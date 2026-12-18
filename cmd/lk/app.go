// Copyright 2024-2026 LiveKit, Inc.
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
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"strings"

	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/bootstrap"
	"github.com/livekit/livekit-cli/v3/pkg/config"
	"github.com/livekit/livekit-cli/v3/pkg/util"
)

var (
	ErrNoProjectSelected = errors.New("no project selected")
)

var (
	template        *bootstrap.Template
	templateName    string
	templateURL     string
	templateBranch  string
	appName         string
	appNameRegex    = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_-]*$`)
	destinationFile string
	exampleFile     string
	project         *config.ProjectConfig
	lkConfig        *config.LiveKitTOML
	AppCommands     = []*cli.Command{
		{
			Name:  "app",
			Usage: "Initialize and manage applications",
			Commands: []*cli.Command{
				{
					Name:      "create",
					Usage:     "Bootstrap a new application from a template or through guided creation",
					Action:    setupTemplate,
					Before:    requireAppProject,
					ArgsUsage: "`APP_NAME`",
					Flags: []cli.Flag{
						templateFlag,
						templateURLFlag,
						templateBranchFlag,
						installFlag,
					},
				},
				{
					Name:   "list-templates",
					Usage:  "List available templates to bootstrap a new application",
					Flags:  []cli.Flag{jsonFlag},
					Action: listTemplates,
				},
				{
					Hidden:    true,
					Name:      "install",
					Usage:     "Execute installation defined in " + bootstrap.TaskFile,
					ArgsUsage: "[DIR] location of the project directory (default: current directory)",
					Before:    requireAppProject,
					Action:    installTemplate,
				},
				{
					Hidden:    true,
					Name:      "run",
					Usage:     "Execute a task defined in " + bootstrap.TaskFile,
					ArgsUsage: "[TASK] to run in the project's taskfile.yaml",
					Action:    runTask,
				},
				{
					Name:  "env",
					Usage: "Fill environment variables based on .env.example (optional) and project credentials",
					Flags: []cli.Flag{
						&cli.BoolFlag{
							Name:    "write",
							Aliases: []string{"w"},
							Usage:   "Write environment variables to file",
						},
						&cli.BoolFlag{
							Name:    "overwrite",
							Aliases: []string{"o"},
							Usage:   "Replace destination file instead of merging into existing contents",
						},
						&cli.StringFlag{
							Name:        "destination",
							Aliases:     []string{"d"},
							Usage:       "Destination file path, when used with --write",
							Value:       ".env.local",
							TakesFile:   true,
							Destination: &destinationFile,
						},
						&cli.StringFlag{
							Name:        "example",
							Aliases:     []string{"e"},
							Usage:       "Example file path",
							Value:       ".env.example",
							TakesFile:   true,
							Destination: &exampleFile,
						},
					},
					ArgsUsage: "[DIR] location of the project directory (default: current directory)",
					Before:    requireAppProject,
					Action:    manageEnv,
				},
			},
		},
	}
)

var missingExecutablePatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?m)["']?([a-zA-Z0-9][a-zA-Z0-9._+-]*)["']?: executable file not found in (?:\$PATH|%PATH%)`),
	regexp.MustCompile(`(?m)^(?:env|/usr/bin/env):[ \t]+([a-zA-Z0-9][a-zA-Z0-9._+-]*):[ \t]+No such file or directory[ \t]*\r?$`),
	regexp.MustCompile(`(?m)^(?:/bin/)?(?:sh|bash|zsh)(?:: [0-9]+)?:[ \t]+([a-zA-Z0-9][a-zA-Z0-9._+-]*):[ \t]+(?:command )?not found[ \t]*\r?$`),
}

func requireProject(ctx context.Context, cmd *cli.Command) (context.Context, error) {
	return requireProjectWithOpts(ctx, cmd)
}

// requireAppProject is requireProject for the app commands, which also run
// as a signed-in user: those that need a real API key get one from
// ensureProjectAPIKey once they know where the app lives.
func requireAppProject(ctx context.Context, cmd *cli.Command) (context.Context, error) {
	return requireProjectForSDK(ctx, cmd)
}

func requireProjectWithOpts(ctx context.Context, cmd *cli.Command, opts ...loadOption) (context.Context, error) {
	if err := userAuthGate(cmd); err != nil {
		return ctx, err
	}
	if project != nil {
		// already resolved (and announced) earlier in this command
		return ctx, nil
	}
	var err error
	if ctx, err = loadProjectConfig(ctx, cmd); err != nil {
		// something is wrong with CLI config file
		return ctx, err
	}

	p := loadParams{requireURL: true}
	for _, opt := range opts {
		opt(&p)
	}

	rp, err := resolveProject(cmd, p)
	switch {
	case errors.Is(err, config.ErrInvalidConfig):
		// something is wrong with the project config file
		return ctx, err
	case err != nil && (namedProject(cmd) || cmd.Bool("dev")):
		// the user named a project, or asked for dev credentials, that doesn't
		// resolve: say so rather than act on another project
		return ctx, err
	case err != nil:
		// no project could be resolved automatically; choose from existing
		// credentials or authenticate, then announce once below.
		if ctx, err = selectProject(ctx, cmd); err != nil {
			return ctx, err
		}
		rp = &resolvedProject{project: project, source: sourceSelected}
	default:
		// when asked to confirm, let the user accept the resolved default or pick another
		if p.confirmProject && rp.source == sourceDefault && !SkipPrompts(cmd) &&
			cliConfig != nil && len(cliConfig.Projects) > 1 {
			useDefault := true
			if err = huh.NewForm(huh.NewGroup(util.Confirm().
				Title(fmt.Sprintf("Use project [%s]?", rp.project.Name)).
				Description(rp.project.URL).
				Value(&useDefault).
				Affirmative("Yes").
				Negative("No, select another...").
				WithTheme(util.FormTheme()))).
				Run(); err != nil {
				return ctx, fmt.Errorf("failed to confirm project: %w", err)
			}
			if !useDefault {
				if ctx, err = selectProject(ctx, cmd); err != nil {
					return ctx, err
				}
				rp = &resolvedProject{project: project, source: sourceSelected}
			}
		}
		project = rp.project
	}

	rp.announce()
	return ctx, nil
}

// namedProject reports whether the user named a project on the command line
// for resolveProject to find, with --project or --subdomain.
func namedProject(cmd *cli.Command) bool {
	return cmd.String("project") != "" || cmd.String("subdomain") != ""
}

// selectProject resolves the package-level `project` interactively: it picks from the
// configured projects, or (when none exist) offers to claim a key for one, as
// `lk cloud auth --legacy-auth` does.
// It does not print a confirmation; the caller announces the result exactly once.
func selectProject(ctx context.Context, cmd *cli.Command) (context.Context, error) {
	var err error

	if cliConfig != nil && len(cliConfig.Projects) > 0 {
		if SkipPrompts(cmd) {
			if len(cliConfig.Projects) == 1 {
				project = &cliConfig.Projects[0]
				return ctx, nil
			}
			return nil, fmt.Errorf("multiple projects configured; set --project in non-interactive mode")
		}
		var options []huh.Option[*config.ProjectConfig]
		for _, p := range cliConfig.Projects {
			options = append(options, huh.NewOption(p.Name+" "+util.Dimmed(util.ExtractSubdomain(p.URL)), &p))
		}
		if err = huh.NewForm(
			huh.NewGroup(huh.NewSelect[*config.ProjectConfig]().
				Title("Select a project to use for this action").
				Description("To use a different project, add its API key with `lk project add`").
				Options(options...).
				Value(&project).
				WithTheme(util.FormTheme()))).
			Run(); err != nil {
			return nil, fmt.Errorf("no project selected: %w", err)
		}
		return ctx, nil
	}

	if SkipPrompts(cmd) {
		return nil, fmt.Errorf("no API-key projects configured; run `lk cloud auth` to sign in, or add an API key with `lk project add`")
	}
	shouldAuth := true
	if err = huh.NewForm(huh.NewGroup(util.Confirm().
		Title("No local projects found. Authenticate one?").
		Value(&shouldAuth).
		WithTheme(util.FormTheme()))).
		Run(); err != nil {
		return nil, fmt.Errorf("no project selected: %w", err)
	}
	if !shouldAuth {
		return nil, ErrNoProjectSelected
	}
	initAuth(ctx, cmd)
	if err = tryAuthIfNeeded(ctx, cmd); err != nil {
		return nil, fmt.Errorf("authentication failed: %w", err)
	}
	// pick up the project just added by the key claim
	dp, err := config.LoadDefaultProject()
	if err != nil {
		return nil, ErrNoProjectSelected
	}
	project = dp
	return ctx, nil
}

func listTemplates(ctx context.Context, cmd *cli.Command) error {
	templates, err := bootstrap.FetchTemplates(ctx)
	if err != nil {
		return err
	}

	if cmd.Bool("json") {
		util.PrintJSON(templates)
	} else {
		const maxDescLength = 64
		table := util.CreateTable().Headers("Template", "Description").BorderRow(true)
		for _, t := range templates {
			desc := strings.Join(util.WrapToLines(t.Desc, maxDescLength), "\n")
			url := util.Theme.Focused.Title.Render(t.URL)
			tags := util.Theme.Help.ShortDesc.Render("#" + strings.Join(t.Tags, " #"))
			table.Row(
				t.Name,
				desc+"\n\n"+url+"\n"+tags,
			)
		}
		out.Result(table)
	}
	return nil
}

func setupTemplate(ctx context.Context, cmd *cli.Command) error {
	return setupTemplateWith(ctx, cmd, nil)
}

// setupTemplateWith is setupTemplate with a step that runs after dependencies
// are installed, before the template's post-create output.
func setupTemplateWith(ctx context.Context, cmd *cli.Command, afterInstall func(ctx context.Context, cmd *cli.Command, dir string) error) error {
	verbose := cmd.Bool("verbose")
	install := cmd.Bool("install")

	var preinstallPrompts []huh.Field

	if templateName != "" && templateURL != "" {
		return errors.New("only one of template or template-url can be specified")
	}

	if SkipPrompts(cmd) && templateName == "" && templateURL == "" {
		return errors.New("non-interactive mode: set --template or --template-url")
	}

	templateOptions, err := bootstrap.FetchTemplates(ctx)
	if err != nil {
		return err
	}

	// if no template name or URL is specified, prompt user to choose from available templates
	if templateName == "" && templateURL == "" {
		templateSelect := huh.NewSelect[string]().
			Title("Select Template").
			Value(&templateURL).
			WithTheme(util.FormTheme())
		var options []huh.Option[string]
		for _, t := range templateOptions {
			if t.IsHidden {
				continue
			}
			descStyle := util.Theme.Help.ShortDesc
			optionText := t.Name + " " + descStyle.Render("#"+strings.Join(t.Tags, " #"))
			options = append(options, huh.NewOption(optionText, t.URL))
		}
		templateSelect.(*huh.Select[string]).Options(options...)
		preinstallPrompts = append(preinstallPrompts, templateSelect)
		// if templateName is specified, locate it in the list of templates
	} else if templateName != "" {
		for _, t := range templateOptions {
			if t.Name == templateName {
				template = &t
				templateURL = t.URL
				break
			}
		}
		if template == nil {
			return errors.New("template not found: " + templateName)
		}
	}

	if appName == "" {
		arg := cmd.Args().First()
		if arg != "" {
			appName = arg
		}
	}
	if appName == "" {
		if SkipPrompts(cmd) {
			return errors.New("non-interactive mode: provide app name as argument")
		}
		if project != nil {
			appName = project.Name
		}
		preinstallPrompts = append(preinstallPrompts, huh.NewInput().
			Title("Application Name").
			Placeholder("my-app").
			Prompt("").
			Value(&appName).
			Validate(func(s string) error {
				if len(s) < 2 {
					return errors.New("name is too short")
				}
				if !appNameRegex.MatchString(s) {
					return errors.New("try a simpler name")
				}
				if s, _ := os.Stat(s); s != nil {
					return errors.New("that name is in use")
				}
				return nil
			}).
			WithTheme(util.FormTheme()))
	}
	if len(preinstallPrompts) > 0 {
		group := huh.NewGroup(preinstallPrompts...)
		if err := huh.NewForm(group).
			WithTheme(util.FormTheme()).
			RunWithContext(ctx); err != nil {
			return err
		}
	}

	// Set environment variables for template instantiation
	os.Setenv("LIVEKIT_AGENT_NAME", appName)
	os.Setenv("LIVEKIT_PROJECT_ID", templateProjectID(project))

	out.Status("Cloning template...")
	if err := cloneTemplate(ctx, cmd, templateURL, appName); err != nil {
		return err
	}

	tf, err := bootstrap.ParseTaskfile(appName)
	if err != nil {
		return err
	}

	out.Status("Instantiating environment...")
	envOutputFile := ".env.local"
	envExampleFile := ".env.example"
	if tf != nil {
		if envFile, ok := tf.Vars.Get("env_file"); ok {
			if customOutput, ok := envFile.Value.(string); ok {
				envOutputFile = customOutput
			}
		}
		if envExample, ok := tf.Vars.Get("env_example"); ok {
			if customExample, ok := envExample.Value.(string); ok {
				envExampleFile = customExample
			}
		}
	}
	env, err := instantiateEnv(ctx, cmd, appName, nil, envExampleFile, nil, false)
	if err != nil {
		return err
	}

	bootstrap.WriteDotEnv(appName, envOutputFile, env, true)

	if !cmd.IsSet("install") && !SkipPrompts(cmd) {
		// Default the prompt to "yes" — installing deps is the common case.
		install = true
		if err := huh.NewForm(huh.NewGroup(util.Confirm().
			Title("Install dependencies?").
			Value(&install).
			WithTheme(util.FormTheme()))).
			Run(); err != nil {
			return err
		}
	}
	if install {
		out.Status("Installing template...")
		if err := doInstall(ctx, bootstrap.TaskInstall, appName, verbose); err != nil {
			// Installation is best-effort — the agent is still created below. But a
			// failed install (e.g. missing Node/pnpm) is easy to miss once the
			// template's post-create step prints "agent created", so render a
			// prominent warning. Each line of the underlying command's error gets
			// a red bar prefix so the actual failure stands out from the guidance.
			header := lipgloss.NewStyle().Foreground(util.Warning()).Bold(true).
				Render("⚠  Installation failed — dependencies were NOT installed")
			errPrefix := lipgloss.NewStyle().Foreground(util.Error()).Render("┃ ")
			fixPrefix := lipgloss.NewStyle().Foreground(util.Warning()).Render("┃ ")
			var b strings.Builder
			b.WriteString(header)
			b.WriteString("\n")
			for _, line := range strings.Split(strings.TrimRight(err.Error(), "\n"), "\n") {
				b.WriteString(errPrefix)
				b.WriteString(line)
				b.WriteString("\n")
			}
			out.Warnf("%s%s%s", b.String(), fixPrefix, installFailureGuidance(err, appName))
		} else {
			// Signal a successful install to post_create so the template can skip
			// printing the now-redundant install hint (guarded via `status:`).
			os.Setenv("LIVEKIT_DEPS_INSTALLED", "1")
		}
	}
	if afterInstall != nil {
		if err := afterInstall(ctx, cmd, appName); err != nil {
			return err
		}
	}
	if err := doPostCreate(ctx, cmd, appName, verbose); err != nil {
		return err
	}

	return cleanupTemplate(ctx, cmd, appName)
}

// templateProjectID is the LIVEKIT_PROJECT_ID a template's tasks get: what
// they put in a dashboard link to land on pc, the project the app was made
// in. A project added by API key has no ID in the CLI config, so it is named
// by its subdomain, which the dashboard accepts in the same place. It is ""
// when pc is not a LiveKit Cloud project.
func templateProjectID(pc *config.ProjectConfig) string {
	if pc.ProjectId != "" {
		return pc.ProjectId
	}
	if _, sub := cloudProject(pc.URL); sub != "" {
		return "d_" + sub
	}
	return ""
}

func cloneTemplate(ctx context.Context, cmd *cli.Command, url, appName string) error {
	var stdout string
	var stderr string

	tempName, relocate, cleanup := util.UseTempPath(appName)
	defer cleanup()

	err := out.Await(
		cloneMessage(url),
		ctx,
		func(ctx context.Context) error {
			var cmdErr error
			stdout, stderr, cmdErr = bootstrap.CloneTemplate(url, templateBranch, tempName)
			return cmdErr
		},
	)

	// err is handled after checking stdout and stderr
	if cmd.Bool("verbose") {
		// Subprocess output forwarded verbatim under --verbose; raw writes preserve
		// any embedded formatting and skip the Printer's quiet/newline handling.
		if len(stdout) > 0 {
			fmt.Fprint(out.Out, stdout)
		}
		if len(stderr) > 0 {
			fmt.Fprint(out.Err, stderr)
		}
	}

	if err != nil {
		// git's own message ("Remote branch x not found", "repository not
		// found") says more than its exit status.
		if msg := strings.TrimSpace(stderr); msg != "" && !cmd.Bool("verbose") {
			lines := strings.Split(msg, "\n")
			last := strings.TrimPrefix(strings.TrimSpace(lines[len(lines)-1]), "fatal: ")
			return fmt.Errorf("could not clone template: %s", last)
		}
		return err
	}

	return relocate()
}

func cloneMessage(url string) string {
	if templateBranch != "" {
		return "Cloning template from " + url + " (" + templateBranch + ")"
	}
	return "Cloning template from " + url
}

func cleanupTemplate(ctx context.Context, cmd *cli.Command, appName string) error {
	return bootstrap.CleanupTemplate(appName)
}

func manageEnv(ctx context.Context, cmd *cli.Command) error {
	rootDir := cmd.Args().First()
	if rootDir == "" {
		rootDir = "."
	}

	overwrite := cmd.Bool("overwrite")

	// When merging into an existing file, seed substitutions with its current
	// values so prompts can be skipped and values already set are not clobbered
	// by .env.example placeholders.
	var priors map[string]string
	if cmd.Bool("write") && !overwrite {
		existing, err := bootstrap.ReadDotEnv(rootDir, destinationFile)
		if err != nil {
			return err
		}
		priors = existing
	}

	env, err := instantiateEnv(ctx, cmd, rootDir, nil, exampleFile, priors, true)
	if err != nil {
		return err
	}

	if cmd.Bool("write") {
		return bootstrap.WriteDotEnv(rootDir, destinationFile, env, overwrite)
	} else {
		return bootstrap.PrintDotEnv(env)
	}
}

// instantiateEnv builds an app's env from exampleFile, with the project's URL
// and API key. keyRequired is false for a template just cloned, which is
// finished without a key (with a warning) rather than left half set up.
func instantiateEnv(ctx context.Context, cmd *cli.Command, rootPath string, addlEnv *map[string]string, exampleFile string, priors map[string]string, keyRequired bool) (map[string]string, error) {
	env := map[string]string{}
	if priors != nil {
		maps.Copy(env, priors)
	}
	if _, err := requireAppProject(ctx, cmd); err != nil {
		if !errors.Is(err, ErrNoProjectSelected) {
			return nil, err
		}
		// if no project is selected, we prompt for all environment variables including LIVEKIT_ ones
	} else {
		if err := ensureProjectAPIKey(ctx, cmd, rootPath, !keyRequired, appEnvFiles(destinationFile)...); err != nil {
			if keyRequired {
				return nil, err
			}
			// The template is already in place: finish it without a key, and
			// say how to add one (agent runs ask again before starting).
			out.Warnf("%v", err)
		} else {
			env["LIVEKIT_API_KEY"] = project.APIKey
			env["LIVEKIT_API_SECRET"] = project.APISecret
		}
		env["LIVEKIT_URL"] = project.URL
		env["NEXT_PUBLIC_LIVEKIT_URL"] = project.URL
	}

	if addlEnv != nil {
		maps.Copy(env, *addlEnv)
	}

	var prompt func(string, string) (string, error)
	if SkipPrompts(cmd) {
		prompt = func(key, oldValue string) (string, error) {
			return oldValue, nil
		}
	} else {
		prompt = func(key, oldValue string) (string, error) {
			var newValue string
			if err := huh.NewInput().
				EchoMode(huh.EchoModePassword).
				Title("Enter " + key + "?").
				Placeholder(oldValue).
				Prompt("").
				Value(&newValue).
				WithTheme(util.FormTheme()).
				Run(); err != nil || newValue == "" {
				return oldValue, err
			}
			return newValue, nil
		}
	}

	return bootstrap.InstantiateDotEnv(ctx, rootPath, exampleFile, env, cmd.Bool("verbose"), prompt)
}

func installTemplate(ctx context.Context, cmd *cli.Command) error {
	verbose := cmd.Bool("verbose")
	rootPath := cmd.Args().First()
	if rootPath == "" {
		rootPath = "."
	}
	return doInstall(ctx, bootstrap.TaskInstall, rootPath, verbose)
}

func doPostCreate(ctx context.Context, _ *cli.Command, rootPath string, verbose bool) error {
	tf, err := bootstrap.ParseTaskfile(rootPath)
	if err != nil {
		return err
	}
	if tf == nil {
		return nil
	}

	task, err := bootstrap.NewTask(ctx, tf, rootPath, string(bootstrap.TaskPostCreate), verbose)
	if task == nil || err != nil {
		return nil
	}

	out.Status("Cleaning up...")
	return task()
}

func doInstall(ctx context.Context, task bootstrap.KnownTask, rootPath string, verbose bool) error {
	// Capture the task's stderr so a failure can report the underlying command's
	// own error (e.g. "env: node: No such file or directory") rather than just
	// go-task's "exit status N" wrapper. Under --verbose the output also streams
	// live to the terminal.
	exe := bootstrap.NewTaskExecutor(rootPath, verbose)
	var stderr bytes.Buffer
	if verbose {
		exe.Stderr = io.MultiWriter(os.Stderr, &stderr)
	} else {
		exe.Stderr = &stderr
	}
	if err := exe.Setup(); err != nil {
		return err
	}
	install, err := bootstrap.NewTaskWithExecutor(ctx, exe, string(task), verbose)
	if err != nil {
		return err
	}

	err = out.Await(
		"Installing...",
		ctx,
		func(ctx context.Context) error {
			return install()
		},
	)
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return errors.New(msg)
		}
		return err
	}
	return nil
}

func missingExecutable(message string) string {
	for _, pattern := range missingExecutablePatterns {
		matches := pattern.FindStringSubmatch(message)
		if len(matches) > 1 {
			return matches[1]
		}
	}
	return ""
}

func installFailureGuidance(err error, appName string) string {
	if err != nil {
		if command := missingExecutable(err.Error()); command != "" {
			return fmt.Sprintf(
				"`%s` is required but was not found in PATH. Install `%s`, ensure it is available in PATH, then re-run the install step manually in ./%s.",
				command,
				command,
				appName,
			)
		}
	}
	return fmt.Sprintf("Fix your toolchain, then re-run the install step manually in ./%s.", appName)
}

func runTask(ctx context.Context, cmd *cli.Command) error {
	verbose := cmd.Bool("verbose")
	rootDir := "."

	args := cmd.Args().Tail()
	if len(args) > 0 {
		dirPath := args[0]
		if stat, err := os.Stat(dirPath); os.IsNotExist(err) {
			return fmt.Errorf("directory does not exist: %s", dirPath)
		} else if err != nil {
			return fmt.Errorf("error accessing directory %s: %v", dirPath, err)
		} else {
			if !stat.IsDir() {
				return fmt.Errorf("path is not a directory: %s", dirPath)
			}
			rootDir = dirPath
		}
	}

	_, err := bootstrap.ParseTaskfile(rootDir)
	if err != nil {
		return err
	}

	exe := bootstrap.NewTaskExecutor(rootDir, verbose)
	if err := exe.Setup(); err != nil {
		return fmt.Errorf("could not initialize task executor: %w", err)
	}

	taskName := cmd.Args().First()
	if taskName == "" {
		if SkipPrompts(cmd) {
			return fmt.Errorf("non-interactive mode: provide task name as argument")
		}
		tasks, err := exe.GetTaskList()
		if err != nil {
			return err
		}

		var options []huh.Option[string]
		for _, t := range tasks {
			options = append(options, huh.NewOption(t.Name(), t.Name()))
		}

		if err := huh.NewForm(
			huh.NewGroup(huh.NewSelect[string]().
				Title("Select Task").
				Options(options...).
				Value(&taskName).
				WithTheme(util.FormTheme()))).
			Run(); err != nil {
			return err
		}
	}

	task, err := bootstrap.NewTaskWithExecutor(ctx, exe, taskName, verbose)
	if err != nil {
		return err
	}
	return task()
}
