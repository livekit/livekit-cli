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
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListEvals(t *testing.T) {
	tests := []struct {
		name string
		opts EvalListOptions
		want url.Values
	}{
		{name: "zero options send nothing", want: url.Values{}},
		{
			name: "agent and deleted",
			opts: EvalListOptions{AgentName: " support ", ShowDeleted: true},
			want: url.Values{"agentName": {"support"}, "showDeleted": {"true"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, gotAuth, gotPath, gotQuery := queryServer(t, http.StatusOK,
				`{"items":[{"evalId":"EVAL_1","name":"resolved","publishedRevision":2,"hasDraft":true}],"pageInfo":{}}`)

			evals, err := c.ListEvals(context.Background(), "p1", tt.opts)
			require.NoError(t, err)

			assert.Equal(t, "Bearer sekret", *gotAuth)
			assert.Equal(t, "/v0/projects/p1/evals", *gotPath)
			assert.Equal(t, tt.want, *gotQuery)
			require.Len(t, evals, 1)
			assert.Equal(t, "EVAL_1", *evals[0].EvalId)
			assert.Equal(t, 2, *evals[0].PublishedRevision)
		})
	}
}

// TestGetEvalKeepsTheDefinition checks GetEval sends the version asked for,
// and keeps the definition as the API sent it: a property the generated type
// doesn't know stays, and pass_threshold keeps its digits.
func TestGetEvalKeepsTheDefinition(t *testing.T) {
	const definition = `{"pass_threshold":0.7,"criteria":[{"id":"resolved","type":"yes_no"}],"future_field":{"a":1}}`
	tests := []struct {
		name    string
		version EvalVersion
		body    string
		want    url.Values
		isDraft bool
	}{
		{
			name: "live revision",
			body: `{"eval":{"evalId":"EVAL_1","publishedRevision":3},"revision":{"revision":3,"definition":` + definition +
				`,"resolvedDefinition":` + definition + `}}`,
			want: url.Values{},
		},
		{
			name:    "revision",
			version: EvalVersion{Revision: 2},
			body:    `{"eval":{"evalId":"EVAL_1"},"revision":{"revision":2,"definition":` + definition + `}}`,
			want:    url.Values{"version.revision": {"2"}},
		},
		{
			name:    "draft",
			version: EvalVersion{Draft: true},
			body:    `{"eval":{"evalId":"EVAL_1"},"draft":{"draftEtag":"e1","definition":` + definition + `}}`,
			want:    url.Values{"version.draft": {"true"}},
			isDraft: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _, gotPath, gotQuery := queryServer(t, http.StatusOK, tt.body)

			got, err := c.GetEval(context.Background(), "p1", "EVAL_1", tt.version)
			require.NoError(t, err)

			assert.Equal(t, "/v0/projects/p1/evals/EVAL_1", *gotPath)
			assert.Equal(t, tt.want, *gotQuery)
			assert.Equal(t, "EVAL_1", *got.Eval.EvalId)
			if tt.isDraft {
				require.NotNil(t, got.Draft)
				assert.Nil(t, got.Revision)
				assert.Equal(t, "e1", *got.Draft.DraftEtag)
				assert.JSONEq(t, definition, string(got.Draft.Definition))
				return
			}
			require.NotNil(t, got.Revision)
			assert.JSONEq(t, definition, string(got.Revision.Definition))
		})
	}
}

func TestGetEvalErrors(t *testing.T) {
	c, _, _, _ := queryServer(t, http.StatusNotFound, `{"code":5,"message":"eval not found"}`)
	_, err := c.GetEval(context.Background(), "p1", "EVAL_X", EvalVersion{})
	require.EqualError(t, err, "eval not found")
	assert.True(t, IsNotFound(err))

	c, _, _, _ = queryServer(t, http.StatusOK, `{"eval":{"evalId":"EVAL_1"}}`)
	_, err = c.GetEval(context.Background(), "p1", "EVAL_1", EvalVersion{})
	require.ErrorContains(t, err, "missing draft and revision")
}

func TestParseEvalVersion(t *testing.T) {
	for in, want := range map[string]EvalVersion{"draft": {Draft: true}, "DRAFT": {Draft: true}, " 3 ": {Revision: 3}} {
		got, err := ParseEvalVersion(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for _, in := range []string{"", "0", "-1", "live", "1.5"} {
		_, err := ParseEvalVersion(in)
		require.ErrorContains(t, err, "expected a revision number from 1 or draft", in)
	}
}

func TestListEvalHistory(t *testing.T) {
	c, _, gotPath, gotQuery := queryServer(t, http.StatusOK,
		`{"items":[{"kind":"EVAL_HISTORY_KIND_PUBLISHED","revision":2}],"pageInfo":{"hasMore":true,"nextCursor":"c2"}}`)

	entries, next, err := c.ListEvalHistory(context.Background(), "p1", "EVAL_1", EvalHistoryOptions{
		PageOptions: PageOptions{Limit: 5, Cursor: "c1"},
		Kinds:       []string{"published", "Rolled-Back"},
	})
	require.NoError(t, err)

	assert.Equal(t, "/v0/projects/p1/evals/EVAL_1/history", *gotPath)
	assert.Equal(t, url.Values{
		"page.pageSize": {"5"}, "page.cursor": {"c1"},
		"kinds": {"EVAL_HISTORY_KIND_PUBLISHED", "EVAL_HISTORY_KIND_ROLLED_BACK"},
	}, *gotQuery)
	require.Len(t, entries, 1)
	assert.Equal(t, "c2", next)
}

func TestListEvalHistoryRejectsBadKinds(t *testing.T) {
	opts := EvalHistoryOptions{Kinds: []string{"renamed"}}
	require.ErrorContains(t, opts.Validate(), `invalid history kind "renamed"`)

	c, called := noRequestServer(t)
	_, _, err := c.ListEvalHistory(context.Background(), "p1", "EVAL_1", opts)
	require.Error(t, err)
	assert.False(t, *called, "no request should be sent")
}

func TestDiffEvalRevisions(t *testing.T) {
	c, _, gotPath, gotQuery := queryServer(t, http.StatusOK,
		`{"changes":[{"path":"pass_threshold","kind":"EVAL_FIELD_CHANGE_KIND_CHANGED","oldValue":0.6,"newValue":0.7}]}`)

	changes, err := c.DiffEvalRevisions(context.Background(), "p1", "EVAL_1", EvalVersion{Revision: 2}, EvalVersion{Draft: true})
	require.NoError(t, err)

	assert.Equal(t, "/v0/projects/p1/evals/EVAL_1/diff", *gotPath)
	assert.Equal(t, url.Values{"from.revision": {"2"}, "to.draft": {"true"}}, *gotQuery)
	require.Len(t, changes, 1)
	assert.Equal(t, "pass_threshold", *changes[0].Path)

	noReq, called := noRequestServer(t)
	_, err = noReq.DiffEvalRevisions(context.Background(), "p1", "EVAL_1", EvalVersion{}, EvalVersion{Draft: true})
	require.ErrorContains(t, err, "a diff needs two versions")
	assert.False(t, *called, "no request should be sent")
}

func TestGetEvalDefaultsKeepsTheDefinition(t *testing.T) {
	const definition = `{"panel":{"members":["openai/gpt-5-mini"]},"future_field":true}`
	c, _, gotPath, _ := queryServer(t, http.StatusOK,
		`{"defaults":{"definition":`+definition+`,"updatedBy":"u_1"},"judgeModels":["openai/gpt-5-mini","google/gemini-3-flash"]}`)

	d, err := c.GetEvalDefaults(context.Background(), "p1")
	require.NoError(t, err)

	assert.Equal(t, "/v0/projects/p1/eval-defaults", *gotPath)
	assert.JSONEq(t, definition, string(d.Defaults.Definition))
	assert.Equal(t, "u_1", *d.Defaults.UpdatedBy)
	assert.Equal(t, []string{"openai/gpt-5-mini", "google/gemini-3-flash"}, d.JudgeModels)
}

func TestListSessionLabels(t *testing.T) {
	c, _, gotPath, gotQuery := queryServer(t, http.StatusOK,
		`{"items":[{"labelId":"LBL_1","kind":"SESSION_LABEL_KIND_OUTCOME","name":"refund given","rating":"SESSION_LABEL_RATING_GOOD"}]}`)

	labels, err := c.ListSessionLabels(context.Background(), "p1", SessionLabelListOptions{Kind: "Outcome", ShowDeleted: true})
	require.NoError(t, err)

	assert.Equal(t, "/v0/projects/p1/session-labels", *gotPath)
	assert.Equal(t, url.Values{"kind": {"SESSION_LABEL_KIND_OUTCOME"}, "showDeleted": {"true"}}, *gotQuery)
	require.Len(t, labels, 1)
	assert.Equal(t, "LBL_1", *labels[0].LabelId)

	require.ErrorContains(t, SessionLabelListOptions{Kind: "topic"}.Validate(), `invalid label kind "topic"`)
}

func TestGetSessionLabelSettings(t *testing.T) {
	c, _, gotPath, _ := queryServer(t, http.StatusOK, `{"settings":{"confidenceThreshold":0.7,"minUserTurns":1}}`)
	s, err := c.GetSessionLabelSettings(context.Background(), "p1")
	require.NoError(t, err)
	assert.Equal(t, "/v0/projects/p1/session-label-settings", *gotPath)
	assert.Equal(t, 0.7, *s.ConfidenceThreshold)

	c, _, _, _ = queryServer(t, http.StatusOK, `{}`)
	_, err = c.GetSessionLabelSettings(context.Background(), "p1")
	require.ErrorContains(t, err, "missing settings")
}
