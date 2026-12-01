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

package public

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
)

// sentRequest is what a stand-in Public API received.
type sentRequest struct {
	method, path, query, body string
}

// bodyServer starts a stand-in Public API that answers every request with
// status and body, recording the request's method, path, query and body.
func bodyServer(t *testing.T, status int, body string) (*Client, *sentRequest) {
	t.Helper()
	got := &sentRequest{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*got = sentRequest{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery, body: string(b)}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "sekret")
	require.NoError(t, err)
	return c, got
}

// definition has a property no generated type knows, and a pass_threshold a
// float32 would change, so a test sees whether it went through verbatim.
const definition = `{"pass_threshold":0.7,"criteria":[{"id":"resolved","type":"yes_no"}],"future_field":{"a":1}}`

func TestValidateEval(t *testing.T) {
	c, got := bodyServer(t, http.StatusOK,
		`{"definition":{"pass_threshold":0.7,"judge":{"model":"openai/gpt-5-mini"}},"violations":[{"path":"criteria[0].question","message":"is required"}]}`)

	v, err := c.ValidateEval(context.Background(), "p1", json.RawMessage(definition))
	require.NoError(t, err)

	assert.Equal(t, http.MethodPost, got.method)
	assert.Equal(t, "/v0/projects/p1/evals:validate", got.path)
	assert.JSONEq(t, `{"definition":`+definition+`}`, got.body)
	assert.JSONEq(t, `{"pass_threshold":0.7,"judge":{"model":"openai/gpt-5-mini"}}`, string(v.Definition))
	require.Len(t, v.Violations, 1)
	assert.Equal(t, "criteria[0].question", *v.Violations[0].Path)
}

func TestCreateEval(t *testing.T) {
	c, got := bodyServer(t, http.StatusOK, `{"eval":{"evalId":"EVAL_1","name":"resolved"},"draft":{"draftEtag":"e1","definition":`+definition+`}}`)

	e, err := c.CreateEval(context.Background(), "p1", "resolved", "", json.RawMessage(definition))
	require.NoError(t, err)

	assert.Equal(t, http.MethodPost, got.method)
	assert.Equal(t, "/v0/projects/p1/evals", got.path)
	assert.JSONEq(t, `{"name":"resolved","definition":`+definition+`}`, got.body)
	assert.Equal(t, "EVAL_1", *e.Eval.EvalId)
	require.NotNil(t, e.Draft)
	assert.JSONEq(t, definition, string(e.Draft.Definition))
}

func TestUpdateEval(t *testing.T) {
	c, got := bodyServer(t, http.StatusOK, `{"eval":{"evalId":"EVAL_1","name":"renamed"}}`)
	e, err := c.UpdateEval(context.Background(), "p1", "EVAL_1", ptr("renamed"), nil)
	require.NoError(t, err)
	assert.Equal(t, http.MethodPatch, got.method)
	assert.JSONEq(t, `{"name":"renamed"}`, got.body)
	assert.Equal(t, "renamed", *e.Name)

	_, err = c.UpdateEval(context.Background(), "p1", "EVAL_1", nil, nil)
	require.ErrorContains(t, err, "nothing to change")
}

func TestSaveEvalDraft(t *testing.T) {
	for _, etag := range []string{"", "e1"} {
		c, got := bodyServer(t, http.StatusOK, `{"draft":{"draftEtag":"e2","definition":`+definition+`}}`)

		d, err := c.SaveEvalDraft(context.Background(), "p1", "EVAL_1", json.RawMessage(definition), etag)
		require.NoError(t, err)

		assert.Equal(t, http.MethodPut, got.method)
		assert.Equal(t, "/v0/projects/p1/evals/EVAL_1/draft", got.path)
		want := `{"definition":` + definition + `}`
		if etag != "" {
			want = `{"definition":` + definition + `,"draftEtag":"e1"}`
		}
		assert.JSONEq(t, want, got.body)
		assert.Equal(t, "e2", *d.DraftEtag)
	}
}

func TestDiscardEvalDraft(t *testing.T) {
	c, got := bodyServer(t, http.StatusOK, `{}`)
	require.NoError(t, c.DiscardEvalDraft(context.Background(), "p1", "EVAL_1", "e1"))
	assert.Equal(t, http.MethodDelete, got.method)
	assert.Equal(t, "/v0/projects/p1/evals/EVAL_1/draft", got.path)
	assert.Equal(t, "draftEtag=e1", got.query)
}

func TestPublishEvalDraft(t *testing.T) {
	c, got := bodyServer(t, http.StatusOK, `{"eval":{"evalId":"EVAL_1","publishedRevision":3},"revision":{"revision":3,"definition":`+definition+`}}`)

	e, err := c.PublishEvalDraft(context.Background(), "p1", "EVAL_1", EvalPublishOptions{Etag: "e1", Message: "stricter", AllowStaleBase: true})
	require.NoError(t, err)

	assert.Equal(t, http.MethodPost, got.method)
	assert.Equal(t, "/v0/projects/p1/evals/EVAL_1/draft:publish", got.path)
	assert.JSONEq(t, `{"draftEtag":"e1","message":"stricter","allowStaleBase":true}`, got.body)
	require.NotNil(t, e.Revision)
	assert.Equal(t, 3, *e.Revision.Revision)
}

// TestPublishEvalDraftErrors checks the API's error codes reach a caller:
// Aborted for a stale etag, FailedPrecondition for a stale base revision.
func TestPublishEvalDraftErrors(t *testing.T) {
	c, _ := bodyServer(t, http.StatusConflict, `{"code":10,"message":"the draft changed"}`)
	_, err := c.PublishEvalDraft(context.Background(), "p1", "EVAL_1", EvalPublishOptions{})
	assert.True(t, IsAborted(err))
	assert.False(t, IsFailedPrecondition(err))

	c, _ = bodyServer(t, http.StatusBadRequest, `{"code":9,"message":"the live revision changed"}`)
	_, err = c.PublishEvalDraft(context.Background(), "p1", "EVAL_1", EvalPublishOptions{})
	assert.True(t, IsFailedPrecondition(err))
	assert.False(t, IsAborted(err))
}

func TestRollbackEval(t *testing.T) {
	c, got := bodyServer(t, http.StatusOK, `{"eval":{"evalId":"EVAL_1"},"revision":{"revision":4,"restoredFrom":2}}`)
	e, err := c.RollbackEval(context.Background(), "p1", "EVAL_1", 2, "undo")
	require.NoError(t, err)
	assert.Equal(t, "/v0/projects/p1/evals/EVAL_1:rollback", got.path)
	assert.JSONEq(t, `{"revision":2,"message":"undo"}`, got.body)
	assert.Equal(t, 2, *e.Revision.RestoredFrom)

	noReq, called := noRequestServer(t)
	_, err = noReq.RollbackEval(context.Background(), "p1", "EVAL_1", 0, "")
	require.ErrorContains(t, err, "must be 1 or more")
	assert.False(t, *called)
}

func TestDeleteAndUndeleteEval(t *testing.T) {
	c, got := bodyServer(t, http.StatusOK, `{"eval":{"evalId":"EVAL_1","active":false}}`)
	e, err := c.DeleteEval(context.Background(), "p1", "EVAL_1")
	require.NoError(t, err)
	assert.Equal(t, http.MethodDelete, got.method)
	assert.False(t, *e.Active)

	c, got = bodyServer(t, http.StatusOK, `{"eval":{"evalId":"EVAL_1","active":true}}`)
	e, err = c.UndeleteEval(context.Background(), "p1", "EVAL_1")
	require.NoError(t, err)
	assert.Equal(t, "/v0/projects/p1/evals/EVAL_1:undelete", got.path)
	assert.True(t, *e.Active)
}

func TestUpdateEvalDefaults(t *testing.T) {
	const defaults = `{"panel":{"members":["openai/gpt-5-mini"]},"future_field":true}`
	c, got := bodyServer(t, http.StatusOK, `{"defaults":{"definition":`+defaults+`}}`)
	d, err := c.UpdateEvalDefaults(context.Background(), "p1", json.RawMessage(defaults))
	require.NoError(t, err)
	assert.Equal(t, http.MethodPut, got.method)
	assert.Equal(t, "/v0/projects/p1/eval-defaults", got.path)
	assert.JSONEq(t, `{"definition":`+defaults+`}`, got.body)
	assert.JSONEq(t, defaults, string(d.Defaults.Definition))
}

func TestCreateSessionLabel(t *testing.T) {
	c, got := bodyServer(t, http.StatusOK, `{"label":{"labelId":"LBL_1"}}`)
	l, err := c.CreateSessionLabel(context.Background(), "p1", SessionLabelCreate{
		Kind: "outcome", Name: "refund given", Description: "The agent gave a refund", Agents: []string{" support "}, Rating: "good",
	})
	require.NoError(t, err)
	assert.Equal(t, "/v0/projects/p1/session-labels", got.path)
	assert.JSONEq(t, `{"kind":"SESSION_LABEL_KIND_OUTCOME","name":"refund given","description":"The agent gave a refund",`+
		`"agents":["support"],"rating":"SESSION_LABEL_RATING_GOOD"}`, got.body)
	assert.Equal(t, "LBL_1", *l.LabelId)

	for _, bad := range []struct {
		l       SessionLabelCreate
		wantErr string
	}{
		{SessionLabelCreate{Kind: "topic"}, `invalid label kind "topic"`},
		{SessionLabelCreate{Kind: "intent", Rating: "good"}, "only an outcome has a rating"},
		{SessionLabelCreate{Kind: "outcome", Rating: "great"}, `invalid rating "great"`},
	} {
		require.ErrorContains(t, bad.l.Validate(), bad.wantErr)
	}
}

// TestUpdateSessionLabelAgents checks agents are sent only when changed, and
// an empty list, every agent, is sent as such rather than left out.
func TestUpdateSessionLabelAgents(t *testing.T) {
	tests := []struct {
		name string
		u    SessionLabelUpdate
		want string
	}{
		{name: "description", u: SessionLabelUpdate{Description: ptr("new")}, want: `{"description":"new"}`},
		{name: "every agent", u: SessionLabelUpdate{Agents: &[]string{}}, want: `{"agents":{"names":[]}}`},
		{name: "rating", u: SessionLabelUpdate{Rating: ptr("bad")}, want: `{"rating":"SESSION_LABEL_RATING_BAD"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, got := bodyServer(t, http.StatusOK, `{"label":{"labelId":"LBL_1"}}`)
			_, err := c.UpdateSessionLabel(context.Background(), "p1", "LBL_1", tt.u)
			require.NoError(t, err)
			assert.Equal(t, http.MethodPatch, got.method)
			assert.JSONEq(t, tt.want, got.body)
		})
	}
	require.ErrorContains(t, SessionLabelUpdate{}.Validate(), "nothing to change")
}

func TestDeleteSessionLabel(t *testing.T) {
	c, got := bodyServer(t, http.StatusOK, `{"label":{"labelId":"LBL_1","active":false},"referencingEvals":[{"evalId":"EVAL_1","name":"resolved"}]}`)
	resp, err := c.DeleteSessionLabel(context.Background(), "p1", "LBL_1")
	require.NoError(t, err)
	assert.Equal(t, http.MethodDelete, got.method)
	require.Len(t, *resp.ReferencingEvals, 1)
}

// TestUpdateSessionLabelSettings checks the fields the API ignores in a
// request are left out.
func TestUpdateSessionLabelSettings(t *testing.T) {
	c, got := bodyServer(t, http.StatusOK, `{"settings":{"confidenceThreshold":0.8}}`)
	by := "u_1"
	s, err := c.UpdateSessionLabelSettings(context.Background(), "p1", oapi.LivekitPublicapiEvalsV1SessionLabelSettings{
		ConfidenceThreshold: ptr(0.8), MinUserTurns: ptr(2), UpdatedBy: &by,
	})
	require.NoError(t, err)
	assert.Equal(t, http.MethodPut, got.method)
	assert.JSONEq(t, `{"settings":{"confidenceThreshold":0.8,"minUserTurns":2}}`, got.body)
	assert.Equal(t, 0.8, *s.ConfidenceThreshold)
}

func TestFieldViolations(t *testing.T) {
	c, _ := bodyServer(t, http.StatusBadRequest, `{"code":3,"message":"the definition is not valid","details":[`+
		`{"@type":"type.googleapis.com/google.rpc.BadRequest","fieldViolations":[{"field":"criteria[0].question","description":"is required"}]}]}`)
	_, err := c.CreateEval(context.Background(), "p1", "x", "", json.RawMessage(`{}`))
	require.EqualError(t, err, "the definition is not valid")
	assert.Equal(t, []FieldViolation{{Field: "criteria[0].question", Description: "is required"}}, FieldViolations(err))
}
