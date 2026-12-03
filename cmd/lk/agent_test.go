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
	"bytes"
	"context"
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v2/pkg/util"
	lkproto "github.com/livekit/protocol/livekit"
)

// buildTestCommand creates a *cli.Command with flags set for testing requireSecrets()
func buildTestCommand(
	t *testing.T,
	ignoreEmpty bool,
	secretsFile string,
	inlineSecrets []string,
) *cli.Command {
	var capturedCmd *cli.Command

	// Create a test app with the necessary flags
	app := &cli.Command{
		Name: "test",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name: "ignore-empty-secrets",
			},
			&cli.StringFlag{
				Name: "secrets-file",
			},
			&cli.StringSliceFlag{
				Name: "secrets",
			},
			&cli.StringSliceFlag{
				Name: "secret-mount",
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			// Capture the command after flags are parsed
			capturedCmd = cmd
			return nil
		},
	}

	// Build args array
	args := []string{"test"}
	if ignoreEmpty {
		args = append(args, "--ignore-empty-secrets")
	}
	if secretsFile != "" {
		args = append(args, "--secrets-file", secretsFile)
	}
	for _, secret := range inlineSecrets {
		args = append(args, "--secrets", secret)
	}

	// Run the app to parse flags
	err := app.Run(context.Background(), args)
	if err != nil {
		t.Fatalf("Failed to run test command: %v", err)
	}

	if capturedCmd == nil {
		t.Fatal("Failed to capture command")
	}

	return capturedCmd
}

// TestRequireSecrets tests the requireSecrets() function with the --ignore-empty-secrets flag
func TestRequireSecrets(t *testing.T) {
	tests := []struct {
		name               string
		ignoreEmpty        bool
		envFileContent     string   // .env file content to create
		inlineSecrets      []string // --secrets flag values
		required           bool     // required parameter
		lazy               bool     // lazy parameter
		expectedError      bool
		expectedErrorMsg   string   // partial match
		expectedSecrets    []string // expected secret names (must be present)
		notExpectedSecrets []string // secret names that must NOT be present
	}{
		// Core 2x2 Matrix
		{
			name:               "Case 1: Empty secrets with ignore-empty-secrets flag",
			ignoreEmpty:        true,
			envFileContent:     "KEY1=value1\nEMPTY_KEY=\nKEY2=value2",
			required:           false,
			lazy:               false,
			expectedError:      false,
			expectedSecrets:    []string{"KEY1", "KEY2"},
			notExpectedSecrets: []string{"EMPTY_KEY"},
		},
		{
			name:             "Case 2: Empty secrets without flag - should error",
			ignoreEmpty:      false,
			envFileContent:   "KEY1=value1\nEMPTY_KEY=\nKEY2=value2",
			required:         false,
			lazy:             false,
			expectedError:    true,
			expectedErrorMsg: "secret EMPTY_KEY is empty",
		},
		{
			name:               "Case 3: No empty secrets with ignore-empty-secrets flag",
			ignoreEmpty:        true,
			envFileContent:     "KEY1=value1\nKEY2=value2",
			required:           false,
			lazy:               false,
			expectedError:      false,
			expectedSecrets:    []string{"KEY1", "KEY2"},
			notExpectedSecrets: []string{},
		},
		{
			name:               "Case 4: No empty secrets without flag (baseline)",
			ignoreEmpty:        false,
			envFileContent:     "KEY1=value1\nKEY2=value2",
			required:           false,
			lazy:               false,
			expectedError:      false,
			expectedSecrets:    []string{"KEY1", "KEY2"},
			notExpectedSecrets: []string{},
		},
		// Extended Cases
		{
			name:             "Case 5: All empty with flag - should error no secrets",
			ignoreEmpty:      true,
			envFileContent:   "EMPTY1=\nEMPTY2=",
			required:         true,
			lazy:             false,
			expectedError:    true,
			expectedErrorMsg: "no secrets provided",
		},
		{
			name:               "Case 6: Mixed empty/non-empty with flag",
			ignoreEmpty:        true,
			envFileContent:     "EMPTY1=\nVALID=value\nEMPTY2=\nALSO_VALID=value2",
			required:           false,
			lazy:               false,
			expectedError:      false,
			expectedSecrets:    []string{"VALID", "ALSO_VALID"},
			notExpectedSecrets: []string{"EMPTY1", "EMPTY2"},
		},
		{
			name:               "Case 7: Multiple empty secrets tracked",
			ignoreEmpty:        true,
			envFileContent:     "E1=\nE2=\nE3=\nVALID=value",
			required:           false,
			lazy:               false,
			expectedError:      false,
			expectedSecrets:    []string{"VALID"},
			notExpectedSecrets: []string{"E1", "E2", "E3"},
		},
		{
			name:               "Case 8: Inline secrets not affected by flag",
			ignoreEmpty:        true,
			envFileContent:     "", // No env file
			inlineSecrets:      []string{"EMPTY_INLINE=", "VALID_INLINE=value"},
			required:           false,
			lazy:               false,
			expectedError:      false,
			expectedSecrets:    []string{"EMPTY_INLINE", "VALID_INLINE"},
			notExpectedSecrets: []string{},
		},
		{
			name:             "Case 9: Error message mentions --ignore-empty-secrets flag",
			ignoreEmpty:      false,
			envFileContent:   "EMPTY=",
			required:         false,
			lazy:             false,
			expectedError:    true,
			expectedErrorMsg: "--ignore-empty-secrets",
		},
		{
			name:               "Case 10: Empty secret skipped, valid retained",
			ignoreEmpty:        true,
			envFileContent:     "EMPTY=\nVALID=value",
			required:           false,
			lazy:               false,
			expectedError:      false,
			expectedSecrets:    []string{"VALID"},
			notExpectedSecrets: []string{"EMPTY"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Setup temporary directory
			tempDir, err := os.MkdirTemp("", "agent-secrets-test")
			require.NoError(t, err)
			defer os.RemoveAll(tempDir)

			// Change to temp directory
			oldWd, _ := os.Getwd()
			err = os.Chdir(tempDir)
			require.NoError(t, err)
			defer os.Chdir(oldWd)

			// Create .env file if specified
			var secretsFile string
			if tt.envFileContent != "" {
				secretsFile = ".env"
				err := os.WriteFile(secretsFile, []byte(tt.envFileContent), 0644)
				require.NoError(t, err)
			}

			// Build test command with proper flags
			cmd := buildTestCommand(t, tt.ignoreEmpty, secretsFile, tt.inlineSecrets)

			// Call the REAL requireSecrets function
			secrets, err := requireSecrets(
				context.Background(),
				cmd,
				tt.required,
				tt.lazy,
			)

			// Assertions
			if tt.expectedError {
				assert.Error(t, err)
				if tt.expectedErrorMsg != "" {
					assert.Contains(t, err.Error(), tt.expectedErrorMsg)
				}
			} else {
				assert.NoError(t, err)

				// Verify expected secrets count
				assert.Equal(t, len(tt.expectedSecrets), len(secrets),
					"Expected %d secrets, got %d", len(tt.expectedSecrets), len(secrets))

				// Collect secret names for assertions
				secretNames := make([]string, len(secrets))
				for i, s := range secrets {
					secretNames[i] = s.Name
				}

				// Verify expected secret names are present
				for _, expected := range tt.expectedSecrets {
					assert.Contains(t, secretNames, expected,
						"Expected secret %s to be present", expected)
				}

				// Verify that empty secrets are NOT present
				for _, notExpected := range tt.notExpectedSecrets {
					assert.NotContains(t, secretNames, notExpected,
						"Secret %s should NOT be present (should have been filtered out)", notExpected)
				}
			}
		})
	}
}

// TestRequireSecrets_InlineOverridesFile tests that inline secrets override file secrets
func TestRequireSecrets_InlineOverridesFile(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "agent-secrets-test")
	require.NoError(t, err)
	defer os.RemoveAll(tempDir)

	oldWd, _ := os.Getwd()
	err = os.Chdir(tempDir)
	require.NoError(t, err)
	defer os.Chdir(oldWd)

	// Create .env with KEY=file_value
	err = os.WriteFile(".env", []byte("KEY=file_value"), 0644)
	require.NoError(t, err)

	// Create command with inline secret KEY=inline_value
	cmd := buildTestCommand(t, true, ".env", []string{"KEY=inline_value"})

	secrets, err := requireSecrets(context.Background(), cmd, false, false)
	require.NoError(t, err)
	require.Len(t, secrets, 1)
	assert.Equal(t, "KEY", secrets[0].Name)
	assert.Equal(t, "inline_value", string(secrets[0].Value))
}

// TestRequireSecrets_LazyDeployMode covers the secret-loading contract used by
// `lk agent deploy` (required=false, lazy=true). Issue #860 depended on this path
// being reached before the --image branch.
func TestRequireSecrets_LazyDeployMode(t *testing.T) {
	tests := []struct {
		name            string
		envFileContent  string
		secretsFile     string
		inlineSecrets   []string
		expectedSecrets []string
	}{
		{
			name:            "does not auto-read .env when lazy and no secrets flags",
			envFileContent:  "FROM_ENV=should-not-appear",
			expectedSecrets: nil,
		},
		{
			name:            "reads secrets when --secrets-file is explicitly set",
			envFileContent:  "OTHER=ignored",
			secretsFile:     ".env.production",
			expectedSecrets: []string{"API_KEY"},
		},
		{
			name:            "uses inline --secrets without reading .env",
			envFileContent:  "FROM_ENV=ignored",
			inlineSecrets:   []string{"FROM_FLAG=value"},
			expectedSecrets: []string{"FROM_FLAG"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tempDir, err := os.MkdirTemp("", "agent-secrets-lazy-test")
			require.NoError(t, err)
			defer os.RemoveAll(tempDir)

			oldWd, _ := os.Getwd()
			require.NoError(t, os.Chdir(tempDir))
			defer os.Chdir(oldWd)

			if tt.envFileContent != "" {
				require.NoError(t, os.WriteFile(".env", []byte(tt.envFileContent), 0644))
			}
			if tt.secretsFile != "" {
				require.NoError(t, os.WriteFile(tt.secretsFile, []byte("API_KEY=secret"), 0644))
			}

			cmd := buildTestCommand(t, false, tt.secretsFile, tt.inlineSecrets)

			secrets, err := requireSecrets(context.Background(), cmd, false, true)
			require.NoError(t, err)

			secretNames := make([]string, len(secrets))
			for i, s := range secrets {
				secretNames[i] = s.Name
			}
			assert.ElementsMatch(t, tt.expectedSecrets, secretNames)
		})
	}
}

// TestQuietFlagAlias verifies the global --quiet flag and its --silent / -q aliases all
// resolve to the same value, so the former per-command --silent keeps working.
func TestQuietFlagAlias(t *testing.T) {
	parse := func(t *testing.T, args ...string) *cli.Command {
		t.Helper()
		var captured *cli.Command
		app := &cli.Command{
			Name:  "lk",
			Flags: []cli.Flag{quietFlag},
			Action: func(_ context.Context, cmd *cli.Command) error {
				captured = cmd
				return nil
			},
		}
		require.NoError(t, app.Run(context.Background(), append([]string{"lk"}, args...)))
		return captured
	}

	tests := []struct {
		name string
		args []string
		want bool
	}{
		{"unset", nil, false},
		{"--quiet", []string{"--quiet"}, true},
		{"-q", []string{"-q"}, true},
		{"--silent alias", []string{"--silent"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := parse(t, tt.args...)
			assert.Equal(t, tt.want, cmd.Bool("quiet"), "--quiet value")
			// The flag is queryable by any of its names, including the legacy "silent".
			assert.Equal(t, tt.want, cmd.Bool("silent"), "queryable via silent alias")
		})
	}
}

// TestRequireSecrets_QuietSuppressesStatus verifies that informational status (the
// "Skipped N empty secret(s)" breadcrumb) is suppressed when the Printer is quiet, and
// that the --silent alias drives the same suppression as --quiet — end to end through the
// real global flag and the Printer, with no code in requireSecrets checking the flag.
func TestRequireSecrets_QuietSuppressesStatus(t *testing.T) {
	tests := []struct {
		name           string
		args           []string
		wantSuppressed bool
	}{
		{"no flag prints status", nil, false},
		{"--quiet suppresses", []string{"--quiet"}, true},
		{"--silent alias suppresses", []string{"--silent"}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			oldWd, _ := os.Getwd()
			require.NoError(t, os.Chdir(dir))
			defer os.Chdir(oldWd)
			require.NoError(t, os.WriteFile(".env", []byte("EMPTY=\nVALID=value"), 0644))

			var buf bytes.Buffer
			var secrets []*lkproto.AgentSecret
			var runErr error
			app := &cli.Command{
				Name: "lk",
				Flags: []cli.Flag{
					quietFlag,
					ignoreEmptySecretsFlag,
					secretsFileFlag,
					secretsFlag,
					secretsMountFlag,
				},
				Action: func(_ context.Context, cmd *cli.Command) error {
					// Build the Printer exactly as main.go does: quiet driven by the flag.
					prev := out
					out = util.NewPrinter(io.Discard, &buf, cmd.Bool("quiet"))
					defer func() { out = prev }()
					secrets, runErr = requireSecrets(context.Background(), cmd, false, false)
					return nil
				},
			}

			args := append([]string{"lk", "--ignore-empty-secrets", "--secrets-file", ".env"}, tt.args...)
			require.NoError(t, app.Run(context.Background(), args))
			require.NoError(t, runErr)

			// Behavior (which secrets survive) is identical regardless of quiet.
			require.Len(t, secrets, 1)
			assert.Equal(t, "VALID", secrets[0].Name)

			// Only the status breadcrumb is gated by quiet.
			if tt.wantSuppressed {
				assert.Empty(t, buf.String(), "quiet should suppress the skip-message breadcrumb")
			} else {
				assert.Contains(t, buf.String(), "Skipped", "non-quiet should print the skip-message breadcrumb")
			}
		})
	}
}

func TestAttributesMatch(t *testing.T) {
	tests := []struct {
		name   string
		attrs  map[string]string
		filter map[string]string
		want   bool
	}{
		{
			name:   "empty filter matches anything",
			attrs:  map[string]string{"env": "prod"},
			filter: nil,
			want:   true,
		},
		{
			name:   "empty filter matches empty attrs",
			attrs:  nil,
			filter: map[string]string{},
			want:   true,
		},
		{
			name:   "single matching pair",
			attrs:  map[string]string{"env": "prod"},
			filter: map[string]string{"env": "prod"},
			want:   true,
		},
		{
			name:   "extra attributes on version are allowed",
			attrs:  map[string]string{"env": "prod", "region": "us-east", "team": "core"},
			filter: map[string]string{"env": "prod"},
			want:   true,
		},
		{
			name:   "all filter pairs must match",
			attrs:  map[string]string{"env": "prod", "region": "us-east"},
			filter: map[string]string{"env": "prod", "region": "us-east"},
			want:   true,
		},
		{
			name:   "missing key fails",
			attrs:  map[string]string{"env": "prod"},
			filter: map[string]string{"region": "us-east"},
			want:   false,
		},
		{
			name:   "mismatched value fails",
			attrs:  map[string]string{"env": "staging"},
			filter: map[string]string{"env": "prod"},
			want:   false,
		},
		{
			name:   "partial match fails when one pair differs",
			attrs:  map[string]string{"env": "prod", "region": "eu-west"},
			filter: map[string]string{"env": "prod", "region": "us-east"},
			want:   false,
		},
		{
			name:   "filter against nil attrs fails",
			attrs:  nil,
			filter: map[string]string{"env": "prod"},
			want:   false,
		},
		{
			name:   "empty string value must match exactly",
			attrs:  map[string]string{"env": "prod"},
			filter: map[string]string{"env": ""},
			want:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, attributesMatch(tt.attrs, tt.filter))
		})
	}
}

func TestResolveAttributes(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    map[string]string
		wantErr bool
	}{
		{
			name: "neither flag set returns nil",
			args: nil,
			want: nil,
		},
		{
			name: "json only",
			args: []string{"--attributes", `{"env":"prod","region":"us-east"}`},
			want: map[string]string{"env": "prod", "region": "us-east"},
		},
		{
			name: "pairs only",
			args: []string{"--attribute", "env=prod", "--attribute", "region=us-east"},
			want: map[string]string{"env": "prod", "region": "us-east"},
		},
		{
			name: "merged, disjoint keys",
			args: []string{"--attributes", `{"env":"prod"}`, "--attribute", "region=us-east"},
			want: map[string]string{"env": "prod", "region": "us-east"},
		},
		{
			name: "pairs take precedence on conflict",
			args: []string{"--attributes", `{"env":"prod","region":"us-east"}`, "--attribute", "env=staging"},
			want: map[string]string{"env": "staging", "region": "us-east"},
		},
		{
			name:    "invalid json surfaces error",
			args:    []string{"--attributes", `not json`},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got map[string]string
			var gotErr error
			// Fresh flag instances per subtest: the package-level flag vars
			// retain parsed state across app.Run calls, which would leak
			// between subtests. Names must match what resolveAttributes reads.
			app := &cli.Command{
				Name: "lk",
				Flags: []cli.Flag{
					&cli.StringFlag{Name: attributesFlag.Name},
					&cli.StringSliceFlag{Name: attributeFlag.Name},
				},
				Action: func(_ context.Context, cmd *cli.Command) error {
					got, gotErr = resolveAttributes(cmd)
					return nil
				},
			}

			require.NoError(t, app.Run(context.Background(), append([]string{"lk"}, tt.args...)))

			if tt.wantErr {
				require.Error(t, gotErr)
				return
			}
			require.NoError(t, gotErr)
			assert.Equal(t, tt.want, got)
		})
	}
}

// An older server sends neither residency_warning_regions nor project_data_region.
// The advisory must then be inert rather than erroring or prompting, so a new CLI
// keeps working against a server that predates it.
func TestConfirmRegionResidencyWithoutServerSettings(t *testing.T) {
	settingsMap := map[string]string{"available_regions": "us-east,eu-central"}
	warnRegions := splitSetting(settingsMap["residency_warning_regions"])
	require.Empty(t, warnRegions)

	err := confirmRegionResidency(&cli.Command{}, "eu-central",
		settingsMap["project_data_region"], warnRegions)
	require.NoError(t, err)
}

// An EU project gets the param with an empty value; it must behave like absent.
func TestConfirmRegionResidencyWithEmptyWarningRegions(t *testing.T) {
	warnRegions := splitSetting("")
	require.Empty(t, warnRegions)
	require.NoError(t, confirmRegionResidency(&cli.Command{}, "eu-central", "eu", warnRegions))
}

// A flagged region without a TTY (or with --yes) warns and proceeds rather than
// blocking, so existing automation deploying into the EU keeps working.
func TestConfirmRegionResidencyProceedsWhenPromptsSkipped(t *testing.T) {
	warnRegions := splitSetting("eu-central")
	require.Equal(t, []string{"eu-central"}, warnRegions)
	require.NoError(t, confirmRegionResidency(&cli.Command{}, "eu-central", "us", warnRegions))
}

// TestAgentDeployRegistersIDFlag is a regression test for #830: `lk agent deploy`
// resolves the agent via getAgentID, which reads cmd.String("id"). The deploy
// subcommand must therefore register the --id flag; it previously omitted it, so
// `lk agent deploy --id ...` failed at flag-parse time with "flag provided but not defined".
func TestAgentDeployRegistersIDFlag(t *testing.T) {
	agentCmd := findCommandByName(AgentCommands, "agent")
	require.NotNil(t, agentCmd, "top-level 'agent' command must exist")

	deployCmd := findCommandByName(agentCmd.Commands, "deploy")
	require.NotNil(t, deployCmd, "'agent deploy' command must exist")

	var names []string
	for _, f := range deployCmd.Flags {
		names = append(names, f.Names()...)
	}
	require.Contains(t, names, "id", "'agent deploy' must register the --id flag")
}

// fakeAgentLogs answers the calls `lk agent logs` makes.
type fakeAgentLogs struct {
	agentAPI
	agents   []*lkproto.AgentInfo
	streamed []string // the server region of each StreamLogs call
}

func (f *fakeAgentLogs) ListAgents(context.Context, *lkproto.ListAgentsRequest) (*lkproto.ListAgentsResponse, error) {
	return &lkproto.ListAgentsResponse{Agents: f.agents}, nil
}

func (f *fakeAgentLogs) StreamLogs(_ context.Context, _, _, _ string, _ io.Writer, serverRegion string) error {
	f.streamed = append(f.streamed, serverRegion)
	return nil
}

// `lk agent logs` streams from the region of the agent's first deployment. An
// agent with no deployment, which has no region to stream from, is an error,
// as no agent is.
func TestGetLogsNeedsADeployment(t *testing.T) {
	for _, tc := range []struct {
		name    string
		agents  []*lkproto.AgentInfo
		wantErr string
		want    []string
	}{
		{name: "no agent", wantErr: "no agent deployments found"},
		{name: "no deployment", agents: []*lkproto.AgentInfo{{AgentId: "CA_1"}}, wantErr: "no agent deployments found"},
		{name: "deployed", agents: []*lkproto.AgentInfo{{AgentId: "CA_1", AgentDeployments: []*lkproto.AgentDeployment{{ServerRegion: "osbxash1a"}}}},
			want: []string{"osbxash1a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeAgentLogs{agents: tc.agents}
			prev := agentsClient
			t.Cleanup(func() { agentsClient = prev })
			agentsClient = fake

			app := &cli.Command{
				Name: "logs",
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "id"},
					&cli.StringFlag{Name: "log-type"},
					&cli.StringFlag{Name: "deployment"},
				},
				Action: getLogs,
			}
			err := app.Run(context.Background(), []string{"logs", "--id", "CA_1"})
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.want, fake.streamed)
		})
	}
}

// `lk agent logs --version` reads one version's build log, which only the
// Public API serves. Every other use is refused, and none of them streams
// the log of the version that a deployment runs in its place.
func TestGetLogsVersionRefusals(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		wantErr string
	}{
		{name: "API key", args: []string{"--log-type", "build", "--version", "v1"},
			wantErr: "--version is only supported with --user-auth"},
		{name: "runtime log", args: []string{"--user-auth", "--version", "v1"},
			wantErr: "--version reads a build log: pass --log-type build"},
		{name: "with a deployment", args: []string{"--user-auth", "--log-type", "build", "--version", "v1", "--deployment", "staging"},
			wantErr: "--version can't be used with --deployment"},
		{name: "a client that reads no version", args: []string{"--user-auth", "--log-type", "build", "--version", "v1"},
			wantErr: "--version is only supported with --user-auth"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeAgentLogs{agents: []*lkproto.AgentInfo{{AgentId: "CA_1", AgentDeployments: []*lkproto.AgentDeployment{{ServerRegion: "osbxash1a"}}}}}
			prev := agentsClient
			t.Cleanup(func() { agentsClient = prev })
			agentsClient = fake

			app := &cli.Command{
				Name: "logs",
				Flags: []cli.Flag{
					&cli.BoolFlag{Name: "user-auth"},
					&cli.StringFlag{Name: "id"},
					&cli.StringFlag{Name: "log-type", Value: "deploy"},
					&cli.StringFlag{Name: "deployment"},
					&cli.StringFlag{Name: "version"},
				},
				Action: getLogs,
			}
			err := app.Run(context.Background(), append([]string{"logs", "--id", "CA_1"}, tc.args...))
			require.EqualError(t, err, tc.wantErr)
			require.Empty(t, fake.streamed)
		})
	}
}
