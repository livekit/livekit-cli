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
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v2/pkg/public"
)

// evalAPI starts a stand-in Public API that answers each "METHOD PATH" in
// routes with its status and body, and records the body of each request it
// answers, by "METHOD PATH". Any other request gets 404.
func evalAPI(t *testing.T, routes map[string]struct {
	status int
	body   string
}) (*public.Client, map[string]string) {
	t.Helper()
	sent := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.Path
		route, ok := routes[key]
		if !ok {
			http.NotFound(w, r)
			return
		}
		b, _ := io.ReadAll(r.Body)
		sent[key] = string(b)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(route.status)
		_, _ = w.Write([]byte(route.body))
	}))
	t.Cleanup(srv.Close)
	client, err := public.New(srv.URL, "sekret")
	require.NoError(t, err)
	return client, sent
}

type route = struct {
	status int
	body   string
}

func TestAgentEvalWriteCommands(t *testing.T) {
	evalCmd := findCommandByName(findCommandByName(AgentCommands, "agent").Commands, "eval")
	for _, name := range []string{"validate", "create", "update", "save", "discard", "publish", "rollback", "delete", "undelete"} {
		require.NotNil(t, findCommandByName(evalCmd.Commands, name), "'agent eval %s' must exist", name)
	}
	require.NotNil(t, findCommandByName(findCommandByName(evalCmd.Commands, "defaults").Commands, "set"))
	labelCmd := findCommandByName(evalCmd.Commands, "label")
	for _, name := range []string{"create", "update", "delete", "undelete"} {
		require.NotNil(t, findCommandByName(labelCmd.Commands, name), "'agent eval label %s' must exist", name)
	}
	require.NotNil(t, findCommandByName(findCommandByName(labelCmd.Commands, "settings").Commands, "set"))
}

func TestReadDefinitionFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		return path
	}

	got, err := readDefinitionFile(write("ok.json", "\n{\"pass_threshold\": 0.7}\n"))
	require.NoError(t, err)
	assert.JSONEq(t, `{"pass_threshold":0.7}`, string(got))

	_, err = readDefinitionFile(write("bad.json", "{\n  \"a\": 1,\n  \"b\" 2\n}"))
	require.ErrorContains(t, err, "isn't valid JSON")
	require.ErrorContains(t, err, "line 3, column 7")

	_, err = readDefinitionFile(write("list.json", `[1, 2]`))
	require.ErrorContains(t, err, "must hold a JSON object")

	_, err = readDefinitionFile(write("null.json", `null`))
	require.ErrorContains(t, err, "must hold a JSON object")

	_, err = readDefinitionFile(write("whole.json", `{"eval":{"evalId":"EVAL_1"},"draft":{"definition":{}}}`))
	require.ErrorContains(t, err, "holds a whole --json response")

	_, err = readDefinitionFile(filepath.Join(dir, "missing.json"))
	require.Error(t, err)
}

// TestValidateEvalFailsOnViolations checks validate prints each violation and
// fails, so a script can gate on it.
func TestValidateEvalFailsOnViolations(t *testing.T) {
	client, _ := evalAPI(t, map[string]route{
		"POST /v0/projects/p1/evals:validate": {200, `{"definition":{},"violations":[{"path":"criteria[0].question","message":"is required"}]}`},
	})
	stdout, _ := captureOut(t)
	err := validateEval(context.Background(), client, "p1", json.RawMessage(`{}`), false)
	require.ErrorContains(t, err, "the definition has 1 violation(s)")
	assert.Equal(t, "criteria[0].question: is required\n", stdout.String())
}

func TestValidateEvalValid(t *testing.T) {
	client, _ := evalAPI(t, map[string]route{"POST /v0/projects/p1/evals:validate": {200, `{"definition":{"a":1}}`}})
	stdout, stderr := captureOut(t)
	require.NoError(t, validateEval(context.Background(), client, "p1", json.RawMessage(`{"a":1}`), true))
	assert.JSONEq(t, `{"definition":{"a":1},"violations":[]}`, stdout.String())
	assert.Empty(t, stderr.String())
}

// TestSaveEvalDraftSendsTheGivenEtag checks save sends the --etag it was
// given, reads nothing first, and prints the new draftEtag for the next change.
func TestSaveEvalDraftSendsTheGivenEtag(t *testing.T) {
	client, sent := evalAPI(t, map[string]route{
		"GET /v0/projects/p1/evals/EVAL_1":       {200, `{"eval":{"evalId":"EVAL_1"},"draft":{"draftEtag":"e1","definition":{}}}`},
		"PUT /v0/projects/p1/evals/EVAL_1/draft": {200, `{"draft":{"draftEtag":"e2"}}`},
	})
	_, stderr := captureOut(t)
	require.NoError(t, saveEvalDraft(context.Background(), client, "p1", "EVAL_1", evalSave{definition: json.RawMessage(`{"a":1}`), etag: "e1"}, false))
	assert.JSONEq(t, `{"definition":{"a":1},"draftEtag":"e1"}`, sent["PUT /v0/projects/p1/evals/EVAL_1/draft"])
	assert.NotContains(t, sent, "GET /v0/projects/p1/evals/EVAL_1")
	assert.Contains(t, stderr.String(), "Saved the draft of eval EVAL_1, draftEtag e2")
}

// TestSaveEvalDraftWithoutEtag checks save without --etag sends no etag, so
// the API refuses to replace a draft that the caller didn't read, and the
// error says how to get its draftEtag.
func TestSaveEvalDraftWithoutEtag(t *testing.T) {
	client, sent := evalAPI(t, map[string]route{
		"PUT /v0/projects/p1/evals/EVAL_1/draft": {409, `{"code":10,"message":"the draft changed"}`},
	})
	err := saveEvalDraft(context.Background(), client, "p1", "EVAL_1", evalSave{definition: json.RawMessage(`{}`)}, false)
	require.ErrorContains(t, err, "without --etag, the eval must have no draft")
	require.ErrorContains(t, err, "lk agent eval get EVAL_1 --draft --json")
	assert.JSONEq(t, `{"definition":{}}`, sent["PUT /v0/projects/p1/evals/EVAL_1/draft"])
}

// TestEtagRequiredWithYes checks publish and discard refuse --yes without
// --etag, so a script acts only on the draft it read.
func TestEtagRequiredWithYes(t *testing.T) {
	flags := func() []cli.Flag { return []cli.Flag{draftEtagFlag(), &cli.BoolFlag{Name: "yes"}} }
	_, err := cmdOptions(t, flags(), evalDiscardOptions, "--yes")
	require.ErrorContains(t, err, "--yes needs --etag")
	_, err = cmdOptions(t, append(flags(), &cli.StringFlag{Name: "message"}, &cli.BoolFlag{Name: "allow-stale-base"}), evalPublishOptions, "--yes")
	require.ErrorContains(t, err, "--yes needs --etag")

	got, err := cmdOptions(t, flags(), evalDiscardOptions, "--yes", "--etag", "e1")
	require.NoError(t, err)
	assert.Equal(t, evalDiscard{etag: "e1", yes: true}, got)
	_, err = cmdOptions(t, flags(), evalDiscardOptions)
	require.NoError(t, err)
}

func TestDraftChange(t *testing.T) {
	var draft public.EvalDraft
	require.NoError(t, json.Unmarshal([]byte(`{"updatedAt":"2026-12-01T15:00:00Z","updatedBy":"u_2"}`), &draft))
	assert.Contains(t, draftChange(&draft), ", by u_2.")
	assert.True(t, strings.HasPrefix(draftChange(&draft), "The draft last changed 2026-12-01"))
}

// TestPublishNeedsYes checks publish, which makes LiveKit judge sessions,
// refuses to run unasked where it can't ask, names --etag as well as --yes,
// which requireEtagWithYes needs with it, and sends nothing.
func TestPublishNeedsYes(t *testing.T) {
	client, sent := evalAPI(t, map[string]route{
		"GET /v0/projects/p1/evals/EVAL_1":                {200, `{"eval":{"evalId":"EVAL_1","name":"resolved","publishedRevision":2},"draft":{"draftEtag":"e1"}}`},
		"POST /v0/projects/p1/evals/EVAL_1/draft:publish": {200, `{"eval":{"evalId":"EVAL_1"},"revision":{"revision":3}}`},
	})
	err := publishEvalDraft(context.Background(), client, "p1", "EVAL_1", evalPublish{}, false)
	require.EqualError(t, err, "publishing EVAL_1 makes LiveKit score live sessions with it; "+
		"re-run with --yes and --etag, the draftEtag of the draft you read, as `get --draft --json` prints it")
	assert.NotContains(t, sent, "POST /v0/projects/p1/evals/EVAL_1/draft:publish")

	_, stderr := captureOut(t)
	require.NoError(t, publishEvalDraft(context.Background(), client, "p1", "EVAL_1", evalPublish{yes: true}, false))
	assert.JSONEq(t, `{"draftEtag":"e1"}`, sent["POST /v0/projects/p1/evals/EVAL_1/draft:publish"])
	assert.Contains(t, stderr.String(), "Published eval EVAL_1 as revision 3")
}

// TestDiscardNeedsYes checks discard refuses to run unasked where it can't
// ask, names --etag as well as --yes, and sends nothing.
func TestDiscardNeedsYes(t *testing.T) {
	client, sent := evalAPI(t, map[string]route{
		"GET /v0/projects/p1/evals/EVAL_1":          {200, `{"eval":{"evalId":"EVAL_1","name":"resolved","publishedRevision":2},"draft":{"draftEtag":"e1"}}`},
		"DELETE /v0/projects/p1/evals/EVAL_1/draft": {200, `{}`},
	})
	err := discardEvalDraft(context.Background(), client, "p1", "EVAL_1", evalDiscard{}, false)
	require.EqualError(t, err, "discarding the draft of EVAL_1 loses it; "+
		"re-run with --yes and --etag, the draftEtag of the draft you read, as `get --draft --json` prints it")
	assert.NotContains(t, sent, "DELETE /v0/projects/p1/evals/EVAL_1/draft")
}

func TestPublishStaleBase(t *testing.T) {
	client, _ := evalAPI(t, map[string]route{
		"GET /v0/projects/p1/evals/EVAL_1":                {200, `{"eval":{"evalId":"EVAL_1","publishedRevision":3},"draft":{"draftEtag":"e1","baseRevision":2}}`},
		"POST /v0/projects/p1/evals/EVAL_1/draft:publish": {400, `{"code":9,"message":"the live revision changed after the draft was opened"}`},
	})
	err := publishEvalDraft(context.Background(), client, "p1", "EVAL_1", evalPublish{yes: true}, false)
	require.ErrorContains(t, err, "lk agent eval diff EVAL_1 --from 3 --to draft")
	require.ErrorContains(t, err, "--allow-stale-base")
}

// TestPublishOtherPrecondition checks a FailedPrecondition that isn't a stale
// base, such as a deleted eval, doesn't point at --allow-stale-base.
func TestPublishOtherPrecondition(t *testing.T) {
	client, _ := evalAPI(t, map[string]route{
		"GET /v0/projects/p1/evals/EVAL_1":                {200, `{"eval":{"evalId":"EVAL_1","publishedRevision":2},"draft":{"draftEtag":"e1","baseRevision":2}}`},
		"POST /v0/projects/p1/evals/EVAL_1/draft:publish": {400, `{"code":9,"message":"the eval is deleted"}`},
	})
	err := publishEvalDraft(context.Background(), client, "p1", "EVAL_1", evalPublish{yes: true}, false)
	require.ErrorContains(t, err, "the eval is deleted")
	assert.NotContains(t, err.Error(), "--allow-stale-base")
}

// TestCreateEvalUnknownProject checks a NotFound on create, which can only be
// about the project, doesn't name an empty eval.
func TestCreateEvalUnknownProject(t *testing.T) {
	client, _ := evalAPI(t, map[string]route{"POST /v0/projects/p1/evals": {404, `{"code":5,"message":"project not found"}`}})
	err := createEval(context.Background(), client, "p1", evalCreate{name: "x", definition: json.RawMessage(`{}`)}, false)
	require.ErrorContains(t, err, "project not found")
	assert.NotContains(t, err.Error(), "(eval  in project")
}

// TestPublishListsViolations checks a refused draft names each field.
func TestPublishListsViolations(t *testing.T) {
	client, _ := evalAPI(t, map[string]route{
		"GET /v0/projects/p1/evals/EVAL_1": {200, `{"eval":{"evalId":"EVAL_1"},"draft":{"draftEtag":"e1"}}`},
		"POST /v0/projects/p1/evals/EVAL_1/draft:publish": {400, `{"code":3,"message":"the draft is not complete","details":[` +
			`{"@type":"type.googleapis.com/google.rpc.BadRequest","fieldViolations":[{"field":"criteria[0].question","description":"is required"}]}]}`},
	})
	err := publishEvalDraft(context.Background(), client, "p1", "EVAL_1", evalPublish{yes: true}, false)
	require.EqualError(t, err, "the draft is not complete\n  criteria[0].question: is required")
}

func TestPublishWithoutADraft(t *testing.T) {
	client, _ := evalAPI(t, map[string]route{
		"GET /v0/projects/p1/evals/EVAL_1": {200, `{"eval":{"evalId":"EVAL_1","publishedRevision":2},"revision":{"revision":2}}`},
	})
	// The draft read and the live read share a path; a 200 with a revision
	// and no draft stands for an eval with no draft.
	err := publishEvalDraft(context.Background(), client, "p1", "EVAL_1", evalPublish{yes: true}, false)
	require.ErrorContains(t, err, "has no draft to publish")
}

func TestRollbackEval(t *testing.T) {
	client, sent := evalAPI(t, map[string]route{
		"POST /v0/projects/p1/evals/EVAL_1:rollback": {200, `{"eval":{"evalId":"EVAL_1"},"revision":{"revision":5,"restoredFrom":2}}`},
	})
	err := rollbackEval(context.Background(), client, "p1", "EVAL_1", evalRollback{revision: 2}, false)
	require.ErrorContains(t, err, "re-run with --yes")

	_, stderr := captureOut(t)
	require.NoError(t, rollbackEval(context.Background(), client, "p1", "EVAL_1", evalRollback{revision: 2, message: "undo", yes: true}, false))
	assert.JSONEq(t, `{"revision":2,"message":"undo"}`, sent["POST /v0/projects/p1/evals/EVAL_1:rollback"])
	assert.Contains(t, stderr.String(), "revision 5, a copy of revision 2, is live")
}

func TestDeleteEvalNeedsWrite(t *testing.T) {
	client, _ := evalAPI(t, map[string]route{"DELETE /v0/projects/p1/evals/EVAL_1": {403, `{"code":7,"message":"not authorized"}`}})
	err := deleteEval(context.Background(), client, "p1", "EVAL_1", struct{}{}, false)
	require.ErrorContains(t, err, "changing a project's evals requires the WRITE role")
}

func TestCreateEvalOptions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eval.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"criteria":[]}`), 0o600))
	got, err := cmdOptions(t, evalCreateFlags(), evalCreateOptions, "--name", " resolved ", "--file", path)
	require.NoError(t, err)
	assert.Equal(t, "resolved", got.name)
	assert.JSONEq(t, `{"criteria":[]}`, string(got.definition))
}

func TestLabelUpdateOptions(t *testing.T) {
	got, err := cmdOptions(t, labelUpdateFlags(), labelUpdateOptions, "--all-agents")
	require.NoError(t, err)
	require.NotNil(t, got.Agents)
	assert.Empty(t, *got.Agents)
}

func TestCreateSessionLabelNeedsYes(t *testing.T) {
	client, sent := evalAPI(t, map[string]route{"POST /v0/projects/p1/session-labels": {200, `{"label":{"labelId":"LBL_1"}}`}})
	l := labelCreate{SessionLabelCreate: public.SessionLabelCreate{Kind: "intent", Name: "billing", Description: "Billing questions"}}
	err := createSessionLabel(context.Background(), client, "p1", l, false)
	require.ErrorContains(t, err, `creating the intent label "billing" makes LiveKit label sessions with an LLM; re-run with --yes`)
	assert.Empty(t, sent)

	l.yes = true
	_, stderr := captureOut(t)
	require.NoError(t, createSessionLabel(context.Background(), client, "p1", l, false))
	assert.Contains(t, stderr.String(), "Created the intent label LBL_1 (billing)")
}

func TestDeleteSessionLabelWarnsAboutEvals(t *testing.T) {
	client, _ := evalAPI(t, map[string]route{
		"DELETE /v0/projects/p1/session-labels/LBL_1": {200, `{"label":{"labelId":"LBL_1"},"referencingEvals":[{"evalId":"EVAL_1","name":"resolved"}]}`},
	})
	_, stderr := captureOut(t)
	require.NoError(t, deleteSessionLabel(context.Background(), client, "p1", "LBL_1", struct{}{}, false))
	assert.Contains(t, stderr.String(), "Deleted label LBL_1")
	assert.Contains(t, stderr.String(), "These evals still run only on sessions with the label, so fix them: resolved (EVAL_1)")
}

// TestSetSessionLabelSettingsKeepsTheRest checks set sends every setting, the
// ones it wasn't asked to change at their current values, since the API
// resets a setting left out.
func TestSetSessionLabelSettingsKeepsTheRest(t *testing.T) {
	client, sent := evalAPI(t, map[string]route{
		"GET /v0/projects/p1/session-label-settings": {200, `{"settings":{"confidenceThreshold":0.7,"minDuration":"30s","minUserTurns":2,"tagsNone":["test"],"updatedBy":"u_1"}}`},
		"PUT /v0/projects/p1/session-label-settings": {200, `{"settings":{"confidenceThreshold":0.9,"minUserTurns":2,"tagsNone":["test"]}}`},
	})
	change, err := cmdOptions(t, labelSettingsFlags(), labelSettingsOptions, "--confidence-threshold", "0.9", "--min-duration", "none")
	require.NoError(t, err)

	captureOut(t)
	require.NoError(t, setSessionLabelSettings(context.Background(), client, "p1", change, false))
	assert.JSONEq(t, `{"settings":{"confidenceThreshold":0.9,"minUserTurns":2,"tagsNone":["test"]}}`,
		sent["PUT /v0/projects/p1/session-label-settings"])
}

func TestLabelSettingsOptionsRefusals(t *testing.T) {
	_, err := cmdOptions(t, labelSettingsFlags(), labelSettingsOptions)
	require.ErrorContains(t, err, "nothing to change")
	_, err = cmdOptions(t, labelSettingsFlags(), labelSettingsOptions, "--confidence-threshold", "1.5")
	require.ErrorContains(t, err, "above 0 and at most 1")
	_, err = cmdOptions(t, labelSettingsFlags(), labelSettingsOptions, "--skip-tag", "a", "--no-skip-tags")
	require.ErrorContains(t, err, "can't be used with --no-skip-tags")
}
