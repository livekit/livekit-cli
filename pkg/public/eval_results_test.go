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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGetEvalResults checks each filter's query param, and that unlabeled
// goes to the API as an empty label ID.
func TestGetEvalResults(t *testing.T) {
	tests := []struct {
		name string
		f    EvalFilters
		want url.Values
	}{
		{name: "zero options send nothing", want: url.Values{}},
		{
			name: "every filter",
			f: EvalFilters{
				Range:      TimeRange{Start: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), End: time.Date(2026, 11, 8, 0, 0, 0, 0, time.UTC)},
				AgentNames: []string{" support "},
				EvalIDs:    []string{"EVAL_1"},
				IntentIDs:  []string{"LBL_1", "other"},
				OutcomeIDs: []string{"Unlabeled"},
			},
			want: url.Values{
				"range.startTime": {"2026-11-01T00:00:00Z"},
				"range.endTime":   {"2026-11-08T00:00:00Z"},
				"agentNames":      {"support"},
				"evalIds":         {"EVAL_1"},
				"intentIds":       {"LBL_1", "other"},
				"outcomeIds":      {""},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _, gotPath, gotQuery := queryServer(t, http.StatusOK,
				`{"summary":{"sessions":"4","pass":"3","fail":"1"},"evals":[{"evalId":"EVAL_1","name":"resolved","pass":"3","fail":"1"}]}`)

			resp, err := c.GetEvalResults(context.Background(), "p1", tt.f)
			require.NoError(t, err)

			assert.Equal(t, "/v0/projects/p1/eval-results", *gotPath)
			assert.Equal(t, tt.want, *gotQuery)
			assert.Equal(t, "4", *resp.Summary.Sessions)
			require.Len(t, *resp.Evals, 1)
		})
	}
}

func TestGetSessionLabelResults(t *testing.T) {
	c, _, gotPath, gotQuery := queryServer(t, http.StatusOK,
		`{"intents":[{"labelId":"LBL_1","name":"billing","sessions":"5","share":0.5}],"flows":[{"intentId":"LBL_1","outcomeId":"other","sessions":"2"}]}`)

	resp, err := c.GetSessionLabelResults(context.Background(), "p1", EvalFilters{EvalIDs: []string{"EVAL_1"}})
	require.NoError(t, err)

	assert.Equal(t, "/v0/projects/p1/session-label-results", *gotPath)
	assert.Equal(t, url.Values{"evalIds": {"EVAL_1"}}, *gotQuery)
	require.Len(t, *resp.Intents, 1)
	require.Len(t, *resp.Flows, 1)
}

// TestEvalFiltersRejectBlankEntries checks a blank entry fails Validate and
// fails the read before any request is sent.
func TestEvalFiltersRejectBlankEntries(t *testing.T) {
	for _, f := range []EvalFilters{
		{AgentNames: []string{" "}},
		{EvalIDs: []string{"EVAL_1", ""}},
		{IntentIDs: []string{""}},
		{OutcomeIDs: []string{"  "}},
	} {
		require.ErrorContains(t, f.Validate(), "must not be empty")

		c, called := noRequestServer(t)
		_, err := c.GetEvalResults(context.Background(), "p1", f)
		require.ErrorContains(t, err, "must not be empty")
		assert.False(t, *called, "no request should be sent")
	}
}

func TestListEvalSessions(t *testing.T) {
	tests := []struct {
		name string
		opts EvalSessionOptions
		want url.Values
	}{
		{name: "zero options send nothing", want: url.Values{}},
		{
			name: "eval and verdict",
			opts: EvalSessionOptions{
				PageOptions: PageOptions{Limit: 20, Cursor: "c1"},
				EvalID:      "EVAL_1",
				Verdict:     "Not-Applicable",
				AgentNames:  []string{"support"},
				IntentIDs:   []string{"unlabeled"},
				SortOrder:   "asc",
			},
			want: url.Values{
				"page.pageSize": {"20"}, "page.cursor": {"c1"},
				"evalId": {"EVAL_1"}, "verdict": {"EVAL_VERDICT_NOT_APPLICABLE"},
				"agentNames": {"support"}, "intentIds": {""}, "sortOrder": {"SORT_ORDER_ASC"},
			},
		},
		{
			name: "criterion",
			opts: EvalSessionOptions{EvalID: "EVAL_1", CriterionID: "resolved"},
			want: url.Values{"evalId": {"EVAL_1"}, "criterionId": {"resolved"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _, gotPath, gotQuery := queryServer(t, http.StatusOK,
				`{"items":[{"sessionId":"RM_1","jobId":"AJ_1","evals":[{"evalId":"EVAL_1","verdict":"EVAL_VERDICT_FAIL"}]}],"pageInfo":{"hasMore":true,"nextCursor":"c2"}}`)

			sessions, next, err := c.ListEvalSessions(context.Background(), "p1", tt.opts)
			require.NoError(t, err)

			assert.Equal(t, "/v0/projects/p1/eval-sessions", *gotPath)
			assert.Equal(t, tt.want, *gotQuery)
			require.Len(t, sessions, 1)
			assert.Equal(t, "c2", next)
		})
	}
}

// TestListEvalSessionsRejectsBadOptions checks what the API would refuse
// fails before any request is sent.
func TestListEvalSessionsRejectsBadOptions(t *testing.T) {
	tests := []struct {
		name    string
		opts    EvalSessionOptions
		wantErr string
	}{
		{name: "bad verdict", opts: EvalSessionOptions{Verdict: "passed"}, wantErr: `invalid verdict "passed"`},
		{name: "bad sort order", opts: EvalSessionOptions{SortOrder: "newest"}, wantErr: "newest"},
		{name: "negative limit", opts: EvalSessionOptions{PageOptions: PageOptions{Limit: -1}}, wantErr: "limit must not be negative"},
		{name: "blank agent", opts: EvalSessionOptions{AgentNames: []string{""}}, wantErr: "must not be empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.ErrorContains(t, tt.opts.Validate(), tt.wantErr)

			c, called := noRequestServer(t)
			_, _, err := c.ListEvalSessions(context.Background(), "p1", tt.opts)
			require.ErrorContains(t, err, tt.wantErr)
			assert.False(t, *called, "no request should be sent")
		})
	}
}

func TestGetSessionEvals(t *testing.T) {
	c, _, gotPath, _ := queryServer(t, http.StatusOK,
		`{"evals":[{"evalId":"EVAL_1","evalName":"resolved","verdict":"EVAL_VERDICT_PASS","score":1}],"labels":[{"jobId":"AJ_1","intentId":"other"}]}`)

	resp, err := c.GetSessionEvals(context.Background(), "p1", "RM_1")
	require.NoError(t, err)

	assert.Equal(t, "/v0/projects/p1/sessions/RM_1/evals", *gotPath)
	require.Len(t, *resp.Evals, 1)
	require.Len(t, *resp.Labels, 1)

	c, _, _, _ = queryServer(t, http.StatusNotFound, `{"code":5,"message":"session not found"}`)
	_, err = c.GetSessionEvals(context.Background(), "p1", "RM_X")
	require.EqualError(t, err, "session not found")
}

func TestListFailureClusters(t *testing.T) {
	c, _, gotPath, gotQuery := queryServer(t, http.StatusOK,
		`{"items":[{"name":"Booking","clusters":[{"id":"c1","failureCount":"3","cause":"FAILURE_CAUSE_AGENT"}]}],"failureCount":"3"}`)

	resp, err := c.ListFailureClusters(context.Background(), "p1", FailureClusterOptions{
		Range:              TimeRange{Start: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)},
		EvalVersions:       []string{" 0123abcd "},
		AgentNames:         []string{"support"},
		IntentIDs:          []string{"unlabeled"},
		Query:              " did not confirm ",
		IncludeUnclustered: true,
	})
	require.NoError(t, err)

	assert.Equal(t, "/v0/projects/p1/failure-clusters", *gotPath)
	assert.Equal(t, url.Values{
		"range.startTime":    {"2026-11-01T00:00:00Z"},
		"evalVersions":       {"0123abcd"},
		"agentNames":         {"support"},
		"intentIds":          {""},
		"query":              {"did not confirm"},
		"includeUnclustered": {"true"},
	}, *gotQuery)
	require.Len(t, *resp.Items, 1)
	assert.Equal(t, "3", *resp.FailureCount)

	_, err = c.ListFailureClusters(context.Background(), "p1", FailureClusterOptions{EvalIDs: []string{""}})
	require.ErrorContains(t, err, "eval ID must not be empty")
}
