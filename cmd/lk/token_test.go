package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/livekit/protocol/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"
)

func TestTokenCommandTree(t *testing.T) {
	tokenCmd := findCommandByName(TokenCommands, "token")
	require.NotNil(t, tokenCmd, "top-level 'token' command must exist")

	createCmd := findCommandByName(tokenCmd.Commands, "create")
	require.NotNil(t, createCmd, "'token create' command must exist")
	require.NotNil(t, createCmd.Action, "'token create' must have an action")
	assert.True(t, commandHasFlag(createCmd, "json"), "'token create' must have --json")
	assert.True(t, commandHasFlag(createCmd, "token-only"), "'token create' must have --token-only")
	assert.True(t, commandHasFlag(createCmd, "thread-id"), "'token create' must have --thread-id")
	for _, name := range []string{"agent-endpoint-grant", "agent-thread-grant", "agent-database-grant"} {
		assert.True(t, commandHasFlag(createCmd, name), "'token create' must have --%s", name)
	}
}

func TestInvalidAgentTokenGrants(t *testing.T) {
	for _, tc := range []struct {
		flag, value, want string
	}{
		{"agent-endpoint-grant", `{"call":true,"agentNmae":"desk"}`, "unknown field"},
		{"agent-endpoint-grant", `{"call":true} {}`, "invalid character"},
		{"agent-endpoint-grant", `{"call":true,"deployment":""}`, "deployment cannot be empty"},
		{"agent-endpoint-grant", `{"call":true,"agentName":" "}`, "agentName cannot be empty"},
		{"agent-endpoint-grant", `{"call":true,"agentName":null}`, "agentName cannot be empty"},
		{"agent-endpoint-grant", `{"agentName":"desk"}`, `"call":true`},
		{"agent-thread-grant", `null`, "JSON object"},
		{"agent-thread-grant", `{"scope":"u","write":1}`, "cannot unmarshal"},
		{"agent-thread-grant", `{"all":true}`, "permission"},
		{"agent-thread-grant", `{"write":true}`, "scope, threadIds or all"},
		{"agent-thread-grant", `{"threadIds":["AT_1"," "],"read":true}`, "non-empty threadIds"},
		{"agent-thread-grant", `{"threadIds":["AT_1"],"list":true}`, "scope or all"},
		{"agent-thread-grant", `{"threadIds":["AT_1"],"create":true}`, "scope or all"},
		{"agent-thread-grant", `{"scope":"u","sql":true}`, "threadIds or all"},
		{"agent-database-grant", `{"databaseIds":["DB_1"]}`, "permission"},
		{"agent-database-grant", `{"databaseIds":[""],"write":true}`, "non-empty databaseIds"},
		{"agent-database-grant", `{"list":true,"delete":true}`, "require databaseIds"},
	} {
		t.Run(tc.flag+"/"+tc.value, func(t *testing.T) {
			_, err := cmdOptions(t, []cli.Flag{&cli.StringFlag{Name: tc.flag}}, agentTokenGrants, "--"+tc.flag, tc.value)
			require.ErrorContains(t, err, "--"+tc.flag)
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestScopedAgentThreadGrants(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  auth.AgentThreadGrant
	}{
		{`{"scope":"user:42","read":true}`, auth.AgentThreadGrant{Scope: "user:42", Read: true}},
		{`{"scope":"user:42","write":true}`, auth.AgentThreadGrant{Scope: "user:42", Write: true}},
		{`{"scope":"user:42","delete":true}`, auth.AgentThreadGrant{Scope: "user:42", Delete: true}},
	} {
		t.Run(tc.input, func(t *testing.T) {
			flags := []cli.Flag{&cli.StringFlag{Name: "agent-thread-grant"}}
			grants, err := cmdOptions(t, flags, agentTokenGrants, "--agent-thread-grant", tc.input)
			require.NoError(t, err)
			require.Equal(t, &auth.ClaimGrants{AgentThread: &tc.want}, grants)
		})
	}
}

func TestTokenOutputFlagsAreMutuallyExclusive(t *testing.T) {
	var actionCalled bool
	app := &cli.Command{
		Name:                   "lk",
		MutuallyExclusiveFlags: tokenOutputMutuallyExclusiveFlags,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			actionCalled = true
			return nil
		},
	}

	err := app.Run(context.Background(), []string{"lk", "--json", "--token-only"})
	require.Error(t, err)
	assert.False(t, actionCalled)
	assert.Contains(t, err.Error(), "option json cannot be set along with option token-only")
}

func TestPrintTokenCreateOutput(t *testing.T) {
	out := tokenCreateOutput{
		AccessToken: "token-value",
		ProjectURL:  "https://example.livekit.cloud",
		Identity:    "test-id",
		Name:        "test-name",
		Room:        "test-room",
		Grants:      &auth.ClaimGrants{Identity: "test-id"},
	}

	var stdout bytes.Buffer
	err := printTokenCreateOutput(&stdout, true, false, out)
	require.NoError(t, err)
	assert.Equal(t, "token-value\n", stdout.String())

	stdout.Reset()
	err = printTokenCreateOutput(&stdout, false, true, out)
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &decoded))
	assert.Equal(t, "token-value", decoded["access_token"])
	assert.Equal(t, "https://example.livekit.cloud", decoded["project_url"])
	assert.Equal(t, "test-id", decoded["identity"])

	stdout.Reset()
	err = printTokenCreateOutput(&stdout, false, false, out)
	require.NoError(t, err)
	assert.Contains(t, stdout.String(), "Token grants:")
	assert.Contains(t, stdout.String(), "Project URL: https://example.livekit.cloud")
	assert.Contains(t, stdout.String(), "Access token: token-value")
}

func commandHasFlag(cmd *cli.Command, flagName string) bool {
	for _, flag := range commandFlags(cmd) {
		if slicesContains(flag.Names(), flagName) {
			return true
		}
	}
	return false
}

func commandFlags(cmd *cli.Command) []cli.Flag {
	flags := append([]cli.Flag{}, cmd.Flags...)
	for _, group := range cmd.MutuallyExclusiveFlags {
		for _, path := range group.Flags {
			flags = append(flags, path...)
		}
	}
	return flags
}

func slicesContains(items []string, item string) bool {
	for _, current := range items {
		if strings.EqualFold(current, item) {
			return true
		}
	}
	return false
}
