// Copyright 2026 LiveKit, Inc.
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
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"charm.land/huh/v2"
	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/config"
	"github.com/livekit/livekit-cli/v3/pkg/util"
)

// legacyAuthEnv selects API-key auth for every command run with it set, as
// --legacy-auth does for one. A CI job or a shell profile sets it once to
// keep using API keys. An explicit --user-auth still wins over it.
const legacyAuthEnv = "LIVEKIT_LEGACY_AUTH"

// reasonSavedLegacy is the authDecision.reason of the saved choice to keep
// using API keys.
const reasonSavedLegacy = "auth_mode: legacy in the CLI config"

// authDecision is how a command authenticates, and why.
type authDecision struct {
	// userAuth is true for a signed-in user's session, false for API keys.
	userAuth bool
	// explicit is true when the user chose the mode for this run, with
	// --legacy-auth, --user-auth or legacyAuthEnv.
	explicit bool
	// reason names what decided the mode, for --verbose.
	reason string
}

// resolveAuthMode decides how cmd authenticates. It is the one place the
// mode is decided: userAuthEnabled and legacyAuthForced only read it.
// Signing in is the default, and API keys are used only when the user asks
// for them. The first match wins:
//
//  1. --legacy-auth: API keys
//  2. --user-auth: the signed-in user (the two flags together are a usage
//     error). It is the default, and stays as a flag so that it can override
//     rules 3 and 6. With --dev, or with --api-key or --api-secret on the
//     command line, it is a usage error too: see devUnderUserAuthGate and
//     keysUnderUserAuthGate
//  3. LIVEKIT_LEGACY_AUTH: API keys
//  4. --dev: API keys (the local dev server's)
//  5. --api-key or --api-secret on the command line: API keys
//  6. auth_mode: legacy in the CLI config: API keys
//  7. otherwise the signed-in user
//
// The mode depends only on what the user typed, exported or saved. It never
// depends on whether anyone is signed in, whether a session has expired,
// which keys or servers are at hand, or whether there is a terminal: a
// command that runs as a user today doesn't run with an API key tomorrow
// because a session ran out. A signed-in command with no valid session
// fails, and says how to sign in or how to choose API keys (see
// requireUserSession). A self-hosted server, which only API keys reach, is
// used with rule 1, 3 or 6.
//
// LIVEKIT_API_KEY, LIVEKIT_API_SECRET and LIVEKIT_URL in the environment
// don't choose API keys (rule 5 is for the command line), since many shells
// have them set for their agents and apps.
func resolveAuthMode(cmd *cli.Command) authDecision {
	return decideAuthMode(cmd, authConfig())
}

// decideAuthMode is resolveAuthMode for the CLI config conf.
func decideAuthMode(cmd *cli.Command, conf *config.CLIConfig) authDecision {
	switch {
	case cmd.Bool("legacy-auth"):
		return authDecision{explicit: true, reason: "--legacy-auth"}
	case cmd.Bool("user-auth"):
		return authDecision{userAuth: true, explicit: true, reason: "--user-auth"}
	}
	if on, err := legacyAuthFromEnv(); on && err == nil {
		return authDecision{explicit: true, reason: legacyAuthEnv}
	}
	if cmd.Bool("dev") {
		return authDecision{reason: "--dev"}
	}
	for _, f := range []*envFlagSource{apiKeyEnv, apiSecretEnv} {
		if f.onCommandLine(cmd) {
			return authDecision{reason: "--" + f.flag}
		}
	}
	if conf.AuthMode == config.AuthModeLegacy {
		return authDecision{reason: reasonSavedLegacy}
	}
	return authDecision{userAuth: true, reason: "default"}
}

// authFlagUsed is the flag that chose this run's auth mode (--legacy-auth or
// --user-auth), or "" when none did. A command that prints a follow-up
// command repeats it, so that one runs in the same mode. initLogger sets it.
var authFlagUsed string

// explicitAuthFlag returns the auth mode flag passed to cmd, or "".
func explicitAuthFlag(cmd *cli.Command) string {
	switch {
	case cmd.Bool("legacy-auth"):
		return "--legacy-auth"
	case cmd.Bool("user-auth"):
		return "--user-auth"
	}
	return ""
}

// legacyAuthFromEnv reads legacyAuthEnv: unset or empty is false, otherwise it
// must parse as a boolean (1, true, 0, false, ...).
func legacyAuthFromEnv() (bool, error) {
	v := strings.TrimSpace(os.Getenv(legacyAuthEnv))
	if v == "" {
		return false, nil
	}
	on, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s=%q: set it to true or false", legacyAuthEnv, v)
	}
	return on, nil
}

// userAuthEnabled reports whether the command runs with a signed-in user's
// session (user auth) rather than API keys. See resolveAuthMode.
func userAuthEnabled(cmd *cli.Command) bool {
	return resolveAuthMode(cmd).userAuth
}

// legacyAuthForced reports whether the user explicitly chose API-key auth,
// with --legacy-auth or LIVEKIT_LEGACY_AUTH. See resolveAuthMode.
func legacyAuthForced(cmd *cli.Command) bool {
	d := resolveAuthMode(cmd)
	return !d.userAuth && d.explicit
}

// authConf caches the CLI config that resolveAuthMode reads, which commands
// ask for many times in a run, until the file changes (a sign-in, say).
var authConf struct {
	conf    *config.CLIConfig
	path    string
	modTime time.Time
	size    int64
}

// authConfig returns the CLI config as it is on disk, or an empty one when
// it can't be read: the command that needs it reports the error.
func authConfig() *config.CLIConfig {
	path, err := config.Path()
	if err != nil {
		return &config.CLIConfig{}
	}
	var modTime time.Time
	var size int64 = -1
	if st, err := os.Stat(path); err == nil {
		modTime, size = st.ModTime(), st.Size()
	}
	if authConf.conf != nil && authConf.path == path && authConf.modTime.Equal(modTime) && authConf.size == size {
		return authConf.conf
	}
	conf, err := config.LoadOrCreate()
	if err != nil || conf == nil {
		conf = &config.CLIConfig{}
	}
	authConf.conf, authConf.path, authConf.modTime, authConf.size = conf, path, modTime, size
	return conf
}

// envFlagSource is the environment variable source of a global flag (--url,
// --api-key or --api-secret). It records whether the flag's value came from
// the variable or the command line, which their values can't tell apart when
// they're equal: urfave/cli sets a flag from its variable by looking it up
// and then setting it, and from the command line by setting it alone (later,
// when the flag follows the subcommand), and runs the flag's Validator on
// every set.
type envFlagSource struct {
	cli.ValueSource
	flag    string
	env     string
	looked  bool // a lookup found the variable, and its set is next
	fromEnv bool // the flag's last set came from the variable
}

var (
	urlEnv       = newEnvFlagSource("url", "LIVEKIT_URL")
	apiKeyEnv    = newEnvFlagSource("api-key", "LIVEKIT_API_KEY")
	apiSecretEnv = newEnvFlagSource("api-secret", "LIVEKIT_API_SECRET")
)

func newEnvFlagSource(flag, env string) *envFlagSource {
	return &envFlagSource{ValueSource: cli.EnvVar(env), flag: flag, env: env}
}

func (s *envFlagSource) chain() cli.ValueSourceChain {
	return cli.ValueSourceChain{Chain: []cli.ValueSource{s}}
}

func (s *envFlagSource) Lookup() (string, bool) {
	v, ok := s.ValueSource.Lookup()
	s.looked = ok
	return v, ok
}

// set is the flag's Validator: it runs on each set, last one winning.
func (s *envFlagSource) set(string) error {
	s.fromEnv, s.looked = s.looked, false
	return nil
}

// onCommandLine reports whether the flag was passed on cmd's command line,
// rather than left unset or set from the variable.
func (s *envFlagSource) onCommandLine(cmd *cli.Command) bool {
	return cmd.Root().IsSet(s.flag) && !s.fromEnv
}

// IsFromEnv and Key keep the variable in the flag's help and EnvKeys.
func (s *envFlagSource) IsFromEnv() bool { return true }
func (s *envFlagSource) Key() string     { return s.env }

// authFreeCommands are the top-level commands that never authenticate, or
// (lk cloud) do the signing in themselves: offerToKeepAPIKeys has nothing to
// ask them.
var authFreeCommands = map[string]bool{
	"cloud":                    true,
	"docs":                     true,
	"skills":                   true,
	"theme":                    true,
	"update":                   true,
	"can-update":               true,
	"generate-docs":            true,
	"generate-fish-completion": true,
}

// helpOnlyGroups are the command groups with no action of their own: run
// without a subcommand, one only prints its help. main fills it in.
var helpOnlyGroups = map[*cli.Command]bool{}

// skipAuthMigration reports whether the selected command skips the sign-in question.
func skipAuthMigration(cmd *cli.Command) bool {
	name := commandName(cmd)
	top, _, _ := strings.Cut(name, " ")
	if top == "" || top == cmd.Root().Name || authFreeCommands[top] {
		return true
	}
	leaf := leafCommand(cmd)
	// The debugger has an action for --endpoint, but otherwise the group
	// only shows help. "dbg" resolves to "debugger", "daemon" is a hidden copy.
	if name == "agent debugger" || name == "agent daemon" {
		return !leaf.IsSet("endpoint")
	}
	return helpOnlyGroups[leaf]
}

// canAskToSignIn reports whether lk can ask a person about signing in: there
// is a terminal, --yes wasn't passed, and the run isn't CI. A CI job can run
// on a terminal (docker run -t, script), where a question that nobody answers
// holds the job until it times out, so CI gets the error that names
// --legacy-auth instead. The question is drawn on stderr, so stdout need not
// be a terminal.
func canAskToSignIn(cmd *cli.Command) bool {
	return !SkipPrompts(cmd) && os.Getenv("CI") == ""
}

// The answers to offerToKeepAPIKeys's question.
const (
	migrateSignIn = "sign-in"
	migrateKeep   = "keep"
)

// offerToKeepAPIKeys asks, once, on a machine set up before LiveKit CLI 3:
// nobody has signed in on it and its CLI config has API keys, which were the
// default then. Signing in is now, so the command is about to ask for it.
// The question offers that, or to keep using API keys, which saves
// auth_mode: legacy: the one way lk writes it. Nothing is chosen for the
// user: a run that can't ask goes on to fail in the signed-in mode, with an
// error that names --legacy-auth and LIVEKIT_LEGACY_AUTH (see
// requireUserSession).
func offerToKeepAPIKeys(ctx context.Context, cmd *cli.Command) error {
	if d := resolveAuthMode(cmd); !d.userAuth || d.explicit {
		return nil
	}
	if skipAuthMigration(cmd) || !canAskToSignIn(cmd) {
		return nil
	}
	if conf := authConfig(); hasSignedInUser(conf) || !hasSavedKey(conf) {
		return nil
	}

	choice := migrateSignIn
	if err := huh.NewForm(huh.NewGroup(huh.NewSelect[string]().
		Title("LiveKit CLI 3 signs in with your LiveKit Cloud account").
		Description("Nobody is signed in on this machine, which has API keys set up from before.\nSigned in, each person has their own access to your projects, and what they do is on record.\nA self-hosted server is used with API keys.").
		Options(
			huh.NewOption("Sign in now", migrateSignIn),
			huh.NewOption("Keep using API keys", migrateKeep),
		).
		Value(&choice).
		WithTheme(util.FormTheme()))).
		RunWithContext(ctx); err != nil {
		return err
	}
	switch choice {
	case migrateSignIn:
		return signInUser(ctx, cmd, "")
	case migrateKeep:
		conf, err := config.LoadOrCreate()
		if err != nil {
			return err
		}
		conf.AuthMode = config.AuthModeLegacy
		if err := conf.PersistIfNeeded(); err != nil {
			return err
		}
		out.Statusf("lk will keep using API keys. Run %s whenever you want to sign in instead.", util.Accented("lk cloud auth"))
	}
	return nil
}

// hasSavedKey reports whether the CLI config has a project with an API key
// and secret, as `lk cloud auth` and `lk project add` saved them before
// LiveKit CLI 3.
func hasSavedKey(conf *config.CLIConfig) bool {
	for _, p := range conf.Projects {
		if p.APIKey != "" && p.APISecret != "" {
			return true
		}
	}
	return false
}
