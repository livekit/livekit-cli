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
	"fmt"
	"strings"

	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
)

// This file reads the eval results of a project: the counts that the evals
// page of the dashboard shows (GetEvalResults, GetSessionLabelResults), the
// sessions behind them (ListEvalSessions), and one session's results
// (GetSessionEvals). Each count is a number of sessions, selected by their end
// time. Simulated sessions are left out. ListFailureClusters reads the failed
// criteria of those sessions, grouped by the meaning of their reasons.

// LabelOther and LabelNone are the label IDs, beside LBL_..., that the label
// filters of the eval reads take: LabelOther matches the sessions that no
// label matched, and LabelNone the sessions that LiveKit didn't label. The
// API spells LabelNone as an empty string.
const (
	LabelOther = "other"
	LabelNone  = "unlabeled"
)

// EvalFilters selects the sessions of GetEvalResults and
// GetSessionLabelResults. Zero values read every session of the last 7 days.
type EvalFilters struct {
	// Range bounds the session end times. The server rounds it out to whole
	// 5-minute periods, and refuses a range longer than 60 days.
	Range TimeRange
	// AgentNames keeps the sessions of these agents.
	AgentNames []string
	// EvalIDs keeps the results of these evals (EVAL_...). GetEvalResults
	// returns the criteria of an eval only when EvalIDs has exactly one ID.
	EvalIDs []string
	// IntentIDs and OutcomeIDs keep the sessions with one of these labels: a
	// label ID (LBL_...), LabelOther or LabelNone. The server refuses more
	// than 25 entries in any one of these lists.
	IntentIDs  []string
	OutcomeIDs []string
}

// evalFilterLists are an EvalFilters' lists, checked and in the API's form.
type evalFilterLists struct {
	agentNames, evalIDs, intentIDs, outcomeIDs *[]string
}

// lists checks f's lists and returns them in the API's form, each nil when it
// is empty, rejecting a blank entry before any request is sent.
func (f EvalFilters) lists() (evalFilterLists, error) {
	var l evalFilterLists
	var err error
	if l.agentNames, err = nonBlankList(f.AgentNames, "agent name"); err != nil {
		return l, err
	}
	if l.evalIDs, err = nonBlankList(f.EvalIDs, "eval ID"); err != nil {
		return l, err
	}
	if l.intentIDs, err = labelIDList(f.IntentIDs, "intent"); err != nil {
		return l, err
	}
	if l.outcomeIDs, err = labelIDList(f.OutcomeIDs, "outcome"); err != nil {
		return l, err
	}
	return l, nil
}

// Validate reports a blank agent name, eval ID or label ID. Every read that
// takes EvalFilters makes the same check before sending a request; callers
// can run it earlier.
func (f EvalFilters) Validate() error {
	_, err := f.lists()
	return err
}

// nonBlankList returns values trimmed, or nil when there are none, failing
// on one that is blank; what names a value in the error.
func nonBlankList(values []string, what string) (*[]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	trimmed, err := nonBlank(values, what)
	if err != nil {
		return nil, err
	}
	return &trimmed, nil
}

// labelIDList returns the label IDs in the API's form, LabelNone as an empty
// string, or nil when there are none; kind names a label in the error.
func labelIDList(ids []string, kind string) (*[]string, error) {
	list, err := nonBlankList(ids, kind+" ID")
	if list == nil || err != nil {
		return list, err
	}
	for i, id := range *list {
		if strings.EqualFold(id, LabelNone) {
			(*list)[i] = ""
		}
	}
	return list, nil
}

// GetEvalResults returns the eval results of a project over a range: the
// totals, the totals of the period of the same length before it, and one item
// for each eval, eval version, agent and error code, plus the criteria when
// f.EvalIDs names one eval. Every project member can read it.
func (c *Client) GetEvalResults(ctx context.Context, projectID string, f EvalFilters) (*oapi.LivekitPublicapiAnalyticsV1EvalResultsGetResponse, error) {
	l, err := f.lists()
	if err != nil {
		return nil, err
	}
	params := &oapi.AnalyticsServiceGetEvalResultsParams{
		AgentNames: l.agentNames, EvalIds: l.evalIDs, IntentIds: l.intentIDs, OutcomeIds: l.outcomeIDs,
	}
	params.RangeStartTime, params.RangeEndTime = f.Range.params()
	resp, err := c.gen.AnalyticsServiceGetEvalResultsWithResponse(ctx, projectID, params)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return resp.JSON200, nil
}

// GetSessionLabelResults returns the session labels of a project over a
// range: the sessions with each intent and outcome, with each pair of them,
// and the eval results of the sessions with each label. f.EvalIDs narrows
// only the eval results. Every project member can read it.
func (c *Client) GetSessionLabelResults(ctx context.Context, projectID string, f EvalFilters) (*oapi.LivekitPublicapiAnalyticsV1SessionLabelResultsGetResponse, error) {
	l, err := f.lists()
	if err != nil {
		return nil, err
	}
	params := &oapi.AnalyticsServiceGetSessionLabelResultsParams{
		AgentNames: l.agentNames, EvalIds: l.evalIDs, IntentIds: l.intentIDs, OutcomeIds: l.outcomeIDs,
	}
	params.RangeStartTime, params.RangeEndTime = f.Range.params()
	resp, err := c.gen.AnalyticsServiceGetSessionLabelResultsWithResponse(ctx, projectID, params)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return resp.JSON200, nil
}

// Eval verdict names that EvalSessionOptions.Verdict takes.
const (
	EvalVerdictPass          = "pass"
	EvalVerdictFail          = "fail"
	EvalVerdictUndecided     = "undecided"
	EvalVerdictNotApplicable = "not-applicable"
	EvalVerdictError         = "error"
)

// parseEvalVerdict maps a verdict name to the wire enum.
func parseEvalVerdict(s string) (oapi.LivekitPublicapiObservabilityV1EvalVerdict, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case EvalVerdictPass:
		return oapi.EVALVERDICTPASS, nil
	case EvalVerdictFail:
		return oapi.EVALVERDICTFAIL, nil
	case EvalVerdictUndecided:
		return oapi.EVALVERDICTUNDECIDED, nil
	case EvalVerdictNotApplicable:
		return oapi.EVALVERDICTNOTAPPLICABLE, nil
	case EvalVerdictError:
		return oapi.EVALVERDICTERROR, nil
	default:
		return "", fmt.Errorf("invalid verdict %q (expected pass, fail, undecided, not-applicable or error)", s)
	}
}

// EvalSessionOptions filters, orders and pages ListEvalSessions. Zero values
// return the first page of every scored or labeled agent job of the last 7
// days, newest first. A cursor pages only a request with the same filters and
// SortOrder, and reads the Range of the first page.
type EvalSessionOptions struct {
	PageOptions
	// Range bounds the session end times. The server refuses a range longer
	// than 30 days.
	Range TimeRange
	// EvalID keeps the sessions that this eval scored (EVAL_...).
	EvalID string
	// Verdict keeps the eval results with this verdict, such as "fail".
	Verdict string
	// CriterionID keeps the sessions in which the eval in EvalID failed this
	// criterion, with the answer of each judge. It needs EvalID, and takes no
	// Verdict.
	CriterionID string
	// AgentNames, IntentIDs and OutcomeIDs keep sessions as in EvalFilters.
	AgentNames []string
	IntentIDs  []string
	OutcomeIDs []string
	// SortOrder orders by session end time: "asc" or "desc" (the server's
	// default).
	SortOrder string
}

// listEvalSessionsParams translates opts into the generated query params,
// rejecting a negative limit, an unknown verdict or sort order and a blank
// list entry before any request is sent.
func listEvalSessionsParams(opts EvalSessionOptions) (*oapi.ObservabilityServiceListEvalSessionsParams, error) {
	if err := opts.PageOptions.Validate(); err != nil {
		return nil, err
	}
	l, err := EvalFilters{AgentNames: opts.AgentNames, IntentIDs: opts.IntentIDs, OutcomeIDs: opts.OutcomeIDs}.lists()
	if err != nil {
		return nil, err
	}
	params := &oapi.ObservabilityServiceListEvalSessionsParams{AgentNames: l.agentNames, IntentIds: l.intentIDs, OutcomeIds: l.outcomeIDs}
	params.PagePageSize, params.PageCursor = opts.params()
	params.RangeStartTime, params.RangeEndTime = opts.Range.params()
	evalID := strings.TrimSpace(opts.EvalID)
	criterionID := strings.TrimSpace(opts.CriterionID)
	// The API refuses a criterion without its eval, or with a verdict.
	if criterionID != "" {
		params.CriterionId = ptr(criterionID)
	}
	if evalID != "" {
		params.EvalId = ptr(evalID)
	}
	if opts.Verdict != "" {
		verdict, err := parseEvalVerdict(opts.Verdict)
		if err != nil {
			return nil, err
		}
		params.Verdict = &verdict
	}
	if opts.SortOrder != "" {
		order, err := parseSortOrder(opts.SortOrder)
		if err != nil {
			return nil, err
		}
		params.SortOrder = &order
	}
	return params, nil
}

// Validate reports what ListEvalSessions refuses before sending a request:
// a negative limit, an unknown verdict or sort order, or a blank list entry.
// Callers can run it earlier.
func (o EvalSessionOptions) Validate() error {
	_, err := listEvalSessionsParams(o)
	return err
}

// ListEvalSessions returns one page of the agent jobs that LiveKit scored or
// labeled, one item for each job, with its eval results, and the cursor of the
// next page ("" on the last). Reading them requires being a project admin,
// since a judge's answer can quote the session.
func (c *Client) ListEvalSessions(ctx context.Context, projectID string, opts EvalSessionOptions) ([]oapi.LivekitPublicapiObservabilityV1EvalSession, string, error) {
	params, err := listEvalSessionsParams(opts)
	if err != nil {
		return nil, "", err
	}
	resp, err := c.gen.ObservabilityServiceListEvalSessionsWithResponse(ctx, projectID, params)
	if err != nil {
		return nil, "", err
	}
	if resp.JSON200 == nil {
		return nil, "", responseError(resp.StatusCode(), resp.Body)
	}
	return items(resp.JSON200.Items), pageCursor(resp.JSON200.PageInfo), nil
}

// GetSessionEvals returns the eval results of a session: the newest result of
// each eval on each of its agent jobs, with each criterion's answer, its
// judges' answers and why it failed, and the intent and outcome of each job.
// A session that LiveKit hasn't scored yet has none, with no error. Reading
// them requires being a project admin.
func (c *Client) GetSessionEvals(ctx context.Context, projectID, sessionID string) (*oapi.LivekitPublicapiObservabilityV1SessionEvalsGetResponse, error) {
	resp, err := c.gen.ObservabilityServiceGetSessionEvalsWithResponse(ctx, projectID, sessionID)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return resp.JSON200, nil
}

// FailureClusterOptions filters ListFailureClusters. Zero values read the
// failures of the last 7 days. The response is always one page.
type FailureClusterOptions struct {
	// Range bounds the session end times. The server refuses a range longer
	// than 60 days.
	Range TimeRange
	// EvalIDs, AgentNames, IntentIDs and OutcomeIDs keep failures as in
	// EvalFilters.
	EvalIDs    []string
	AgentNames []string
	IntentIDs  []string
	OutcomeIDs []string
	// EvalVersions keeps the failures of these eval versions, the hashes that
	// an eval result names as its evalVersion.
	EvalVersions []string
	// Query keeps the failures whose reasons are closest in meaning to this
	// search in natural language, at most 200. The server refuses one longer
	// than 500 characters.
	Query string
	// IncludeUnclustered lists the newest failures that have no cluster yet.
	IncludeUnclustered bool
}

// listFailureClustersParams translates opts into the generated query params,
// rejecting a blank list entry before any request is sent.
func listFailureClustersParams(opts FailureClusterOptions) (*oapi.ObservabilityServiceListFailureClustersParams, error) {
	l, err := EvalFilters{
		AgentNames: opts.AgentNames, EvalIDs: opts.EvalIDs, IntentIDs: opts.IntentIDs, OutcomeIDs: opts.OutcomeIDs,
	}.lists()
	if err != nil {
		return nil, err
	}
	evalVersions, err := nonBlankList(opts.EvalVersions, "eval version")
	if err != nil {
		return nil, err
	}
	params := &oapi.ObservabilityServiceListFailureClustersParams{
		AgentNames: l.agentNames, EvalIds: l.evalIDs, IntentIds: l.intentIDs, OutcomeIds: l.outcomeIDs,
		EvalVersions: evalVersions,
	}
	params.RangeStartTime, params.RangeEndTime = opts.Range.params()
	if query := strings.TrimSpace(opts.Query); query != "" {
		params.Query = ptr(query)
	}
	if opts.IncludeUnclustered {
		params.IncludeUnclustered = ptr(true)
	}
	return params, nil
}

// Validate reports what ListFailureClusters refuses before sending a
// request: a blank list entry. Callers can run it earlier.
func (o FailureClusterOptions) Validate() error {
	_, err := listFailureClustersParams(o)
	return err
}

// ListFailureClusters returns the failure clusters of a project, in
// categories, the most failures first. A failure is a criterion that failed
// in a failed eval, or a question that the judges could not decide, with the
// reason that LiveKit wrote from the transcript; a cluster groups failures
// whose reasons mean nearly the same thing. LiveKit updates the clusters once
// a day. Reading them requires being a project admin, since a failure reason
// can quote the session.
func (c *Client) ListFailureClusters(ctx context.Context, projectID string, opts FailureClusterOptions) (*oapi.LivekitPublicapiObservabilityV1FailureClustersListResponse, error) {
	params, err := listFailureClustersParams(opts)
	if err != nil {
		return nil, err
	}
	resp, err := c.gen.ObservabilityServiceListFailureClustersWithResponse(ctx, projectID, params)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return resp.JSON200, nil
}
