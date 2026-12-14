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
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/livekit/livekit-cli/v3/pkg/public"
	"github.com/livekit/livekit-cli/v3/pkg/public/render"
	"github.com/livekit/livekit-cli/v3/pkg/util"
)

// A successful delete acknowledges one storage API call. No other store
// has acknowledged deletion, including any previously exported copies.
type storageReceipt struct {
	Project   string          `json:"projectId"`
	ID        string          `json:"id"`
	Scope     string          `json:"scope,omitempty"`
	IdleTTL   string          `json:"idleTtl,omitempty"`
	ExpiresAt *time.Time      `json:"expiresAt,omitempty"`
	CheckedAt time.Time       `json:"checkedAt"`
	Deleted   bool            `json:"deleted"`
	Stores    []storageEffect `json:"stores"`
}

type storageEffect struct {
	Store  string `json:"store"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

func storeRetention(ctx context.Context, c *public.Client, project string, o storeRequest, asJSON bool) error {
	r := storageReceipt{Project: project, ID: o.id}
	var title string
	remove := c.DeleteDatabase
	if strings.HasPrefix(o.id, "AT_") {
		t, err := c.GetThread(ctx, project, o.id)
		if err != nil {
			return cloudOnlyAPIError(err)
		}
		r.Scope = util.Deref(t.Scope)
		if util.Deref(t.ThreadId) != o.id || r.Scope == "" || (o.scope != "" && o.scope != r.Scope) {
			return errors.New("thread ID or scope did not match. No action was taken")
		}
		r.ExpiresAt = t.ExpiresAt
		r.IdleTTL = util.Deref(t.IdleTtl)
		remove = c.DeleteThread
		title = fmt.Sprintf("Delete thread %s and its database in project %s, scope %q?", o.id, project, r.Scope)
		r.Stores = append(r.Stores,
			storageEffect{"Thread", "in_scope", "Conversation, attributes and task history"},
			storageEffect{"AgentDB", "in_scope", "Backing database for this thread only"})
	} else {
		db, err := c.GetDatabase(ctx, project, o.id)
		if err != nil {
			return cloudOnlyAPIError(err)
		}
		if util.Deref(db.DatabaseId) != o.id {
			return errors.New("database ID did not match. No action was taken")
		}
		r.ExpiresAt = db.ExpiresAt
		title = fmt.Sprintf("Delete standalone database %s in project %s?", o.id, project)
		r.Stores = append(r.Stores, storageEffect{"AgentDB", "in_scope", "Standalone database only"})
	}
	if o.action == "delete" {
		if err := confirmAction(ctx, o.yes, title, "Permanent. Recordings, telemetry, evaluations and exported copies have independent retention. Existing links may remain valid.", "deletion cancelled"); err != nil {
			return err
		}
		if err := remove(ctx, project, o.id); err != nil {
			return cloudOnlyAPIError(err)
		}
		r.Deleted = true
		for i := range r.Stores {
			r.Stores[i].Status = "api_acknowledged"
		}
		// Avoid repeating identity-bearing scope or stale expiry in receipts.
		r.Scope, r.IdleTTL, r.ExpiresAt = "", "", nil
	}
	r.CheckedAt = time.Now().UTC()
	r.Stores = append(r.Stores,
		storageEffect{"Recordings", "independent", "Review recording consent and egress destination"},
		storageEffect{"Telemetry", "independent", "Review session, trace and log retention"},
		storageEffect{"Evaluations", "independent", "Check retained evaluator inputs and reports"},
		storageEffect{"Export links", "unverified", "Issued links may work until they expire"},
		storageEffect{"External copies", "independent", "Manage downloads and backups at their destinations"})
	if asJSON {
		return util.PrintJSONTo(out.ResultWriter(), r)
	}
	out.Resultf("Project %s · %s · %s\n", project, r.ID, r.CheckedAt.Format(time.RFC3339))
	if r.Deleted {
		out.Result("Deletion acknowledged by the storage API.")
	} else {
		if r.Scope != "" {
			out.Resultf("Thread scope %q · idle TTL %s\n", r.Scope, render.StripControls(cmpOr(r.IdleTTL, "not reported")))
		}
		expiry := "not set"
		if r.ExpiresAt != nil {
			expiry = r.ExpiresAt.UTC().Format(time.RFC3339)
		}
		out.Resultf("Expires %s · no changes requested\n", expiry)
	}
	return util.RenderList(out, false, r.Stores, "", []string{"Store", "Status", "Impact"}, func(e storageEffect) []string {
		return []string{e.Store, strings.ReplaceAll(e.Status, "_", " "), e.Detail}
	})
}
