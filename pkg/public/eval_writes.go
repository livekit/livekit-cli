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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
)

// This file changes the evals, judge defaults and session labels of a project
// through the Public API's EvalService. Each change requires the WRITE role on
// the project, except ValidateEval, which saves nothing and needs READ.
//
// A definition goes to the API as the caller wrote it, a JSON object, for the
// reason in EvalDraft: the generated type would drop what it doesn't know.

// EvalValidation is ValidateEval's answer: the definition with the project's
// judge defaults applied, verbatim, and each field that is wrong or missing.
// No violations means the definition can be published.
type EvalValidation struct {
	Definition json.RawMessage                             `json:"definition,omitempty"`
	Violations []oapi.LivekitPublicapiEvalsV1EvalViolation `json:"violations"`
}

// evalRequestBody encodes a request body as JSON.
func evalRequestBody(v any) (*bytes.Reader, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return bytes.NewReader(b), nil
}

// decodeOK decodes a 200 response's body into out, and returns the API's
// error for any other status.
func decodeOK(status int, body []byte, out any) error {
	if status != http.StatusOK {
		return responseError(status, body)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("unexpected response from server: %w", err)
	}
	return nil
}

// ValidateEval checks a definition and saves nothing. The call succeeds also
// when the definition has violations.
func (c *Client) ValidateEval(ctx context.Context, projectID string, definition json.RawMessage) (*EvalValidation, error) {
	var got EvalValidation
	reqBody, err := evalRequestBody(map[string]json.RawMessage{"definition": definition})
	if err != nil {
		return nil, err
	}
	resp, err := c.gen.EvalServiceValidateEvalWithBodyWithResponse(ctx, projectID, "application/json", reqBody)
	if err != nil {
		return nil, err
	}
	if err := decodeOK(resp.StatusCode(), resp.Body, &got); err != nil {
		return nil, err
	}
	return &got, nil
}

// CreateEval creates an eval named name, with definition as its first draft.
// It scores nothing until the draft is published. It returns the eval and the
// draft.
func (c *Client) CreateEval(ctx context.Context, projectID, name, description string, definition json.RawMessage) (*EvalWithVersion, error) {
	body := struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Definition  json.RawMessage `json:"definition"`
	}{name, description, definition}
	var got EvalWithVersion
	reqBody, err := evalRequestBody(body)
	if err != nil {
		return nil, err
	}
	resp, err := c.gen.EvalServiceCreateEvalWithBodyWithResponse(ctx, projectID, "application/json", reqBody)
	if err != nil {
		return nil, err
	}
	if err := decodeOK(resp.StatusCode(), resp.Body, &got); err != nil {
		return nil, err
	}
	return &got, nil
}

// UpdateEval changes an eval's name, description, or both. A nil field
// stays as it is. The change needs no publish.
func (c *Client) UpdateEval(ctx context.Context, projectID, evalID string, name, description *string) (*oapi.LivekitPublicapiEvalsV1Eval, error) {
	if name == nil && description == nil {
		return nil, errors.New("nothing to change: give a new name or description")
	}
	resp, err := c.gen.EvalServiceUpdateEvalWithResponse(ctx, projectID, evalID,
		oapi.EvalServiceUpdateEvalJSONRequestBody{Name: name, Description: description})
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return requirePayload(resp.JSON200.Eval, "eval")
}

// SaveEvalDraft replaces an eval's draft with definition. etag is the
// draftEtag of the draft the caller last read, or empty when the eval has no
// draft; the API refuses a stale one with Aborted (see IsAborted).
func (c *Client) SaveEvalDraft(ctx context.Context, projectID, evalID string, definition json.RawMessage, etag string) (*EvalDraft, error) {
	body := struct {
		Definition json.RawMessage `json:"definition"`
		DraftEtag  string          `json:"draftEtag,omitempty"`
	}{definition, etag}
	var got struct {
		Draft *EvalDraft `json:"draft"`
	}
	reqBody, err := evalRequestBody(body)
	if err != nil {
		return nil, err
	}
	resp, err := c.gen.EvalServiceSaveEvalDraftWithBodyWithResponse(ctx, projectID, evalID, "application/json", reqBody)
	if err != nil {
		return nil, err
	}
	if err := decodeOK(resp.StatusCode(), resp.Body, &got); err != nil {
		return nil, err
	}
	return requirePayload(got.Draft, "draft")
}

// DiscardEvalDraft discards an eval's draft. The live revision doesn't
// change. etag is as for SaveEvalDraft.
func (c *Client) DiscardEvalDraft(ctx context.Context, projectID, evalID, etag string) error {
	params := &oapi.EvalServiceDiscardEvalDraftParams{}
	if etag != "" {
		params.DraftEtag = ptr(etag)
	}
	resp, err := c.gen.EvalServiceDiscardEvalDraftWithResponse(ctx, projectID, evalID, params)
	if err != nil {
		return err
	}
	return okOrError(resp.StatusCode(), resp.Body)
}

// EvalPublishOptions are PublishEvalDraft's options.
type EvalPublishOptions struct {
	// Etag is the draftEtag of the draft the caller last read.
	Etag string
	// Message goes in the eval's history, such as what changed.
	Message string
	// AllowStaleBase publishes the draft also when the live revision changed
	// after the draft was made; the draft then replaces those changes.
	// Without it the API refuses with FailedPrecondition.
	AllowStaleBase bool
}

// PublishEvalDraft publishes an eval's draft as its next revision and makes
// it live: from then on the eval scores every matching live session. It
// returns the eval and the new revision.
func (c *Client) PublishEvalDraft(ctx context.Context, projectID, evalID string, opts EvalPublishOptions) (*EvalWithVersion, error) {
	body := oapi.EvalServicePublishEvalDraftJSONRequestBody{}
	if opts.Etag != "" {
		body.DraftEtag = ptr(opts.Etag)
	}
	if opts.Message != "" {
		body.Message = ptr(opts.Message)
	}
	if opts.AllowStaleBase {
		body.AllowStaleBase = ptr(true)
	}
	var got EvalWithVersion
	reqBody, err := evalRequestBody(body)
	if err != nil {
		return nil, err
	}
	resp, err := c.gen.EvalServicePublishEvalDraftWithBodyWithResponse(ctx, projectID, evalID, "application/json", reqBody)
	if err != nil {
		return nil, err
	}
	if err := decodeOK(resp.StatusCode(), resp.Body, &got); err != nil {
		return nil, err
	}
	return &got, nil
}

// RollbackEval copies an older revision of an eval as its next revision and
// makes it live. It returns the eval and the new revision.
func (c *Client) RollbackEval(ctx context.Context, projectID, evalID string, revision int, message string) (*EvalWithVersion, error) {
	if revision < 1 {
		return nil, errors.New("the revision to roll back to must be 1 or more")
	}
	body := oapi.EvalServiceRollbackEvalJSONRequestBody{Revision: ptr(revision)}
	if message != "" {
		body.Message = ptr(message)
	}
	var got EvalWithVersion
	reqBody, err := evalRequestBody(body)
	if err != nil {
		return nil, err
	}
	resp, err := c.gen.EvalServiceRollbackEvalWithBodyWithResponse(ctx, projectID, evalID, "application/json", reqBody)
	if err != nil {
		return nil, err
	}
	if err := decodeOK(resp.StatusCode(), resp.Body, &got); err != nil {
		return nil, err
	}
	return &got, nil
}

// DeleteEval deletes an eval: LiveKit stops scoring sessions with it, and its
// past results stay. UndeleteEval brings it back.
func (c *Client) DeleteEval(ctx context.Context, projectID, evalID string) (*oapi.LivekitPublicapiEvalsV1Eval, error) {
	resp, err := c.gen.EvalServiceDeleteEvalWithResponse(ctx, projectID, evalID)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return requirePayload(resp.JSON200.Eval, "eval")
}

// UndeleteEval brings a deleted eval back. If it has a live revision, LiveKit
// scores sessions with it again.
func (c *Client) UndeleteEval(ctx context.Context, projectID, evalID string) (*oapi.LivekitPublicapiEvalsV1Eval, error) {
	resp, err := c.gen.EvalServiceUndeleteEvalWithResponse(ctx, projectID, evalID)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return requirePayload(resp.JSON200.Eval, "eval")
}

// UpdateEvalDefaults replaces a project's judge defaults with definition, a
// JSON object. A revision keeps the defaults it was published with, so the
// change reaches an eval at its next publish. It returns the new defaults.
func (c *Client) UpdateEvalDefaults(ctx context.Context, projectID string, definition json.RawMessage) (*EvalDefaults, error) {
	var got EvalDefaults
	reqBody, err := evalRequestBody(map[string]json.RawMessage{"definition": definition})
	if err != nil {
		return nil, err
	}
	resp, err := c.gen.EvalServiceUpdateEvalDefaultsWithBodyWithResponse(ctx, projectID, "application/json", reqBody)
	if err != nil {
		return nil, err
	}
	if err := decodeOK(resp.StatusCode(), resp.Body, &got); err != nil {
		return nil, err
	}
	return &got, nil
}

// Session label rating names that the label writes take.
const (
	SessionLabelGood    = "good"
	SessionLabelNeutral = "neutral"
	SessionLabelBad     = "bad"
)

// parseSessionLabelRating maps "good", "neutral" or "bad" to the wire enum.
func parseSessionLabelRating(s string) (oapi.LivekitPublicapiEvalsV1SessionLabelRating, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case SessionLabelGood:
		return oapi.SESSIONLABELRATINGGOOD, nil
	case SessionLabelNeutral:
		return oapi.SESSIONLABELRATINGNEUTRAL, nil
	case SessionLabelBad:
		return oapi.SESSIONLABELRATINGBAD, nil
	default:
		return "", fmt.Errorf("invalid rating %q (expected good, neutral or bad)", s)
	}
}

// SessionLabelCreate is a new session label.
type SessionLabelCreate struct {
	// Kind is "intent" or "outcome". It doesn't change later.
	Kind string
	// Name is unique among the active labels of the kind.
	Name string
	// Description says which sessions get the label; the LLM that assigns
	// labels reads it.
	Description string
	// Agents are the agent names the label applies to; empty is every agent.
	Agents []string
	// Rating is an outcome's "good", "neutral" (the API's default) or "bad".
	// An intent has none.
	Rating string
}

// createSessionLabelBody translates l into the request body, rejecting an
// unknown kind or rating, a rating on an intent, and a blank agent before any
// request is sent.
func createSessionLabelBody(l SessionLabelCreate) (oapi.EvalServiceCreateSessionLabelJSONRequestBody, error) {
	body := oapi.EvalServiceCreateSessionLabelJSONRequestBody{Name: ptr(l.Name), Description: ptr(l.Description)}
	kind, err := parseSessionLabelKind(l.Kind)
	if err != nil {
		return body, err
	}
	body.Kind = &kind
	if l.Rating != "" {
		if kind == oapi.SESSIONLABELKINDINTENT {
			return body, errors.New("only an outcome has a rating")
		}
		rating, err := parseSessionLabelRating(l.Rating)
		if err != nil {
			return body, err
		}
		body.Rating = &rating
	}
	if body.Agents, err = nonBlankList(l.Agents, "agent name"); err != nil {
		return body, err
	}
	return body, nil
}

// Validate reports what CreateSessionLabel refuses before sending a request.
func (l SessionLabelCreate) Validate() error {
	_, err := createSessionLabelBody(l)
	return err
}

// CreateSessionLabel creates a session label. LiveKit applies it to the
// sessions that end from then on. The first label of a project turns
// labeling on.
func (c *Client) CreateSessionLabel(ctx context.Context, projectID string, l SessionLabelCreate) (*oapi.LivekitPublicapiEvalsV1SessionLabel, error) {
	body, err := createSessionLabelBody(l)
	if err != nil {
		return nil, err
	}
	resp, err := c.gen.EvalServiceCreateSessionLabelWithResponse(ctx, projectID, body)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return requirePayload(resp.JSON200.Label, "label")
}

// SessionLabelUpdate changes a session label. A nil field stays as it is.
type SessionLabelUpdate struct {
	Name        *string
	Description *string
	// Agents replaces the agents the label applies to; an empty list is
	// every agent.
	Agents *[]string
	// Rating is an outcome's new "good", "neutral" or "bad".
	Rating *string
}

// updateSessionLabelBody translates u into the request body, rejecting an
// empty change, an unknown rating and a blank agent before any request is
// sent.
func updateSessionLabelBody(u SessionLabelUpdate) (oapi.EvalServiceUpdateSessionLabelJSONRequestBody, error) {
	body := oapi.EvalServiceUpdateSessionLabelJSONRequestBody{Name: u.Name, Description: u.Description}
	if u.Name == nil && u.Description == nil && u.Agents == nil && u.Rating == nil {
		return body, errors.New("nothing to change: give a new name, description, agents or rating")
	}
	if u.Agents != nil {
		names := []string{}
		if len(*u.Agents) > 0 {
			trimmed, err := nonBlank(*u.Agents, "agent name")
			if err != nil {
				return body, err
			}
			names = trimmed
		}
		body.Agents = &oapi.LivekitPublicapiEvalsV1SessionLabelAgents{Names: &names}
	}
	if u.Rating != nil {
		rating, err := parseSessionLabelRating(*u.Rating)
		if err != nil {
			return body, err
		}
		body.Rating = &rating
	}
	return body, nil
}

// Validate reports what UpdateSessionLabel refuses before sending a request.
func (u SessionLabelUpdate) Validate() error {
	_, err := updateSessionLabelBody(u)
	return err
}

// UpdateSessionLabel changes a session label. The change applies to the
// sessions that end after it; evals name the label by its ID, so a new name
// doesn't change them.
func (c *Client) UpdateSessionLabel(ctx context.Context, projectID, labelID string, u SessionLabelUpdate) (*oapi.LivekitPublicapiEvalsV1SessionLabel, error) {
	body, err := updateSessionLabelBody(u)
	if err != nil {
		return nil, err
	}
	resp, err := c.gen.EvalServiceUpdateSessionLabelWithResponse(ctx, projectID, labelID, body)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return requirePayload(resp.JSON200.Label, "label")
}

// DeleteSessionLabel deletes a session label: LiveKit stops assigning it,
// and the labels it assigned stay. It returns the label and the active evals
// that still name it in run.when; the delete happens either way.
func (c *Client) DeleteSessionLabel(ctx context.Context, projectID, labelID string) (*oapi.LivekitPublicapiEvalsV1SessionLabelsDeleteResponse, error) {
	resp, err := c.gen.EvalServiceDeleteSessionLabelWithResponse(ctx, projectID, labelID)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return resp.JSON200, nil
}

// UndeleteSessionLabel brings a deleted session label back with its old ID,
// so the evals that name it match it again.
func (c *Client) UndeleteSessionLabel(ctx context.Context, projectID, labelID string) (*oapi.LivekitPublicapiEvalsV1SessionLabel, error) {
	resp, err := c.gen.EvalServiceUndeleteSessionLabelWithResponse(ctx, projectID, labelID)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return requirePayload(resp.JSON200.Label, "label")
}

// UpdateSessionLabelSettings replaces a project's session label settings. A
// field left unset goes back to its default, so pass every field to keep. It
// returns the settings in effect after the change.
func (c *Client) UpdateSessionLabelSettings(ctx context.Context, projectID string, s oapi.LivekitPublicapiEvalsV1SessionLabelSettings) (*oapi.LivekitPublicapiEvalsV1SessionLabelSettings, error) {
	// The API ignores these in a request; leave them out.
	s.UpdatedAt, s.UpdatedBy, s.UpdatedSource = nil, nil, nil
	resp, err := c.gen.EvalServiceUpdateSessionLabelSettingsWithResponse(ctx, projectID,
		oapi.EvalServiceUpdateSessionLabelSettingsJSONRequestBody{Settings: &s})
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return requirePayload(resp.JSON200.Settings, "settings")
}
