// Copyright 2025 LiveKit, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/crane"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/twitchtv/twirp"
	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/agentfs"
	"github.com/livekit/livekit-cli/v3/pkg/config"
	"github.com/livekit/livekit-cli/v3/pkg/util"
	lkproto "github.com/livekit/protocol/livekit"
	"github.com/livekit/protocol/logger"
	"github.com/livekit/server-sdk-go/v2/pkg/cloudagents"
)

const (
	maxSecretFileSize = 1024 * 1024 // 1MB
	buildTimeout      = 15 * time.Minute
)

// Categories for the agent subcommands. They group `lk agent --help` and are
// expanded inline in `lk --help` (see rootHelpTemplate). Names are chosen so
// that cli/v3's alphabetical category order puts local work first.
const (
	agentCategoryLocal = "Build and test agents locally"
	agentCategoryCloud = "Deploy and manage agents on LiveKit Cloud"
)

var agentCommandCategories = map[string]string{
	"init":     agentCategoryLocal,
	"dev":      agentCategoryLocal,
	"start":    agentCategoryLocal,
	"console":  agentCategoryLocal,
	"debugger": agentCategoryLocal,
	"simulate": agentCategoryLocal,
}

// categorizeAgentCommands assigns every visible agent subcommand a category.
// It runs from main() after all init()s have appended their commands, so
// commands registered from other files (console, debugger, simulate) are
// covered without each having to know the category names.
func categorizeAgentCommands() {
	for _, sub := range AgentCommands[0].Commands {
		if sub.Hidden {
			continue
		}
		if cat, ok := agentCommandCategories[sub.Name]; ok {
			sub.Category = cat
		} else {
			sub.Category = agentCategoryCloud
		}
	}
	// Present the local workflow in the order people meet it; everything
	// else keeps its registration order.
	sort.SliceStable(AgentCommands[0].Commands, func(i, j int) bool {
		return agentCommandRank(AgentCommands[0].Commands[i]) < agentCommandRank(AgentCommands[0].Commands[j])
	})
}

var agentLocalOrder = map[string]int{
	"init": 1, "dev": 2, "start": 3, "console": 4, "debugger": 5, "simulate": 6,
}

func agentCommandRank(c *cli.Command) int {
	if r, ok := agentLocalOrder[c.Name]; ok {
		return r
	}
	return 100
}

// agentHelpTemplate is cli/v3's SubcommandHelpTemplate with commands grouped
// by category (via agentSections in main.go), which the stock template does
// not do for subcommands. main.go's HelpPrinter swaps it in for `lk agent`.
const agentHelpTemplate = `NAME:
   {{template "helpNameTemplate" .}}

USAGE:
   {{.FullName}} command [command options]{{if .Description}}

DESCRIPTION:
   {{template "descriptionTemplate" .}}{{end}}{{if .VisibleCommands}}

COMMANDS:{{range $i, $s := agentSections .}}{{if $i}}
{{end}}
   {{if $s.Title}}{{$s.Title}}{{else}}Other{{end}}:{{range $s.Rows}}
     {{.Name}}{{"\t"}}{{.Usage}}{{end}}{{end}}{{end}}{{if .VisibleFlagCategories}}

OPTIONS:{{template "visibleFlagCategoryTemplate" .}}{{else if .VisibleFlags}}

OPTIONS:{{template "visibleFlagTemplate" .}}{{end}}
`

var (
	idFlag = func(required bool) *cli.StringFlag {
		return &cli.StringFlag{
			Name:     "id",
			Usage:    fmt.Sprintf("Agent `ID`. If unset, uses the ID in %s; without that file, the CLI prompts you to choose an agent.", config.LiveKitTOMLFile),
			Required: required,
		}
	}

	idSliceFlag = &cli.StringSliceFlag{
		Name:     "id",
		Usage:    "Filter to one or more agent `IDs`. Repeatable.",
		Required: false,
	}

	attributesFlag = &cli.StringFlag{
		Name:     "attributes",
		Usage:    "`JSON` literal or file path containing an object of string key-value pairs. Use \"-\" to read from stdin.",
		Required: false,
	}

	attributeFlag = &cli.StringSliceFlag{
		Name:     "attribute",
		Usage:    "`KEY=VALUE` attribute to record on the new version. Repeatable. Merged with --attributes, taking precedence on conflicting keys.",
		Required: false,
	}

	// versions filters by attributes instead of recording them.
	versionsAttributesFlag = &cli.StringFlag{
		Name:  "attributes",
		Usage: "Show only versions that have every attribute in this `JSON` object of string key-value pairs, given as a literal or file path. Use \"-\" to read from stdin.",
	}
	versionsAttributeFlag = &cli.StringSliceFlag{
		Name:  "attribute",
		Usage: "Show only versions that have this `KEY=VALUE` attribute. Repeatable; a version must have all of them.",
	}

	noDefaultAttributesFlag = &cli.BoolFlag{
		Name:  "no-default-attributes",
		Usage: "Don't record the default git_commit, git_branch, and git_tree attributes, which are added when the working directory is a git repository.",
	}

	secretsFileFlag = &cli.StringFlag{
		Name:      "secrets-file",
		Usage:     "`FILE` containing secret KEY=VALUE pairs, one per line. Injected as environment variables into the agent.",
		TakesFile: true,
		Required:  false,
	}

	secretsFlag = &cli.StringSliceFlag{
		Name:     "secrets",
		Usage:    "One or more `KEY=VALUE` secrets. Repeat the flag for each secret. Injected as environment variables into the agent. Takes precedence over --secrets-file.",
		Required: false,
	}

	secretsMountFlag = &cli.StringSliceFlag{
		Name:     "secret-mount",
		Usage:    "Path to a `FILE` to load as a file-mounted secret in the agent container.",
		Required: false,
	}

	ignoreEmptySecretsFlag = &cli.BoolFlag{
		Name:     "ignore-empty-secrets",
		Usage:    "If set, will skip environment variables with empty values from secrets files instead of failing.",
		Required: false,
		Value:    false,
	}

	logTypeFlag = &cli.StringFlag{
		Name:     "log-type",
		Usage:    "Log `TYPE` to retrieve. Valid values: deploy, build.",
		Value:    "deploy",
		Required: false,
	}

	regionFlag = &cli.StringFlag{
		Name:     "region",
		Usage:    "`REGION` code to deploy the agent to. If unset, the CLI prompts you to select a region. Required in non-interactive mode.",
		Required: false,
	}

	initRegionFlag = &cli.StringFlag{
		Name:  "region",
		Usage: "`REGION` code to deploy the agent to. Used only with --deploy. If unset, the CLI prompts you to select a region. Required in non-interactive mode.",
	}

	deploymentFlag = &cli.StringFlag{
		Name:     "deployment",
		Usage:    "`NAME` of the deployment. Defaults to production.",
		Required: false,
		Aliases:  []string{"d"},
	}

	// create always deploys to production and deploy keeps the region the agent
	// was created in; both still accept these flags so existing scripts keep working.
	ignoredDeploymentFlag = &cli.StringFlag{
		Name:    "deployment",
		Aliases: []string{"d"},
		Hidden:  true,
	}
	ignoredRegionFlag = &cli.StringFlag{
		Name:   "region",
		Hidden: true,
	}

	deleteDeploymentFlag = &cli.StringFlag{
		Name:    "deployment",
		Usage:   "`NAME` of the non-production deployment to delete. If unset, deletes the entire agent, including production.",
		Aliases: []string{"d"},
	}

	promoteDeploymentFlag = &cli.StringFlag{
		Name:     "deployment",
		Usage:    "`NAME` of the non-production deployment whose image is promoted to production.",
		Required: true,
		Aliases:  []string{"d"},
	}

	agentPrebuiltImageFlag = &cli.StringFlag{
		Name:  "image",
		Usage: "Pre-built `IMAGE` from the local Docker daemon (e.g. myimage:latest). Requires Docker. lk agent deploy ignores --deployment with this flag.",
	}

	agentPrebuiltImageTarFlag = &cli.StringFlag{
		Name:  "image-tar",
		Usage: "Pre-built image from an OCI tar `FILE` (e.g. ./image.tar). No Docker daemon required. lk agent deploy ignores --deployment with this flag.",
	}

	agentRootFlag = &cli.StringFlag{
		Name:  "root",
		Usage: "Override the detected workspace root with `DIR` (relative to the current directory). Source builds upload this root as the build context.",
	}

	skipSDKCheckFlag = &cli.BoolFlag{
		Name:  "skip-sdk-check",
		Usage: "Skip the minimum agent SDK version check",
	}

	AgentCommands = []*cli.Command{
		{
			Name:    "agent",
			Aliases: []string{"a"},
			Usage:   "Build, test, and deploy agents",
			Description: `Everything for LiveKit agents, from a new project to production.

Locally: "init" scaffolds a project, "dev" runs it with hot reload, "console"
lets you talk to it by voice or text, "debugger" lets a coding agent or script
converse with it turn by turn, and "simulate" tests it with Agent Simulations.

On LiveKit Cloud: "create" and "deploy" ship it, then "status", "logs",
"secrets", "versions", "rollback", and the rest manage it.`,
			Commands: []*cli.Command{
				{
					Name:   "init",
					Usage:  "Create a new agent project from a template",
					Before: createInitAgentClient,
					Action: initAgent,
					Flags: []cli.Flag{
						&cli.StringFlag{
							Name:  "lang",
							Usage: "`LANGUAGE` of the starter template. One of python, node. If unset, the CLI asks, with Python preselected. Defaults to Python in non-interactive mode. Ignored with --template or --template-url.",
							Action: func(ctx context.Context, cmd *cli.Command, l string) error {
								if _, ok := starterTemplateURLs[l]; !ok {
									return fmt.Errorf("unsupported language: %s", l)
								}
								return nil
							},
						},
						&cli.BoolFlag{
							Name:  "deploy",
							Usage: "Deploy the agent to LiveKit Cloud after initialization. Implies --install.",
							Value: false,
						},
						templateFlag,
						templateURLFlag,
						templateBranchFlag,
						initRegionFlag,
						installFlag,
						skillsSetupFlag,
					},
					ArgsUsage:                 "[AGENT-NAME]",
					DisableSliceFlagSeparator: true,
				},
				{
					Name:  "create",
					Usage: "Create and deploy a new agent from a folder or workspace member",
					Description: `Create an agent on LiveKit Cloud and save livekit.toml in the agent folder.
Source builds detect pnpm, npm, Yarn, and uv workspace members and upload the
workspace root, including shared packages. Use --root DIR to override detection;
DIR is relative to the current directory and must contain the agent folder.
Missing Dockerfiles and ignore rules are generated for pnpm and uv workspaces.
npm, Yarn, and custom layouts need a Dockerfile written for the root build context.`,
					Action: createAgent,
					Before: createAgentClient,
					Flags: []cli.Flag{
						secretsFlag,
						secretsFileFlag,
						secretsMountFlag,
						ignoreEmptySecretsFlag,
						regionFlag,
						ignoredDeploymentFlag,
						skipSDKCheckFlag,
						agentRootFlag,
						agentPrebuiltImageFlag,
						agentPrebuiltImageTarFlag,
						attributeFlag,
						attributesFlag,
						noDefaultAttributesFlag,
					},
					// NOTE: since secrets may contain commas, or indeed any special character we might want to treat as a flag separator,
					// we disable it entirely here and require multiple --secrets flags to be used.
					DisableSliceFlagSeparator: true,
					ArgsUsage:                 "[working-dir]",
				},
				{
					Name:  "dockerfile",
					Usage: "Generate Dockerfile and .dockerignore for an agent folder or workspace member",
					Description: `Write build artifacts in the agent folder. For pnpm and uv workspace members,
the generated Dockerfile uses the workspace root as its build context and builds
the selected member with its dependencies. Use --root DIR to override detection;
DIR is relative to the current directory and must contain the agent folder.
npm, Yarn, and custom layouts need a Dockerfile written for the root build context.`,
					Before: createAgentClient,
					Action: generateAgentDockerfile,
					Flags: []cli.Flag{
						agentRootFlag,
						&cli.BoolFlag{
							Name:     "overwrite",
							Usage:    "Overwrite existing Dockerfile and .dockerignore files.",
							Required: false,
							Value:    false,
						},
					},
					ArgsUsage: "[working-dir]",
				},
				{
					Name:   "config",
					Usage:  fmt.Sprintf("Write a %s for an existing agent into the working directory", config.LiveKitTOMLFile),
					Before: createAgentClient,
					Action: createAgentConfig,
					Flags: []cli.Flag{
						idFlag(false),
					},
					ArgsUsage: "[working-dir]",
				},
				{
					Name:  "deploy",
					Usage: "Deploy a new version from an agent folder or workspace member",
					Description: `Read livekit.toml from the agent folder and deploy a new version to LiveKit Cloud.
Source builds detect pnpm, npm, Yarn, and uv workspace members, check the SDK
against the root lockfile, and upload the workspace root with the agent Dockerfile.
Use --root DIR to override detection; DIR is relative to the current directory
and must contain the agent folder. Prebuilt image deployments skip workspace detection.`,
					Before: createAgentClient,
					Action: deployAgent,
					Flags: []cli.Flag{
						idFlag(false),
						attributesFlag,
						attributeFlag,
						noDefaultAttributesFlag,
						secretsFlag,
						secretsFileFlag,
						secretsMountFlag,
						ignoredRegionFlag,
						deploymentFlag,
						ignoreEmptySecretsFlag,
						skipSDKCheckFlag,
						agentRootFlag,
						agentPrebuiltImageFlag,
						agentPrebuiltImageTarFlag,
					},
					// NOTE: since secrets may contain commas, or indeed any special character we might want to treat as a flag separator,
					// we disable it entirely here and require multiple --secrets flags to be used.
					DisableSliceFlagSeparator: true,
					ArgsUsage:                 "[working-dir]",
				},
				{
					Name:   "promote",
					Usage:  "Promote an agent to a new deployment",
					Before: createAgentClient,
					Action: promoteAgent,
					Flags: []cli.Flag{
						idFlag(false),
						promoteDeploymentFlag,
					},
					ArgsUsage: "[working-dir]",
				},
				{
					Name:   "status",
					Usage:  "Get the status of an agent",
					Before: createAgentClient,
					Action: getAgentStatus,
					Flags: []cli.Flag{
						idFlag(false),
						jsonFlag,
					},
					ArgsUsage: "[working-dir]",
				},
				{
					Name:   "update",
					Usage:  "Update an agent's metadata and secrets (restarts the agent)",
					Before: createAgentClient,
					Action: updateAgent,
					Flags: []cli.Flag{
						secretsFlag,
						secretsFileFlag,
						secretsMountFlag,
						ignoreEmptySecretsFlag,
					},
					// NOTE: since secrets may contain commas, or indeed any special character we might want to treat as a flag separator,
					// we disable it entirely here and require multiple --secrets flags to be used.
					DisableSliceFlagSeparator: true,
					ArgsUsage:                 "[working-dir]",
				},
				{
					Name:   "restart",
					Usage:  "Restart an agent",
					Before: createAgentClient,
					Action: restartAgent,
					Flags: []cli.Flag{
						idFlag(false),
					},
					ArgsUsage: "[working-dir]",
				},
				{
					Name:   "rollback",
					Usage:  "Roll back an agent to a previous version",
					Before: createAgentClient,
					Action: rollbackAgent,
					Flags: []cli.Flag{
						&cli.StringFlag{
							Name:     "version",
							Usage:    "`VERSION` to roll back to, as listed by lk agent versions.",
							Required: true,
						},
						idFlag(false),
					},
					ArgsUsage: "[working-dir]",
				},
				{
					Name:    "logs",
					Aliases: []string{"tail"},
					Usage:   "Tail an agent's logs",
					Before:  createAgentClient,
					Action:  getLogs,
					Flags: []cli.Flag{
						idFlag(false),
						logTypeFlag,
						deploymentFlag,
						&cli.StringFlag{
							Name:  "version",
							Usage: "`VERSION` whose build log to print, as listed by lk agent versions, such as one whose build failed. With --log-type build (signed-in users only; not with an API key)",
						},
					},
					ArgsUsage: "[working-dir]",
				},
				{
					Name:    "delete",
					Usage:   "Delete an agent",
					Before:  createAgentClient,
					Action:  deleteAgent,
					Aliases: []string{"destroy"},
					Flags: []cli.Flag{
						idFlag(false),
						deleteDeploymentFlag,
					},
					ArgsUsage: "[working-dir]",
				},
				{
					Name:   "versions",
					Usage:  "List versions of an agent",
					Before: createAgentClient,
					Action: listAgentVersions,
					Flags: []cli.Flag{
						idFlag(false),
						versionsAttributeFlag,
						versionsAttributesFlag,
						jsonFlag,
					},
					ArgsUsage: "[working-dir]",
				},
				{
					Name:   "list",
					Usage:  "List the agents in the current project",
					Action: listAgents,
					Before: createAgentClient,
					Flags: []cli.Flag{
						idSliceFlag,
						jsonFlag,
					},
				},
				{
					Name:   "secrets",
					Usage:  "List an agent's secrets",
					Before: createAgentClient,
					Action: listAgentSecrets,
					Flags: []cli.Flag{
						idFlag(false),
						jsonFlag,
					},
					ArgsUsage: "[working-dir]",
				},
				{
					Name:   "update-secrets",
					Usage:  "Update an agent's secrets (restarts the agent)",
					Before: createAgentClient,
					Action: updateAgentSecrets,
					Flags: []cli.Flag{
						secretsFlag,
						secretsFileFlag,
						secretsMountFlag,
						ignoreEmptySecretsFlag,
						idFlag(false),
						&cli.BoolFlag{
							Name:     "overwrite",
							Usage:    "Replace all of the agent's existing secrets with the ones given, instead of adding to and updating them. Asks for confirmation unless --yes.",
							Required: false,
							Value:    false,
						},
					},
					// NOTE: since secrets may contain commas, or indeed any special character we might want to treat as a flag separator,
					// we disable it entirely here and require multiple --secrets flags to be used.
					DisableSliceFlagSeparator: true,
					ArgsUsage:                 "[working-dir]",
				},
				privateLinkCommands,
			},
		},
	}
	subdomainPattern = regexp.MustCompile(`^(?:https?|wss?)://([^.]+)\.`)
	agentsClient     agentAPI
	ignoredSecrets   = []string{
		"LIVEKIT_API_KEY",
		"LIVEKIT_API_SECRET",
		"LIVEKIT_URL",
	}
)

func noAgentError() error {
	return fmt.Errorf("no agent project detected in the current directory\n\n" +
		"Make sure you are running this command from an agent project directory\n" +
		"containing one of: pyproject.toml, requirements.txt, uv.lock, package.json, or lock files.\n\n" +
		"To get started, see: https://docs.livekit.io/agents/quickstart")
}

// createAgentClient is the Before of the commands whose argument is an
// existing agent's directory. The directory comes first: resolving the
// project reads (and caches, see requireConfig) the livekit.toml in it, which
// must be that agent's rather than the current directory's.
func createAgentClient(ctx context.Context, cmd *cli.Command) (context.Context, error) {
	if cmd.NArg() > 0 {
		workingDir = cmd.Args().First()
	}
	if _, err := requireProjectForSDK(ctx, cmd); err != nil {
		return ctx, err
	}
	return createAgentClientForDir(ctx, cmd)
}

// createInitAgentClient is the Before of `agent init`, whose argument names
// the directory it creates. The project comes from the current directory, as
// for an agent made there; then the new agent's directory becomes the working
// directory, without the current directory's livekit.toml, which belongs to
// another agent.
func createInitAgentClient(ctx context.Context, cmd *cli.Command) (context.Context, error) {
	if _, err := requireProjectForSDK(ctx, cmd, confirmProject); err != nil {
		return ctx, err
	}
	if cmd.NArg() > 0 {
		workingDir = cmd.Args().First()
		lkConfig = nil
	}
	return createAgentClientForDir(ctx, cmd)
}

// createAgentClientForDir creates agentsClient and privateLinksClient for the
// resolved project, once it's checked against the livekit.toml in workingDir,
// if any. cmd picks their backend (see newAgentAPI).
func createAgentClientForDir(ctx context.Context, cmd *cli.Command) (context.Context, error) {
	// If a project has been manually selected that conflicts with the agent's config,
	// or if the config file is malformed, this is an error. If the config does not exist,
	// we assume it gets created later.
	configExists, err := requireConfig(workingDir, tomlFilename)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return ctx, err
	}
	if configExists {
		projectSubdomainMatch := subdomainPattern.FindStringSubmatch(project.URL)
		if len(projectSubdomainMatch) < 2 {
			return ctx, fmt.Errorf("invalid project URL [%s]", project.URL)
		}
		if projectSubdomainMatch[1] != lkConfig.Project.Subdomain {
			return ctx, fmt.Errorf("project does not match agent subdomain [%s]", lkConfig.Project.Subdomain)
		}
	}

	agentsClient, privateLinksClient, err = newAgentAPI(cmd, project)
	if err != nil {
		return ctx, err
	}
	return ctx, nil
}

// starterTemplateURLs maps each `lk agent init` language to the template it
// scaffolds when no explicit template is given.
var starterTemplateURLs = map[string]string{
	"python": "https://github.com/livekit-examples/agent-starter-python",
	"node":   "https://github.com/livekit-examples/agent-starter-node",
}

// newAgentsClient returns a cloud agents client for pc. For a session project
// its requests (twirp calls, the log/build streams and image pushes alike) go
// through an HTTP client that swaps in session tokens.
func newAgentsClient(pc *config.ProjectConfig) (*cloudagents.Client, error) {
	opts := []cloudagents.ClientOption{cloudagents.WithProject(pc.URL, pc.APIKey, pc.APISecret)}
	if src := sessionTokenSource(pc); src != nil {
		opts = append(opts, cloudagents.WithHTTPClient(&http.Client{Transport: src.Transport(nil)}))
	}
	return cloudagents.New(opts...)
}

func initAgent(ctx context.Context, cmd *cli.Command) error {
	// TODO: (@rektdeckard) move compatibility flag into template index,
	// then show template picker containing only compatible templates
	if !cmd.IsSet("template") && !cmd.IsSet("template-url") {
		lang := cmd.String("lang")
		if lang == "" {
			// Preset so the select opens on Python; non-interactive runs keep it.
			lang = "python"
		}
		if !cmd.IsSet("lang") && !SkipPrompts(cmd) {
			if err := huh.NewSelect[string]().
				Title("Select the language for your agent project").
				Options(
					huh.NewOption("Python", "python"),
					huh.NewOption("Node.js", "node"),
				).
				Value(&lang).
				WithTheme(util.FormTheme()).
				Run(); err != nil {
				return err
			}
		}
		templateURL = starterTemplateURLs[lang]
	}

	logger.Debugw("Initializing agent project", "working-dir", workingDir)

	appName = cmd.Args().First()
	if appName == "" {
		appName = project.Name
	}

	// Run template bootstrap
	shouldDeploy := cmd.Bool("deploy")
	if shouldDeploy {
		cmd.Set("install", "true")
	}
	if err := setupTemplateWith(ctx, cmd, func(ctx context.Context, cmd *cli.Command, dir string) error {
		// Best-effort, like dependency install: the project is still usable.
		if err := setupProjectSkills(ctx, cmd, dir); err != nil {
			out.Warnf("Couldn't install coding agent skills: %v\nRun %s in ./%s to try again.", err, "lk skills install", dir)
		}
		return nil
	}); err != nil {
		return err
	}
	// The new agent is in the directory just made (named by the argument, the
	// project or the prompt), with its own livekit.toml: the current
	// directory's, if any, is another agent's.
	workingDir, lkConfig = appName, nil

	// Deploy if requested
	if shouldDeploy {
		out.Status("Deploying agent...")
		if err := createAgent(ctx, cmd); err != nil {
			return fmt.Errorf("failed to deploy agent: %w", err)
		}
	}

	return nil
}

func createAgent(ctx context.Context, cmd *cli.Command) error {
	subdomainMatches := subdomainPattern.FindStringSubmatch(project.URL)
	if len(subdomainMatches) < 2 {
		return fmt.Errorf("invalid project URL [%s]", project.URL)
	}

	// We have a configured project, but don't need to double-confirm if it was
	// set via a command line flag, because intent is clear.
	if !cmd.IsSet("project") {
		useProject := true
		if !SkipPrompts(cmd) {
			if err := huh.NewForm(huh.NewGroup(util.Confirm().
				Title(fmt.Sprintf("Use project [%s] (%s) to create agent deployment?", project.Name, project.URL)).
				Value(&useProject).
				Affirmative("Yes").
				Negative("No, select another...").
				WithTheme(util.FormTheme()))).
				Run(); err != nil {
				return err
			}
		}
		if !useProject {
			if isSessionProject(project) {
				return errors.New("rerun with --project to choose another project")
			}
			if _, err := selectProject(ctx, cmd); err != nil {
				return err
			}
			(&resolvedProject{project: project, source: sourceSelected}).announce()
			var err error
			// Recreate the client with the new project
			agentsClient, privateLinksClient, err = newAgentAPI(cmd, project)
			if err != nil {
				return err
			}

			// Re-parse the project URL to get the subdomain
			subdomainMatches = subdomainPattern.FindStringSubmatch(project.URL)
			if len(subdomainMatches) < 2 {
				return fmt.Errorf("invalid project URL [%s]", project.URL)
			}
		}
	}

	logger.Debugw("Creating agent", "working-dir", workingDir)
	configExists, err := requireConfig(workingDir, tomlFilename)
	if err != nil && configExists {
		return err
	}

	if configExists && lkConfig.Agent != nil {
		out.Statusf("Using agent configuration [%s]", util.Accented(tomlFilename))
		// The agent is created in the project chosen above, so that's the
		// project its livekit.toml must name once it holds the new agent's
		// ID. They differ when a template brought its own livekit.toml, or
		// another project was selected above.
		if sub := subdomainMatches[1]; lkConfig.Project.Subdomain != sub {
			out.Statusf("Setting the project in [%s] to [%s], was [%s]", util.Accented(tomlFilename), util.Accented(sub), lkConfig.Project.Subdomain)
			lkConfig.Project.Subdomain = sub
		}
	} else {
		lkConfig = config.NewLiveKitTOML(subdomainMatches[1]).WithDefaultAgent()
	}
	out.Status("Creating new agent deployment")

	secrets, err := requireSecrets(ctx, cmd, false, false)
	if err != nil {
		return err
	}

	settingsMap, err := getClientSettings(ctx)
	if err != nil {
		return err
	}

	attrs, err := resolveDeployAttributes(ctx, cmd)
	if err != nil {
		return err
	}

	imageRef := cmd.String("image")
	imageTar := cmd.String("image-tar")
	// Prebuilt image: no local project layout is required; skip language/dockerfile/sdk checks.
	if imageRef != "" || imageTar != "" {
		region, err := resolveRegion(cmd, settingsMap, "Select region for agent deployment")
		if err != nil {
			return err
		}
		buildContext, cancel := context.WithTimeout(ctx, buildTimeout)
		defer cancel()
		regions := []string{region}
		agentID, err := agentsClient.RegisterAgent(buildContext, secrets, regions)
		if err != nil {
			if twerr, ok := err.(twirp.Error); ok {
				return fmt.Errorf("unable to create agent: %s", twerr.Msg())
			}
			return fmt.Errorf("unable to create agent: %w", err)
		}
		lkConfig.Agent.ID = agentID
		if err := lkConfig.SaveTOMLFile(workingDir, tomlFilename); err != nil {
			return err
		}
		out.Statusf("Created agent with ID [%s]", util.Accented(agentID))
		if err := deployPrebuiltImage(buildContext, agentID, imageRef, imageTar, attrs); err != nil {
			return err
		}
		return renderAgentDone(cmd, agentID, "created")
	}

	workspace, err := resolveAgentWorkspace(cmd)
	if err != nil {
		return err
	}

	projectType, err := agentfs.DetectProjectType(os.DirFS(workingDir))
	if err != nil {
		return noAgentError()
	}
	out.Statusf("Detected agent language [%s]", util.Accented(string(projectType)))

	if err := requireDockerfile(ctx, cmd, workingDir, projectType, settingsMap, workspace); err != nil {
		return err
	}

	if err := agentfs.CheckSDKVersion(workingDir, projectType, settingsMap, workspace); err != nil {
		if cmd.Bool("skip-sdk-check") {
			out.Warnf("Error checking SDK version: %v, skipping...", err)
		} else {
			return err
		}
	}

	region, err := resolveRegion(cmd, settingsMap, "Select region for agent deployment")
	if err != nil {
		return err
	}

	buildContext, cancel := context.WithTimeout(ctx, buildTimeout)
	defer cancel()
	regions := []string{region}

	excludeFiles := []string{fmt.Sprintf("**/%s", config.LiveKitTOMLFile)}
	source, err := prepareAgentSource(workspace, excludeFiles)
	if err != nil {
		return err
	}
	resp, err := agentsClient.CreateAgent(buildContext, source, secrets, regions, attrs, excludeFiles, os.Stderr)
	if err != nil {
		// For a signed-in user, CreateAgent can fail after it created the agent.
		// Save its ID then, as the --image path does once it registers the
		// agent, so that `lk agent deploy` and `lk agent status` find it.
		var created *agentCreatedError
		if errors.As(err, &created) {
			lkConfig.Agent.ID = created.agentID
			if saveErr := lkConfig.SaveTOMLFile(workingDir, tomlFilename); saveErr != nil {
				return errors.Join(fmt.Errorf("unable to create agent: %w", err), saveErr)
			}
			out.Statusf("Created agent with ID [%s]", util.Accented(created.agentID))
		}
		if errors.Is(err, context.Canceled) {
			// The client disconnected (Ctrl-C). A build that the server has started runs
			// to completion, so this is not a failure. With an API key, lk can't tell
			// whether the request got that far, so the line doesn't say that it did.
			// When no agent ID was saved locally (created is nil), `lk agent status`
			// finds no agent, so point at `list`.
			check := "list"
			if created != nil {
				check = "status"
			}
			out.Statusf("Disconnected. If the build started, it continues on the server; run `lk agent %s` to check.", check)
			return nil
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("build timed out possibly due to large image size")
		}
		if twerr, ok := err.(twirp.Error); ok {
			return fmt.Errorf("unable to create agent: %s", twerr.Msg())
		}
		return fmt.Errorf("unable to create agent: %w", err)
	}

	lkConfig.Agent.ID = resp.AgentId
	if err := lkConfig.SaveTOMLFile(workingDir, tomlFilename); err != nil {
		return err
	}

	out.Statusf("Created agent with ID [%s]", util.Accented(resp.AgentId))

	out.Status("Build completed - You can view build logs later with `lk agent logs --log-type=build`")

	// With --json the result is the agent, on stdout, so lk doesn't offer to
	// follow the runtime log there.
	if cmd.Bool("json") {
		return renderAgentDone(cmd, resp.AgentId, "created")
	}
	if !SkipPrompts(cmd) {
		viewLogs := true
		if err := huh.NewForm(
			huh.NewGroup(
				util.Confirm().
					Title("Agent deploying. Would you like to view logs?").
					Description("You can view logs later with `lk agent logs`").
					Value(&viewLogs).
					WithTheme(util.FormTheme()),
			),
		).Run(); err != nil {
			return err
		} else if viewLogs {
			if len(resp.ServerRegions) == 0 {
				return fmt.Errorf("agent [%s] was created, but no region was returned to stream its logs from; view them with `lk agent logs`", resp.AgentId)
			}
			out.Status("Tailing runtime logs...safe to exit at any time")
			return tailCreatedAgentLogs(ctx, agentsClient, lkConfig.Agent.ID, resp.ServerRegions[0], os.Stdout)
		}
	}
	return nil
}

func createAgentConfig(ctx context.Context, cmd *cli.Command) error {
	if _, err := os.Stat(tomlFilename); err == nil {
		overwrite := false
		if SkipPrompts(cmd) {
			overwrite = true
		} else {
			var overwriteVal bool
			if err := huh.NewForm(
				huh.NewGroup(
					util.Confirm().
						Title(
							fmt.Sprintf("Config file [%s] file already exists. Overwrite?", tomlFilename),
						).
						Value(&overwriteVal).
						WithTheme(util.FormTheme()),
				),
			).
				Run(); err != nil {
				return err
			}
			overwrite = overwriteVal
		}
		if !overwrite {
			return fmt.Errorf("config file [%s] already exists", util.Accented(tomlFilename))
		}
	}

	agentID := cmd.String("id")
	if agentID == "" {
		configExists, err := requireConfig(workingDir, tomlFilename)
		if err != nil && configExists {
			return err
		}

		if configExists && lkConfig.HasAgent() {
			agentID = lkConfig.Agent.ID
		} else {
			agentID, err = selectAgent(ctx, cmd, false)
			if err != nil {
				return err
			}
		}
	}

	response, err := agentsClient.ListAgents(ctx, &lkproto.ListAgentsRequest{
		AgentId: agentID,
	})
	if err != nil {
		if twerr, ok := err.(twirp.Error); ok {
			return fmt.Errorf("unable to list agents: %s", twerr.Msg())
		}
		return fmt.Errorf("unable to list agents: %w", err)
	}
	if len(response.Agents) == 0 {
		return fmt.Errorf("agent not found")
	}

	subdomainPattern := regexp.MustCompile(`^(?:https?|wss?)://([^.]+)\.`)
	matches := subdomainPattern.FindStringSubmatch(project.URL)
	if len(matches) < 1 {
		return fmt.Errorf("invalid project URL: %s", project.URL)
	}

	agent := response.Agents[0]
	lkConfig := config.NewLiveKitTOML(matches[1])
	lkConfig.Agent = &config.LiveKitTOMLAgentConfig{
		ID: agent.AgentId,
	}

	if err := lkConfig.SaveTOMLFile(workingDir, tomlFilename); err != nil {
		return err
	}
	return nil
}

func deployAgent(ctx context.Context, cmd *cli.Command) error {
	agentId, err := getAgentID(ctx, cmd, workingDir, tomlFilename, false)
	if err != nil {
		return err
	}

	buildContext, cancel := context.WithTimeout(ctx, buildTimeout)
	defer cancel()

	attrs, err := resolveDeployAttributes(buildContext, cmd)
	if err != nil {
		return err
	}

	secrets, err := requireSecrets(ctx, cmd, false, true)
	if err != nil {
		return err
	}

	// --image or --image-tar: skip source build and push a prebuilt image via the OCI proxy.
	imageRef := cmd.String("image")
	imageTar := cmd.String("image-tar")
	if imageRef != "" || imageTar != "" {
		if len(secrets) > 0 {
			resp, err := agentsClient.UpdateAgentSecrets(buildContext, &lkproto.UpdateAgentSecretsRequest{
				AgentId: agentId,
				Secrets: secrets,
			})
			if err != nil {
				if twerr, ok := err.(twirp.Error); ok {
					return fmt.Errorf("unable to update agent secrets: %s", twerr.Msg())
				}
				return fmt.Errorf("unable to update agent secrets: %w", err)
			}
			if !resp.Success {
				return fmt.Errorf("failed to update agent secrets: %s", resp.Message)
			}
		}
		if err := deployPrebuiltImage(buildContext, agentId, imageRef, imageTar, attrs); err != nil {
			return fmt.Errorf("unable to deploy prebuilt image: %w", err)
		}
		out.Status("Deployed agent")
		// No deployment in the result: a prebuilt image doesn't go to the
		// one --deployment names (see the flag's help).
		return renderAgentDone(cmd, agentId, "deployed")
	}

	workspace, err := resolveAgentWorkspace(cmd)
	if err != nil {
		return err
	}

	projectType, err := agentfs.DetectProjectType(os.DirFS(workingDir))
	if err != nil {
		return noAgentError()
	}
	out.Statusf("Detected agent language [%s]", util.Accented(string(projectType)))

	settingsMap, err := getClientSettings(ctx)
	if err != nil {
		return err
	}

	if err := agentfs.CheckSDKVersion(workingDir, projectType, settingsMap, workspace); err != nil {
		if cmd.Bool("skip-sdk-check") {
			out.Warnf("Error checking SDK version: %v, skipping...", err)
		} else {
			return err
		}
	}

	agentDeployment := ""
	if cmd.IsSet("deployment") {
		agentDeployment = cmd.String("deployment")
		out.Statusf("Using deployment [%s]", util.Accented(agentDeployment))
	}

	excludeFiles := []string{fmt.Sprintf("**/%s", config.LiveKitTOMLFile)}
	source, err := prepareAgentSource(workspace, excludeFiles)
	if err != nil {
		return err
	}
	if err := agentsClient.DeployAgentV2(buildContext, agentId, source, secrets, attrs, agentDeployment, excludeFiles, os.Stderr); err != nil {
		if errors.Is(err, context.Canceled) {
			// The client disconnected (Ctrl-C). Deploys are durable — the build runs to
			// completion and deploys on the server regardless, so this is not a failure.
			out.Status("Disconnected. The deploy continues on the server; run `lk agent status` to check.")
			return nil
		}
		if twerr, ok := err.(twirp.Error); ok {
			return fmt.Errorf("unable to deploy agent: %s", twerr.Msg())
		}
		return fmt.Errorf("unable to deploy agent: %w", err)
	}

	reportDeployment(ctx, agentId, agentDeployment)
	return renderAgentDone(cmd, agentId, "deployed", "deployment", deploymentName(agentDeployment))
}

// renderAgentDone is the --json result of lk agent create and deploy, which
// say what they did on stderr as they go: the agent's ID and done, which is
// true, with fields, as in {"id": "CA_1", "deployed": true, "deployment":
// "production"}. Neither command gets the new version from the server, so
// the result names none: lk agent versions --json lists it. Without --json
// it prints nothing.
func renderAgentDone(cmd *cli.Command, agentID, done string, fields ...any) error {
	if !cmd.Bool("json") {
		return nil
	}
	return renderDone(cmd, "", done, append([]any{"id", agentID}, fields...)...)
}

// reportDeployment prints a summary of a completed deployment — the agent name,
// the target deployment, and links to the agent details page and the agent
// console for the deployment. It resolves the name with a single ListAgents
// call; on any failure it falls back to the minimal status line so a successful
// deploy is never reported as a failure.
//
// The version is intentionally omitted: the deploy API doesn't return the new
// version, the agent-level version reflects the production deployment (wrong
// for a non-production deploy), and the per-deployment version isn't populated
// until the agent is scraped. There is no source that is both correct and ready
// synchronously at deploy time, so reporting it would risk showing the wrong
// version.
func reportDeployment(ctx context.Context, agentID, deployment string) {
	targetDeployment := deployment
	if targetDeployment == "" {
		targetDeployment = "production"
	}

	// Read the agent-level name, not the per-region AgentDeployments entry: the
	// per-region fields aren't populated until the agent is scraped (a reconcile
	// that runs shortly after deploy), so right after a deploy they can be empty.
	// The agent-level name is set from agent metadata and is what `lk agent list`
	// shows immediately after deploy.
	agentName := ""
	if res, err := agentsClient.ListAgents(ctx, &lkproto.ListAgentsRequest{AgentId: agentID}); err == nil {
		for _, agent := range res.Agents {
			if agent.AgentId != agentID {
				continue
			}
			agentName = agent.AgentName
		}
	}

	summary := "Completed deployment of agent"
	if agentName != "" {
		summary += fmt.Sprintf(" %s", util.Accented(agentName))
	}
	summary += fmt.Sprintf(" to %s", util.Accented(targetDeployment))
	out.Status(summary)

	// Links use the same ws URL the deploy ran against; both are "" for
	// non-cloud projects, in which case nothing is printed.
	wsURL := project.URL
	if link := cloudAgentURL(wsURL, agentID); link != "" {
		out.Statusf("Agent details: %s", consoleLinkLabel(link))
	}
	if link := cloudConsoleURL(wsURL, agentName, deployment); link != "" {
		out.Statusf("Test in Agent Console: %s", consoleLinkLabel(link))
	}
}

// consoleLinkLabel accents a URL and makes it a clickable OSC 8 hyperlink on
// interactive terminals, matching how `lk agent start` renders console links.
func consoleLinkLabel(link string) string {
	label := util.Accented(link)
	if out.Interactive() {
		label = util.Hyperlink(link, label)
	}
	return label
}

func promoteAgent(ctx context.Context, cmd *cli.Command) error {
	agentID, err := getAgentID(ctx, cmd, workingDir, tomlFilename, false)
	if err != nil {
		return err
	}
	agentDeployment := cmd.String("deployment")
	if agentDeployment == "" {
		return fmt.Errorf("cannot promote production deployment")
	}
	if err := agentsClient.PromoteAgent(ctx, agentID, agentDeployment, ""); err != nil {
		if twerr, ok := err.(twirp.Error); ok {
			return fmt.Errorf("unable to promote agent: %s", twerr.Msg())
		}
		return fmt.Errorf("unable to promote agent: %w", err)
	}
	return util.RenderAction(out, cmd.Bool("json"), "id", agentID, "promoted",
		fmt.Sprintf("Promoted agent from deployment [%s] to production", util.Accented(agentDeployment)))
}

// deployPrebuiltImage pushes a locally-built image through the cloud-agents OCI proxy.
// Exactly one of imageRef (Docker daemon via the Docker API) or imageTar must be non-empty.
func deployPrebuiltImage(ctx context.Context, agentID, imageRef, imageTar string, attrs map[string]string) error {
	target, err := agentsClient.GetPushTarget(ctx, agentID)
	if err != nil {
		return fmt.Errorf("failed to get push target: %w", err)
	}

	var img v1.Image
	if imageRef != "" {
		imageRef = strings.TrimSpace(imageRef)
		out.Statusf("Loading image from Docker daemon [%s]", util.Accented(imageRef))
		var dockerCloser io.Closer
		img, dockerCloser, err = agentfs.LoadDockerDaemonImage(ctx, imageRef)
		if err != nil {
			return err
		}
		defer dockerCloser.Close()
	} else {
		out.Statusf("Loading image from [%s]", util.Accented(imageTar))
		img, err = crane.Load(imageTar)
		if err != nil {
			return fmt.Errorf("failed to load image: %w", err)
		}
	}

	proxyRef := fmt.Sprintf("%s/%s:%s", target.ProxyHost, target.Name, target.Tag)
	out.Statusf("Pushing image [%s]", util.Accented(proxyRef))

	rt := agentsClient.NewRegistryTransport(attrs)
	if err := crane.Push(img, proxyRef,
		crane.WithTransport(rt),
		crane.WithAuth(authn.Anonymous),
	); err != nil {
		return fmt.Errorf("failed to push image: %w", err)
	}
	return nil
}

func getAgentStatus(ctx context.Context, cmd *cli.Command) error {
	agentID, err := getAgentID(ctx, cmd, workingDir, tomlFilename, false)
	if err != nil {
		return err
	}

	res, err := agentsClient.ListAgents(ctx, &lkproto.ListAgentsRequest{
		AgentId: agentID,
	})
	if err != nil {
		if twerr, ok := err.(twirp.Error); ok {
			return fmt.Errorf("unable to list agents: %s", twerr.Msg())
		}
		return fmt.Errorf("unable to list agents: %w", err)
	}

	if len(res.Agents) == 0 {
		return fmt.Errorf("no agents found")
	}

	if cmd.Bool("json") {
		util.PrintJSON(res)
		return nil
	}

	var rows [][]string
	for _, agent := range res.Agents {
		for _, regionalAgent := range agent.AgentDeployments {
			curCPU := "-"
			curMem := "-"
			agentName := "--"
			deployment := "--"
			lastScrapedAt := "--"
			if regionalAgent.LastScrapedAt != nil {
				lastScrapedAt = util.FormatRFC3339(regionalAgent.LastScrapedAt.AsTime(), "--")
			}

			if regionalAgent.LastScrapedAt != nil {
				// deployment, cpu, mem, replicas, name
				curCPU, err = agentfs.ParseCpu(regionalAgent.CurCpu)
				if err != nil {
					logger.Errorw("error parsing cpu", err)
				}
				curMem, err = agentfs.ParseMem(regionalAgent.CurMem, false)
				if err != nil {
					logger.Errorw("error parsing mem", err)
				}
				agentName = regionalAgent.AgentName
			}

			if regionalAgent.DeploymentEnabled {
				deployment = regionalAgent.Deployment
				if deployment == "" {
					deployment = "production"
				}
			}

			memLimit, err := agentfs.ParseMem(regionalAgent.MemLimit, true)
			if err != nil {
				logger.Errorw("error parsing mem req", err)
			}

			version := regionalAgent.Version
			if version == "" {
				version = agent.Version
			}

			rows = append(rows, []string{
				agent.AgentId,
				agentName,
				version,
				regionalAgent.Region,
				deployment,
				regionalAgent.Status,
				fmt.Sprintf("%s / %s", curCPU, regionalAgent.CpuLimit),
				fmt.Sprintf("%s / %s", curMem, memLimit),
				fmt.Sprintf("%d / %d / %d", regionalAgent.Replicas, regionalAgent.MinReplicas, regionalAgent.MaxReplicas),
				util.FormatRFC3339(agent.DeployedAt.AsTime(), "--"),
				lastScrapedAt,
			})
		}
	}

	t := util.CreateTable().
		Headers(
			"ID",
			"Name",
			"Version",
			"Region",
			"Deployment",
			"Status",
			"CPU",
			"Mem",
			"Replicas",
			"Deployed At",
			"Last Observed",
		).
		Rows(rows...)

	out.Result(t)
	return nil
}

func restartAgent(ctx context.Context, cmd *cli.Command) error {
	agentID, err := getAgentID(ctx, cmd, workingDir, tomlFilename, false)
	if err != nil {
		return err
	}

	resp, err := agentsClient.RestartAgent(ctx, &lkproto.RestartAgentRequest{
		AgentId: agentID,
	})
	if err != nil {
		if twerr, ok := err.(twirp.Error); ok {
			return fmt.Errorf("unable to restart agent: %s", twerr.Msg())
		}
		return fmt.Errorf("unable to restart agent: %w", err)
	}
	if !resp.Success {
		return fmt.Errorf("failed to restart agent: %s", resp.Message)
	}

	return util.RenderAction(out, cmd.Bool("json"), "id", agentID, "restarted",
		fmt.Sprintf("Restarted agent [%s]", util.Accented(agentID)))
}

func updateAgent(ctx context.Context, cmd *cli.Command) error {
	configExists, err := requireConfig(workingDir, tomlFilename)
	if err != nil && configExists {
		return err
	}
	if !configExists {
		return fmt.Errorf("config file [%s] required to update agent", tomlFilename)
	}
	if !lkConfig.HasAgent() {
		return fmt.Errorf("no agent config found in [%s]", tomlFilename)
	}

	req := &lkproto.UpdateAgentRequest{
		AgentId: lkConfig.Agent.ID,
	}

	secrets, err := requireSecrets(ctx, cmd, false, true)
	if err != nil {
		return err
	}
	if len(secrets) > 0 {
		req.Secrets = secrets
	}

	var resp *lkproto.UpdateAgentResponse
	err = out.Await("Updating agent ["+util.Accented(lkConfig.Agent.ID)+"]", ctx, func(ctx context.Context) error {
		var clientErr error
		resp, clientErr = agentsClient.UpdateAgent(ctx, req)
		return clientErr
	})
	if err != nil {
		if twerr, ok := err.(twirp.Error); ok {
			return fmt.Errorf("unable to update agent: %s", twerr.Msg())
		}
		return fmt.Errorf("unable to update agent: %w", err)
	}

	if resp.Success {
		// The agent's config is unchanged, so there's nothing to save: saving
		// it to the current directory would overwrite another agent's when
		// the agent's directory was given.
		return util.RenderAction(out, cmd.Bool("json"), "id", lkConfig.Agent.ID, "updated",
			fmt.Sprintf("Updated agent [%s]", util.Accented(lkConfig.Agent.ID)))
	}

	return fmt.Errorf("failed to update agent: %s", resp.Message)
}

func rollbackAgent(ctx context.Context, cmd *cli.Command) error {
	agentID, err := getAgentID(ctx, cmd, workingDir, tomlFilename, false)
	if err != nil {
		return err
	}

	var resp *lkproto.RollbackAgentResponse
	err = out.Await("Rolling back agent ["+util.Accented(agentID)+"]", ctx, func(ctx context.Context) error {
		var clientErr error
		resp, clientErr = agentsClient.RollbackAgent(ctx, &lkproto.RollbackAgentRequest{
			AgentId: agentID,
			Version: cmd.String("version"),
		})
		return clientErr
	})

	if err != nil {
		if twerr, ok := err.(twirp.Error); ok {
			return fmt.Errorf("unable to rollback agent: %s", twerr.Msg())
		}
		return fmt.Errorf("unable to rollback agent: %w", err)
	}

	if !resp.Success {
		return fmt.Errorf("failed to rollback agent %s", resp.Message)
	}

	return util.RenderAction(out, cmd.Bool("json"), "id", agentID, "rolledBack",
		fmt.Sprintf("Rolled back agent [%s] to version [%s]", util.Accented(agentID), util.Accented(cmd.String("version"))))
}

// agentLogsModeFlags: only the Public API reads a build log by its version.
// With an API key, cloud agents streams the log of the version that a
// deployment runs.
var agentLogsModeFlags = authModeFlags{userAuthOnly: []string{"version"}}

func getLogs(ctx context.Context, cmd *cli.Command) error {
	if err := agentLogsModeFlags.validate(cmd); err != nil {
		return err
	}
	logType, version := cmd.String("log-type"), cmd.String("version")
	switch {
	case cmd.IsSet("version") && version == "":
		return errors.New("--version needs a version, as listed by `lk agent versions`")
	case version != "" && logType != buildLogType:
		return errors.New("--version names a build, so it needs --log-type build: a runtime log is the log of a deployment")
	case version != "" && cmd.String("deployment") != "":
		return errors.New("pass --version or --deployment, not both: --deployment prints the build log of the version that the deployment runs")
	}

	agentID, err := getAgentID(ctx, cmd, workingDir, tomlFilename, true)
	if err != nil {
		return err
	}

	// For a signed-in user, lk reads a build log from the Public API by the
	// agent's version, so it needs no deployment to stream from.
	if logType == buildLogType && userAuthEnabled(cmd) {
		if api, ok := agentsClient.(*userAuthAgentAPI); ok {
			return api.WriteBuildLog(ctx, agentID, cmd.String("deployment"), version, os.Stdout)
		}
		return agentsClient.StreamLogs(ctx, logType, agentID, cmd.String("deployment"), os.Stdout, "")
	}

	response, err := agentsClient.ListAgents(ctx, &lkproto.ListAgentsRequest{
		AgentId: agentID,
	})
	if err != nil {
		return err
	}

	if len(response.Agents) == 0 || len(response.Agents[0].AgentDeployments) == 0 {
		return fmt.Errorf("no agent deployments found")
	}

	return agentsClient.StreamLogs(ctx, cmd.String("log-type"), agentID, cmd.String("deployment"), os.Stdout, response.Agents[0].AgentDeployments[0].ServerRegion)
}

func deleteAgent(ctx context.Context, cmd *cli.Command) error {
	agentID, err := getAgentID(ctx, cmd, workingDir, tomlFilename, false)
	if err != nil {
		return err
	}

	agentDeployment := cmd.String("deployment")
	agentMsg := fmt.Sprintf("agent [%s]", util.Accented(agentID))
	if agentDeployment != "" {
		agentMsg = fmt.Sprintf("deployment [%s] of agent [%s]", util.Accented(agentDeployment), util.Accented(agentID))
	}

	refusal := fmt.Sprintf("this deletes agent [%s], which can't be undone", agentID)
	if agentDeployment != "" {
		refusal = fmt.Sprintf("this deletes deployment [%s] of agent [%s], which can't be undone", agentDeployment, agentID)
	}
	if err := requireYesIfCantAsk(cmd, refusal); err != nil {
		return err
	}
	if !SkipPrompts(cmd) {
		var confirmDelete bool
		if err := huh.NewForm(
			huh.NewGroup(
				util.Confirm().
					Title(fmt.Sprintf("Are you sure you want to delete %s?", agentMsg)).
					Value(&confirmDelete).
					WithTheme(util.FormTheme()),
			),
		).Run(); err != nil {
			return err
		}

		if !confirmDelete {
			return nil
		}
	}

	var res *lkproto.DeleteAgentResponse
	if err = out.Await(
		fmt.Sprintf("Deleting %s", agentMsg),
		ctx,
		func(ctx context.Context) error {
			var clientErr error
			res, clientErr = agentsClient.DeleteAgent(ctx, &lkproto.DeleteAgentRequest{
				AgentId:    agentID,
				Deployment: agentDeployment,
			})
			return clientErr
		},
	); err != nil {
		if twerr, ok := err.(twirp.Error); ok {
			return fmt.Errorf("unable to delete agent: %s", twerr.Msg())
		}
		return fmt.Errorf("unable to delete agent: %w", err)
	}

	if !res.Success {
		return fmt.Errorf("failed to delete agent %s", res.Message)
	}

	// With --deployment the agent is still there: the JSON names the
	// deployment that was deleted, and the agent it was a deployment of.
	fields := []any{"id", agentID}
	if agentDeployment != "" {
		fields = append(fields, "deployment", agentDeployment)
	}
	return renderDone(cmd, fmt.Sprintf("Deleted %s", agentMsg), "deleted", fields...)
}

// resolveAttributes merges attribute inputs from the --attributes JSON flag
// (literal, file path, or "-" for stdin) and the repeatable --attribute
// key=value flag. The key=value pairs take precedence over the JSON object on
// conflicting keys. Returns nil when neither flag is set.
func resolveAttributes(cmd *cli.Command) (map[string]string, error) {
	attrs := map[string]string{}
	if cmd.IsSet(attributesFlag.Name) {
		if _, err := ReadJSONFileOrLiteral(cmd.String(attributesFlag.Name), &attrs); err != nil {
			return nil, err
		}
	}
	pairs, err := parseKeyValuePairs(cmd, attributeFlag.Name)
	if err != nil {
		return nil, err
	}
	maps.Copy(attrs, pairs)
	if len(attrs) == 0 {
		return nil, nil
	}
	return attrs, nil
}

// Attribute keys used to tag a deployed agent version with the git metadata it
// was built from. Any of these supplied explicitly by the user takes precedence.
const (
	gitCommitAttribute = "git_commit"
	gitBranchAttribute = "git_branch"
	gitTreeAttribute   = "git_tree"
)

// resolveDeployAttributes resolves the user-supplied attributes and, when the
// working directory is inside a git repository, automatically tags the
// deployment with git metadata: git_commit (HEAD SHA) and git_branch (current
// branch). Any attribute the user supplied explicitly always wins. When the
// working tree has uncommitted changes the tagged commit may not reflect the
// deployed code, so the user is asked to confirm (skipped, with a warning,
// under --yes or a non-interactive terminal); if they proceed, a git_tree
// attribute is added with a content hash that uniquely identifies the dirty
// working state.
func resolveDeployAttributes(ctx context.Context, cmd *cli.Command) (map[string]string, error) {
	attrs, err := resolveAttributes(cmd)
	if err != nil {
		return nil, err
	}

	if cmd.Bool("no-default-attributes") || !util.IsGitRepository(ctx, workingDir) {
		return attrs, nil
	}

	// setDefault assigns key=value only when value is non-empty and the user
	// hasn't already supplied the key. Reports whether it assigned.
	setDefault := func(key, value string) bool {
		if value == "" {
			return false
		}
		if _, ok := attrs[key]; ok {
			return false
		}
		if attrs == nil {
			attrs = map[string]string{}
		}
		attrs[key] = value
		return true
	}

	commit, _ := util.GitHeadCommit(ctx, workingDir)
	branch, _ := util.GitCurrentBranch(ctx, workingDir)

	// Warn/confirm on a dirty tree before auto-tagging the commit, unless the
	// user pinned the commit attribute themselves.
	var treeHash string
	_, commitPinned := attrs[gitCommitAttribute]
	if commit != "" && !commitPinned {
		if dirty, err := util.HasUncommittedChanges(ctx, workingDir); err == nil && dirty {
			out.Warnf("Working tree has uncommitted changes; commit [%s] may not reflect the deployed code.", util.Accented(commit))
			if !SkipPrompts(cmd) {
				proceed := false
				if err := huh.NewForm(
					huh.NewGroup(
						util.Confirm().
							Title("Continue deploying anyway?").
							Value(&proceed).
							WithTheme(util.FormTheme()),
					),
				).Run(); err != nil {
					return nil, err
				}
				if !proceed {
					return nil, errors.New("deployment cancelled")
				}
			}
			// Proceeding with a dirty tree: capture a content hash so the exact
			// working state remains identifiable despite the mismatched commit.
			treeHash, _ = util.GitWorkingTreeHash(ctx, workingDir)
		}
	}

	taggedCommit := setDefault(gitCommitAttribute, commit)
	setDefault(gitBranchAttribute, branch)
	setDefault(gitTreeAttribute, treeHash)

	if taggedCommit {
		if branch != "" {
			out.Statusf("Tagging deployment with commit [%s] on branch [%s]", util.Accented(commit), util.Accented(branch))
		} else {
			out.Statusf("Tagging deployment with commit [%s]", util.Accented(commit))
		}
		if treeHash != "" {
			out.Statusf("Working tree is dirty; tagged with tree hash [%s]", util.Accented(treeHash))
		}
	}
	return attrs, nil
}

// attributesMatch reports whether attrs contains every key-value pair in
// filter. Extra keys in attrs are allowed, so the match is inclusive.
func attributesMatch(attrs, filter map[string]string) bool {
	for k, want := range filter {
		if got, ok := attrs[k]; !ok || got != want {
			return false
		}
	}
	return true
}

func listAgentVersions(ctx context.Context, cmd *cli.Command) error {
	agentID, err := getAgentID(ctx, cmd, workingDir, tomlFilename, false)
	if err != nil {
		return err
	}

	req := &lkproto.ListAgentVersionsRequest{
		AgentId: agentID,
	}

	versions, err := agentsClient.ListAgentVersions(ctx, req)
	if err != nil {
		if twerr, ok := err.(twirp.Error); ok {
			return fmt.Errorf("unable to list agent versions: %s", twerr.Msg())
		}
		return fmt.Errorf("unable to list agent versions: %w", err)
	}

	// Filter to versions containing all requested attributes. Extra attributes
	// on a version are allowed; the filter is inclusive, not exclusive.
	attrFilter, err := resolveAttributes(cmd)
	if err != nil {
		return err
	}
	if len(attrFilter) > 0 {
		versions.Versions = slices.DeleteFunc(versions.Versions, func(v *lkproto.AgentVersion) bool {
			return !attributesMatch(v.Attributes, attrFilter)
		})
	}

	// Sort versions by created date descending
	slices.SortFunc(versions.Versions, func(a, b *lkproto.AgentVersion) int {
		return b.CreatedAt.AsTime().Compare(a.CreatedAt.AsTime())
	})

	if cmd.Bool("json") {
		util.PrintJSON(versions)
		return nil
	}

	showDigest := false
	for _, v := range versions.Versions {
		if v.Attributes["image_digest"] != "" {
			showDigest = true
			break
		}
	}

	flag := func(b bool) string {
		if b {
			return "✓"
		}
		return "--"
	}
	headers := []string{"Version", "Production", "Draining", "Active", "Status", "Attributes", "Created At", "Deployed At"}
	if showDigest {
		headers = append(headers, "Digest")
	}
	table := util.CreateTable().Headers(headers...)

	for _, version := range versions.Versions {
		attrs, err := json.Marshal(version.Attributes)
		if err != nil || len(version.Attributes) == 0 {
			attrs = []byte("--")
		}
		row := []string{
			version.Version,
			flag(version.Current),
			flag(version.Draining),
			flag(version.Active),
			version.Status,
			string(attrs),
			util.FormatRFC3339(version.CreatedAt.AsTime(), "--"),
			util.FormatRFC3339(version.DeployedAt.AsTime(), "--"),
		}
		if showDigest {
			row = append(row, version.Attributes["image_digest"])
		}
		table.Row(row...)
	}

	out.Result(table)
	return nil
}

func listAgents(ctx context.Context, cmd *cli.Command) error {
	var items []*lkproto.AgentInfo
	if cmd.IsSet("id") {
		for _, agentID := range cmd.StringSlice("id") {
			if agentID == "" {
				continue
			}
			res, err := agentsClient.ListAgents(ctx, &lkproto.ListAgentsRequest{
				AgentId: agentID,
			})
			if err != nil {
				if twerr, ok := err.(twirp.Error); ok {
					return fmt.Errorf("unable to list agents: %s", twerr.Msg())
				}
				return fmt.Errorf("unable to list agents: %w", err)
			}
			items = append(items, res.Agents...)
		}
	} else {
		agents, err := agentsClient.ListAgents(ctx, &lkproto.ListAgentsRequest{})
		if err != nil {
			if twerr, ok := err.(twirp.Error); ok {
				return fmt.Errorf("unable to list agents: %s", twerr.Msg())
			}
			return fmt.Errorf("unable to list agents: %w", err)
		}
		items = agents.Agents
	}

	slices.SortFunc(items, func(a, b *lkproto.AgentInfo) int {
		return b.DeployedAt.AsTime().Compare(a.DeployedAt.AsTime())
	})

	if cmd.Bool("json") {
		util.PrintJSON(&lkproto.ListAgentsResponse{Agents: items})
		return nil
	}

	if len(items) == 0 {
		out.Status("No agents found")
		return nil
	}

	var rows [][]string
	for _, agent := range items {
		regionSet := map[string]struct{}{}
		deploymentSet := map[string]struct{}{}
		for _, regionalAgent := range agent.AgentDeployments {
			regionSet[regionalAgent.Region] = struct{}{}
			deploymentSet[regionalAgent.Deployment] = struct{}{}
		}
		regions := make([]string, 0, len(regionSet))
		for region := range regionSet {
			regions = append(regions, region)
		}
		deployments := make([]string, 0, len(deploymentSet))
		for deployment := range deploymentSet {
			if deployment == "" {
				deployment = "production"
			}
			deployments = append(deployments, deployment)
		}
		// Always sort "production" first, then the rest alphabetically.
		slices.SortFunc(deployments, func(a, b string) int {
			if a == "production" {
				return -1
			}
			if b == "production" {
				return 1
			}
			return strings.Compare(a, b)
		})
		rows = append(rows, []string{
			agent.AgentId,
			agent.AgentName,
			strings.Join(regions, ","),
			strings.Join(deployments, ","),
			agent.Version,
			util.FormatRFC3339(agent.DeployedAt.AsTime(), "---"),
		})
	}

	t := util.CreateTable().
		Headers("ID", "Dispatch Name", "Regions", "Deployments", "Version", "Deployed At").
		Rows(rows...)

	out.Result(t)
	return nil
}

func listAgentSecrets(ctx context.Context, cmd *cli.Command) error {
	agentID, err := getAgentID(ctx, cmd, workingDir, tomlFilename, false)
	if err != nil {
		return err
	}

	req := &lkproto.ListAgentSecretsRequest{
		AgentId: agentID,
	}

	secrets, err := agentsClient.ListAgentSecrets(ctx, req)
	if err != nil {
		if twerr, ok := err.(twirp.Error); ok {
			return fmt.Errorf("unable to list agent secrets: %s", twerr.Msg())
		}
		return fmt.Errorf("unable to list agent secrets: %w", err)
	}

	// NOTE: Maybe these should be omitted on the server side?
	visible := make([]*lkproto.AgentSecret, 0, len(secrets.Secrets))
	for _, secret := range secrets.Secrets {
		if slices.Contains(ignoredSecrets, secret.Name) {
			continue
		}
		visible = append(visible, secret)
	}

	if cmd.Bool("json") {
		util.PrintJSON(&lkproto.ListAgentSecretsResponse{Secrets: visible})
		return nil
	}

	// TODO (steveyoon): show secret.Kind.String() once cloud-agents is released
	table := util.CreateTable().
		Headers("Name", "Created At", "Updated At")

	for _, secret := range visible {
		table.Row(secret.Name, util.FormatRFC3339(secret.CreatedAt.AsTime(), "--"), util.FormatRFC3339(secret.UpdatedAt.AsTime(), "--"))
	}

	out.Result(table)
	return nil
}

func updateAgentSecrets(ctx context.Context, cmd *cli.Command) error {
	agentID, err := getAgentID(ctx, cmd, workingDir, tomlFilename, false)
	if err != nil {
		return err
	}

	secrets, err := requireSecrets(ctx, cmd, true, true)
	if err != nil {
		return err
	}

	var confirmOverwrite bool
	if cmd.Bool("overwrite") {
		if err := requireYesIfCantAsk(cmd, fmt.Sprintf("--overwrite removes every secret agent [%s] has before it sets these", agentID)); err != nil {
			return err
		}
		confirmOverwrite = SkipPrompts(cmd)
		if !SkipPrompts(cmd) {
			if err := huh.NewForm(
				huh.NewGroup(
					util.Confirm().
						Title(fmt.Sprintf("This will remove all existing secrets. Are you sure you want to proceed [%s]?", agentID)).
						Value(&confirmOverwrite).
						WithTheme(util.FormTheme()),
				),
			).Run(); err != nil {
				return err
			}
		}
		if !confirmOverwrite {
			return nil
		}
	}

	req := &lkproto.UpdateAgentSecretsRequest{
		AgentId:   agentID,
		Secrets:   secrets,
		Overwrite: cmd.Bool("overwrite"),
	}

	resp, err := agentsClient.UpdateAgentSecrets(ctx, req)
	if err != nil {
		if twerr, ok := err.(twirp.Error); ok {
			return fmt.Errorf("unable to update agent secrets: %s", twerr.Msg())
		}
		return fmt.Errorf("unable to update agent secrets: %w", err)
	}

	if resp.Success {
		return util.RenderAction(out, cmd.Bool("json"), "id", agentID, "secretsUpdated", "Updated agent secrets")
	}

	return fmt.Errorf("failed to update agent secrets: %s", resp.Message)
}

func getAgentID(ctx context.Context, cmd *cli.Command, agentDir string, tomlFileName string, excludeEmptyVersion bool) (string, error) {
	agentID := cmd.String("id")
	if agentID == "" {
		configExists, err := requireConfig(agentDir, tomlFileName)
		if err != nil && configExists {
			return "", err
		}

		if configExists {
			if !lkConfig.HasAgent() {
				return "", fmt.Errorf("no agent config found in [%s]", tomlFilename)
			}
			agentID = lkConfig.Agent.ID
		} else {
			agentID, err = selectAgent(ctx, cmd, excludeEmptyVersion)
			if err != nil {
				return "", err
			}
		}
	}

	if agentID == "" {
		// shouldn't happen, but check to ensure we have a name
		return "", fmt.Errorf("agent ID or [%s] required", util.Accented(tomlFileName))
	}

	out.Statusf("Using agent [%s]", util.Accented(agentID))

	return agentID, nil
}

func selectAgent(ctx context.Context, cmd *cli.Command, excludeEmptyVersion bool) (string, error) {
	var agents *lkproto.ListAgentsResponse

	err := out.Await("No agent ID provided, selecting from available agents...", ctx, func(ctx context.Context) error {
		var clientErr error
		agents, clientErr = agentsClient.ListAgents(ctx, &lkproto.ListAgentsRequest{})
		return clientErr
	})
	if err != nil {
		if twerr, ok := err.(twirp.Error); ok {
			return "", fmt.Errorf("unable to list agents: %s", twerr.Msg())
		}
		return "", fmt.Errorf("unable to list agents: %w", err)
	}

	if len(agents.Agents) == 0 {
		return "", fmt.Errorf("no agents found")
	}

	slices.SortFunc(agents.Agents, func(a, b *lkproto.AgentInfo) int {
		return b.DeployedAt.AsTime().Compare(a.DeployedAt.AsTime())
	})

	type agentOption struct {
		primary   string
		secondary string
		id        string
	}
	var opts []agentOption
	maxWidth := 0
	for _, agent := range agents.Agents {
		if excludeEmptyVersion && agent.Version == "--" {
			continue
		}
		var deployedStr string
		if deployedAt := agent.DeployedAt.AsTime(); deployedAt.IsZero() {
			deployedStr = "never deployed"
		} else {
			deployedStr = "deployed " + util.FormatRFC3339(deployedAt, "--")
		}
		opt := agentOption{id: agent.AgentId}
		if agent.AgentName != "" {
			opt.primary = agent.AgentName
			opt.secondary = agent.AgentId + " · " + deployedStr
		} else {
			opt.primary = agent.AgentId
			opt.secondary = deployedStr
		}
		maxWidth = max(maxWidth, lipgloss.Width(opt.primary))
		opts = append(opts, opt)
	}

	var agentNames []huh.Option[string]
	for _, opt := range opts {
		pad := strings.Repeat(" ", maxWidth-lipgloss.Width(opt.primary)+2)
		agentNames = append(agentNames, huh.Option[string]{
			Key:   opt.primary + pad + util.Dimmed(opt.secondary),
			Value: opt.id,
		})
	}

	if SkipPrompts(cmd) {
		if len(agentNames) != 1 {
			return "", fmt.Errorf("non-interactive mode: set --id when multiple agents exist")
		}
		return agentNames[0].Value, nil
	}

	var selectedAgent string
	if err := huh.NewSelect[string]().
		Title("Select an agent").
		Options(agentNames...).
		Value(&selectedAgent).
		WithTheme(util.FormTheme()).
		Run(); err != nil {
		return "", err
	}

	return selectedAgent, nil
}

func requireSecrets(_ context.Context, cmd *cli.Command, required, lazy bool) ([]*lkproto.AgentSecret, error) {
	secrets := make(map[string]*lkproto.AgentSecret)

	mountableSecretFiles := cmd.StringSlice("secret-mount")
	for _, filePath := range mountableSecretFiles {
		fileInfo, err := os.Stat(filePath)
		if err != nil {
			return nil, fmt.Errorf("failed to get secret file: %w", err)
		}
		if fileInfo.Size() > maxSecretFileSize {
			return nil, fmt.Errorf("secret file size is too large (must be under %d MB): %s", maxSecretFileSize/(1024*1024), filePath)
		}
		fileContent, err := os.ReadFile(filePath)
		if err != nil {
			return nil, fmt.Errorf("failed to read secret file: %w", err)
		}
		name := fileInfo.Name()
		agentSecret := &lkproto.AgentSecret{
			Name:  name,
			Value: []byte(fileContent),
			Kind:  lkproto.AgentSecretKind_AGENT_SECRET_KIND_FILE,
		}
		secrets[name] = agentSecret
	}

	if values, err := parseKeyValuePairs(cmd, "secrets"); err != nil {
		return nil, fmt.Errorf("failed to parse secrets: %w", err)
	} else {
		for key, val := range values {
			agentSecret := &lkproto.AgentSecret{
				Name:  key,
				Value: []byte(val),
				Kind:  lkproto.AgentSecretKind_AGENT_SECRET_KIND_ENVIRONMENT,
			}
			secrets[key] = agentSecret
		}
	}

	shouldReadFromDisk := cmd.IsSet("secrets-file") || !lazy || (required && len(secrets) == 0)
	if shouldReadFromDisk {
		file, env, err := agentfs.DetectEnvFile(cmd.String("secrets-file"), SkipPrompts(cmd))
		if err != nil {
			return nil, err
		}
		if file != "" {
			out.Statusf("Using secrets file [%s]", util.Accented(file))
		}

		ignoreEmpty := cmd.Bool("ignore-empty-secrets")
		var skippedEmpty []string

		for k, v := range env {
			if _, exists := secrets[k]; exists {
				continue
			}

			if v == "" {
				if ignoreEmpty {
					skippedEmpty = append(skippedEmpty, k)
					continue
				}
				return nil, fmt.Errorf("failed to parse secrets file: secret %s is empty, either remove it or provide a value, or use --ignore-empty-secrets to skip empty values", k)
			}

			secret := &lkproto.AgentSecret{
				Name:  k,
				Value: []byte(v),
				Kind:  lkproto.AgentSecretKind_AGENT_SECRET_KIND_ENVIRONMENT,
			}
			secrets[k] = secret
		}

		// Note any empty secrets that were skipped (suppressed by --quiet via the Printer)
		if len(skippedEmpty) > 0 {
			skippedNames := strings.Join(skippedEmpty, ", ")
			out.Statusf("Skipped %d empty secret(s): %s", len(skippedEmpty), util.Dimmed(skippedNames))
		}
	}

	var secretsSlice []*lkproto.AgentSecret
	var secretsIgnored bool
	for _, secret := range secrets {
		if slices.Contains(ignoredSecrets, secret.Name) {
			secretsIgnored = true
			continue
		}
		secretsSlice = append(secretsSlice, secret)
	}

	if required && len(secretsSlice) == 0 {
		msg := "no secrets provided"
		if secretsIgnored {
			msg = "no valid secrets provided, LIVEKIT_ secrets are ignored and injected automatically to your agent"
		}
		return nil, errors.New(msg)
	}

	return secretsSlice, nil
}

func requireDockerfile(ctx context.Context, cmd *cli.Command, workingDir string, projectType agentfs.ProjectType, settingsMap map[string]string, workspace *agentfs.Workspace) error {
	dockerfileExists, err := agentfs.HasDockerfile(workingDir)
	if err != nil {
		return err
	}

	dockerIgnoreExists, err := agentfs.HasDockerIgnore(workingDir)
	if err != nil {
		return err
	}

	if !dockerfileExists {
		// out.Await handles spinner suppression (--quiet / non-interactive) internally.
		if err := out.Await(
			"Creating Dockerfile...",
			ctx,
			func(ctx context.Context) error {
				return agentfs.CreateDockerfile(workingDir, projectType, settingsMap, SkipPrompts(cmd), workspace)
			},
		); err != nil {
			return err
		}
		out.Statusf("Created [%s]", util.Accented("Dockerfile"))
	} else {
		out.Status("Using existing Dockerfile")
	}

	if !dockerIgnoreExists {
		out.Status("Creating .dockerignore...")
		if err := agentfs.CreateDockerIgnoreFile(workingDir, projectType, workspace); err != nil {
			return err
		}
		out.Statusf("Created [%s]", util.Accented(".dockerignore"))
	} else {
		out.Status("Using existing .dockerignore")
	}

	return nil
}

func getClientSettings(ctx context.Context) (map[string]string, error) {
	var clientSettingsResponse *lkproto.ClientSettingsResponse
	// out.Await handles spinner suppression (--quiet / non-interactive) internally.
	err := out.Await(
		"Loading client settings...",
		ctx,
		func(ctx context.Context) error {
			var e error
			clientSettingsResponse, e = agentsClient.GetClientSettings(ctx, &lkproto.ClientSettingsRequest{})
			return e
		},
	)

	if err != nil {
		if twerr, ok := err.(twirp.Error); ok {
			return nil, fmt.Errorf("unable to get client settings: %s", twerr.Msg())
		}
		return nil, fmt.Errorf("unable to get client settings: %w", err)
	}

	if clientSettingsResponse == nil {
		return nil, fmt.Errorf("unable to contact server; please try again later")
	}

	settingsMap := make(map[string]string)
	for _, setting := range clientSettingsResponse.Params {
		settingsMap[setting.Name] = setting.Value
	}

	return settingsMap, nil
}

// resolveRegion returns the LiveKit region to use, prompting the user with a
// picker populated from server-reported available_regions when --region is
// unset and the CLI is interactive. In non-interactive mode an unset --region
// is an error so invocations fail loudly instead of silently defaulting.
//
// Regions the server flags in residency_warning_regions are annotated in the
// picker and confirmed before use; see confirmRegionResidency.
func resolveRegion(cmd *cli.Command, settingsMap map[string]string, title string) (string, error) {
	warnRegions := splitSetting(settingsMap["residency_warning_regions"])

	if region := cmd.String("region"); region != "" {
		return region, confirmRegionResidency(cmd, region, settingsMap["project_data_region"], warnRegions)
	}

	availableRegionsStr, ok := settingsMap["available_regions"]
	if !ok || availableRegionsStr == "" {
		// we shouldn't ever get here, but if we do, just default to us-east
		logger.Debugw("no available regions found, defaulting to us-east. please contact LiveKit support if this is unexpected.")
		return "us-east", nil
	}

	regionOptions := splitSetting(availableRegionsStr)
	slices.Sort(regionOptions)
	slices.Reverse(regionOptions)

	if SkipPrompts(cmd) {
		return "", fmt.Errorf("non-interactive mode: --region flag must be specified, available regions: %v", regionOptions)
	}

	options := make([]huh.Option[string], 0, len(regionOptions))
	for _, r := range regionOptions {
		label := r
		if slices.Contains(warnRegions, r) {
			label = r + " " + util.Warn("⚠︎ Compliance warning for GDPR")
		}
		options = append(options, huh.NewOption(label, r))
	}

	var region string
	if err := huh.NewSelect[string]().
		Title(title).
		Options(options...).
		Value(&region).
		WithTheme(util.FormTheme()).
		Run(); err != nil {
		return "", err
	}
	if err := confirmRegionResidency(cmd, region, settingsMap["project_data_region"], warnRegions); err != nil {
		return "", err
	}
	out.Statusf("Using region [%s]", util.Accented(region))
	return region, nil
}

// confirmRegionResidency asks the user to confirm deploying into a region the
// server flagged as a data-residency risk for this project — an EU region while
// the project stores its data elsewhere, meaning an agent that may serve EU end
// users records their data outside the EU.
//
// Deploying there is permitted, so this only prompts; in non-interactive mode it
// warns and proceeds rather than failing, since the region was named explicitly
// and blocking would break existing automation. An older server sends no warning
// regions, in which case nothing here fires.
func confirmRegionResidency(cmd *cli.Command, region, dataRegion string, warnRegions []string) error {
	if !slices.Contains(warnRegions, region) {
		return nil
	}

	detail := util.Warn(fmt.Sprintf(
		"Data residency warning: This agent will run in [%s], but your project observability region is [%s]. Its recordings, transcripts, and traces will be stored outside the EU, which may breach GDPR. To keep this data in-region, create a new project with with an EU observability region.",
		region,
		dataRegion,
	))
	if SkipPrompts(cmd) {
		out.Warnf("Deploying to [%s]. %s", region, detail)
		return nil
	}

	confirmed := false
	if err := huh.NewForm(huh.NewGroup(util.Confirm().
		Title(fmt.Sprintf("Are you sure you want to deploy to [%s]?", region)).
		Description(detail).
		Affirmative("Deploy").
		Negative("Cancel").
		Value(&confirmed))).
		WithTheme(util.FormTheme()).
		Run(); err != nil {
		return err
	}
	if !confirmed {
		return fmt.Errorf("deployment cancelled")
	}
	return nil
}

// splitSetting parses a comma-separated client setting into trimmed values,
// returning nil for an absent or empty setting.
func splitSetting(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	parts := strings.Split(value, ",")
	for i, p := range parts {
		parts[i] = strings.TrimSpace(p)
	}
	return parts
}

func requireConfig(workingDir, tomlFilename string) (bool, error) {
	if lkConfig != nil {
		return true, nil
	}

	var exists bool
	var err error
	lkConfig, exists, err = config.LoadTOMLFile(workingDir, tomlFilename)
	return exists, err
}

func generateAgentDockerfile(ctx context.Context, cmd *cli.Command) error {
	if cmd.NArg() > 0 {
		workingDir = cmd.Args().First()
	}

	if stat, err := os.Stat(workingDir); err != nil || !stat.IsDir() {
		return fmt.Errorf("invalid working directory: %s", workingDir)
	}

	settingsMap, err := getClientSettings(ctx)
	if err != nil {
		return err
	}
	workspace, err := resolveAgentWorkspace(cmd)
	if err != nil {
		return err
	}
	projectType, err := agentfs.DetectProjectType(os.DirFS(workingDir))
	if err != nil {
		return noAgentError()
	}
	out.Statusf("Detected agent language [%s]", util.Accented(string(projectType)))

	dockerfilePath := filepath.Join(workingDir, "Dockerfile")
	dockerignorePath := filepath.Join(workingDir, ".dockerignore")
	overwrite := cmd.Bool("overwrite")

	writeDockerfile := true
	writeDockerignore := true
	if !overwrite {
		if _, err := os.Stat(dockerfilePath); err == nil {
			out.Statusf("%s already exists; skipping. Use --overwrite to replace.", util.Accented("Dockerfile"))
			writeDockerfile = false
		}
		if _, err := os.Stat(dockerignorePath); err == nil {
			out.Statusf("%s already exists; skipping. Use --overwrite to replace.", util.Accented(".dockerignore"))
			writeDockerignore = false
		}
	}

	if !writeDockerfile && !writeDockerignore {
		return nil
	}

	// Generate contents without writing
	dockerfileContent, dockerignoreContent, err := agentfs.GenerateDockerArtifacts(workingDir, projectType, settingsMap, SkipPrompts(cmd), workspace)
	if err != nil {
		return err
	}

	if writeDockerfile {
		if err := os.WriteFile(dockerfilePath, dockerfileContent, 0644); err != nil {
			return err
		}

		out.Statusf("Wrote new %s", util.Accented("Dockerfile"))
	}

	if writeDockerignore {
		if err := os.WriteFile(dockerignorePath, dockerignoreContent, 0644); err != nil {
			return err
		}
		out.Statusf("Wrote new %s", util.Accented(".dockerignore"))
	}

	return nil
}

// resolveAgentWorkspace leaves workingDir unchanged so livekit.toml stays in the agent directory.
func resolveAgentWorkspace(cmd *cli.Command) (*agentfs.Workspace, error) {
	workspace, err := agentfs.ResolveWorkspace(workingDir, cmd.String("root"))
	if err != nil {
		return nil, err
	}
	if workspace != nil {
		out.Statusf("Using workspace root [%s] for agent [%s]", util.Accented(workspace.Root), util.Accented(workspace.AgentRel))
	}
	return workspace, nil
}

// prepareAgentSource prepares the same build context for API key and user auth uploads.
func prepareAgentSource(workspace *agentfs.Workspace, excludeFiles []string) (fs.FS, error) {
	if workspace == nil {
		return os.DirFS(workingDir), nil
	}
	source, err := agentfs.WorkspaceSource(workspace)
	if err != nil {
		return nil, fmt.Errorf("prepare workspace source: %w", err)
	}
	if workspace.AgentRel != "." {
		if _, err := os.Stat(filepath.Join(workspace.Root, "Dockerfile")); err == nil {
			out.Status("Replacing workspace root Dockerfile in upload with agent Dockerfile")
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	// Count the compressed archive without retaining another copy in memory.
	// Stop once it exceeds the threshold; the uploader will produce the archive.
	counter := &archiveSizeWriter{remaining: 100 * 1024 * 1024}
	if err := cloudagents.CreateSourceTarball(source, excludeFiles, counter); err != nil {
		if !errors.Is(err, errLargeAgentArchive) {
			return nil, err
		}
		out.Warnf("Workspace source archive exceeds 100 MiB; check .dockerignore for node_modules, .venv, and other build artifacts")
	}
	return source, nil
}

var errLargeAgentArchive = errors.New("agent source archive exceeds size threshold")

type archiveSizeWriter struct{ remaining int64 }

func (w *archiveSizeWriter) Write(p []byte) (int, error) {
	w.remaining -= int64(len(p))
	if w.remaining < 0 {
		return 0, errLargeAgentArchive
	}
	return len(p), nil
}
