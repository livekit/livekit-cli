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
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
)

// This file reads the evals and session labels of a project from the Public
// API's EvalService. An eval is a set of criteria that LiveKit checks on each
// finished live session of a project's agents. A session label is an intent
// or an outcome that an LLM assigns to each finished session. Every read here
// needs the READ role on the project.

// EvalDraft is the draft of an eval as the Public API sent it, with its
// definition verbatim. The generated definition type drops the properties this
// client doesn't know, and keeps pass_threshold as a float32, so a definition
// read through it would not be the one LiveKit stores.
type EvalDraft struct {
	oapi.LivekitPublicapiEvalsV1EvalDraft
	Definition json.RawMessage `json:"definition,omitempty"`
}

// EvalRevision is a published revision of an eval, with its definitions
// verbatim, as in EvalDraft. ResolvedDefinition is the definition with the
// project's judge defaults when it was published: LiveKit scores sessions
// with it.
type EvalRevision struct {
	oapi.LivekitPublicapiEvalsV1EvalRevision
	Definition         json.RawMessage `json:"definition,omitempty"`
	ResolvedDefinition json.RawMessage `json:"resolvedDefinition,omitempty"`
}

// EvalWithVersion is an eval and one version of its definition: a draft or a
// revision. Exactly one of Draft and Revision is set.
type EvalWithVersion struct {
	Eval     oapi.LivekitPublicapiEvalsV1Eval `json:"eval"`
	Draft    *EvalDraft                       `json:"draft,omitempty"`
	Revision *EvalRevision                    `json:"revision,omitempty"`
}

// EvalVersion names a version of an eval's definition: a revision number, or
// the draft. The zero value names neither.
type EvalVersion struct {
	Revision int
	Draft    bool
}

// IsSet reports whether v names a revision or the draft.
func (v EvalVersion) IsSet() bool { return v.Draft || v.Revision > 0 }

// String renders v as ParseEvalVersion reads it: "draft" or the revision
// number.
func (v EvalVersion) String() string {
	if v.Draft {
		return "draft"
	}
	return strconv.Itoa(v.Revision)
}

// ParseEvalVersion reads a version of an eval's definition: "draft", or a
// revision number from 1.
func ParseEvalVersion(s string) (EvalVersion, error) {
	s = strings.TrimSpace(s)
	if strings.EqualFold(s, "draft") {
		return EvalVersion{Draft: true}, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return EvalVersion{}, fmt.Errorf("invalid version %q, expected a revision number from 1 or draft", s)
	}
	return EvalVersion{Revision: n}, nil
}

// EvalListOptions filters ListEvals. Zero values list every active eval.
type EvalListOptions struct {
	// AgentName keeps the evals whose live revision runs on this agent,
	// including the evals that run on every agent.
	AgentName string
	// ShowDeleted includes the deleted evals.
	ShowDeleted bool
}

// ListEvals returns the evals of a project, sorted by name. The list is
// always one page, with every eval, and has no definitions: GetEval reads one.
func (c *Client) ListEvals(ctx context.Context, projectID string, opts EvalListOptions) ([]oapi.LivekitPublicapiEvalsV1Eval, error) {
	params := &oapi.EvalServiceListEvalsParams{}
	if name := strings.TrimSpace(opts.AgentName); name != "" {
		params.AgentName = ptr(name)
	}
	if opts.ShowDeleted {
		params.ShowDeleted = ptr(true)
	}
	resp, err := c.gen.EvalServiceListEvalsWithResponse(ctx, projectID, params)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return items(resp.JSON200.Items), nil
}

// GetEval returns an eval and one version of its definition. An unset version
// returns the live revision, or the draft when nothing is published. A
// deleted eval is still readable.
func (c *Client) GetEval(ctx context.Context, projectID, evalID string, version EvalVersion) (*EvalWithVersion, error) {
	params := &oapi.EvalServiceGetEvalParams{}
	if version.Draft {
		params.VersionDraft = ptr(true)
	} else if version.Revision > 0 {
		params.VersionRevision = ptr(version.Revision)
	}
	resp, err := c.gen.EvalServiceGetEvalWithResponse(ctx, projectID, evalID, params)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode() != http.StatusOK {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	var got EvalWithVersion
	if err := json.Unmarshal(resp.Body, &got); err != nil {
		return nil, fmt.Errorf("unexpected response from server: %w", err)
	}
	if got.Draft == nil && got.Revision == nil {
		return nil, errors.New("unexpected response from server: missing draft and revision")
	}
	return &got, nil
}

// Eval history kind names that EvalHistoryOptions.Kinds takes.
const (
	EvalHistoryPublished      = "published"
	EvalHistoryRolledBack     = "rolled-back"
	EvalHistoryDeleted        = "deleted"
	EvalHistoryUndeleted      = "undeleted"
	EvalHistoryDetailsChanged = "details-changed"
)

// parseEvalHistoryKind maps a history kind name to the wire enum.
func parseEvalHistoryKind(s string) (oapi.LivekitPublicapiEvalsV1EvalHistoryKind, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case EvalHistoryPublished:
		return oapi.EVALHISTORYKINDPUBLISHED, nil
	case EvalHistoryRolledBack:
		return oapi.EVALHISTORYKINDROLLEDBACK, nil
	case EvalHistoryDeleted:
		return oapi.EVALHISTORYKINDDELETED, nil
	case EvalHistoryUndeleted:
		return oapi.EVALHISTORYKINDUNDELETED, nil
	case EvalHistoryDetailsChanged:
		return oapi.EVALHISTORYKINDDETAILSCHANGED, nil
	default:
		return "", fmt.Errorf("invalid history kind %q (expected published, rolled-back, deleted, undeleted or details-changed)", s)
	}
}

// EvalHistoryOptions filters and pages ListEvalHistory. Zero values return
// the first page of every kind, newest first.
type EvalHistoryOptions struct {
	PageOptions
	// Kinds keeps the entries of these kinds, such as "published". Empty
	// returns every kind. A cursor pages only a request with the same Kinds.
	Kinds []string
}

// listEvalHistoryParams translates opts into the generated query params,
// rejecting a negative limit or an unknown kind before any request is sent.
func listEvalHistoryParams(opts EvalHistoryOptions) (*oapi.EvalServiceListEvalHistoryParams, error) {
	if err := opts.PageOptions.Validate(); err != nil {
		return nil, err
	}
	params := &oapi.EvalServiceListEvalHistoryParams{}
	params.PagePageSize, params.PageCursor = opts.params()
	if len(opts.Kinds) > 0 {
		kinds := make([]oapi.LivekitPublicapiEvalsV1EvalHistoryKind, 0, len(opts.Kinds))
		for _, name := range opts.Kinds {
			kind, err := parseEvalHistoryKind(name)
			if err != nil {
				return nil, err
			}
			kinds = append(kinds, kind)
		}
		params.Kinds = &kinds
	}
	return params, nil
}

// Validate reports a negative limit or an unknown kind. ListEvalHistory makes
// the same check before sending a request; callers can run it earlier.
func (o EvalHistoryOptions) Validate() error {
	_, err := listEvalHistoryParams(o)
	return err
}

// ListEvalHistory returns one page of an eval's history, newest first: each
// publish, rollback, delete and undelete, and each change of its name or
// description. It also returns the cursor of the next page ("" on the last).
func (c *Client) ListEvalHistory(ctx context.Context, projectID, evalID string, opts EvalHistoryOptions) ([]oapi.LivekitPublicapiEvalsV1EvalHistoryEntry, string, error) {
	params, err := listEvalHistoryParams(opts)
	if err != nil {
		return nil, "", err
	}
	resp, err := c.gen.EvalServiceListEvalHistoryWithResponse(ctx, projectID, evalID, params)
	if err != nil {
		return nil, "", err
	}
	if resp.JSON200 == nil {
		return nil, "", responseError(resp.StatusCode(), resp.Body)
	}
	return items(resp.JSON200.Items), pageCursor(resp.JSON200.PageInfo), nil
}

// DiffEvalRevisions returns the fields that changed between two versions of
// an eval's definition, sorted by path. The definitions are compared as they
// were written, without the project's judge defaults.
func (c *Client) DiffEvalRevisions(ctx context.Context, projectID, evalID string, from, to EvalVersion) ([]oapi.LivekitPublicapiEvalsV1EvalFieldChange, error) {
	if !from.IsSet() || !to.IsSet() {
		return nil, errors.New("a diff needs two versions, each a revision number or the draft")
	}
	params := &oapi.EvalServiceDiffEvalRevisionsParams{}
	if from.Draft {
		params.FromDraft = ptr(true)
	} else {
		params.FromRevision = ptr(from.Revision)
	}
	if to.Draft {
		params.ToDraft = ptr(true)
	} else {
		params.ToRevision = ptr(to.Revision)
	}
	resp, err := c.gen.EvalServiceDiffEvalRevisionsWithResponse(ctx, projectID, evalID, params)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return items(resp.JSON200.Changes), nil
}

// EvalDefaults is the judge defaults of a project as the Public API sent them,
// with the definition verbatim, as in EvalDraft. JudgeModels are the IDs of
// the judge models that a definition can name.
type EvalDefaults struct {
	Defaults struct {
		oapi.LivekitPublicapiEvalsV1JudgeDefaults
		Definition json.RawMessage `json:"definition,omitempty"`
	} `json:"defaults"`
	JudgeModels []string `json:"judgeModels,omitempty"`
}

// GetEvalDefaults returns the judge defaults of a project: the judge settings
// that each eval uses when its definition doesn't set its own.
func (c *Client) GetEvalDefaults(ctx context.Context, projectID string) (*EvalDefaults, error) {
	resp, err := c.gen.EvalServiceGetEvalDefaultsWithResponse(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode() != http.StatusOK {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	var got EvalDefaults
	if err := json.Unmarshal(resp.Body, &got); err != nil {
		return nil, fmt.Errorf("unexpected response from server: %w", err)
	}
	return &got, nil
}

// Session label kind names that SessionLabelListOptions.Kind takes.
const (
	SessionLabelIntent  = "intent"
	SessionLabelOutcome = "outcome"
)

// parseSessionLabelKind maps "intent" or "outcome" to the wire enum.
func parseSessionLabelKind(s string) (oapi.LivekitPublicapiEvalsV1SessionLabelKind, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case SessionLabelIntent:
		return oapi.SESSIONLABELKINDINTENT, nil
	case SessionLabelOutcome:
		return oapi.SESSIONLABELKINDOUTCOME, nil
	default:
		return "", fmt.Errorf("invalid label kind %q (expected intent or outcome)", s)
	}
}

// SessionLabelListOptions filters ListSessionLabels. Zero values list every
// active label of both kinds.
type SessionLabelListOptions struct {
	// Kind keeps the labels of one kind: "intent" or "outcome".
	Kind string
	// ShowDeleted includes the deleted labels.
	ShowDeleted bool
}

// listSessionLabelsParams translates opts into the generated query params,
// rejecting an unknown kind before any request is sent.
func listSessionLabelsParams(opts SessionLabelListOptions) (*oapi.EvalServiceListSessionLabelsParams, error) {
	params := &oapi.EvalServiceListSessionLabelsParams{}
	if opts.Kind != "" {
		kind, err := parseSessionLabelKind(opts.Kind)
		if err != nil {
			return nil, err
		}
		params.Kind = &kind
	}
	if opts.ShowDeleted {
		params.ShowDeleted = ptr(true)
	}
	return params, nil
}

// Validate reports an unknown kind. ListSessionLabels makes the same check
// before sending a request; callers can run it earlier.
func (o SessionLabelListOptions) Validate() error {
	_, err := listSessionLabelsParams(o)
	return err
}

// ListSessionLabels returns the session labels of a project, sorted by name.
// The list is always one page, with every label of the kind.
func (c *Client) ListSessionLabels(ctx context.Context, projectID string, opts SessionLabelListOptions) ([]oapi.LivekitPublicapiEvalsV1SessionLabel, error) {
	params, err := listSessionLabelsParams(opts)
	if err != nil {
		return nil, err
	}
	resp, err := c.gen.EvalServiceListSessionLabelsWithResponse(ctx, projectID, params)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return items(resp.JSON200.Items), nil
}

// GetSessionLabelSettings returns the settings that decide which sessions
// LiveKit labels: the values the project set, and the default of each other
// field.
func (c *Client) GetSessionLabelSettings(ctx context.Context, projectID string) (*oapi.LivekitPublicapiEvalsV1SessionLabelSettings, error) {
	resp, err := c.gen.EvalServiceGetSessionLabelSettingsWithResponse(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return requirePayload(resp.JSON200.Settings, "settings")
}
