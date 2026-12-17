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
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/agentfs"
	"github.com/livekit/livekit-cli/v3/pkg/config"
	"github.com/livekit/livekit-cli/v3/pkg/util"
	"github.com/livekit/protocol/logger"
)

// cloudConsoleURL returns the LiveKit Cloud agents-console URL for a worker that
// registered against wsURL with the given agent name, or "" when wsURL is not a
// LiveKit Cloud project (e.g. a self-hosted or localhost server), in which case
// no console link is shown. A non-empty deployment is deep-linked so the console
// targets that deployment; an empty deployment targets production.
func cloudConsoleURL(wsURL, agentName, deployment string) string {
	consoleHost, sub := cloudProject(wsURL)
	if consoleHost == "" {
		return ""
	}
	link := fmt.Sprintf(
		"https://%s/projects/d_%s/agents/console?agentName=%s&autoStart=false",
		consoleHost, sub, url.QueryEscape(agentName),
	)
	if deployment != "" {
		link += "&deployment=" + url.QueryEscape(deployment)
	}
	return link
}

// cloudAgentURL returns the LiveKit Cloud analytics URL for a specific agent, or
// "" when wsURL is not a recognized LiveKit Cloud project.
func cloudAgentURL(wsURL, agentID string) string {
	consoleHost, sub := cloudProject(wsURL)
	if consoleHost == "" {
		return ""
	}
	return fmt.Sprintf(
		"https://%s/projects/d_%s/agents/%s",
		consoleHost, sub, url.QueryEscape(agentID),
	)
}

// cloudProject maps a LiveKit Cloud project URL to its console host and project
// subdomain, or ("", "") if the host is not a recognized cloud project (self-
// hosted, localhost, or any other domain). Both production and staging are
// supported:
//
//	wss://my-proj.livekit.cloud         -> cloud.livekit.io,         my-proj
//	wss://my-proj.staging.livekit.cloud -> cloud.staging.livekit.io, my-proj
func cloudProject(wsURL string) (consoleHost, subdomain string) {
	u, err := url.Parse(wsURL)
	if err != nil {
		return "", ""
	}
	sub := util.ExtractSubdomain(wsURL)
	if sub == "" {
		return "", ""
	}
	host := u.Hostname()
	switch {
	case strings.EqualFold(host, sub+".livekit.localhost"), strings.EqualFold(host, sub+".local.livekit.cloud"):
		return "cloud.livekit.run", sub
	case strings.EqualFold(host, sub+".staging.livekit.cloud"):
		return "cloud.staging.livekit.io", sub
	case strings.EqualFold(host, sub+".livekit.cloud"):
		return "cloud.livekit.io", sub
	}
	return "", ""
}

func init() {
	AgentCommands[0].Commands = append(AgentCommands[0].Commands, startCommand, devCommand)
}

var agentRunFlags = []cli.Flag{
	&cli.StringFlag{
		Name:  "log-level",
		Usage: "Log `LEVEL`. One of TRACE, DEBUG, INFO, WARN, ERROR, plus CRITICAL for Python and FATAL for Node.js.",
	},
}

// agentCredentialsHelp is the part of the run commands' help that says where
// the agent's API key comes from (see app_credentials.go).
const agentCredentialsHelp = `Credentials: the agent gets LIVEKIT_URL, LIVEKIT_API_KEY and
LIVEKIT_API_SECRET from --url/--api-key/--api-secret or the LIVEKIT_*
environment variables, else from its .env.local (or .env), else from the
project's key in the CLI config. When you're signed in and there's no key
yet, lk creates one if your role allows (Admin); otherwise it asks you to
enter one. A key lk creates or you enter is saved to the CLI config, not to
the agent's files;
to run the agent without lk, write it there with "lk app env --write".
Without a terminal, lk stops before the agent starts and lists the ways to
supply a key.`

// devCredentialsHelp is agentCredentialsHelp for agent dev, which as a
// signed-in user runs the agent without a key (token mode).
const devCredentialsHelp = `Credentials: as a signed-in user, which is the default, lk runs the agent
without an API key, also when you have one. The agent gets LIVEKIT_URL and
LIVEKIT_TOKEN: a short-lived token for your account, which lk renews while
the agent runs. lk creates no key. This needs livekit-agents
` + tokenModeMinPython + ` or later (Python), or @livekit/agents ` + tokenModeMinNode + ` or later (Node.js).
Agents 2.0 preview builds may lack token support. If a Python 2.x SDK
reports that it cannot use a token, lk stops. To use an existing key for
your selected project explicitly, pass --use-existing-project-key.
When an older 1.x SDK fails in token mode, lk restarts the agent on a key from
the LIVEKIT_* environment variables, its .env.local (or .env), or the CLI
config; without one, lk asks you to upgrade the SDK.

With API keys (--legacy-auth, or --api-key and --api-secret on the command
line), the agent gets LIVEKIT_URL, LIVEKIT_API_KEY and LIVEKIT_API_SECRET as
for "lk agent start" (see its help).`

// consoleCredentialsHelp is agentCredentialsHelp for agent console, where the
// key is optional.
const consoleCredentialsHelp = `Use --inference-token to authorize the SDK's LiveKit Inference calls
with your signed-in project. Restart to renew after an hour.

Otherwise, credentials are found as for "lk agent start" (see its help). Console runs the
agent on this machine, so an agent that brings its own providers needs no
LiveKit key: without one, lk warns how to add one (LiveKit Inference needs it)
and starts the agent anyway.`

var startCommand = &cli.Command{
	Name:        "start",
	Usage:       "Run an agent locally in production mode",
	Description: agentCredentialsHelp,
	ArgsUsage:   "[entrypoint] [-- node/python-args...]",
	Flags:       agentRunFlags,
	Action:      runAgentStart,
	// Leaf command whose positional arg is an entrypoint file. Drop the implicit
	// `help` subcommand so shell completion returns nothing for the positional,
	// letting the shell fall back to native filename completion (--help kept).
	HideHelpCommand: true,
}

var devCommand = &cli.Command{
	Name:        "dev",
	Usage:       "Run an agent locally with hot reload",
	Description: devCredentialsHelp,
	ArgsUsage:   "[entrypoint] [-- node/python-args...]",
	Flags: append(agentRunFlags,
		&cli.BoolFlag{
			Name:  "check",
			Usage: "Check project credentials, SDK and deployment without starting a worker or creating credentials",
		},
		&cli.BoolFlag{
			Name:  "use-existing-project-key",
			Usage: "Run with an existing key bound to the signed-in project. Never create or save a key.",
		},
		&cli.StringFlag{
			Name:  "multiprocessing-context",
			Usage: "Python worker process startup, e.g. spawn in a Linux container",
		},
		&cli.BoolFlag{
			Name:  "no-reload",
			Usage: "Disable auto-reload on file changes.",
		},
		&cli.StringFlag{
			Name:    "deployment",
			Sources: cli.EnvVars(agentDeploymentEnv),
			Usage:   "Deployment `NAME` to register the agent under. Defaults to a random dev- ID so dev traffic is isolated from production; pass production to explicitly serve production traffic. Overrides any value in the agent's .env file.",
		},
	),
	Action: runAgentDev,
	// See startCommand: hide `help` so filenames complete for the entrypoint arg.
	HideHelpCommand: true,
}

// agentCredentials holds the connection details forwarded to the agent subprocess.
type agentCredentials struct {
	url       string
	apiKey    string
	apiSecret string
	// workerToken is set in token mode (agent_token_mode.go), with no key.
	workerToken *workerToken
	// project is the project a token-mode run picked, for its fallback to
	// keep (see tokenFallback).
	project *config.ProjectConfig
}

// complete reports whether every field is populated, meaning no project lookup
// is needed to fill in the gaps.
func (c agentCredentials) complete() bool {
	return c.url != "" && c.apiKey != "" && c.apiSecret != ""
}

// env renders the credentials as LIVEKIT_* environment entries for the agent
// subprocess, skipping any empty field so the agent can fall back to its own
// environment / .env file. Credentials travel by environment rather than argv
// so the API secret never shows up in `ps` output; entries are appended after
// the inherited environment, so they override any stale shell values.
func (c agentCredentials) env() []string {
	var env []string
	if c.url != "" {
		env = append(env, "LIVEKIT_URL="+c.url)
	}
	if c.apiKey != "" {
		env = append(env, "LIVEKIT_API_KEY="+c.apiKey)
	}
	if c.apiSecret != "" {
		env = append(env, "LIVEKIT_API_SECRET="+c.apiSecret)
	}
	if c.workerToken != nil {
		// Empty, the key and secret also keep the agent's env file from
		// setting them (dotenv loaders don't overwrite a set variable), which
		// would turn token mode off.
		env = append(env, "LIVEKIT_API_KEY=", "LIVEKIT_API_SECRET=", "LIVEKIT_TOKEN="+c.workerToken.current())
	}
	return env
}

// explicitCredentials returns only the credentials the user explicitly provided,
// via command-line flags or the LIVEKIT_* environment variables.
//
// The global --url flag carries a localhost default (so commands targeting a
// local server work out of the box). That default must NOT count as an explicit
// value here: if it did, it would mask the URL of the configured/default project
// and the agent would dial localhost with the project's cloud credentials. We use
// IsSet, which is true only when the flag was set from the command line or from
// LIVEKIT_URL — not when it falls back to its static default.
func explicitCredentials(cmd *cli.Command) agentCredentials {
	var c agentCredentials
	if cmd.IsSet("url") {
		c.url = cmd.String("url")
	}
	if cmd.IsSet("api-key") {
		c.apiKey = cmd.String("api-key")
	}
	if cmd.IsSet("api-secret") {
		c.apiSecret = cmd.String("api-secret")
	}
	return c
}

// mergeCredentials fills empty explicit fields from the project config. Explicit
// values (an intentional override) always win; the project supplies whatever the
// user did not provide — including the URL, so the configured project overrides
// the --url localhost default.
func mergeCredentials(explicit, project agentCredentials) agentCredentials {
	merged := explicit
	if merged.url == "" {
		merged.url = project.url
	}
	if merged.apiKey == "" {
		merged.apiKey = project.apiKey
	}
	if merged.apiSecret == "" {
		merged.apiSecret = project.apiSecret
	}
	return merged
}

// resolveCredentials returns LIVEKIT_* environment entries for the agent
// subprocess running from dir: the credentials resolveAgentCredentials finds
// (or creates, or asks for) before the agent starts.
func resolveCredentials(ctx context.Context, cmd *cli.Command, dir string) ([]string, error) {
	creds, err := resolveAgentCredentials(ctx, cmd, dir)
	if err != nil {
		return nil, err
	}
	return creds.env(), nil
}

// resolveOptionalCredentials is resolveCredentials for an agent that can run
// without a LiveKit key (see resolveOptionalAgentCredentials).
func resolveOptionalCredentials(ctx context.Context, cmd *cli.Command, dir string) ([]string, error) {
	creds, err := resolveOptionalAgentCredentials(ctx, cmd, dir)
	if err != nil {
		return nil, err
	}
	return creds.env(), nil
}

// agentDeploymentEnv is read by the agents SDKs to tag the worker's registration
// with a deployment; an empty value registers into the production pool.
const agentDeploymentEnv = "LIVEKIT_AGENT_DEPLOYMENT"

// productionDeployment is the reserved name for the production deployment.
// Production is "" everywhere on the wire (hosted workers, Console, dispatch),
// and dispatch treats a worker registered as literal "production" as its own
// pool, so the CLI maps this name to "" before handing it to the agent.
const productionDeployment = "production"

// resolveDevDeployment picks the deployment `lk agent dev` registers under, so a
// local worker doesn't join (and steal jobs from) the production dispatch pool.
// An explicit --deployment wins, then a LIVEKIT_AGENT_DEPLOYMENT already in the
// environment (the flag's env source), which the CLI must not quietly override;
// either counts even if empty, and "production" means "". Otherwise a random
// dev-<hex> ID. A value in the agent's .env is deliberately overridden: the
// result is set in the subprocess env, which dotenv loaders (python-dotenv,
// dotenv, node --env-file) don't overwrite.
func resolveDevDeployment(cmd *cli.Command) string {
	if cmd.IsSet("deployment") {
		if d := cmd.String("deployment"); d != productionDeployment {
			return d
		}
		return ""
	}
	return newDevDeploymentID()
}

func newDevDeploymentID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b) // never returns an error
	return "dev-" + hex.EncodeToString(b)
}

func buildCLIArgs(projectType agentfs.ProjectType, subcmd string, cmd *cli.Command) []string {
	args := []string{subcmd}
	if logLevel := cmd.String("log-level"); logLevel != "" {
		args = append(args, "--log-level", normalizeLogLevel(projectType, logLevel))
	}
	return args
}

func runAgentStart(ctx context.Context, cmd *cli.Command) error {
	projectDir, projectType, entrypoint, err := detectProject(cmd)
	if err != nil {
		return err
	}
	out.Statusf("Detected %s agent (%s in %s)", projectType.Lang(), util.Accented(entrypoint), util.Accented(projectDir))

	credsEnv, err := resolveCredentials(ctx, cmd, projectDir)
	if err != nil {
		return err
	}

	agent, err := startAgent(AgentStartConfig{
		Dir:           projectDir,
		Entrypoint:    entrypoint,
		ProjectType:   projectType,
		RuntimeArgs:   forwardedArgs(cmd),
		CLIArgs:       buildCLIArgs(projectType, "start", cmd),
		Env:           credsEnv,
		ForwardOutput: os.Stdout,
	})
	if err != nil {
		return err
	}

	// Take over signal handling from the global NotifyContext.
	signal.Reset(syscall.SIGINT, syscall.SIGTERM)
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	// Forward every signal to the agent — the agent decides:
	// first = graceful shutdown, second = force exit.
	go func() {
		for range sigCh {
			agent.Shutdown()
		}
	}()

	// Wait for agent to exit
	<-agent.exitCh
	signal.Stop(sigCh)
	return nil
}

func runAgentDev(ctx context.Context, cmd *cli.Command) error {
	projectDir, projectType, entrypoint, err := detectProject(cmd)
	if err != nil {
		return err
	}

	// Python has no dedicated dev subcommand: dev mode is `start --dev`.
	// agents-js has a `dev` subcommand that already defaults to debug logs.
	subcmd := "dev"
	if projectType.IsPython() {
		subcmd = "start"
	}
	cliArgs := buildCLIArgs(projectType, subcmd, cmd)
	if mode := cmd.String("multiprocessing-context"); mode != "" {
		if !projectType.IsPython() || (mode != "spawn" && mode != "forkserver") {
			return errors.New("--multiprocessing-context accepts spawn or forkserver for Python workers")
		}
		cliArgs = append(cliArgs, "--multiprocessing-context", mode)
	}
	deployment := resolveDevDeployment(cmd)
	if cmd.Bool("check") {
		return checkDevAgent(ctx, cmd, projectDir, entrypoint, projectType, deployment)
	}
	creds, err := resolveDevAgentCredentials(ctx, cmd, projectDir)
	if err != nil {
		return err
	}
	if localAgentAPI() && projectType.IsPython() {
		if err := prepareLocalWorker(&creds, projectDir, entrypoint); err != nil {
			return err
		}
	}
	env := append(creds.env(), agentDeploymentEnv+"="+deployment)
	if projectType.IsPython() {
		cliArgs = append(cliArgs, "--dev")
		if cmd.String("log-level") == "" {
			cliArgs = append(cliArgs, "--log-level", "DEBUG")
		}
	}

	agentOutput := &quietWriter{w: os.Stdout, last: time.Now()}
	cfg := AgentStartConfig{
		Dir:           projectDir,
		Entrypoint:    entrypoint,
		ProjectType:   projectType,
		RuntimeArgs:   forwardedArgs(cmd),
		CLIArgs:       cliArgs,
		Env:           env,
		ForwardOutput: agentOutput,
	}

	// When the agent reports its ServerInfo over the dev channel, print a console
	// link (LiveKit Cloud projects only) the user can open to drive/debug the
	// agent in the browser. Printed once, even across hot reloads (link stays valid).
	var consoleLinkOnce sync.Once
	cfg.OnServerInfo = func(agentName, wsURL string) {
		if link := cloudConsoleURL(wsURL, agentName, deployment); link != "" {
			consoleLinkOnce.Do(func() {
				// Print once the agent's startup logs settle, so the link is not
				// buried in them.
				go func() {
					agentOutput.waitQuiet(150*time.Millisecond, time.Second)
					// Accent-colored, and a clickable OSC 8 hyperlink on terminals
					// that support it (gated so the escape never leaks into pipes).
					label := util.Accented(link)
					if out.Interactive() {
						label = util.Hyperlink(link, label)
					}
					out.Statusf("Agent console: %s", label)
				}()
			})
		}
	}

	out.Statusf("Detected %s agent (%s in %s)", projectType.Lang(), util.Accented(entrypoint), util.Accented(projectDir))
	if deployment == "" {
		out.Statusf("Using production deployment %s", util.Warn("(agent will receive production traffic)"))
	} else {
		out.Statusf("Using deployment [%s]", util.Accented(deployment))
	}

	err = runDevAgent(ctx, cmd, cfg, creds)
	if errors.Is(err, errSDKTooOld) && projectType.IsPython() {
		if version := agentfs.ResolveInstalledSDKVersion(projectDir, entrypoint, projectType); strings.HasPrefix(version, "2.") {
			return previewTokenError(version, "reported no worker token support")
		}
	}
	if !errors.Is(err, errSDKTooOld) {
		return err
	}
	// Token mode failed on an SDK too old for it: restart the agent on an
	// API key that exists. lk creates none.
	sdk, minVersion := tokenModeSDK(projectType)
	key, err := agentCredentialsChain(ctx, cmd, projectDir, false, false, &tokenFallback{project: creds.project, upgrade: upgradeError(sdk, minVersion)})
	if err != nil {
		return err
	}
	out.Statusf("Falling back to an API key: the agent's SDK is older than %s %s", sdk, minVersion)
	cfg.Env = append(key.env(), agentDeploymentEnv+"="+deployment)
	return runDevAgent(ctx, cmd, cfg, key)
}

// runDevAgent runs the agent of `lk agent dev` with cfg until it exits or lk
// is stopped. In token mode (creds.workerToken), it returns errSDKTooOld when
// the agent's SDK is too old for token mode.
func runDevAgent(ctx context.Context, cmd *cli.Command, cfg AgentStartConfig, creds agentCredentials) error {
	// Take over signal handling from the global NotifyContext.
	signal.Reset(syscall.SIGINT, syscall.SIGTERM)
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	// In token mode, lk refreshes the worker token for as long as it runs.
	var tokenMode *devTokenMode
	if creds.workerToken != nil {
		tokenMode = newDevTokenMode(creds.workerToken, cfg)
		logger.Debugw("token mode: the agent starts with LIVEKIT_TOKEN, and an empty LIVEKIT_API_KEY and LIVEKIT_API_SECRET")
		refreshCtx, stopRefresh := context.WithCancel(ctx)
		defer stopRefresh()
		go creds.workerToken.keepFresh(refreshCtx, tokenMode.push)
	}

	if cmd.Bool("no-reload") {
		// No reload: run like start, plus the dev channel. The channel carries
		// the agent's ServerInfo (for the console link) and, in token mode, the
		// refreshed worker token.
		devSrv, err := newDevServer()
		if err != nil {
			return err
		}
		defer devSrv.close()
		devSrv.onServerInfo = cfg.OnServerInfo
		devSrv.tokenMode = tokenMode
		if addrFlag := devChannelAddrFlag(cfg); addrFlag != "" {
			cfg.CLIArgs = append(cfg.CLIArgs, addrFlag, devSrv.addr())
		}
		go devSrv.serve()
		agent, err := startAgent(cfg)
		if err != nil {
			return err
		}

		var stopping atomic.Bool
		go func() {
			for range sigCh {
				stopping.Store(true)
				agent.Shutdown()
			}
		}()

		select {
		case <-agent.exitCh:
		case <-tokenMode.unsupportedCh():
			agent.Kill()
		}
		signal.Stop(sigCh)
		if stopping.Load() {
			return nil
		}
		if tokenMode != nil {
			if err := tokenMode.exitError(); err != nil {
				return err
			}
		}
		return <-agent.Done()
	}

	// Dev mode with file watching
	watcher, err := newAgentWatcher(cfg)
	if err != nil {
		return err
	}
	watcher.devSrv.tokenMode = tokenMode

	done := make(chan struct{})
	doneOnce := sync.Once{}

	// Forward signals to the current agent, and stop the watcher on first signal.
	go func() {
		for range sigCh {
			doneOnce.Do(func() { close(done) })
			if watcher.agent != nil {
				watcher.agent.Shutdown()
			}
		}
	}()

	err = watcher.Run(done)
	signal.Stop(sigCh)
	return err
}

// quietWriter forwards agent output and remembers when it last wrote, so status
// lines can wait for the agent's logs to settle instead of a fixed delay.
type quietWriter struct {
	w    io.Writer
	mu   sync.Mutex
	last time.Time
}

func (q *quietWriter) Write(p []byte) (int, error) {
	q.mu.Lock()
	q.last = time.Now()
	q.mu.Unlock()
	return q.w.Write(p)
}

// waitQuiet returns once nothing was written for quiet, or after max.
func (q *quietWriter) waitQuiet(quiet, max time.Duration) {
	deadline := time.Now().Add(max)
	for {
		q.mu.Lock()
		idle := time.Since(q.last)
		q.mu.Unlock()
		if idle >= quiet || !time.Now().Before(deadline) {
			return
		}
		time.Sleep(min(quiet-idle, time.Until(deadline)))
	}
}
