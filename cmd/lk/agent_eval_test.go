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
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v2/pkg/public"
)

// TestAgentEvalCommands checks `lk agent eval` has its reads, each with its
// flags, and is for a signed-in user only.
func TestAgentEvalCommands(t *testing.T) {
	agentCmd := findCommandByName(AgentCommands, "agent")
	require.NotNil(t, agentCmd)
	evalCmd := findCommandByName(agentCmd.Commands, "eval")
	require.NotNil(t, evalCmd, "'agent eval' command must exist")
	assert.Equal(t, true, evalCmd.Metadata[userAuthOnlyKey])

	for name, flags := range map[string][]string{
		"list":     {"agent-name", "show-deleted", "json"},
		"get":      {"revision", "draft", "json"},
		"history":  {"kind", "limit", "cursor", "json"},
		"diff":     {"from", "to", "json"},
		"defaults": {"json"},
	} {
		sub := findCommandByName(evalCmd.Commands, name)
		require.NotNil(t, sub, "'agent eval %s' must exist", name)
		require.NotNil(t, sub.Action, name)
		for _, flag := range flags {
			assert.NotNil(t, findFlagByName(sub.Flags, flag), "%s --%s", name, flag)
		}
	}
	labelCmd := findCommandByName(evalCmd.Commands, "label")
	require.NotNil(t, labelCmd)
	for _, name := range []string{"list", "settings"} {
		require.NotNil(t, findCommandByName(labelCmd.Commands, name), "'agent eval label %s' must exist", name)
	}
}

func TestAgentEvalRequiresUserAuth(t *testing.T) {
	for _, name := range []string{"list", "get", "history", "diff", "defaults"} {
		app := &cli.Command{Name: "lk", Flags: []cli.Flag{&cli.BoolFlag{Name: "legacy-auth"}}, Commands: AgentCommands}
		args := []string{"lk", "--legacy-auth", "agent", "eval", name}
		if name == "diff" {
			args = append(args, "--from", "1", "--to", "2")
		}
		err := app.Run(context.Background(), args)
		require.ErrorContains(t, err, "this command isn't available with an API key; re-run without --legacy-auth", name)
	}
}

func TestEvalVersionOptions(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    public.EvalVersion
		wantErr string
	}{
		{name: "live", want: public.EvalVersion{}},
		{name: "revision", args: []string{"--revision", "2"}, want: public.EvalVersion{Revision: 2}},
		{name: "draft", args: []string{"--draft"}, want: public.EvalVersion{Draft: true}},
		{name: "zero revision", args: []string{"--revision", "0"}, wantErr: "--revision must be 1 or more"},
		{name: "both", args: []string{"--revision", "2", "--draft"}, wantErr: "can't be used with --draft"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := cmdOptions(t, evalGetFlags(), evalVersionOptions, tt.args...)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestFetchEvals(t *testing.T) {
	const body = `{"items":[` +
		`{"evalId":"EVAL_1","name":"resolved","active":true,"publishedRevision":3,"hasDraft":true,"usesJudge":true},` +
		`{"evalId":"EVAL_2","name":"greeting","active":false,"agents":["support","sales"]}]}`
	client, query := projectAPI(t, "/v0/projects/p1/evals", http.StatusOK, body)
	stdout, _ := captureOut(t)

	require.NoError(t, fetchEvals(context.Background(), client, "p1", public.EvalListOptions{ShowDeleted: true}, false))

	assert.Equal(t, url.Values{"showDeleted": {"true"}}, *query)
	for _, want := range []string{"EVAL_1", "resolved", "3", "yes", "all", "EVAL_2", "greeting (deleted)", "support, sales"} {
		assert.Contains(t, stdout.String(), want)
	}
}

func TestFetchEvalsEmpty(t *testing.T) {
	client, _ := projectAPI(t, "/v0/projects/p1/evals", http.StatusOK, `{"items":[]}`)
	stdout, stderr := captureOut(t)
	require.NoError(t, fetchEvals(context.Background(), client, "p1", public.EvalListOptions{AgentName: "support"}, false))
	assert.Empty(t, stdout.String())
	assert.Contains(t, stderr.String(), "No evals run on the agent support")
}

// TestFetchEval checks get prints the version and the definition as written,
// and --json prints the response with the definition verbatim.
func TestFetchEval(t *testing.T) {
	const body = `{"eval":{"evalId":"EVAL_1","name":"resolved","publishedRevision":3,"hasDraft":true},` +
		`"revision":{"revision":3,"message":"stricter","publishedBy":"u_1","source":"EVAL_SOURCE_MCP",` +
		`"definition":{"pass_threshold":0.7,"future_field":1},"resolvedDefinition":{"pass_threshold":0.7}}}`
	client, query := projectAPI(t, "/v0/projects/p1/evals/EVAL_1", http.StatusOK, body)
	stdout, _ := captureOut(t)

	require.NoError(t, fetchEval(context.Background(), client, "p1", "EVAL_1", public.EvalVersion{}, false))

	assert.Equal(t, url.Values{}, *query)
	for _, want := range []string{"resolved (EVAL_1)", "revision 3 (live)", "u_1 (via mcp)", "stricter", "read it with --draft", `"future_field": 1`} {
		assert.Contains(t, stdout.String(), want)
	}

	stdout, _ = captureOut(t)
	require.NoError(t, fetchEval(context.Background(), client, "p1", "EVAL_1", public.EvalVersion{}, true))
	assert.JSONEq(t, body, stdout.String())
}

func TestFetchEvalNotFound(t *testing.T) {
	client, _ := projectAPI(t, "/v0/projects/p1/evals/EVAL_1", http.StatusNotFound, `{"code":5,"message":"revision 9 not found"}`)
	err := fetchEval(context.Background(), client, "p1", "EVAL_1", public.EvalVersion{Revision: 9}, false)
	require.ErrorContains(t, err, "revision 9 not found (eval EVAL_1 in project p1)")
	require.ErrorContains(t, err, "lk agent eval list")
}

func TestFetchEvalHistory(t *testing.T) {
	const body = `{"items":[` +
		`{"kind":"EVAL_HISTORY_KIND_ROLLED_BACK","revision":4,"restoredFrom":2,"changesScores":true,"actorId":"u_1","source":"EVAL_SOURCE_API","message":"undo"},` +
		`{"kind":"EVAL_HISTORY_KIND_DETAILS_CHANGED","revision":3}],"pageInfo":{}}`
	client, query := projectAPI(t, "/v0/projects/p1/evals/EVAL_1/history", http.StatusOK, body)
	stdout, _ := captureOut(t)

	require.NoError(t, fetchEvalHistory(context.Background(), client, "p1", "EVAL_1", public.EvalHistoryOptions{Kinds: []string{"rolled-back"}}, false))

	assert.Equal(t, url.Values{"kinds": {"EVAL_HISTORY_KIND_ROLLED_BACK"}}, *query)
	for _, want := range []string{"rolled-back to 2", "4", "yes", "api", "u_1", "undo", "details-changed"} {
		assert.Contains(t, stdout.String(), want)
	}
}

func TestFetchEvalDiff(t *testing.T) {
	const body = `{"changes":[` +
		`{"path":"criteria[tone]","kind":"EVAL_FIELD_CHANGE_KIND_ADDED","newValue":{"id":"tone"}},` +
		`{"path":"judge.model","kind":"EVAL_FIELD_CHANGE_KIND_REMOVED","oldValue":"openai/gpt-5-mini"},` +
		`{"path":"pass_threshold","kind":"EVAL_FIELD_CHANGE_KIND_CHANGED","oldValue":0.6,"newValue":0.7}]}`
	client, query := projectAPI(t, "/v0/projects/p1/evals/EVAL_1/diff", http.StatusOK, body)
	stdout, _ := captureOut(t)

	diff := evalDiff{from: public.EvalVersion{Revision: 2}, to: public.EvalVersion{Draft: true}}
	require.NoError(t, fetchEvalDiff(context.Background(), client, "p1", "EVAL_1", diff, false))

	assert.Equal(t, url.Values{"from.revision": {"2"}, "to.draft": {"true"}}, *query)
	assert.Equal(t, "+ criteria[tone]: {\"id\":\"tone\"}\n"+
		"- judge.model: \"openai/gpt-5-mini\"\n"+
		"~ pass_threshold: 0.6 -> 0.7\n", stdout.String())
}

func TestFetchEvalDiffSame(t *testing.T) {
	client, _ := projectAPI(t, "/v0/projects/p1/evals/EVAL_1/diff", http.StatusOK, `{}`)
	stdout, stderr := captureOut(t)
	diff := evalDiff{from: public.EvalVersion{Revision: 2}, to: public.EvalVersion{Revision: 3}}
	require.NoError(t, fetchEvalDiff(context.Background(), client, "p1", "EVAL_1", diff, true))
	assert.JSONEq(t, `{"changes":[]}`, stdout.String())
	assert.Contains(t, stderr.String(), "Versions 2 and 3 of the definition are the same")
}

func TestEvalDiffOptions(t *testing.T) {
	got, err := cmdOptions(t, evalDiffFlags(), evalDiffOptions, "--from", "1", "--to", "draft")
	require.NoError(t, err)
	assert.Equal(t, evalDiff{from: public.EvalVersion{Revision: 1}, to: public.EvalVersion{Draft: true}}, got)

	_, err = cmdOptions(t, evalDiffFlags(), evalDiffOptions, "--from", "live", "--to", "draft")
	require.ErrorContains(t, err, "--from: invalid version")
}

func TestFetchEvalDefaults(t *testing.T) {
	const body = `{"defaults":{"definition":{"panel":{"members":["openai/gpt-5-mini"]}}},"judgeModels":["openai/gpt-5-mini"]}`
	client, _ := projectAPI(t, "/v0/projects/p1/eval-defaults", http.StatusOK, body)
	stdout, _ := captureOut(t)
	require.NoError(t, fetchEvalDefaults(context.Background(), client, "p1", struct{}{}, false))
	for _, want := range []string{"never", "Judge models: openai/gpt-5-mini", `"members": [`} {
		assert.Contains(t, stdout.String(), want)
	}
}

func TestFetchSessionLabels(t *testing.T) {
	const body = `{"items":[` +
		`{"labelId":"LBL_1","kind":"SESSION_LABEL_KIND_OUTCOME","name":"refund given","rating":"SESSION_LABEL_RATING_GOOD","active":true,"description":"The agent gave a refund"},` +
		`{"labelId":"LBL_2","kind":"SESSION_LABEL_KIND_INTENT","name":"billing","agents":["support"],"active":false}]}`
	client, query := projectAPI(t, "/v0/projects/p1/session-labels", http.StatusOK, body)
	stdout, _ := captureOut(t)

	require.NoError(t, fetchSessionLabels(context.Background(), client, "p1", public.SessionLabelListOptions{ShowDeleted: true}, false))

	assert.Equal(t, url.Values{"showDeleted": {"true"}}, *query)
	for _, want := range []string{"LBL_1", "outcome", "refund given", "good", "all", "The agent gave a refund", "billing (deleted)", "intent", "support"} {
		assert.Contains(t, stdout.String(), want)
	}
}

func TestFetchSessionLabelSettings(t *testing.T) {
	client, _ := projectAPI(t, "/v0/projects/p1/session-label-settings", http.StatusOK,
		`{"settings":{"confidenceThreshold":0.7,"minUserTurns":1,"tagsNone":["test"],"updatedBy":"u_1","updatedAt":"2026-11-20T00:00:00Z"}}`)
	stdout, _ := captureOut(t)
	require.NoError(t, fetchSessionLabelSettings(context.Background(), client, "p1", struct{}{}, false))
	for _, want := range []string{"Confidence threshold: 0.7", "Minimum duration:     no limit", "Minimum user turns:   1", "Skip sessions tagged: test", "by u_1"} {
		assert.Contains(t, stdout.String(), want)
	}
}

// TestEvalReadsRefusedAsNonMember checks a 403 says the caller has no access
// to the project, not that the read needs an admin.
func TestEvalReadsRefusedAsNonMember(t *testing.T) {
	client, _ := projectAPI(t, "/v0/projects/p1/evals", http.StatusForbidden, `{"code":7,"message":"not authorized"}`)
	err := fetchEvals(context.Background(), client, "p1", public.EvalListOptions{}, false)
	require.ErrorContains(t, err, "you don't have access to this project")
	assert.NotContains(t, err.Error(), "admin")
}
