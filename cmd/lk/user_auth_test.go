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
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/config"
	"github.com/livekit/livekit-cli/v3/pkg/public"
)

func TestMatchDefaultProject(t *testing.T) {
	user := &config.UserConfig{Projects: []config.UserProjectConfig{
		{ProjectId: "p_a", Name: "Alpha", Alias: "alpha", Subdomain: "alpha-xyz"},
		{ProjectId: "p_b", Name: "Beta", Alias: "beta", Subdomain: "beta-xyz"},
	}}

	cases := []struct {
		name   string
		conf   config.CLIConfig
		wantID string
	}{
		{"no default", config.CLIConfig{}, ""},
		{
			"api-key entry matched by project id",
			config.CLIConfig{DefaultProject: "mine", Projects: []config.ProjectConfig{{Name: "mine", ProjectId: "p_b"}}},
			"p_b",
		},
		{
			"api-key entry without id matched by url subdomain",
			config.CLIConfig{DefaultProject: "mine", Projects: []config.ProjectConfig{{Name: "mine", URL: "wss://alpha-xyz.livekit.cloud"}}},
			"p_a",
		},
		{
			// An api-key entry pins the default to that project; don't fall back
			// to a same-named project the user happens to have.
			"api-key entry for an inaccessible project",
			config.CLIConfig{DefaultProject: "Alpha", Projects: []config.ProjectConfig{{Name: "Alpha", ProjectId: "p_other"}}},
			"",
		},
		{
			"self-hosted entry sharing a cloud project's first label",
			config.CLIConfig{DefaultProject: "lab", Projects: []config.ProjectConfig{{Name: "lab", URL: "wss://alpha-xyz.example.net"}}},
			"",
		},
		{"bare project id", config.CLIConfig{DefaultProject: "p_b"}, "p_b"},
		{"bare alias", config.CLIConfig{DefaultProject: "alpha"}, "p_a"},
		{"unknown ref", config.CLIConfig{DefaultProject: "nope"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := matchDefaultProject(&tc.conf, user)
			if tc.wantID == "" {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, tc.wantID, got.ProjectId)
		})
	}
}

// TestMatchProjectRef checks how a project named on the command line maps
// onto the user's projects under user auth: their own id, name or alias
// first, then the name of an API-key project in the CLI config.
func TestMatchProjectRef(t *testing.T) {
	user := &config.UserConfig{Projects: []config.UserProjectConfig{
		{ProjectId: "p_a", Name: "Alpha", Alias: "alpha", Subdomain: "alpha-xyz"},
		{ProjectId: "p_b", Name: "Beta", Alias: "beta", URL: "wss://beta-xyz.livekit.cloud"},
		{ProjectId: "p_dev", Name: "p_archived"},
	}}
	conf := &config.CLIConfig{Projects: []config.ProjectConfig{
		{Name: "by-id", ProjectId: "p_b"},
		{Name: "by-url", URL: "wss://alpha-xyz.livekit.cloud"},
		{Name: "by-url-field", URL: "wss://beta-xyz.livekit.cloud"},
		{Name: "elsewhere", ProjectId: "p_other"},
		{Name: "archived", ProjectId: "p_archived"},
		// A user project's name wins over a CLI config entry's.
		{Name: "alpha", ProjectId: "p_b"},
		// A self-hosted server whose first hostname label is a Cloud
		// project's subdomain is a different server.
		{Name: "lab", URL: "wss://alpha-xyz.example.net"},
	}}
	cases := map[string]string{
		"p_a":          "p_a",
		"Beta":         "p_b",
		"alpha":        "p_a",
		"by-id":        "p_b",
		"by-url":       "p_a",
		"by-url-field": "p_b",
		"elsewhere":    "",
		"archived":     "",
		"lab":          "",
		"nope":         "",
	}
	for ref, wantID := range cases {
		t.Run(ref, func(t *testing.T) {
			got := matchProjectRef(conf, user, ref)
			if wantID == "" {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, wantID, got.ProjectId)
		})
	}
}

// TestFindUserProjectByURL checks that a URL picks a user's project by its
// URL, or, for a LiveKit Cloud URL, by subdomain within the same Cloud, and
// that another URL names none.
func TestFindUserProjectByURL(t *testing.T) {
	user := &config.UserConfig{Projects: []config.UserProjectConfig{
		{ProjectId: "p_a", Subdomain: "alpha-xyz", URL: "wss://alpha-xyz.livekit.cloud"},
		{ProjectId: "p_b", URL: "wss://beta.example.com/"},
		{ProjectId: "p_c", Subdomain: "gamma-xyz"},
	}}
	cases := map[string]string{
		"wss://alpha-xyz.livekit.cloud": "p_a",
		"wss://gamma-xyz.livekit.cloud": "p_c",
		// A staging URL isn't a production project of the same subdomain.
		"https://alpha-xyz.staging.livekit.cloud": "",
		"wss://beta.example.com":                  "p_b",
		"wss://other-xyz.livekit.cloud":           "",
		"ws://localhost:7880":                     "",
		"wss://alpha-xyz.example.com":             "",
	}
	for url, wantID := range cases {
		t.Run(url, func(t *testing.T) {
			got := findUserProjectByURL(user, url)
			if wantID == "" {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, wantID, got.ProjectId)
		})
	}

	// A user signed in to staging has staging projects: a staging URL picks
	// one by subdomain, a production URL doesn't, and a project's own Cloud
	// URL decides over the API's.
	staging := &config.UserConfig{APIURL: "https://beta-api.staging.livekit.cloud", Projects: []config.UserProjectConfig{
		{ProjectId: "p_s", Subdomain: "alpha-xyz"},
		{ProjectId: "p_prod", Subdomain: "beta-xyz", URL: "wss://beta-xyz.livekit.cloud"},
	}}
	assert.Equal(t, "p_s", findUserProjectByURL(staging, "wss://alpha-xyz.staging.livekit.cloud").ProjectId)
	assert.Nil(t, findUserProjectByURL(staging, "wss://alpha-xyz.livekit.cloud"))
	assert.Equal(t, "p_prod", findUserProjectByURL(staging, "wss://beta-xyz.livekit.cloud").ProjectId)
	assert.Nil(t, findUserProjectByURL(staging, "wss://beta-xyz.staging.livekit.cloud"))
}

// TestDevUnderUserAuthGate checks that --dev under --user-auth, in either
// spelling, is an error, and that each flag alone is not.
func TestDevUnderUserAuthGate(t *testing.T) {
	gate := func(t *testing.T, args ...string) error {
		t.Helper()
		var err error
		cmd := &cli.Command{
			Name: "lk",
			Flags: []cli.Flag{
				&cli.BoolFlag{Name: "user-auth", Aliases: []string{"experimental-auth"}},
				&cli.BoolFlag{Name: "dev"},
			},
			Action: func(_ context.Context, cmd *cli.Command) error {
				err = devUnderUserAuthGate(cmd)
				return nil
			},
		}
		require.NoError(t, cmd.Run(context.Background(), append([]string{"lk"}, args...)))
		return err
	}

	const want = "--dev can't be combined with --user-auth; remove --user-auth or drop --dev"
	assert.EqualError(t, gate(t, "--user-auth", "--dev"), want)
	assert.EqualError(t, gate(t, "--experimental-auth", "--dev"), want)
	assert.NoError(t, gate(t, "--dev"))
	assert.NoError(t, gate(t, "--user-auth"))
}

// TestKeysUnderUserAuthGate checks that --api-key or --api-secret on the
// command line under --user-auth is an error, that the same from the
// environment is not, and that each alone is not.
func TestKeysUnderUserAuthGate(t *testing.T) {
	gate := func(t *testing.T, env map[string]string, args ...string) error {
		t.Helper()
		for k, v := range env {
			t.Setenv(k, v)
		}
		var err error
		cmd := &cli.Command{
			Name: "lk",
			Flags: []cli.Flag{
				&cli.BoolFlag{Name: "user-auth", Aliases: []string{"experimental-auth"}},
				&cli.StringFlag{Name: "api-key", Sources: apiKeyEnv.chain(), Validator: apiKeyEnv.set},
				&cli.StringFlag{Name: "api-secret", Sources: apiSecretEnv.chain(), Validator: apiSecretEnv.set},
			},
			Commands: []*cli.Command{{
				Name: "sub",
				Action: func(_ context.Context, cmd *cli.Command) error {
					err = keysUnderUserAuthGate(cmd)
					return nil
				},
			}},
		}
		require.NoError(t, cmd.Run(context.Background(), append([]string{"lk"}, args...)))
		return err
	}
	exported := map[string]string{"LIVEKIT_API_KEY": "APIenv", "LIVEKIT_API_SECRET": "secretenv"}

	const both = "--api-key and --api-secret can't be combined with --user-auth; remove --user-auth or drop --api-key and --api-secret"
	assert.EqualError(t, gate(t, nil, "--user-auth", "--api-key", "k", "--api-secret", "s", "sub"), both)
	assert.EqualError(t, gate(t, nil, "--experimental-auth", "sub", "--api-key", "k", "--api-secret", "s"), both)
	assert.EqualError(t, gate(t, exported, "--user-auth", "sub", "--api-key", "APIenv", "--api-secret", "secretenv"), both)
	assert.EqualError(t, gate(t, nil, "--user-auth", "sub", "--api-key", "k"),
		"--api-key can't be combined with --user-auth; remove --user-auth or drop --api-key")
	assert.EqualError(t, gate(t, exported, "--user-auth", "sub", "--api-secret", "s"),
		"--api-secret can't be combined with --user-auth; remove --user-auth or drop --api-secret")
	assert.NoError(t, gate(t, exported, "--user-auth", "sub"))
	assert.NoError(t, gate(t, nil, "sub", "--api-key", "k", "--api-secret", "s"))
	assert.NoError(t, gate(t, nil, "--user-auth", "sub"))
}

func TestRequireUserSessionAPIURL(t *testing.T) {
	const staging = "https://api.staging.livekit.cloud"
	setHome(t, t.TempDir())
	conf := &config.CLIConfig{
		DefaultUser: "usr_stg",
		Users: []config.UserConfig{
			{Id: "usr_prod", Email: "alice@livekit.io", SessionToken: "prod"},
			{Id: "usr_stg", Email: "alice@livekit.io", SessionToken: "stg", APIURL: staging},
			{Id: "usr_bob", Email: "bob@livekit.io", SessionToken: "bob", APIURL: staging},
		},
	}
	require.NoError(t, conf.PersistQuietly())

	resolve := func(t *testing.T, args ...string) (token, apiURL string, err error) {
		t.Helper()
		prev := publicAPIURL
		t.Cleanup(func() { publicAPIURL = prev })
		cmd := &cli.Command{
			Name: "lk",
			Flags: []cli.Flag{
				&cli.StringFlag{Name: "user"},
				&cli.StringFlag{
					Name:        "public-api-url",
					Aliases:     []string{"experimental-api-url"},
					Value:       public.DefaultBaseURL,
					Destination: &publicAPIURL,
					Sources:     cli.EnvVars("LIVEKIT_API_URL"),
				},
			},
			Action: func(_ context.Context, cmd *cli.Command) error {
				_, user, err := requireUserSession(cmd)
				if err != nil {
					return err
				}
				token = user.SessionToken
				return nil
			},
		}
		err = cmd.Run(context.Background(), append([]string{"lk"}, args...))
		return token, publicAPIURL, err
	}

	t.Run("default user", func(t *testing.T) {
		token, apiURL, err := resolve(t)
		require.NoError(t, err)
		assert.Equal(t, "stg", token, "default user's API is used when no URL is given")
		assert.Equal(t, staging, apiURL)

		token, apiURL, err = resolve(t, "--public-api-url", public.DefaultBaseURL)
		require.NoError(t, err)
		assert.Equal(t, "prod", token, "an explicit URL overrides the default user's API")
		assert.Equal(t, public.DefaultBaseURL, apiURL)

		token, _, err = resolve(t, "--experimental-api-url", public.DefaultBaseURL)
		require.NoError(t, err)
		assert.Equal(t, "prod", token, "the old --experimental-api-url spelling still sets the URL")

		_, _, err = resolve(t, "--public-api-url", "https://other.example")
		assert.ErrorContains(t, err, `the default user "usr_stg" is signed in to `+staging+`, not https://other.example`,
			"an API nobody is signed in to names where the default user is")
	})

	t.Run("--user", func(t *testing.T) {
		token, apiURL, err := resolve(t, "--user", "bob@livekit.io")
		require.NoError(t, err)
		assert.Equal(t, "bob", token, "another user on the same API")
		assert.Equal(t, staging, apiURL, "--user's API is used when no URL is given")

		token, apiURL, err = resolve(t, "--user", "usr_prod")
		require.NoError(t, err)
		assert.Equal(t, "prod", token)
		assert.Equal(t, public.DefaultBaseURL, apiURL)

		token, _, err = resolve(t, "--user", "alice@livekit.io", "--public-api-url", staging)
		require.NoError(t, err)
		assert.Equal(t, "stg", token)

		_, _, err = resolve(t, "--user", "alice@livekit.io")
		assert.ErrorContains(t, err, "signed in to multiple APIs", "an email on several APIs needs a URL")

		_, _, err = resolve(t, "--user", "bob@livekit.io", "--public-api-url", public.DefaultBaseURL)
		assert.ErrorContains(t, err, "not signed in to", "an explicit --user never falls back to another user")

		_, _, err = resolve(t, "--user", "nobody@livekit.io")
		assert.ErrorContains(t, err, "not signed in")
	})

	t.Run("LIVEKIT_API_URL", func(t *testing.T) {
		t.Setenv("LIVEKIT_API_URL", public.DefaultBaseURL)
		token, _, err := resolve(t)
		require.NoError(t, err)
		assert.Equal(t, "prod", token, "LIVEKIT_API_URL overrides the default user's API")
	})
}

// TestSignInHint checks that re-auth hints carry --public-api-url when the
// session belongs to a non-default API, and --user-auth when
// LIVEKIT_LEGACY_AUTH would otherwise make `lk cloud auth` claim an API key.
func TestSignInHint(t *testing.T) {
	const staging = "https://api.staging.livekit.cloud"
	prev := publicAPIURL
	t.Cleanup(func() { publicAPIURL = prev })

	publicAPIURL = public.DefaultBaseURL
	assert.Equal(t, "`lk cloud auth`", signInCommand())
	publicAPIURL = staging
	assert.Equal(t, "`lk cloud auth --public-api-url "+staging+"`", signInCommand())
	t.Run("LIVEKIT_LEGACY_AUTH", func(t *testing.T) {
		t.Setenv(legacyAuthEnv, "1")
		assert.Equal(t, "`lk cloud auth --user-auth --public-api-url "+staging+"`", signInCommand())
	})

	setHome(t, t.TempDir())
	publicAPIURL = public.DefaultBaseURL
	_, _, err := requireUserSession(nil)
	assert.ErrorContains(t, err, "no user is signed in. Sign in with `lk cloud auth`: it prints a link for a person to open in a browser.")

	conf := &config.CLIConfig{
		DefaultUser: "usr_stg",
		Users:       []config.UserConfig{{Id: "usr_stg", SessionToken: "stg", SessionExpiry: 1, APIURL: staging}},
	}
	require.NoError(t, conf.PersistQuietly())
	_, _, err = requireUserSession(nil)
	assert.ErrorContains(t, err, "session for usr_stg has expired. Sign in with `lk cloud auth --public-api-url "+staging+"`: it prints a link",
		"the hint follows the API the default user signed in to")
}

// TestCloudAPIError checks how a Public API refusal reads once a command
// passes it through cloudAPIError. The scripts only check that commands do.
func TestCloudAPIError(t *testing.T) {
	prev := publicAPIURL
	t.Cleanup(func() { publicAPIURL = prev })
	publicAPIURL = public.DefaultBaseURL

	plain := errors.New("connection refused")
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"unauthenticated says how to sign in again",
			&public.APIError{Status: http.StatusUnauthorized, Message: "authentication required"},
			"authentication required (run `lk cloud auth` to sign in again)"},
		{"permission denied says why and what to do instead",
			&public.APIError{Status: http.StatusForbidden, Message: "permission denied: this needs ADMIN on the project"},
			"permission denied: this needs ADMIN on the project — your account doesn't have access to this project or action. Ask a project admin for access, or re-run with `--legacy-auth` to use an API key instead"},
		{"not found passes through",
			&public.APIError{Status: http.StatusNotFound, Message: "project not found"},
			"project not found"},
		{"other errors pass through", plain, "connection refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := cloudAPIError(tc.err)
			assert.EqualError(t, err, tc.want)
			assert.ErrorIs(t, err, tc.err)
		})
	}
}

// TestCloudOnlyAPIError checks that a command with no API-key implementation
// doesn't suggest re-running with --legacy-auth, and otherwise reads as
// cloudAPIError.
func TestCloudOnlyAPIError(t *testing.T) {
	prev := publicAPIURL
	t.Cleanup(func() { publicAPIURL = prev })
	publicAPIURL = public.DefaultBaseURL

	denied := &public.APIError{Status: http.StatusForbidden, Message: "this needs agent:manage on the project"}
	err := cloudOnlyAPIError(denied)
	assert.EqualError(t, err, "this needs agent:manage on the project — your account doesn't have access to this project or action")
	assert.ErrorIs(t, err, denied)

	expired := &public.APIError{Status: http.StatusUnauthorized, Message: "authentication required"}
	assert.EqualError(t, cloudOnlyAPIError(expired), cloudAPIError(expired).Error())
	plain := errors.New("connection refused")
	assert.Equal(t, plain, cloudOnlyAPIError(plain))
}

// TestAnnounceUserNamesIgnoredEnvCredentials checks the note announceUser adds
// for LIVEKIT_* credentials in the environment that --user-auth leaves unused,
// and that commands handing them to an agent don't get it.
func TestAnnounceUserNamesIgnoredEnvCredentials(t *testing.T) {
	prevAnnounced, prevUsed := userAnnounced, envCredentialsUsed
	t.Cleanup(func() { userAnnounced, envCredentialsUsed = prevAnnounced, prevUsed })
	user := &config.UserConfig{Id: "u_1", Email: "dev@example.com"}

	for _, tc := range []struct {
		name         string
		url, key     string
		secret       string
		usedByAgent  bool
		wantIgnoring string
	}{
		// LIVEKIT_URL can pick the project, so resolveProjectRef, not
		// announceUser, says when it's ignored (see ignoreEnvURL).
		{name: "all three", url: "ws://env.test", key: "APIenv", secret: "secretenv",
			wantIgnoring: "Ignoring LIVEKIT_API_KEY, LIVEKIT_API_SECRET from environment (you're signed in; pass --legacy-auth to use the API key)"},
		{name: "only the key", key: "APIenv",
			wantIgnoring: "Ignoring LIVEKIT_API_KEY from environment (you're signed in; pass --legacy-auth to use the API key)"},
		{name: "none set"},
		{name: "handed to an agent", url: "ws://env.test", key: "APIenv", secret: "secretenv", usedByAgent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("LIVEKIT_URL", tc.url)
			t.Setenv("LIVEKIT_API_KEY", tc.key)
			t.Setenv("LIVEKIT_API_SECRET", tc.secret)
			userAnnounced, envCredentialsUsed = false, tc.usedByAgent
			buf := withCapturedAnnounce(t)

			announceUser(user)

			if tc.wantIgnoring == "" {
				assert.NotContains(t, buf.String(), "Ignoring")
			} else {
				assert.Contains(t, buf.String(), tc.wantIgnoring+"\n")
			}
		})
	}
}

// TestUserAuthCommandsListed checks which signed-in-only commands and flags
// help and completion show: all of them, since signing in is the default,
// except the unlisted ones, which still run when typed. --user-auth itself is
// hidden: it is the default.
func TestUserAuthCommandsListed(t *testing.T) {
	root := &cli.Command{Flags: globalFlags}
	for _, cmds := range [][]*cli.Command{ProjectCommands, WorkspaceCommands, UserCommands, CloudCommands, AgentCommands, AnalyticsCommands, SIPCommands} {
		root.Commands = append(root.Commands, cmds...)
	}
	names := func(cmds []*cli.Command) []string {
		var out []string
		for _, c := range cmds {
			out = append(out, c.Name)
		}
		return out
	}
	assert.NotContains(t, names(root.VisibleCommands()), "workspace", "workspace is unlisted")
	assert.NotNil(t, root.Command("workspace"), "an unlisted command still runs when typed")
	assert.Contains(t, names(root.VisibleCommands()), "user")
	assert.Contains(t, names(root.Command("project").VisibleCommands()), "member")
	assert.Contains(t, names(root.Command("cloud").VisibleCommands()), "whoami")
	assert.True(t, userAuthFlag.Hidden)
	assert.False(t, legacyAuthFlag.Hidden)
	assert.False(t, root.Command("agent").Command("simulate").Command("list").Flags[1].(*cli.StringFlag).Hidden)

	var walk func(path string, cmds []*cli.Command)
	walk = func(path string, cmds []*cli.Command) {
		for _, c := range cmds {
			p := path + " " + c.Name
			if c.Metadata[userAuthOnlyKey] == true {
				assert.Equal(t, c.Metadata[unlistedKey] == true, c.Hidden, "%s: a signed-in-only command is hidden only when unlisted", p)
			}
			assert.NotContains(t, c.Usage+c.UsageText, "--user-auth", "%s: signing in is the default", p)
			walk(p, c.Commands)
		}
	}
	walk("lk", root.Commands)
}

// The command sent to the API is the command's name, never its arguments.
func TestCommandNameLeavesOutArguments(t *testing.T) {
	var got string
	root := &cli.Command{
		Name: "lk",
		Commands: []*cli.Command{{
			Name: "analytics",
			Commands: []*cli.Command{{
				Name: "session",
				Commands: []*cli.Command{{
					Name:      "transcript",
					ArgsUsage: "SESSION_ID",
					Action:    func(context.Context, *cli.Command) error { return nil },
				}},
			}},
		}},
		Before: func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
			got = commandName(cmd)
			return ctx, nil
		},
	}
	require.NoError(t, root.Run(context.Background(), []string{"lk", "analytics", "session", "transcript", "RM_secret123"}))
	assert.Equal(t, "analytics session transcript", got)
}

// TestIsLoopbackURL checks which URLs skip the project refresh in
// resolveProjectRef: only this machine's.
func TestIsLoopbackURL(t *testing.T) {
	for url, want := range map[string]bool{
		"ws://localhost:7880":     true,
		"http://LOCALHOST":        true,
		"ws://127.0.0.1:7880":     true,
		"ws://[::1]:7880":         true,
		"http://0.0.0.0:7880":     true,
		"wss://calls.example.org": false,
		"ws://192.168.1.20:7880":  false,
		"wss://localhost.example": false,
		"":                        false,
	} {
		assert.Equal(t, want, isLoopbackURL(url), url)
	}
}
