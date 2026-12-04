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
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/livekit/livekit-cli/v2/pkg/public"
	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
	"github.com/livekit/livekit-cli/v2/pkg/public/render"
)

// TestAnalyticsEvalCommands checks the eval results reads exist under
// `lk analytics`, each with its flags.
func TestAnalyticsEvalCommands(t *testing.T) {
	analyticsCmd := findCommandByName(AnalyticsCommands, "analytics")
	require.NotNil(t, analyticsCmd)
	for name, flags := range map[string][]string{
		"evals":         {"since", "start", "end", "eval-id", "agent-name", "intent-id", "outcome-id", "json"},
		"labels":        {"since", "start", "end", "eval-id", "agent-name", "intent-id", "outcome-id", "json"},
		"eval-sessions": {"since", "start", "end", "eval-id", "verdict", "criterion-id", "agent-name", "intent-id", "outcome-id", "sort-order", "limit", "cursor", "json"},
		"failure-patterns": {"since", "start", "end", "eval-id", "eval-version", "agent-name", "intent-id", "outcome-id",
			"query", "cause", "include-unpatterned", "json"},
	} {
		sub := findCommandByName(analyticsCmd.Commands, name)
		require.NotNil(t, sub, "'analytics %s' must exist", name)
		for _, flag := range flags {
			assert.NotNil(t, findFlagByName(sub.Flags, flag), "%s --%s", name, flag)
		}
	}
	sessionCmd := findCommandByName(analyticsCmd.Commands, "session")
	require.NotNil(t, findCommandByName(sessionCmd.Commands, "evals"), "'analytics session evals' must exist")
}

func TestEvalFilterOptions(t *testing.T) {
	got, err := cmdOptions(t, evalFilterFlags(), evalFilterOptions,
		"--eval-id", "EVAL_1", "--agent-name", "support", "--intent-id", "LBL_1", "--outcome-id", "unlabeled")
	require.NoError(t, err)
	assert.Equal(t, []string{"EVAL_1"}, got.EvalIDs)
	assert.Equal(t, []string{"unlabeled"}, got.OutcomeIDs)
	assert.True(t, got.filtered())

	got, err = cmdOptions(t, evalFilterFlags(), evalFilterOptions, "--since", "2d")
	require.NoError(t, err)
	assert.False(t, got.defaultRange)
	assert.False(t, got.filtered())

	_, err = cmdOptions(t, evalFilterFlags(), evalFilterOptions, "--eval-id", " ")
	require.ErrorContains(t, err, "eval ID must not be empty")
}

func TestEvalSessionOptions(t *testing.T) {
	_, err := cmdOptions(t, evalSessionFlags(), evalSessionOptions, "--eval-id", " ")
	require.ErrorContains(t, err, "--eval-id must not be empty")

	_, err = cmdOptions(t, evalSessionFlags(), evalSessionOptions, "--eval-id", "EVAL_1", "--criterion-id", "")
	require.ErrorContains(t, err, "--criterion-id must not be empty")

	_, err = cmdOptions(t, evalSessionFlags(), evalSessionOptions, "--verdict", "passed")
	require.ErrorContains(t, err, `invalid verdict "passed"`)

	got, err := cmdOptions(t, evalSessionFlags(), evalSessionOptions, "--eval-id", "EVAL_1", "--verdict", "fail", "--limit", "5")
	require.NoError(t, err)
	assert.Equal(t, "EVAL_1", got.EvalID)
	assert.Equal(t, int32(5), got.Limit)
}

func TestFetchEvalResults(t *testing.T) {
	const results = `{"summary":{"sessions":"10","pass":"14","fail":"6","undecided":"1","judgedSessions":"10","failedSessions":"4"},` +
		`"previousSummary":{"sessions":"8","pass":"10","fail":"10"},` +
		`"evals":[{"evalId":"EVAL_1","name":"resolved","pass":"7","fail":"3"},{"evalId":"EVAL_2","name":"greeting","deleted":true,"pass":"7","fail":"3"}],` +
		`"versions":[{"evalId":"EVAL_1","evalVersion":"0123456789abcdef","pass":"7","fail":"3"}],` +
		`"criteria":[{"evalId":"EVAL_1","criterionId":"asked_name","fail":"3","failInFailedEval":"2"}],"criteriaTotal":"4",` +
		`"agents":[{"agentName":"support","sessions":"10","pass":"14","fail":"6"}],` +
		`"errors":[{"evalId":"EVAL_1","errorCode":"judge_timeout","sessions":"1"}]}`
	client, query := projectAPI(t, "/v0/projects/p1/eval-results", http.StatusOK, results)
	stdout, stderr := captureOut(t)

	r := evalFilterRead{EvalFilters: public.EvalFilters{EvalIDs: []string{"EVAL_1"}}}
	require.NoError(t, fetchEvalResults(context.Background(), client, "p1", r, false))

	assert.Equal(t, url.Values{"evalIds": {"EVAL_1"}}, *query)
	for _, want := range []string{"70.0%", "resolved", "greeting (deleted)", "0123456789ab", "asked_name", "support", "judge_timeout"} {
		assert.Contains(t, stdout.String(), want)
	}
	assert.NotContains(t, stdout.String(), "0123456789abcdef")
	assert.Contains(t, stderr.String(), "The period before: 8 sessions, pass rate 50.0%")
	assert.Contains(t, stderr.String(), "1 of 4 criteria shown")
}

func TestFetchEvalResultsEmpty(t *testing.T) {
	client, _ := projectAPI(t, "/v0/projects/p1/eval-results", http.StatusOK, `{"summary":{}}`)
	stdout, stderr := captureOut(t)
	require.NoError(t, fetchEvalResults(context.Background(), client, "p1", evalFilterRead{defaultRange: true}, true))
	assert.JSONEq(t, `{"summary":{}}`, stdout.String())
	assert.Contains(t, stderr.String(), "No eval results in the last 7 days")
}

func TestFetchSessionLabelResults(t *testing.T) {
	const body = `{"intents":[{"labelId":"LBL_1","name":"billing","sessions":"6","share":0.6},{"labelId":"other","sessions":"4","share":0.4}],` +
		`"outcomes":[{"labelId":"LBL_2","name":"refund given","rating":"SESSION_LABEL_RATING_GOOD","sessions":"5","share":0.5},{"labelId":"","sessions":"5","share":0.5}],` +
		`"flows":[{"intentId":"LBL_1","outcomeId":"LBL_2","sessions":"3"}],` +
		`"totals":[{"kind":"SESSION_LABEL_KIND_INTENT","labelId":"LBL_1","sessions":"6","decidedSessions":"4","failedSessions":"1"}]}`
	client, _ := projectAPI(t, "/v0/projects/p1/session-label-results", http.StatusOK, body)
	stdout, _ := captureOut(t)

	require.NoError(t, fetchSessionLabelResults(context.Background(), client, "p1", evalFilterRead{}, false))

	for _, want := range []string{"billing (LBL_1)", "(other)", "60%", "refund given (LBL_2)", "good", "(unlabeled)", "25.0%"} {
		assert.Contains(t, stdout.String(), want)
	}
}

func TestFetchEvalSessions(t *testing.T) {
	const body = `{"items":[` +
		`{"sessionId":"RM_1","jobId":"AJ_1","agentName":"support","intentId":"LBL_1","outcomeId":"other",` +
		`"evals":[{"evalId":"EVAL_1","verdict":"EVAL_VERDICT_FAIL","score":0.25,"failedCriterionIds":["asked_name","resolved"]}]},` +
		`{"sessionId":"RM_2","jobId":"AJ_2","agentName":"support"}],` +
		`"pageInfo":{"hasMore":true,"nextCursor":"c2"}}`
	client, query := projectAPI(t, "/v0/projects/p1/eval-sessions", http.StatusOK, body)
	stdout, stderr := captureOut(t)

	opts := evalSessionRead{EvalSessionOptions: public.EvalSessionOptions{EvalID: "EVAL_1", Verdict: "fail"}}
	require.NoError(t, fetchEvalSessions(context.Background(), client, "p1", opts, false))

	assert.Equal(t, url.Values{"evalId": {"EVAL_1"}, "verdict": {"EVAL_VERDICT_FAIL"}}, *query)
	for _, want := range []string{"RM_1", "support", "LBL_1", "(other)", "fail", "0.25", "failed: asked_name, resolved", "RM_2", "(unlabeled)"} {
		assert.Contains(t, stdout.String(), want)
	}
	assert.Contains(t, stderr.String(), "More sessions available")
	// The test server answers only eval-sessions, so the names fall back to the IDs.
	assert.Contains(t, stderr.String(), "The label names couldn't be read")
	assert.Contains(t, stderr.String(), "The eval names couldn't be read")
}

// TestEvalSessionsShowsNames checks the table shows labels and evals by name,
// cuts a long eval name, and keeps the ID of one with no name.
func TestEvalSessionsShowsNames(t *testing.T) {
	sessions := []oapi.LivekitPublicapiObservabilityV1EvalSession{{
		SessionId: ptrTo("RM_1"), IntentId: ptrTo("LBL_1"), OutcomeId: ptrTo("LBL_2"),
		Evals: &[]oapi.LivekitPublicapiObservabilityV1EvalSessionResult{{EvalId: ptrTo("EVAL_1")}, {EvalId: ptrTo("EVAL_2")}},
	}}
	names := render.EvalSessionNames{
		Labels: map[string]string{"LBL_1": "billing"},
		Evals:  map[string]string{"EVAL_1": "Seed · Off-topic handling (all agents, draft pending)"},
	}
	stdout, _ := captureOut(t)
	require.NoError(t, render.EvalSessions(out, false, sessions, names, "", ""))
	for _, want := range []string{"billing", "LBL_2", "Seed · Off-topic handling (al…", "EVAL_2"} {
		assert.Contains(t, stdout.String(), want)
	}
	assert.NotContains(t, stdout.String(), "LBL_1")
}

// TestFetchEvalSessionsNeedsAdmin checks a 403 says the read needs a project
// admin.
func TestFetchEvalSessionsNeedsAdmin(t *testing.T) {
	client, _ := projectAPI(t, "/v0/projects/p1/eval-sessions", http.StatusForbidden, `{"code":7,"message":"not authorized"}`)
	err := fetchEvalSessions(context.Background(), client, "p1", evalSessionRead{}, false)
	require.ErrorContains(t, err, "reading a project's eval sessions requires being a project admin")
}

func TestFailurePatternOptions(t *testing.T) {
	_, err := cmdOptions(t, failurePatternFlags(), failurePatternOptions, "--cause", "user")
	require.ErrorContains(t, err, `invalid cause "user"`)

	_, err = cmdOptions(t, failurePatternFlags(), failurePatternOptions, "--eval-version", " ")
	require.ErrorContains(t, err, "eval version must not be empty")

	got, err := cmdOptions(t, failurePatternFlags(), failurePatternOptions,
		"--cause", "Agent", "--query", " date ", "--include-unpatterned", "--intent-id", "unlabeled")
	require.NoError(t, err)
	assert.Equal(t, oapi.FAILURECAUSEAGENT, got.cause)
	assert.Equal(t, "date", got.Query)
	assert.True(t, got.IncludeUnpatterned)
	assert.True(t, got.defaultRange)
}

// failurePatternsBody has two categories: one with a pattern that blames the
// agent and one that blames the eval, and one with only an eval pattern.
const failurePatternsBody = `{"items":[` +
	`{"name":"Booking","patterns":[` +
	`{"id":"c1","name":"Did not confirm the date","failureCount":"12","previousFailureCount":"9",` +
	`"lastFailureAt":"2026-11-30T10:00:00Z","cause":"FAILURE_CAUSE_AGENT"},` +
	`{"id":"c2","name":"Question does not fit the call","failureCount":"4","stale":true,"cause":"FAILURE_CAUSE_EVAL"}]},` +
	`{"name":"Judging","patterns":[{"id":"c3","name":"Judges split on tone","failureCount":"2","cause":"FAILURE_CAUSE_EVAL"}]}],` +
	`"failureCount":"20","previousFailureCount":"15","unpatterned":{"count":"2"},"searchTruncated":true}`

func TestFetchFailurePatterns(t *testing.T) {
	client, query := projectAPI(t, "/v0/projects/p1/failure-patterns", http.StatusOK, failurePatternsBody)
	stdout, stderr := captureOut(t)

	r := failurePatternRead{FailurePatternOptions: public.FailurePatternOptions{
		EvalIDs: []string{"EVAL_1"}, EvalVersions: []string{"0123abcd"}, OutcomeIDs: []string{"unlabeled"},
		Query: "the agent did not confirm", IncludeUnpatterned: true,
	}}
	require.NoError(t, fetchFailurePatterns(context.Background(), client, "p1", r, false))

	assert.Equal(t, url.Values{
		"evalIds": {"EVAL_1"}, "evalVersions": {"0123abcd"}, "outcomeIds": {""},
		"query": {"the agent did not confirm"}, "includeUnpatterned": {"true"},
	}, *query)
	for _, want := range []string{"Booking", "Did not confirm the date", "agent", "12 (+3)", "Question does not fit the call", "eval", "yes", "Judging"} {
		assert.Contains(t, stdout.String(), want)
	}
	assert.Contains(t, stderr.String(), "20 failures in the range, 15 in the period before")
	assert.Contains(t, stderr.String(), "2 failures have no pattern yet")
	assert.Contains(t, stderr.String(), "count only the closest matches")
}

// TestFetchFailurePatternsByCause checks --cause keeps only the patterns that
// blame it, and drops a category left with none, in the table and in --json.
func TestFetchFailurePatternsByCause(t *testing.T) {
	client, query := projectAPI(t, "/v0/projects/p1/failure-patterns", http.StatusOK, failurePatternsBody)
	stdout, stderr := captureOut(t)
	r := failurePatternRead{cause: oapi.FAILURECAUSEAGENT}
	require.NoError(t, fetchFailurePatterns(context.Background(), client, "p1", r, false))

	assert.Equal(t, url.Values{}, *query, "the API has no cause filter")
	assert.Contains(t, stdout.String(), "Did not confirm the date")
	assert.NotContains(t, stdout.String(), "Question does not fit the call")
	assert.NotContains(t, stdout.String(), "Judging")
	assert.NotContains(t, stderr.String(), "no pattern yet", "only --include-unpatterned prints the count")

	client, _ = projectAPI(t, "/v0/projects/p1/failure-patterns", http.StatusOK, failurePatternsBody)
	stdout, _ = captureOut(t)
	r.cause = oapi.FAILURECAUSEEVAL
	require.NoError(t, fetchFailurePatterns(context.Background(), client, "p1", r, true))
	var resp oapi.LivekitPublicapiObservabilityV1FailurePatternsListResponse
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &resp))
	require.Len(t, *resp.Items, 2)
	assert.Len(t, *(*resp.Items)[0].Patterns, 1)
	assert.Equal(t, "c2", *(*(*resp.Items)[0].Patterns)[0].Id)
}

func TestEmptyFailurePatternsReason(t *testing.T) {
	tests := []struct {
		name        string
		r           failurePatternRead
		unpatterned *string
		want        string
	}{
		{name: "cause", r: failurePatternRead{cause: oapi.FAILURECAUSEEVAL}, want: "No failure patterns in the range blame the eval"},
		{name: "cause with unpatterned", r: failurePatternRead{cause: oapi.FAILURECAUSEEVAL,
			FailurePatternOptions: public.FailurePatternOptions{IncludeUnpatterned: true}}, unpatterned: ptrTo("2"),
			want: "No failure patterns in the range blame the eval; 2 failures have no pattern yet"},
		{name: "filters with unpatterned", r: failurePatternRead{FailurePatternOptions: public.FailurePatternOptions{
			Query: "date", IncludeUnpatterned: true}}, unpatterned: ptrTo("2"),
			want: "No failure patterns in the range match the filters; 2 failures have no pattern yet"},
		{name: "filters", r: failurePatternRead{FailurePatternOptions: public.FailurePatternOptions{Query: "date"}},
			want: "No failure patterns in the range match the filters"},
		{name: "in no pattern yet", r: failurePatternRead{defaultRange: true}, unpatterned: ptrTo("3"),
			want: "No failure patterns in the range yet: 3 failures have no pattern"},
		{name: "default range", r: failurePatternRead{defaultRange: true}, unpatterned: ptrTo("0"),
			want: "No failure patterns in the last 7 days"},
		{name: "explicit range", want: "No failure patterns in the range"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Contains(t, emptyFailurePatternsReason(tt.r, tt.unpatterned), tt.want)
		})
	}
}

func TestFetchFailurePatternsEmpty(t *testing.T) {
	client, _ := projectAPI(t, "/v0/projects/p1/failure-patterns", http.StatusOK, `{"unpatterned":{}}`)
	stdout, stderr := captureOut(t)
	require.NoError(t, fetchFailurePatterns(context.Background(), client, "p1", failurePatternRead{defaultRange: true}, false))
	assert.Empty(t, stdout.String())
	assert.Contains(t, stderr.String(), "No failure patterns in the last 7 days")
}

// TestFetchFailurePatternsNeedsAdmin checks a 403 says the read needs a
// project admin.
func TestFetchFailurePatternsNeedsAdmin(t *testing.T) {
	client, _ := projectAPI(t, "/v0/projects/p1/failure-patterns", http.StatusForbidden, `{"code":7,"message":"not authorized"}`)
	err := fetchFailurePatterns(context.Background(), client, "p1", failurePatternRead{}, false)
	require.ErrorContains(t, err, "reading a project's failure patterns requires being a project admin")
}

func TestFetchSessionEvals(t *testing.T) {
	const body = `{"evals":[{"evalId":"EVAL_1","evalName":"resolved","jobId":"AJ_1","agentName":"support","evalRevision":3,` +
		`"verdict":"EVAL_VERDICT_FAIL","score":0.5,"passThreshold":0.7,"criteria":[` +
		`{"criterionId":"resolved","kind":"yes_no","verdict":"EVAL_VERDICT_FAIL","answer":"no","pointsPossible":2,"pointsEarned":0,` +
		`"judges":[{"index":0,"outcome":"answered","answer":"no"},{"index":1,"outcome":"refused"}],` +
		`"failureReason":"The agent never confirmed the refund.","failureExcerpt":"user: so is it done?"},` +
		`{"criterionId":"polite","parentId":"resolved","depth":1,"kind":"rule","verdict":"EVAL_VERDICT_PASS","pointsPossible":1,"pointsEarned":1}]}],` +
		`"labels":[{"jobId":"AJ_1","agentName":"support","intentId":"LBL_1","intentName":"billing","outcomeId":"other"}]}`
	client, _ := projectAPI(t, "/v0/projects/p1/sessions/RM_1/evals", http.StatusOK, body)
	stdout, _ := captureOut(t)

	require.NoError(t, fetchSessionEvals(context.Background(), client, "p1", "RM_1", struct{}{}, false))

	for _, want := range []string{
		"resolved (EVAL_1, revision 3) on support, job AJ_1: FAIL 0.50 (passes at 0.70)",
		"0/2", "no, refused", "  polite", "1/1",
		"resolved failed:\n  The agent never confirmed the refund.\n  > user: so is it done?",
		"billing (LBL_1)", "(other)",
	} {
		assert.Contains(t, stdout.String(), want)
	}
}

// TestFetchSessionEvalsWrapsFailure checks a long failure reason and its
// excerpt wrap under the criterion, the excerpt quoted as written, a heading
// with no agent name leaves out "on", and a blank line ends each eval's block.
func TestFetchSessionEvalsWrapsFailure(t *testing.T) {
	const body = `{"evals":[{"evalId":"EVAL_1","evalName":"off topic","jobId":"AJ_1","evalRevision":1,"verdict":"EVAL_VERDICT_FAIL",` +
		`"criteria":[{"criterionId":"declined","kind":"yes_no","verdict":"EVAL_VERDICT_FAIL",` +
		`"failureReason":"The agent helped the caller with their calendar and schedule instead of declining the off-topic request.",` +
		`"failureExcerpt":"assistant: <expr label=\"happy\"/> I can help you manage your schedule, answer questions, or just chat."}]},` +
		`{"evalId":"EVAL_2","evalName":"latency","jobId":"AJ_1","evalRevision":1,"verdict":"EVAL_VERDICT_PASS"}]}`
	client, _ := projectAPI(t, "/v0/projects/p1/sessions/RM_1/evals", http.StatusOK, body)
	stdout, _ := captureOut(t)

	require.NoError(t, fetchSessionEvals(context.Background(), client, "p1", "RM_1", struct{}{}, false))

	out := stdout.String()
	assert.Contains(t, out, "off topic (EVAL_1, revision 1), job AJ_1: FAIL")
	assert.Contains(t, out, "declined failed:\n"+
		"  The agent helped the caller with their calendar and schedule instead of\n"+
		"  declining the off-topic request.\n"+
		"  > assistant: <expr label=\"happy\"/> I can help you manage your schedule, answer\n"+
		"  > questions, or just chat.\n\nlatency (EVAL_2, revision 1), job AJ_1: PASS\n")
}

func TestFetchSessionEvalsNotScoredYet(t *testing.T) {
	client, _ := projectAPI(t, "/v0/projects/p1/sessions/RM_1/evals", http.StatusOK, `{}`)
	stdout, stderr := captureOut(t)
	require.NoError(t, fetchSessionEvals(context.Background(), client, "p1", "RM_1", struct{}{}, false))
	assert.Empty(t, stdout.String())
	assert.Contains(t, stderr.String(), "LiveKit hasn't scored or labeled session RM_1")
}

func TestFetchSessionEvalsErrors(t *testing.T) {
	client, _ := projectAPI(t, "/v0/projects/p1/sessions/RM_X/evals", http.StatusNotFound, `{"code":5,"message":"session not found"}`)
	err := fetchSessionEvals(context.Background(), client, "p1", "RM_X", struct{}{}, false)
	require.ErrorContains(t, err, "no session RM_X in project p1")

	client, _ = projectAPI(t, "/v0/projects/p1/sessions/RM_1/evals", http.StatusForbidden, `{"code":7,"message":"not authorized"}`)
	err = fetchSessionEvals(context.Background(), client, "p1", "RM_1", struct{}{}, false)
	require.ErrorContains(t, err, "reading a session's eval results requires being a project admin")
}
