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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"
	"google.golang.org/protobuf/proto"

	"github.com/livekit/livekit-cli/v2/pkg/agentfs"
	"github.com/livekit/livekit-cli/v2/pkg/config"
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

func findStringFlag(flags []cli.Flag, name string) *cli.StringFlag {
	for _, f := range flags {
		if sf, ok := f.(*cli.StringFlag); ok && sf.Name == name {
			return sf
		}
	}
	return nil
}

func TestAgentLanguageFlagRegistration(t *testing.T) {
	agentCmd := findCommandByName(AgentCommands, "agent")
	require.NotNil(t, agentCmd, "top-level 'agent' command must exist")

	debuggerCmd := findCommandByName(agentCmd.Commands, "debugger")
	require.NotNil(t, debuggerCmd, "'agent debugger' command must exist")
	debuggerStartCmd := findCommandByName(debuggerCmd.Commands, "start")
	require.NotNil(t, debuggerStartCmd, "'agent debugger start' command must exist")

	daemonCmd := findCommandByName(agentCmd.Commands, "daemon")
	require.NotNil(t, daemonCmd, "hidden 'agent daemon' command must exist")
	daemonStartCmd := findCommandByName(daemonCmd.Commands, "start")
	require.NotNil(t, daemonStartCmd, "'agent daemon start' command must exist")

	subcommands := []struct {
		name string
		cmd  *cli.Command
	}{
		{"create", findCommandByName(agentCmd.Commands, "create")},
		{"deploy", findCommandByName(agentCmd.Commands, "deploy")},
		{"dockerfile", findCommandByName(agentCmd.Commands, "dockerfile")},
		{"start", findCommandByName(agentCmd.Commands, "start")},
		{"dev", findCommandByName(agentCmd.Commands, "dev")},
		{"console", findCommandByName(agentCmd.Commands, "console")},
		{"debugger start", debuggerStartCmd},
		{"daemon start", daemonStartCmd},
		{"simulate", findCommandByName(agentCmd.Commands, "simulate")},
	}

	for _, sc := range subcommands {
		t.Run(sc.name, func(t *testing.T) {
			require.NotNil(t, sc.cmd, "%q command must exist", sc.name)
			fl := findStringFlag(sc.cmd.Flags, "language")
			require.NotNil(t, fl, "%q must register --language StringFlag", sc.name)
			assert.Contains(t, fl.Aliases, "lang", "%q --language flag must have --lang alias", sc.name)
		})
	}

	// Verify start and dev do not share mutable flag instances.
	startCmd := findCommandByName(agentCmd.Commands, "start")
	devCmd := findCommandByName(agentCmd.Commands, "dev")
	assert.NotSame(t, findStringFlag(startCmd.Flags, "language"), findStringFlag(devCmd.Flags, "language"))
	assert.NotSame(t, findStringFlag(startCmd.Flags, "log-level"), findStringFlag(devCmd.Flags, "log-level"))

	// Verify init's --lang flag was left untouched and does not register --language.
	initCmd := findCommandByName(agentCmd.Commands, "init")
	require.NotNil(t, initCmd)
	assert.Nil(t, findStringFlag(initCmd.Flags, "language"))
	assert.NotNil(t, findStringFlag(initCmd.Flags, "lang"))
}

func TestAgentLanguageFlagParsingAndValidation(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		wantLang  agentfs.Language
		wantVerb  string
		wantErr   string
		wantHooks bool
	}{
		{
			name:      "unset defaults to auto",
			args:      nil,
			wantLang:  agentfs.LanguageAuto,
			wantVerb:  "Detected",
			wantHooks: true,
		},
		{
			name:      "--language python",
			args:      []string{"--language", "python"},
			wantLang:  agentfs.LanguagePython,
			wantVerb:  "Using",
			wantHooks: true,
		},
		{
			name:      "--lang NODE normalizes case",
			args:      []string{"--lang", "NODE"},
			wantLang:  agentfs.LanguageNode,
			wantVerb:  "Using",
			wantHooks: true,
		},
		{
			name:      "--language trims whitespace",
			args:      []string{"--language", "  Python  "},
			wantLang:  agentfs.LanguagePython,
			wantVerb:  "Using",
			wantHooks: true,
		},
		{
			name:      "--language rust rejected before Before/Action",
			args:      []string{"--language", "rust"},
			wantErr:   `unsupported language "rust" (expected one of: python, node)`,
			wantHooks: false,
		},
		{
			name:      "--language empty string rejected before Before/Action",
			args:      []string{"--language", ""},
			wantErr:   `unsupported language "" (expected one of: python, node)`,
			wantHooks: false,
		},
		{
			name:      "--lang whitespace rejected before Before/Action",
			args:      []string{"--lang", "   "},
			wantErr:   `unsupported language "   " (expected one of: python, node)`,
			wantHooks: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var beforeCalled, actionCalled bool
			var gotLang agentfs.Language
			var gotVerb string

			app := &cli.Command{
				Name:      "test",
				Writer:    io.Discard,
				ErrWriter: io.Discard,
				Flags:     []cli.Flag{agentLanguageFlag()},
				Before: func(ctx context.Context, _ *cli.Command) (context.Context, error) {
					beforeCalled = true
					return ctx, nil
				},
				Action: func(_ context.Context, cmd *cli.Command) error {
					actionCalled = true
					var err error
					gotLang, err = parseLanguageFlag(cmd)
					gotVerb = agentLanguageVerb(cmd)
					return err
				},
			}

			err := app.Run(context.Background(), append([]string{"test"}, tc.args...))
			assert.Equal(t, tc.wantHooks, beforeCalled, "Before called mismatch")
			assert.Equal(t, tc.wantHooks, actionCalled, "Action called mismatch")
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantLang, gotLang)
			assert.Equal(t, tc.wantVerb, gotVerb)
		})
	}

	t.Run("persistent language flag inherited by simulate subcommands", func(t *testing.T) {
		for _, argv := range [][]string{
			{"simulate", "--language", "python", "text"},
			{"simulate", "text", "--lang", "python"},
		} {
			var gotLang agentfs.Language
			sim := &cli.Command{
				Name:  "simulate",
				Flags: []cli.Flag{agentLanguageFlag()},
				Commands: []*cli.Command{
					{
						Name: "text",
						Action: func(_ context.Context, cmd *cli.Command) error {
							var err error
							gotLang, err = parseLanguageFlag(cmd)
							return err
						},
					},
				},
			}
			require.NoError(t, sim.Run(context.Background(), argv))
			assert.Equal(t, agentfs.LanguagePython, gotLang, "argv=%v", argv)
		}
	})
}

func TestDetectProject_LanguageOverride(t *testing.T) {
	runDetect := func(t *testing.T, dir string, args ...string) (string, agentfs.ProjectType, string, string, error) {
		t.Helper()
		oldWd, err := os.Getwd()
		require.NoError(t, err)
		require.NoError(t, os.Chdir(dir))
		t.Cleanup(func() { _ = os.Chdir(oldWd) })

		oldArgs := os.Args
		argv := append([]string{"lk"}, args...)
		os.Args = argv
		t.Cleanup(func() { os.Args = oldArgs })

		var (
			projectDir  string
			projectType agentfs.ProjectType
			entrypoint  string
			verb        string
			detectErr   error
		)
		app := &cli.Command{
			Name:  "lk",
			Flags: []cli.Flag{agentLanguageFlag()},
			Action: func(_ context.Context, cmd *cli.Command) error {
				verb = agentLanguageVerb(cmd)
				projectDir, projectType, entrypoint, detectErr = detectProject(cmd)
				return nil
			},
		}
		require.NoError(t, app.Run(context.Background(), argv))
		return projectDir, projectType, entrypoint, verb, detectErr
	}

	t.Run("polyglot dir selects node by default and python with --language python", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "src"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"workspace"}`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "src", "main.js"), []byte("console.log('hi')\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "pyproject.toml"), []byte("[project]\nname = \"agent\"\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "uv.lock"), []byte("version = 1\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "agent.py"), []byte("print('hi')\n"), 0o644))

		wantDir, err := filepath.EvalSymlinks(dir)
		require.NoError(t, err)

		// Auto-detect picks Node.
		gotDir, gotType, gotEntry, gotVerb, err := runDetect(t, dir)
		require.NoError(t, err)
		gotDirEval, err := filepath.EvalSymlinks(gotDir)
		require.NoError(t, err)
		assert.Equal(t, wantDir, gotDirEval)
		assert.Equal(t, agentfs.ProjectTypeNode, gotType)
		assert.Equal(t, filepath.Join("src", "main.js"), gotEntry)
		assert.Equal(t, "Detected", gotVerb)

		// Explicit --language python picks python.uv + agent.py.
		gotDir, gotType, gotEntry, gotVerb, err = runDetect(t, dir, "--language", "python")
		require.NoError(t, err)
		gotDirEval, err = filepath.EvalSymlinks(gotDir)
		require.NoError(t, err)
		assert.Equal(t, wantDir, gotDirEval)
		assert.Equal(t, agentfs.ProjectTypePythonUV, gotType)
		assert.Equal(t, "agent.py", gotEntry)
		assert.Equal(t, "Using", gotVerb)
	})

	t.Run("polyglot dir without JS entrypoint succeeds with --language python", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"workspace"}`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "pyproject.toml"), []byte("[project]\nname = \"agent\"\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "uv.lock"), []byte("version = 1\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "agent.py"), []byte("print('hi')\n"), 0o644))

		// Auto detects Node and fails finding a Node entrypoint.
		_, _, _, _, err := runDetect(t, dir)
		require.Error(t, err)

		// Explicit --lang python succeeds with python.uv + agent.py.
		_, gotType, gotEntry, gotVerb, err := runDetect(t, dir, "--lang", "python")
		require.NoError(t, err)
		assert.Equal(t, agentfs.ProjectTypePythonUV, gotType)
		assert.Equal(t, "agent.py", gotEntry)
		assert.Equal(t, "Using", gotVerb)
	})

	t.Run("mismatched dir returns language-specific error", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"node-only"}`), 0o644))

		_, _, _, _, err := runDetect(t, dir, "--language", "python")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "could not detect Python project in")
		assert.NotContains(t, err.Error(), "no agent project detected in the current directory")
	})

	t.Run("empty dir with auto returns noAgentError", func(t *testing.T) {
		dir := t.TempDir()

		_, _, _, _, err := runDetect(t, dir)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no agent project detected in the current directory")
	})

	t.Run("monorepo root with explicit positional python entrypoint and forwarded args", func(t *testing.T) {
		root := t.TempDir()
		child := filepath.Join(root, "apps", "voice-agent")
		require.NoError(t, os.MkdirAll(child, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"name":"monorepo","private":true}`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(child, "pyproject.toml"), []byte("[project]\nname = \"voice-agent\"\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(child, "uv.lock"), []byte("version = 1\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(child, "agent.py"), []byte("print('hi')\n"), 0o644))

		wantChild, err := filepath.EvalSymlinks(child)
		require.NoError(t, err)

		gotDir, gotType, gotEntry, gotVerb, err := runDetect(t, root, "--language", "python", filepath.Join("apps", "voice-agent", "agent.py"), "--", "--env-file=.env")
		require.NoError(t, err)
		gotDirEval, err := filepath.EvalSymlinks(gotDir)
		require.NoError(t, err)
		assert.Equal(t, wantChild, gotDirEval)
		assert.Equal(t, agentfs.ProjectTypePythonUV, gotType)
		assert.Equal(t, "agent.py", gotEntry)
		assert.Equal(t, "Using", gotVerb)
	})
}

func TestInitLangFlagDoesNotLeakToCreateAgent(t *testing.T) {
	// Guard against drift: init defines --lang, not --language.
	agentCmd := findCommandByName(AgentCommands, "agent")
	require.NotNil(t, agentCmd)
	initCmd := findCommandByName(agentCmd.Commands, "init")
	require.NotNil(t, initCmd)
	require.NotNil(t, findStringFlag(initCmd.Flags, "lang"))
	require.Nil(t, findStringFlag(initCmd.Flags, "language"))

	nodeDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(nodeDir, "package.json"), []byte(`{"name":"starter-node"}`), 0o644))

	var statusBuf bytes.Buffer
	prevOut := out
	out = util.NewPrinter(io.Discard, &statusBuf, false)
	t.Cleanup(func() { out = prevOut })

	var (
		gotLang      agentfs.Language
		gotLangErr   error
		gotProjType  agentfs.ProjectType
		gotDetectErr error
		initLangSet  bool
		languageSet  bool
	)
	app := &cli.Command{
		Name: "init",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "lang"},
			&cli.StringFlag{Name: "template"},
			&cli.BoolFlag{Name: "deploy"},
		},
		Action: func(_ context.Context, cmd *cli.Command) error {
			initLangSet = cmd.IsSet("lang")
			languageSet = cmd.IsSet("language")
			gotLang, gotLangErr = parseLanguageFlag(cmd)
			gotProjType, gotDetectErr = detectAgentProjectType(cmd, nodeDir)
			return nil
		},
	}

	require.NoError(t, app.Run(context.Background(), []string{"init", "--template", "agent-starter-node", "--lang", "python", "--deploy"}))
	assert.True(t, initLangSet, "init --lang should be set")
	assert.False(t, languageSet, "create's --language must not be reported as set on init")
	require.NoError(t, gotLangErr)
	assert.Equal(t, agentfs.LanguageAuto, gotLang)
	require.NoError(t, gotDetectErr)
	assert.Equal(t, agentfs.ProjectTypeNode, gotProjType)
	assert.Contains(t, statusBuf.String(), "Detected agent language [node]")
	assert.NotContains(t, statusBuf.String(), "Using agent language")
}

func TestDeployAgentAndDockerfile_LanguageOverride(t *testing.T) {
	var settingsCalls atomic.Int32
	var deployCalls atomic.Int32
	var createCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/twirp/livekit.CloudAgent/GetClientSettings":
			settingsCalls.Add(1)
			body, err := proto.Marshal(&lkproto.ClientSettingsResponse{
				Params: []*lkproto.SettingsParam{
					{Name: "python-min-sdk-version", Value: "1.0.0"},
					{Name: "node-min-sdk-version", Value: "1.0.0"},
					{Name: "available_regions", Value: "us-east"},
				},
			})
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/protobuf")
			_, _ = w.Write(body)
		case "/twirp/livekit.CloudAgent/DeployAgentV2":
			deployCalls.Add(1)
			body, err := proto.Marshal(&lkproto.DeployAgentV2Response{
				Success: false,
				Message: "stop-after-sdk-check",
			})
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/protobuf")
			_, _ = w.Write(body)
		case "/twirp/livekit.CloudAgent/CreateAgent":
			createCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"code":"internal","msg":"stop-after-sdk-check"}`))
		default:
			http.Error(w, "unexpected path: "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	t.Setenv("LK_AGENTS_URL", srv.URL)

	// Save and restore package globals touched by deployAgent / generateAgentDockerfile.
	prevWorkingDir := workingDir
	prevAgentsClient := agentsClient
	prevProject := project
	prevLKConfig := lkConfig
	prevOut := out
	t.Cleanup(func() {
		workingDir = prevWorkingDir
		agentsClient = prevAgentsClient
		project = prevProject
		lkConfig = prevLKConfig
		out = prevOut
	})

	pc := &config.ProjectConfig{
		Name:      "test",
		URL:       "http://agent.test",
		APIKey:    "APIkey",
		APISecret: "secret",
	}
	client, err := newAgentsClient(pc)
	require.NoError(t, err)

	writePolyglotDir := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"),
			[]byte(`{"name":"workspace","private":true,"scripts":{"dev":"pnpm -r dev"}}`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "pyproject.toml"),
			[]byte("[project]\nname = \"voice-agent\"\ndependencies = [\"livekit-agents>=1.0\"]\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "uv.lock"),
			[]byte("version = 1\n\n[[package]]\nname = \"livekit-agents\"\nversion = \"1.6.0\"\nsource = { registry = \"https://pypi.org/simple\" }\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "agent.py"),
			[]byte("print('hello agent')\n"), 0o644))
		return dir
	}

	runDeploy := func(t *testing.T, dir string, extraArgs ...string) (string, error) {
		t.Helper()
		var statusBuf bytes.Buffer
		workingDir = dir
		project = pc
		agentsClient = client
		lkConfig = nil
		out = util.NewPrinter(io.Discard, &statusBuf, false)

		var actionErr error
		app := &cli.Command{
			Name: "deploy",
			Flags: []cli.Flag{
				idFlag(false),
				&cli.StringFlag{Name: attributesFlag.Name},
				&cli.StringSliceFlag{Name: attributeFlag.Name},
				&cli.BoolFlag{Name: "no-default-attributes"},
				&cli.StringSliceFlag{Name: "secrets"},
				&cli.StringFlag{Name: "secrets-file"},
				&cli.StringSliceFlag{Name: "secret-mount"},
				&cli.StringFlag{Name: "deployment"},
				&cli.BoolFlag{Name: "ignore-empty-secrets"},
				&cli.BoolFlag{Name: "skip-sdk-check"},
				&cli.StringFlag{Name: "image"},
				&cli.StringFlag{Name: "image-tar"},
				agentLanguageFlag(),
			},
			Action: func(ctx context.Context, cmd *cli.Command) error {
				actionErr = deployAgent(ctx, cmd)
				return nil
			},
		}
		argv := append([]string{"deploy", "--id", "CA_1", "--no-default-attributes"}, extraArgs...)
		require.NoError(t, app.Run(context.Background(), argv))
		return statusBuf.String(), actionErr
	}

	t.Run("deployAgent fails without --language on polyglot dir", func(t *testing.T) {
		settingsCalls.Store(0)
		deployCalls.Store(0)
		dir := writePolyglotDir(t)

		status, err := runDeploy(t, dir)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "package @livekit/agents not found")
		assert.Contains(t, status, "Detected agent language [node]")
		assert.Equal(t, int32(1), settingsCalls.Load())
		assert.Equal(t, int32(0), deployCalls.Load())
	})

	t.Run("deployAgent succeeds through detection and SDK check with --language python", func(t *testing.T) {
		settingsCalls.Store(0)
		deployCalls.Store(0)
		dir := writePolyglotDir(t)

		status, err := runDeploy(t, dir, "--language", "python")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "stop-after-sdk-check")
		assert.Contains(t, status, "Using agent language [python.uv]")
		assert.Equal(t, int32(1), settingsCalls.Load())
		assert.Equal(t, int32(1), deployCalls.Load())
	})

	t.Run("deployAgent with mismatched --language fails before GetClientSettings", func(t *testing.T) {
		settingsCalls.Store(0)
		deployCalls.Store(0)
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"node-only"}`), 0o644))

		_, err := runDeploy(t, dir, "--language", "python")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no Python project detected")
		assert.Equal(t, int32(0), settingsCalls.Load())
		assert.Equal(t, int32(0), deployCalls.Load())
	})

	runDockerfile := func(t *testing.T, dir string, extraArgs ...string) (string, error) {
		t.Helper()
		oldWd, err := os.Getwd()
		require.NoError(t, err)
		require.NoError(t, os.Chdir(dir))
		t.Cleanup(func() { _ = os.Chdir(oldWd) })

		var statusBuf bytes.Buffer
		workingDir = "."
		project = pc
		agentsClient = client
		lkConfig = nil
		out = util.NewPrinter(io.Discard, &statusBuf, false)

		var actionErr error
		app := &cli.Command{
			Name: "dockerfile",
			Flags: []cli.Flag{
				&cli.BoolFlag{Name: "overwrite"},
				&cli.BoolFlag{Name: "yes"},
				agentLanguageFlag(),
			},
			Action: func(ctx context.Context, cmd *cli.Command) error {
				actionErr = generateAgentDockerfile(ctx, cmd)
				return nil
			},
		}
		argv := append([]string{"dockerfile", "--yes"}, extraArgs...)
		require.NoError(t, app.Run(context.Background(), argv))
		return statusBuf.String(), actionErr
	}

	t.Run("generateAgentDockerfile fails fast without network call on mismatched --language", func(t *testing.T) {
		settingsCalls.Store(0)
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"node-only"}`), 0o644))

		_, err := runDockerfile(t, dir, "--language", "python")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no Python project detected")
		assert.Equal(t, int32(0), settingsCalls.Load(), "must fail before calling GetClientSettings")
	})

	t.Run("generateAgentDockerfile generates python.uv Dockerfile on polyglot dir with --language python", func(t *testing.T) {
		settingsCalls.Store(0)
		dir := writePolyglotDir(t)

		status, err := runDockerfile(t, dir, "--language", "python")
		require.NoError(t, err)
		assert.Contains(t, status, "Using agent language [python.uv]")
		assert.Equal(t, int32(1), settingsCalls.Load())

		dockerfileBytes, err := os.ReadFile(filepath.Join(dir, "Dockerfile"))
		require.NoError(t, err)
		assert.Contains(t, string(dockerfileBytes), "uv sync --locked")
		assert.Contains(t, string(dockerfileBytes), `CMD ["uv", "run", "agent.py", "start"]`)

		_, err = os.Stat(filepath.Join(dir, ".dockerignore"))
		require.NoError(t, err)
	})

	runCreate := func(t *testing.T, dir string, extraArgs ...string) (string, error) {
		t.Helper()
		oldWd, err := os.Getwd()
		require.NoError(t, err)
		require.NoError(t, os.Chdir(dir))
		t.Cleanup(func() { _ = os.Chdir(oldWd) })

		var statusBuf bytes.Buffer
		workingDir = "."
		project = pc
		agentsClient = client
		lkConfig = nil
		out = util.NewPrinter(io.Discard, &statusBuf, false)

		var actionErr error
		app := &cli.Command{
			Name: "create",
			Flags: []cli.Flag{
				&cli.StringFlag{Name: "project"},
				&cli.BoolFlag{Name: "yes"},
				&cli.StringFlag{Name: "region"},
				&cli.StringFlag{Name: attributesFlag.Name},
				&cli.StringSliceFlag{Name: attributeFlag.Name},
				&cli.BoolFlag{Name: "no-default-attributes"},
				&cli.StringSliceFlag{Name: "secrets"},
				&cli.StringFlag{Name: "secrets-file"},
				&cli.StringSliceFlag{Name: "secret-mount"},
				&cli.BoolFlag{Name: "ignore-empty-secrets"},
				&cli.BoolFlag{Name: "skip-sdk-check"},
				&cli.StringFlag{Name: "image"},
				&cli.StringFlag{Name: "image-tar"},
				agentLanguageFlag(),
			},
			Action: func(ctx context.Context, cmd *cli.Command) error {
				actionErr = createAgent(ctx, cmd)
				return nil
			},
		}
		argv := append([]string{"create", "--project", "test", "--yes", "--region", "us-east", "--no-default-attributes"}, extraArgs...)
		require.NoError(t, app.Run(context.Background(), argv))
		return statusBuf.String(), actionErr
	}

	t.Run("createAgent fails SDK check without --language and succeeds with --language python on polyglot dir", func(t *testing.T) {
		settingsCalls.Store(0)
		createCalls.Store(0)
		dirAuto := writePolyglotDir(t)

		status, err := runCreate(t, dirAuto)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "package @livekit/agents not found")
		assert.Contains(t, status, "Detected agent language [node]")
		assert.Equal(t, int32(0), createCalls.Load())

		settingsCalls.Store(0)
		createCalls.Store(0)
		dirPy := writePolyglotDir(t)

		status, err = runCreate(t, dirPy, "--language", "python")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "stop-after-sdk-check")
		assert.Contains(t, status, "Using agent language [python.uv]")
		assert.Equal(t, int32(1), createCalls.Load())

		dockerfileBytes, err := os.ReadFile(filepath.Join(dirPy, "Dockerfile"))
		require.NoError(t, err)
		assert.Contains(t, string(dockerfileBytes), "uv sync --locked")
		assert.Contains(t, string(dockerfileBytes), `CMD ["uv", "run", "agent.py", "start"]`)
	})
}
