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
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/config"
)

// authModeTestFlags returns fresh copies of the global flags resolveAuthMode reads,
// wired to the same environment sources as the real ones.
func authModeTestFlags() []cli.Flag {
	return []cli.Flag{
		&cli.BoolFlag{Name: "user-auth", Aliases: []string{"experimental-auth"}},
		&cli.BoolFlag{Name: "legacy-auth"},
		&cli.BoolFlag{Name: "dev"},
		&cli.BoolFlag{Name: "yes"},
		&cli.StringFlag{Name: "project"},
		&cli.StringFlag{Name: "url", Sources: urlEnv.chain(), Validator: urlEnv.set, Value: "http://localhost:7880"},
		&cli.StringFlag{Name: "api-key", Sources: apiKeyEnv.chain(), Validator: apiKeyEnv.set},
		&cli.StringFlag{Name: "api-secret", Sources: apiSecretEnv.chain(), Validator: apiSecretEnv.set},
	}
}

// TestDecideAuthMode checks each rule of resolveAuthMode, in order, and that
// nothing else decides the mode: for each command line, environment and
// saved auth_mode, the decision is the same whoever is or isn't signed in,
// whether their session has expired, whichever API keys and servers are
// saved or exported, and with or without a terminal.
func TestDecideAuthMode(t *testing.T) {
	const selfHosted = "ws://lab.internal:7880"
	user := func(expiry int64) config.UserConfig {
		return config.UserConfig{Id: "u_1", Email: "dev@example.com", SessionToken: "st_1", SessionExpiry: expiry,
			Projects: []config.UserProjectConfig{
				{ProjectId: "p_1", Name: "one", URL: "wss://one.livekit.cloud"},
				{ProjectId: "p_2", Name: "calls", URL: "wss://calls.example.org"},
			}}
	}
	saved := []config.ProjectConfig{
		{Name: "one", ProjectId: "p_1", URL: "wss://one.livekit.cloud", APIKey: "APIone", APISecret: "secretone"},
		{Name: "lab", URL: selfHosted, APIKey: "APIlab", APISecret: "secretlab"},
	}
	// What is on the machine, none of which decides the mode.
	machines := map[string]config.CLIConfig{
		"nothing":                     {},
		"signed in":                   {Users: []config.UserConfig{user(0)}},
		"signed in, saved keys":       {Users: []config.UserConfig{user(0)}, Projects: saved},
		"expired":                     {Users: []config.UserConfig{user(1)}},
		"expired, saved keys":         {Users: []config.UserConfig{user(1)}, Projects: saved},
		"expired, saved self-hosted":  {Users: []config.UserConfig{user(1)}, Projects: saved[1:]},
		"nobody, saved keys":          {Projects: saved},
		"nobody, saved Cloud key":     {Projects: saved[:1]},
		"nobody, saved self-hosted":   {Projects: saved[1:]},
		"two users, one expired":      {Users: []config.UserConfig{user(1), {Id: "u_2", Email: "b@example.com", SessionToken: "st_2"}}},
		"signed in, default project":  {Users: []config.UserConfig{user(0)}, Projects: saved, DefaultProject: "lab"},
		"nobody, default self-hosted": {Projects: saved, DefaultProject: "lab"},
	}

	envPair := map[string]string{"LIVEKIT_API_KEY": "APIenv", "LIVEKIT_API_SECRET": "secretenv"}
	with := func(base map[string]string, k, v string) map[string]string {
		m := map[string]string{k: v}
		for bk, bv := range base {
			m[bk] = bv
		}
		return m
	}
	byDefault := authDecision{userAuth: true, reason: "default"}
	userAuthFlag := authDecision{userAuth: true, explicit: true, reason: "--user-auth"}
	apiKey := func(reason string) authDecision { return authDecision{reason: reason} }

	cases := []struct {
		name   string
		legacy bool // auth_mode: legacy is saved
		env    map[string]string
		args   []string
		want   authDecision
	}{
		// 1-3: the explicit choices.
		{name: "--legacy-auth", args: []string{"--legacy-auth"}, want: authDecision{explicit: true, reason: "--legacy-auth"}},
		{name: "--user-auth", args: []string{"--user-auth"}, want: userAuthFlag},
		{name: "--experimental-auth", args: []string{"--experimental-auth"}, want: userAuthFlag},
		{name: "env", env: map[string]string{legacyAuthEnv: "1"}, want: authDecision{explicit: true, reason: legacyAuthEnv}},
		{name: "env spelled true", env: map[string]string{legacyAuthEnv: "true"}, want: authDecision{explicit: true, reason: legacyAuthEnv}},
		{name: "env off", env: map[string]string{legacyAuthEnv: "0"}, want: byDefault},
		// initLogger rejects it before any command runs; here it's just not on.
		{name: "env invalid", env: map[string]string{legacyAuthEnv: "maybe"}, want: byDefault},
		{name: "--user-auth beats env", env: map[string]string{legacyAuthEnv: "1"}, args: []string{"--user-auth"}, want: userAuthFlag},
		// keysUnderUserAuthGate refuses this one.
		{name: "--user-auth beats credential flags", args: []string{"--user-auth", "--api-key", "k", "--api-secret", "s", "--url", selfHosted}, want: userAuthFlag},
		// devUnderUserAuthGate refuses this one.
		{name: "--user-auth beats --dev", args: []string{"--user-auth", "--dev"}, want: userAuthFlag},
		{name: "--legacy-auth with auth_mode: legacy", legacy: true, args: []string{"--legacy-auth"}, want: authDecision{explicit: true, reason: "--legacy-auth"}},

		// 4-5: asking for an API key on the command line.
		{name: "--dev", args: []string{"--dev"}, want: apiKey("--dev")},
		{name: "--api-key", args: []string{"--api-key", "k", "--api-secret", "s"}, want: apiKey("--api-key")},
		{name: "--api-secret alone", args: []string{"--api-secret", "s"}, want: apiKey("--api-secret")},
		{name: "--api-key equal to LIVEKIT_API_KEY", env: envPair, args: []string{"--api-key", "APIenv"}, want: apiKey("--api-key")},
		{name: "--api-key with a self-hosted --url", args: []string{"--api-key", "k", "--api-secret", "s", "--url", selfHosted}, want: apiKey("--api-key")},

		// 6: the saved choice.
		{name: "auth_mode: legacy", legacy: true, want: apiKey(reasonSavedLegacy)},
		{name: "auth_mode: legacy, --user-auth", legacy: true, args: []string{"--user-auth"}, want: userAuthFlag},
		{name: "auth_mode: legacy, --dev", legacy: true, args: []string{"--dev"}, want: apiKey("--dev")},

		// 7: everything else is the signed-in user. In particular, what the
		// environment holds, and which server or project is the target.
		{name: "nothing", want: byDefault},
		{name: "key and secret in the environment", env: envPair, want: byDefault},
		{name: "half a key in the environment", env: map[string]string{"LIVEKIT_API_KEY": "APIenv"}, want: byDefault},
		{name: "key, secret and Cloud URL in the environment", env: with(envPair, "LIVEKIT_URL", "wss://other.livekit.cloud"), want: byDefault},
		{name: "self-hosted LIVEKIT_URL with a key", env: with(envPair, "LIVEKIT_URL", selfHosted), want: byDefault},
		{name: "self-hosted --url with a key in the environment", env: envPair, args: []string{"--url", selfHosted}, want: byDefault},
		{name: "self-hosted LIVEKIT_URL alone", env: map[string]string{"LIVEKIT_URL": selfHosted}, want: byDefault},
		{name: "self-hosted --url alone", args: []string{"--url", selfHosted}, want: byDefault},
		{name: "--project names a saved self-hosted server", args: []string{"--project", "lab"}, want: byDefault},
		{name: "--project names a saved Cloud project", args: []string{"--project", "one"}, want: byDefault},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, name := range []string{legacyAuthEnv, "LIVEKIT_URL", "LIVEKIT_API_KEY", "LIVEKIT_API_SECRET"} {
				t.Setenv(name, tc.env[name])
			}
			for machine, conf := range machines {
				if tc.legacy {
					conf.AuthMode = config.AuthModeLegacy
				}
				// A fresh command each time: urfave/cli keeps flag state between runs.
				decide := func(args ...string) authDecision {
					var got authDecision
					cmd := &cli.Command{
						Name:  "lk",
						Flags: authModeTestFlags(),
						Commands: []*cli.Command{{Name: "run", Action: func(_ context.Context, cmd *cli.Command) error {
							got = decideAuthMode(cmd, &conf)
							return nil
						}}},
					}
					require.NoError(t, cmd.Run(context.Background(), append([]string{"lk"}, args...)))
					return got
				}
				// Global flags work on either side of the subcommand, and
				// --yes, which says there is nobody to ask, changes nothing.
				assert.Equal(t, tc.want, decide(append(append([]string{}, tc.args...), "run")...), machine)
				assert.Equal(t, tc.want, decide(append([]string{"run"}, tc.args...)...), "%s: flags after the subcommand", machine)
				assert.Equal(t, tc.want, decide(append(append([]string{"--yes"}, tc.args...), "run")...), "%s: --yes", machine)
			}
		})
	}

	t.Setenv(legacyAuthEnv, "maybe")
	_, err := legacyAuthFromEnv()
	assert.EqualError(t, err, `LIVEKIT_LEGACY_AUTH="maybe": set it to true or false`)
}

func TestDebuggerAuthMigration(t *testing.T) {
	for _, tc := range []struct {
		args []string
		skip bool
	}{
		{[]string{"debugger"}, true},
		{[]string{"dbg"}, true},
		{[]string{"daemon"}, true},
		{[]string{"debugger", "--endpoint", "chat"}, false},
		{[]string{"dbg", "--endpoint=chat"}, false},
		{[]string{"daemon", "--endpoint", "chat"}, false},
		{[]string{"debugger", "start"}, false},
		{[]string{"debugger", "status"}, false},
	} {
		// The root Before runs before the debugger's own hook or action.
		// Stop there so the test never prompts or launches a daemon.
		group := *agentDaemonCommand
		group.Flags = debuggerEndpointFlags()
		if tc.args[0] == "daemon" {
			group.Name = "daemon"
		}
		group.Commands = []*cli.Command{{Name: "start"}, {Name: "status"}}
		var skip bool
		stop := errors.New("stop after startup check")
		app := &cli.Command{
			Name: "lk",
			Before: func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
				skip = skipAuthMigration(cmd)
				return ctx, stop
			},
			Commands: []*cli.Command{{Name: "agent", Commands: []*cli.Command{&group}}},
		}
		err := app.Run(t.Context(), append([]string{"lk", "agent"}, tc.args...))
		require.ErrorIs(t, err, stop, "%v", tc.args)
		assert.Equal(t, tc.skip, skip, "%v", tc.args)
	}
}
