// Copyright 2021-2026 LiveKit, Inc.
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
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"charm.land/huh/v2"
	"github.com/joho/godotenv"
	"github.com/mattn/go-isatty"
	"github.com/twitchtv/twirp"
	"github.com/urfave/cli/v3"

	"github.com/livekit/protocol/logger"
	"github.com/livekit/protocol/utils/interceptors"
	"github.com/livekit/server-sdk-go/v2/signalling"

	"github.com/livekit/livekit-cli/v3/pkg/bootstrap"
	"github.com/livekit/livekit-cli/v3/pkg/config"
	"github.com/livekit/livekit-cli/v3/pkg/public"
	"github.com/livekit/livekit-cli/v3/pkg/util"
)

const (
	cloudAPIServerURL = "https://cloud-api.livekit.io"
	// Staging has no cloud-api.staging.livekit.io; this is the host the
	// staging dashboard itself talks to.
	stagingCloudAPIServerURL = "https://cloud-api-server-public.ochicago1a.staging.livekit-external.net"
	cloudDashboardURL        = "https://cloud.livekit.io"
)

var (
	printCurl    bool
	workingDir   string = "."
	tomlFilename string = config.LiveKitTOMLFile
	serverURL    string = cloudAPIServerURL
	dashboardURL string = cloudDashboardURL
	publicAPIURL string = public.DefaultBaseURL

	roomFlag = &TemplateStringFlag{
		Name:     "room",
		Aliases:  []string{"r"},
		Usage:    "`NAME` of the room (supports templates)",
		Required: true,
	}
	identityFlag = &TemplateStringFlag{
		Name:     "identity",
		Aliases:  []string{"i"},
		Usage:    "`ID` of participant (supports templates)",
		Required: true,
	}
	jsonFlag          = jsonFlagWithUsage("Output as JSON.")
	jsonFlagWithUsage = func(usage string) *cli.BoolFlag {
		return &cli.BoolFlag{
			Name:    "json",
			Aliases: []string{"j"},
			Usage:   usage,
		}
	}
	// quietFlag is global. "silent" is kept as an alias for backwards compatibility with
	// the former per-command --silent flag; both resolve to the same value and feed the
	// Printer's Quiet gating.
	quietFlag = &cli.BoolFlag{
		Name:    "quiet",
		Aliases: []string{"q", "silent"},
		Usage:   "Suppress informational output to stderr (warnings and errors still print)",
	}
	// userAuthFlag and legacyAuthFlag select the auth mode and are
	// mutually exclusive (enforced via the root command's MutuallyExclusiveFlags,
	// see main.go), so they aren't listed in globalFlags directly.
	userAuthFlag = &cli.BoolFlag{
		Name:    "user-auth",
		Aliases: []string{"experimental-auth"},
		Usage:   "Run as the signed-in user. That is the default, so this only overrides what would select an API key instead, such as " + legacyAuthEnv + ".",
		// Hidden: it's the default, and was the opt-in before LiveKit CLI 3,
		// whose scripts still pass it.
		Hidden: true,
	}
	// LIVEKIT_LEGACY_AUTH does the same as legacyAuthFlag; resolveAuthMode
	// reads it itself rather than as this flag's Source, so that an explicit
	// --user-auth wins over it instead of tripping the flags' mutual
	// exclusion.
	legacyAuthFlag = &cli.BoolFlag{
		Name: "legacy-auth",
		Usage: "Use an API key (--api-key and --api-secret, their LIVEKIT_* environment variables, or a project saved in the CLI config), " +
			"not the signed-in user. " + legacyAuthEnv + "=1 does the same for every command. lk uses an API key only when asked to, also for a self-hosted server.",
	}
	templateFlag = &cli.StringFlag{
		Name:        "template",
		Usage:       "`TEMPLATE` to instantiate. For example, agent-starter-python or agent-starter-node. See " + bootstrap.TemplateBaseURL + " for the full list.",
		Destination: &templateName,
	}
	templateURLFlag = &cli.StringFlag{
		Name:        "template-url",
		Usage:       "Custom `URL` to a repository or archive to instantiate (for example, a Git repo URL). The project at that URL must include a taskfile.yaml file at its root.",
		Destination: &templateURL,
	}
	templateBranchFlag = &cli.StringFlag{
		Name:        "template-branch",
		Usage:       "Git `BRANCH` or tag of the template repository to clone. Defaults to the repository's default branch.",
		Destination: &templateBranch,
	}
	installFlag = &cli.BoolFlag{
		Name:  "install",
		Usage: "Install the project's dependencies after creating it. If unset, the CLI asks. Skipped in non-interactive mode. Pass --install=false to skip.",
	}
	// skillsSetupFlag controls whether lk agent init installs LiveKit's coding
	// agent skills; unset, lk asks (or installs, without a terminal).
	skillsSetupFlag = &cli.BoolFlag{
		Name:  "skills",
		Usage: "Install LiveKit Agent Skills and the Docs MCP server for your coding agents (see lk skills). If unset, the CLI asks. Automatically installed in non-interactive mode. Pass --skills=false to skip.",
	}
	// roleFlag selects a member/invite access level for the Public API commands.
	roleFlag = &cli.StringFlag{
		Name:     "role",
		Usage:    "Access `ROLE`: one of read, write, admin",
		Required: true,
	}
	// workspaceFlag references a LiveKit Cloud workspace by id, name, or alias for
	// the Public API commands (resolved against the per-user workspace cache).
	workspaceFlag = &cli.StringFlag{
		Name:  "workspace",
		Usage: "`NAME`, alias, or ID of the LiveKit Cloud workspace",
	}
	// limitFlag and cursorFlag are the pagination controls shared by the
	// cursor-paginated Public API list commands. limit caps the page size (0 lets
	// the server choose); cursor requests the page named by a prior --json
	// listing's nextCursor.
	limitFlag = &cli.IntFlag{
		Name:  "limit",
		Usage: "Maximum number of items to return",
	}
	cursorFlag = &cli.StringFlag{
		Name:  "cursor",
		Usage: "Page `CURSOR` from a prior --json listing",
	}
	// acceptedExperimentalFlag is the --experimental that 2.x needed to read
	// analytics with an API key, and accepted from a signed-in user. That
	// API-key path is gone; the flag is still accepted, and does nothing, so
	// that a 2.x command line keeps running once its user signs in.
	acceptedExperimentalFlag = &cli.BoolFlag{
		Name:   "experimental",
		Usage:  "Does nothing; accepted so that commands written for lk 2.x still run",
		Hidden: true,
	}

	// out is the process-wide sink for human-facing CLI output. It is initialized
	// in main.go's root Before hook from the parsed root command, so all status,
	// warning, and result lines share consistent streams (stderr/stdout) and
	// --quiet gating. Before init it is nil and all methods no-op safely.
	out *util.Printer

	openFlag    = util.OpenFlag
	globalFlags = []cli.Flag{
		&cli.StringFlag{
			Name:      "url",
			Usage:     "`URL` to LiveKit instance",
			Sources:   urlEnv.chain(),
			Value:     "http://localhost:7880",
			Validator: urlEnv.set,
		},
		&cli.StringFlag{
			Name:      "api-key",
			Usage:     "Your `KEY`",
			Sources:   apiKeyEnv.chain(),
			Validator: apiKeyEnv.set,
		},
		&cli.StringFlag{
			Name:      "api-secret",
			Usage:     "Your `SECRET`",
			Sources:   apiSecretEnv.chain(),
			Validator: apiSecretEnv.set,
		},
		&cli.BoolFlag{
			Name:  "dev",
			Usage: "Use developer credentials for local LiveKit server",
		},
		&cli.StringFlag{
			Name:  "project",
			Usage: "`NAME` of a configured project",
		},
		&cli.StringFlag{
			Name:  "subdomain",
			Usage: "`SUBDOMAIN` of a configured project",
		},
		&cli.StringFlag{
			Name:        "config",
			Usage:       "Config `TOML` to use in the working directory",
			Value:       config.LiveKitTOMLFile,
			Destination: &tomlFilename,
			Required:    false,
		},
		&cli.BoolFlag{
			Name:        "curl",
			Usage:       "Print curl commands for API actions",
			Destination: &printCurl,
			Required:    false,
		},
		&cli.BoolFlag{
			Name:     "verbose",
			Required: false,
		},
		&cli.BoolFlag{
			Name:    "yes",
			Aliases: []string{"y"},
			Usage:   "Assume yes for confirmations; fail or use default for other prompts (use in CI/non-interactive)",
		},
		quietFlag,
		&cli.StringFlag{
			Name:  "user",
			Usage: "Signed-in `USER` (id or email) to act as; defaults to the default user",
		},
		&cli.StringFlag{
			Name:        "public-api-url",
			Aliases:     []string{"experimental-api-url"},
			Usage:       "Base `URL` of the LiveKit Cloud API that a signed-in user's commands call",
			Value:       public.DefaultBaseURL,
			Destination: &publicAPIURL,
			Sources:     cli.EnvVars("LIVEKIT_API_URL"),
		},
		&cli.StringFlag{
			Name:        "server-url",
			Value:       cloudAPIServerURL,
			Destination: &serverURL,
			Hidden:      true,
		},
		&cli.StringFlag{
			Name:        "dashboard-url",
			Value:       cloudDashboardURL,
			Destination: &dashboardURL,
			Hidden:      true,
		},
	}
)

// SkipPrompts returns true when the CLI should not prompt (e.g. --yes or non-interactive terminal).
// When true, confirmations are treated as accepted; selects/inputs should use a default or return an error.
// A change that can't be undone is the exception: without a terminal it needs --yes (see requireYesIfCantAsk
// and confirmAction).
func SkipPrompts(cmd *cli.Command) bool {
	return cmd.Bool("yes") || !isatty.IsTerminal(os.Stdin.Fd())
}

func optional[T any, C any, VC cli.ValueCreator[T, C]](flag *cli.FlagBase[T, C, VC]) *cli.FlagBase[T, C, VC] {
	newFlag := *flag
	newFlag.Required = false
	return &newFlag
}

func hidden[T any, C any, VC cli.ValueCreator[T, C]](flag *cli.FlagBase[T, C, VC]) *cli.FlagBase[T, C, VC] {
	newFlag := *flag
	newFlag.Hidden = true
	return &newFlag
}

func withDefaultClientOpts(c *config.ProjectConfig) []twirp.ClientOption {
	var (
		opts []twirp.ClientOption
		ics  []twirp.Interceptor
	)
	if printCurl {
		ics = append(ics, interceptors.NewCurlPrinter(os.Stdout, signalling.ToHttpURL(c.URL)))
	}
	if len(ics) != 0 {
		opts = append(opts, twirp.WithClientInterceptors(ics...))
	}
	if src := sessionTokenSource(c); src != nil {
		opts = append(opts, src.ClientOptions()...)
	}
	return opts
}

func extractArg(c *cli.Command) (string, error) {
	if !c.Args().Present() {
		return "", errors.New("no argument provided")
	}
	return c.Args().First(), nil
}

func extractArgs(c *cli.Command) ([]string, error) {
	if !c.Args().Present() {
		return nil, errors.New("no arguments provided")
	}
	return c.Args().Slice(), nil
}

func extractFlagOrArg(c *cli.Command, flag string) (string, error) {
	value := c.String(flag)
	if value == "" {
		argValue := c.Args().First()
		if argValue == "" {
			return "", fmt.Errorf("no option or argument found for \"--%s\"", flag)
		}
		value = argValue
	}
	return value, nil
}

func parseKeyValuePairs(c *cli.Command, flag string) (map[string]string, error) {
	pairs := c.StringSlice(flag)
	if len(pairs) == 0 {
		return nil, nil
	}

	result := make(map[string]string, len(pairs))

	for i, pair := range pairs {
		hidden, restore := hideFromDotenv(pair)
		m, err := godotenv.Unmarshal(hidden)
		if err != nil {
			// The pair, and godotenv's error, which quotes it, may hold a
			// secret: name only the flag, the pair's position and its key.
			where := fmt.Sprintf("--%s %d", flag, i+1)
			if key, _, ok := strings.Cut(pair, "="); ok {
				where += fmt.Sprintf(" (%s)", strings.TrimSpace(key))
			}
			return nil, fmt.Errorf("%s isn't a KEY=VALUE pair that lk can read; check its quotes and its key", where)
		}
		for k, v := range m {
			result[restore(k)] = restore(v)
		}
	}
	return result, nil
}

// hideFromDotenv replaces what godotenv would change in pair with runes that
// pair doesn't hold, and returns restore, which puts the original bytes back.
// godotenv changes two things that a KEY=VALUE flag must keep:
//
//   - a $ that no backslash escapes: godotenv expands $NAME and ${NAME} from
//     the variables parsed before it, and a pair has none, so expansion could
//     only erase part of a value, such as a password with a $ in it. An
//     escaped \$ stays for godotenv, which reads it as $, as before.
//   - a byte that isn't UTF-8: godotenv reads an unquoted value as runes,
//     which turns such a byte into U+FFFD. A shell passes any bytes, and a
//     secret may hold them.
func hideFromDotenv(pair string) (string, func(string) string) {
	if utf8.ValidString(pair) && !strings.Contains(pair, "$") {
		return pair, func(s string) string { return s }
	}
	// base is the first of 257 private-use runes that pair doesn't hold:
	// base+b stands for the byte b, and base+256 for a $.
	base := rune(0xF0000)
	for collides := true; collides; {
		collides = false
		for _, r := range pair {
			if r >= base && r <= base+256 {
				base, collides = r+1, true
				break
			}
		}
	}
	var b strings.Builder
	for i := 0; i < len(pair); {
		r, size := utf8.DecodeRuneInString(pair[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			b.WriteRune(base + rune(pair[i]))
		case r == '$' && (i == 0 || pair[i-1] != '\\'):
			b.WriteRune(base + 256)
		default:
			b.WriteString(pair[i : i+size])
		}
		i += size
	}
	restore := func(s string) string {
		var out strings.Builder
		for _, r := range s {
			switch {
			case r >= base && r < base+256:
				out.WriteByte(byte(r - base))
			case r == base+256:
				out.WriteByte('$')
			default:
				out.WriteRune(r)
			}
		}
		return out.String()
	}
	return b.String(), restore
}

type loadParams struct {
	requireURL bool
	// urlUnused is set for a command that has no use for the server's URL,
	// such as one that only signs a token.
	urlUnused      bool
	confirmProject bool
}

type loadOption func(*loadParams)

var (
	ignoreURL = func(p *loadParams) {
		p.requireURL = false
		p.urlUnused = true
	}
	confirmProject = func(p *loadParams) {
		p.confirmProject = true
	}
)

// projectSource records how a project's credentials were resolved. It feeds two things:
// the confirm-default prompt (only triggers for sourceDefault) and the notice string
// composed in resolveProject and emitted by callers via out.Status.
type projectSource int

const (
	sourceFlag        projectSource = iota // --project NAME
	sourceSubdomain                        // --subdomain SUBDOMAIN
	sourceEnv                              // credentials from LIVEKIT_* environment variables
	sourceInlineFlags                      // credentials from --url/--api-key/--api-secret (name-less; silent)
	sourceDev                              // --dev
	sourceTOML                             // livekit.toml in the working directory
	sourceDefault                          // configured default project
	sourceSelected                         // interactively picked, or added via `lk cloud auth`
)

// resolvedProject is the outcome of project resolution: the chosen credentials, how they
// were resolved, and (for sourceEnv) which env vars came through. Call rp.announce() to
// surface the outcome to the user — that is the single hand-off from resolution to output.
type resolvedProject struct {
	project *config.ProjectConfig
	source  projectSource
	envVars []string // which LIVEKIT_* vars were used, for sourceEnv
	// defaultURL is set when a key was given with no URL, and the URL is the
	// built-in default of --url: the command reaches a server nothing named.
	defaultURL bool
}

// announce surfaces how the project was resolved: a one-line breadcrumb through the
// package-level Printer (stderr, suppressed by --quiet), plus a structured debug log via
// protocol/logger (gated to --verbose). Centralizing the source→message mapping here keeps
// the resolver pure and gives us one place to evolve wording or wire color/decoration.
func (rp *resolvedProject) announce() {
	if rp == nil {
		return
	}
	switch rp.source {
	case sourceEnv:
		out.Statusf("Using %s from environment", strings.Join(rp.envVars, ", "))
	case sourceDev:
		out.Status("Using dev credentials")
	case sourceInlineFlags:
		// name-less credentials supplied directly via flags; nothing to
		// surface but a URL that wasn't (below)
	default: // sourceFlag, sourceSubdomain, sourceTOML, sourceDefault, sourceSelected
		out.Statusf("Using project [%s]", util.Accented(rp.project.Name))
	}
	if rp.defaultURL {
		// A key for another server, a LiveKit Cloud project's say, fails
		// there without a word about where "there" is.
		out.Statusf("Using %s, the default: no --url or LIVEKIT_URL was given", rp.project.URL)
	}
	if rp.project != nil && rp.source != sourceDev {
		logger.Debugw("project resolved",
			"source", rp.source,
			"url", rp.project.URL,
			"api-key", rp.project.APIKey,
		)
	}
}

// resolveProject determines which project's credentials to use, in priority order:
//  1. --project flag
//  2. --subdomain flag
//  3. --url/--api-key/--api-secret flags or LIVEKIT_* env vars
//  4. --dev credentials
//  5. livekit.toml in the working directory
//  6. the configured default project
//
// It performs no prompting and no printing: callers print rp.notice via out.Status.
// requireProjectWithOpts handles a returned error by offering interactive
// selection, unless --project or --subdomain named a project (see namedProject)
// or --dev asked for dev credentials.
func resolveProject(c *cli.Command, p loadParams) (*resolvedProject, error) {
	// 1. explicit project
	if c.String("project") != "" {
		if c.Bool("dev") {
			return nil, errors.New("both project and dev flags are set")
		}
		pc, err := config.LoadProject(c.String("project"))
		if err != nil {
			return nil, err
		}
		return &resolvedProject{project: pc, source: sourceFlag}, nil
	}

	// 2. explicit subdomain
	if c.String("subdomain") != "" {
		if c.Bool("dev") {
			return nil, errors.New("both subdomain and dev flags are set")
		}
		pc, err := config.LoadProjectBySubdomain(c.String("subdomain"))
		if err != nil {
			return nil, err
		}
		return &resolvedProject{project: pc, source: sourceSubdomain}, nil
	}

	// 3. inline credentials (flags or environment)
	if c.Bool("dev") && (c.String("api-key") != "" || c.String("api-secret") != "") {
		return nil, devCredentialsError(c)
	}
	pc := &config.ProjectConfig{}
	if val := c.String("url"); val != "" {
		pc.URL = val
	}
	if val := c.String("api-key"); val != "" {
		pc.APIKey = val
	}
	if val := c.String("api-secret"); val != "" {
		pc.APISecret = val
	}
	if pc.APIKey != "" && pc.APISecret != "" && (pc.URL != "" || !p.requireURL) {
		var envVars []string
		// if it's set via env, we should let users know
		if os.Getenv("LIVEKIT_URL") == pc.URL && pc.URL != "" {
			envVars = append(envVars, "url")
		}
		if os.Getenv("LIVEKIT_API_KEY") == pc.APIKey {
			envVars = append(envVars, "api-key")
		}
		if os.Getenv("LIVEKIT_API_SECRET") == pc.APISecret {
			envVars = append(envVars, "api-secret")
		}
		defaultURL := pc.URL != "" && !c.IsSet("url") && !p.urlUnused
		if len(envVars) > 0 {
			return &resolvedProject{project: pc, source: sourceEnv, envVars: envVars, defaultURL: defaultURL}, nil
		}
		return &resolvedProject{project: pc, source: sourceInlineFlags, defaultURL: defaultURL}, nil
	}

	// 4. dev credentials
	if c.Bool("dev") {
		pc.APIKey = "devkey"
		pc.APISecret = "secret"
		return &resolvedProject{project: pc, source: sourceDev}, nil
	}

	// 5. livekit.toml in the working directory
	if _, err := requireConfig(workingDir, tomlFilename); errors.Is(err, config.ErrInvalidConfig) {
		return nil, err
	}
	if lkConfig != nil {
		pc, err := config.LoadProjectBySubdomain(lkConfig.Project.Subdomain)
		if err != nil {
			return nil, err
		}
		return &resolvedProject{project: pc, source: sourceTOML}, nil
	}

	// 6. configured default project
	if dp, err := config.LoadDefaultProject(); err == nil {
		return &resolvedProject{project: dp, source: sourceDefault}, nil
	}

	if p.requireURL && pc.URL == "" {
		return nil, errors.New("url is required")
	}
	if pc.APIKey == "" {
		return nil, errors.New("api-key is required")
	}
	if pc.APISecret == "" {
		return nil, errors.New("api-secret is required")
	}

	// cannot happen
	return &resolvedProject{project: pc, source: sourceInlineFlags}, nil
}

// devCredentialsError is the error for --dev with an API key or secret. It
// names each one to remove: the env var when the value is the env var's, the
// flag otherwise.
func devCredentialsError(c *cli.Command) error {
	var envVars, flags []string
	for _, cred := range []struct{ flag, env string }{
		{"api-key", "LIVEKIT_API_KEY"},
		{"api-secret", "LIVEKIT_API_SECRET"},
	} {
		switch val := c.String(cred.flag); {
		case val == "":
		case val == os.Getenv(cred.env):
			envVars = append(envVars, cred.env)
		default:
			flags = append(flags, "--"+cred.flag)
		}
	}
	var fixes []string
	if len(envVars) > 0 {
		fixes = append(fixes, "unset "+strings.Join(envVars, " and "))
	}
	if len(flags) > 0 {
		fixes = append(fixes, "remove "+strings.Join(flags, " and "))
	}
	return fmt.Errorf("--dev can't be combined with API key credentials; %s or drop --dev", strings.Join(fixes, " and "))
}

// loadProjectDetails resolves project credentials for commands that consume the result
// directly (egress, ingress, token, …) and announces the resolution. Commands that rely on
// the package-level `project` (app/agent) go through requireProject instead, which layers
// interactive selection on top of the same resolver before announcing.
func loadProjectDetails(c *cli.Command, opts ...loadOption) (*config.ProjectConfig, error) {
	if err := userAuthGate(c); err != nil {
		return nil, err
	}
	p := loadParams{requireURL: true}
	for _, opt := range opts {
		opt(&p)
	}
	rp, err := resolveProject(c, p)
	if err != nil {
		return nil, err
	}
	rp.announce()
	return rp.project, nil
}

type TemplateStringFlag = cli.FlagBase[string, cli.StringConfig, templateStringValue]

type templateStringValue struct {
	destination *string
	trimSpace   bool
}

func (s templateStringValue) Create(val string, p *string, c cli.StringConfig) cli.Value {
	*p = util.ExpandTemplate(val)
	return &templateStringValue{
		destination: p,
		trimSpace:   c.TrimSpace,
	}
}

func (s templateStringValue) ToString(val string) string {
	if val == "" {
		return val
	}
	return fmt.Sprintf("%q", val)
}

func (s *templateStringValue) Get() any { return util.ExpandTemplate(*s.destination) }

func (s *templateStringValue) Set(val string) error {
	if s.trimSpace {
		val = strings.TrimSpace(val)
	}
	*s.destination = util.ExpandTemplate(val)
	return nil
}

func (s *templateStringValue) String() string {
	if s.destination != nil {
		return *s.destination
	}
	return ""
}

// int32Flag reads the int flag name for a value that a request holds as an
// int32, refusing one that doesn't fit, as pageOptions does for --limit,
// rather than letting it wrap to another value.
func int32Flag(cmd *cli.Command, name string) (int32, error) {
	v := cmd.Int(name)
	switch {
	case v > math.MaxInt32:
		return 0, fmt.Errorf("%s must be at most %d", name, math.MaxInt32)
	case v < math.MinInt32:
		return 0, fmt.Errorf("%s must be at least %d", name, math.MinInt32)
	}
	return int32(v), nil
}

// addJSONFlag gives --json to the commands at paths under root, each a
// space-separated path of names such as "inbound create". It is for commands
// that print one result and predate --json: their actions print it with
// printOrJSON or util.RenderAction. A path that names no command panics, at
// start-up, so a renamed command can't lose the flag unnoticed.
func addJSONFlag(root []*cli.Command, paths ...string) {
	for _, path := range paths {
		cmds, names := root, strings.Fields(path)
		var c *cli.Command
		for _, name := range names {
			i := slices.IndexFunc(cmds, func(c *cli.Command) bool { return c.Name == name })
			if i < 0 {
				panic("addJSONFlag: no command " + path)
			}
			c, cmds = cmds[i], cmds[i].Commands
		}
		c.Flags = append(slices.Clone(c.Flags), jsonFlag)
	}
}

// renderDone reports a change whose response has nothing to show, such as
// a delete, a removal or a move: message, on stderr, or with --json an
// object of the fields that name what changed, as pairs of a key and a
// value, and done, which is true, such as {"room": "r", "deleted": true}.
func renderDone(cmd *cli.Command, message, done string, fields ...any) error {
	if !cmd.Bool("json") {
		out.Status(message)
		return nil
	}
	obj := map[string]any{done: true}
	for i := 0; i+1 < len(fields); i += 2 {
		obj[fields[i].(string)] = fields[i+1]
	}
	return util.PrintJSONTo(out.ResultWriter(), obj)
}

// printVerboseRequest prints the request a command is about to send, as
// JSON, with --verbose. It is debugging output, so it goes to stderr: stdout
// stays the command's result, and one JSON document with --json.
func printVerboseRequest(cmd *cli.Command, req any) {
	if cmd.Bool("verbose") {
		_ = util.PrintJSONTo(out.WarnWriter(), req)
	}
}

// printOrJSON returns the printer of a command's result: with --json the
// result as JSON, otherwise print.
func printOrJSON[R any](cmd *cli.Command, print func(R)) func(R) {
	return func(r R) {
		if cmd.Bool("json") {
			util.PrintJSON(r)
			return
		}
		print(r)
	}
}

// requireYesIfCantAsk is the gate of a change that can't be undone, ahead of
// its confirmation prompt: a run that can't ask (no terminal, or CI) goes
// ahead only with --yes, and otherwise fails with refusal, which says what
// the change does. Not being asked isn't agreeing: a script or a coding
// agent has to say it means to.
func requireYesIfCantAsk(cmd *cli.Command, refusal string) error {
	if cmd.Bool("yes") || isInteractive() {
		return nil
	}
	return errors.New(refusal + "; re-run with --yes to go ahead")
}

// confirmAction asks the user to agree to a change that is hard to undo,
// with title as the question and description under it. yes (--yes) agrees
// without asking. A run that can't ask fails with refusal, which says what
// the change does, and tells the user to pass --yes.
func confirmAction(ctx context.Context, yes bool, title, description, refusal string) error {
	if yes {
		return nil
	}
	if !isInteractive() {
		return errors.New(refusal + "; re-run with --yes to go ahead")
	}
	confirmed := false
	if err := huh.NewForm(huh.NewGroup(util.Confirm().
		Title(title).
		Description(description).
		Value(&confirmed).
		WithTheme(util.FormTheme()))).
		RunWithContext(ctx); err != nil {
		if errors.Is(err, huh.ErrUserAborted) {
			return errors.New("aborted")
		}
		return err
	}
	if !confirmed {
		return errors.New("aborted")
	}
	return nil
}
