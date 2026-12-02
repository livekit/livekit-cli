// Copyright 2024 LiveKit, Inc.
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
	"io"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v2/pkg/config"
	"github.com/livekit/livekit-cli/v2/pkg/util"
)

// findCommandByName returns the command with the given name from commands, or nil.
func findCommandByName(commands []*cli.Command, name string) *cli.Command {
	for _, cmd := range commands {
		if cmd != nil && cmd.Name == name {
			return cmd
		}
	}
	return nil
}

// findFlagByName returns the flag matching name (by any of its names) from flags, or nil.
func findFlagByName(flags []cli.Flag, name string) cli.Flag {
	for _, flag := range flags {
		if flag == nil {
			continue
		}
		if slices.Contains(flag.Names(), name) {
			return flag
		}
	}
	return nil
}

// setHome points os.UserHomeDir at dir: $HOME, or %USERPROFILE% on Windows.
func setHome(t *testing.T, dir string) {
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}

// withCapturedAnnounce swaps the package-level Printer for a buffer-backed one for the
// duration of the test, returning the buffer that captures status output. The Printer's
// nil-safety means we don't have to worry about state from other tests.
func withCapturedAnnounce(t *testing.T) *bytes.Buffer {
	t.Helper()
	prev := out
	var buf bytes.Buffer
	out = util.NewPrinter(io.Discard, &buf, false)
	t.Cleanup(func() { out = prev })
	return &buf
}

// resolveWith parses the given args against a fresh copy of the credential-related global
// flags and returns the resolveProject outcome. Fresh flags per call avoid state leaking
// between subtests, and isolating to these flags keeps the test independent of the
// on-disk CLI config (the branches exercised here return before any config is read).
func resolveWith(t *testing.T, args ...string) (*resolvedProject, error) {
	t.Helper()
	var rp *resolvedProject
	var rerr error
	app := &cli.Command{
		Name: "lk",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "url", Sources: cli.EnvVars("LIVEKIT_URL"), Value: "http://localhost:7880"},
			&cli.StringFlag{Name: "api-key", Sources: cli.EnvVars("LIVEKIT_API_KEY")},
			&cli.StringFlag{Name: "api-secret", Sources: cli.EnvVars("LIVEKIT_API_SECRET")},
			&cli.BoolFlag{Name: "dev"},
			&cli.StringFlag{Name: "project"},
			&cli.StringFlag{Name: "subdomain"},
		},
		Action: func(_ context.Context, cmd *cli.Command) error {
			rp, rerr = resolveProject(cmd, loadParams{requireURL: true})
			return nil
		},
	}
	require.NoError(t, app.Run(context.Background(), append([]string{"lk"}, args...)))
	return rp, rerr
}

func TestResolveProjectSource(t *testing.T) {
	// Isolate from any ambient LIVEKIT_* credentials in the dev's environment.
	t.Setenv("LIVEKIT_URL", "")
	t.Setenv("LIVEKIT_API_KEY", "")
	t.Setenv("LIVEKIT_API_SECRET", "")

	t.Run("dev credentials", func(t *testing.T) {
		buf := withCapturedAnnounce(t)
		rp, err := resolveWith(t, "--dev")
		require.NoError(t, err)
		require.NotNil(t, rp)
		assert.Equal(t, sourceDev, rp.source)
		assert.Equal(t, "devkey", rp.project.APIKey)

		rp.announce()
		assert.Equal(t, "Using dev credentials\n", buf.String())
	})

	t.Run("inline flags are name-less and silent", func(t *testing.T) {
		buf := withCapturedAnnounce(t)
		rp, err := resolveWith(t, "--url", "ws://x", "--api-key", "k", "--api-secret", "s")
		require.NoError(t, err)
		require.NotNil(t, rp)
		assert.Equal(t, sourceInlineFlags, rp.source)
		assert.Empty(t, rp.envVars)

		rp.announce()
		assert.Empty(t, buf.String(), "name-less sources surface nothing to the user")
	})

	t.Run("env credentials are reported", func(t *testing.T) {
		t.Setenv("LIVEKIT_URL", "ws://env-url")
		t.Setenv("LIVEKIT_API_KEY", "envkey")
		t.Setenv("LIVEKIT_API_SECRET", "envsecret")
		buf := withCapturedAnnounce(t)
		rp, err := resolveWith(t)
		require.NoError(t, err)
		require.NotNil(t, rp)
		assert.Equal(t, sourceEnv, rp.source)
		assert.ElementsMatch(t, []string{"url", "api-key", "api-secret"}, rp.envVars)

		rp.announce()
		assert.Equal(t, "Using url, api-key, api-secret from environment\n", buf.String())
	})

	t.Run("project and dev conflict", func(t *testing.T) {
		_, err := resolveWith(t, "--project", "foo", "--dev")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "both project and dev flags are set")
	})

	t.Run("dev and inline credentials conflict", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			key, secret string // LIVEKIT_API_KEY, LIVEKIT_API_SECRET
			args        []string
			want        string
		}{
			{name: "env key", key: "envkey",
				want: "--dev can't be combined with API key credentials; unset LIVEKIT_API_KEY or drop --dev"},
			{name: "env key and secret", key: "envkey", secret: "envsecret",
				want: "--dev can't be combined with API key credentials; unset LIVEKIT_API_KEY and LIVEKIT_API_SECRET or drop --dev"},
			{name: "flag key", args: []string{"--api-key", "k"},
				want: "--dev can't be combined with API key credentials; remove --api-key or drop --dev"},
			{name: "flag key over env key", key: "envkey", args: []string{"--api-key", "k"},
				want: "--dev can't be combined with API key credentials; remove --api-key or drop --dev"},
			{name: "flag key and env secret", secret: "envsecret", args: []string{"--api-key", "k"},
				want: "--dev can't be combined with API key credentials; unset LIVEKIT_API_SECRET and remove --api-key or drop --dev"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Setenv("LIVEKIT_API_KEY", tc.key)
				t.Setenv("LIVEKIT_API_SECRET", tc.secret)
				_, err := resolveWith(t, append([]string{"--dev"}, tc.args...)...)
				assert.EqualError(t, err, tc.want)
			})
		}
	})

	t.Run("--quiet suppresses the breadcrumb", func(t *testing.T) {
		prev := out
		var buf bytes.Buffer
		out = util.NewPrinter(io.Discard, &buf, true /* quiet */)
		t.Cleanup(func() { out = prev })

		rp, err := resolveWith(t, "--dev")
		require.NoError(t, err)
		rp.announce()
		assert.Empty(t, buf.String(), "--quiet suppresses status output")
	})
}

// TestRequireProjectNamedProjectIsAnError checks that a --project or
// --subdomain naming no configured project fails instead of falling back to
// the only configured one, even when prompts are skipped.
func TestRequireProjectNamedProjectIsAnError(t *testing.T) {
	t.Setenv("LIVEKIT_URL", "")
	t.Setenv("LIVEKIT_API_KEY", "")
	t.Setenv("LIVEKIT_API_SECRET", "")
	setHome(t, t.TempDir())
	conf := &config.CLIConfig{Projects: []config.ProjectConfig{
		{Name: "one", URL: "https://one.livekit.cloud", APIKey: "APIone", APISecret: "secretone"},
	}}
	require.NoError(t, conf.PersistQuietly())
	prevProject, prevConfig := project, cliConfig
	t.Cleanup(func() { project, cliConfig = prevProject, prevConfig })

	for _, args := range [][]string{{"--project", "onee"}, {"--subdomain", "onee"}} {
		t.Run(args[0], func(t *testing.T) {
			project = nil
			var err error
			app := &cli.Command{
				Name: "lk",
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "url", Value: "http://localhost:7880"},
					&cli.StringFlag{Name: "api-key"},
					&cli.StringFlag{Name: "api-secret"},
					&cli.BoolFlag{Name: "dev"},
					&cli.StringFlag{Name: "project"},
					&cli.StringFlag{Name: "subdomain"},
					&cli.BoolFlag{Name: "user-auth"},
					&cli.BoolFlag{Name: "legacy-auth"},
					&cli.BoolFlag{Name: "yes"},
				},
				Action: func(ctx context.Context, cmd *cli.Command) error {
					_, err = requireProjectWithOpts(ctx, cmd)
					return nil
				},
			}
			require.NoError(t, app.Run(context.Background(), append([]string{"lk", "--yes", "--legacy-auth"}, args...)))
			assert.ErrorContains(t, err, "project not found")
			assert.Nil(t, project, "no project is chosen for a name that doesn't resolve")
		})
	}
}

// TestRequireProjectDevWithCredentialsIsAnError checks that --dev with an API
// key or secret, from its flag or its env var, fails instead of falling back
// to the only configured project, even when prompts are skipped.
func TestRequireProjectDevWithCredentialsIsAnError(t *testing.T) {
	t.Setenv("LIVEKIT_URL", "")
	t.Setenv("LIVEKIT_API_KEY", "")
	t.Setenv("LIVEKIT_API_SECRET", "")
	setHome(t, t.TempDir())
	conf := &config.CLIConfig{Projects: []config.ProjectConfig{
		{Name: "one", URL: "https://one.livekit.cloud", APIKey: "APIone", APISecret: "secretone"},
	}}
	require.NoError(t, conf.PersistQuietly())
	prevProject, prevConfig := project, cliConfig
	t.Cleanup(func() { project, cliConfig = prevProject, prevConfig })

	for _, tc := range []struct {
		name string
		env  string // LIVEKIT_API_KEY
		args []string
	}{
		{name: "env key", env: "APIenv"},
		{name: "flag key", args: []string{"--api-key", "APIflag"}},
		{name: "flag secret", args: []string{"--api-secret", "secretflag"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("LIVEKIT_API_KEY", tc.env)
			project = nil
			var err error
			app := &cli.Command{
				Name: "lk",
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "url", Sources: cli.EnvVars("LIVEKIT_URL"), Value: "http://localhost:7880"},
					&cli.StringFlag{Name: "api-key", Sources: cli.EnvVars("LIVEKIT_API_KEY")},
					&cli.StringFlag{Name: "api-secret", Sources: cli.EnvVars("LIVEKIT_API_SECRET")},
					&cli.BoolFlag{Name: "dev"},
					&cli.StringFlag{Name: "project"},
					&cli.StringFlag{Name: "subdomain"},
					&cli.BoolFlag{Name: "user-auth"},
					&cli.BoolFlag{Name: "yes"},
				},
				Action: func(ctx context.Context, cmd *cli.Command) error {
					_, err = requireProjectWithOpts(ctx, cmd)
					return nil
				},
			}
			require.NoError(t, app.Run(context.Background(), append([]string{"lk", "--yes", "--dev"}, tc.args...)))
			assert.ErrorContains(t, err, "--dev can't be combined with API key credentials")
			assert.Nil(t, project, "no project is chosen when --dev conflicts with API key credentials")
		})
	}
}

func TestOptionalFlag(t *testing.T) {
	requiredFlag := &cli.StringFlag{
		Name:     "test",
		Required: true,
	}
	optionalFlag := optional(requiredFlag)

	if requiredFlag == optionalFlag {
		t.Error("optional should return a new flag")
	}
	if !requiredFlag.Required {
		t.Error("optional should not mutate the original flag")
	}
	if optionalFlag.Required {
		t.Error("optional should return a new flag with Required set to false")
	}
}

func TestHiddenFlag(t *testing.T) {
	visibleFlag := &cli.StringFlag{
		Name:   "test",
		Hidden: false,
	}
	hiddenFlag := hidden(visibleFlag)

	if visibleFlag == hiddenFlag {
		t.Error("hidden should return a new flag")
	}
	if visibleFlag.Hidden {
		t.Error("hidden should not mutate the original flag")
	}
	if !hiddenFlag.Hidden {
		t.Error("hidden should return a new flag with Hidden set to true")
	}
}

// TestInt32Flag checks a value that doesn't fit an int32 is refused rather
// than wrapped to another value, such as 4294967346 to 50.
func TestInt32Flag(t *testing.T) {
	read := func(arg string) (int32, error) {
		var v int32
		var readErr error
		cmd := &cli.Command{
			Name:  "read",
			Flags: []cli.Flag{&cli.IntFlag{Name: "limit"}},
			Action: func(_ context.Context, cmd *cli.Command) error {
				v, readErr = int32Flag(cmd, "limit")
				return nil
			},
		}
		require.NoError(t, cmd.Run(context.Background(), []string{"read", "--limit", arg}))
		return v, readErr
	}

	for arg, want := range map[string]int32{"50": 50, "0": 0, "-3": -3, "2147483647": 2147483647, "-2147483648": -2147483648} {
		v, err := read(arg)
		require.NoError(t, err, arg)
		assert.Equal(t, want, v, arg)
	}
	for _, arg := range []string{"4294967346", "2147483648"} {
		_, err := read(arg)
		assert.EqualError(t, err, "limit must be at most 2147483647", arg)
	}
	_, err := read("-2147483649")
	assert.EqualError(t, err, "limit must be at least -2147483648")
}

// parsePairs runs parseKeyValuePairs on a --secrets flag given args, one
// value each, as the lk agent commands take them.
func parsePairs(t *testing.T, args ...string) (map[string]string, error) {
	t.Helper()
	var got map[string]string
	var parseErr error
	cmd := &cli.Command{
		Name:                      "parse",
		Flags:                     []cli.Flag{&cli.StringSliceFlag{Name: "secrets"}},
		DisableSliceFlagSeparator: true,
		Action: func(_ context.Context, cmd *cli.Command) error {
			got, parseErr = parseKeyValuePairs(cmd, "secrets")
			return nil
		},
	}
	argv := []string{"parse"}
	for _, a := range args {
		argv = append(argv, "--secrets", a)
	}
	require.NoError(t, cmd.Run(context.Background(), argv))
	return got, parseErr
}

// A pair that dotenv can't parse names its position and key, never its
// value, which may be a secret.
func TestParseKeyValuePairsErrorHidesValue(t *testing.T) {
	for arg, key := range map[string]string{`DB_PASSWORD="hunter2`: "DB_PASSWORD", `DB-PASSWORD=hunter2`: "DB-PASSWORD"} {
		_, err := parsePairs(t, "OK=1", arg)
		require.EqualError(t, err, "--secrets 2 ("+key+") isn't a KEY=VALUE pair that lk can read; check its quotes and its key", arg)
	}
	_, err := parsePairs(t, `"hunter2`)
	require.EqualError(t, err, "--secrets 1 isn't a KEY=VALUE pair that lk can read; check its quotes and its key",
		"without an =, the whole pair could be the value")
}

// A value keeps its dollar signs. godotenv expands $NAME from the pair
// itself, where nothing is defined, so expansion could only erase part of
// a value. The rest of dotenv's syntax still applies.
func TestParseKeyValuePairsKeepsDollarSigns(t *testing.T) {
	got, err := parsePairs(t,
		`DB_PASSWORD=rotated$SUFFIX`,
		`BRACED=a${B}c`,
		`QUOTED="x$Y"`,
		`SINGLE='x$Y'`,
		`ESCAPED=\$Z`,
		`TRAILING=cost$`,
		`COMMENT=v #note`,
	)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"DB_PASSWORD": "rotated$SUFFIX",
		"BRACED":      "a${B}c",
		"QUOTED":      "x$Y",
		"SINGLE":      "x$Y",
		"ESCAPED":     "$Z",
		"TRAILING":    "cost$",
		"COMMENT":     "v",
	}, got)
}

// A value's bytes reach the API as given, UTF-8 or not, with a $ or without,
// quoted or not. Shells can pass any bytes, and a secret may be binary.
func TestParseKeyValuePairsKeepsBytes(t *testing.T) {
	got, err := parsePairs(t,
		"SINGLE='pa$s\xe9'",
		"DOUBLE=\"pa$s\xe9\"",
		"UNQUOTED=pa$s\xe9",
		"NO_DOLLAR=\xe9\xff\xfe",
		"VALID=café � \U000F0000 \U000F0101 $X",
	)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"SINGLE":    "pa$s\xe9",
		"DOUBLE":    "pa$s\xe9",
		"UNQUOTED":  "pa$s\xe9",
		"NO_DOLLAR": "\xe9\xff\xfe",
		"VALID":     "café � \U000F0000 \U000F0101 $X",
	}, got)
}
