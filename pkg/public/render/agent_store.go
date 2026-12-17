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

package render

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/livekit/livekit-cli/v3/pkg/public/oapi"
	"github.com/livekit/livekit-cli/v3/pkg/util"
)

var (
	ThreadHeaders   = []string{"Thread ID", "Scope", "Last active", "Expires", "Attributes"}
	DatabaseHeaders = []string{"Database ID", "Type", "Region", "Tip", "Created", "Expires"}
)

func storeTime(t *time.Time) string {
	if t == nil || t.IsZero() {
		return "—"
	}
	return t.UTC().Format("2006-01-02 15:04Z")
}

func storeText(s *string) string {
	return util.EllipsizeTo(strings.Join(strings.Fields(StripControls(util.Deref(s))), " "), 72)
}

func DatabaseRow(d oapi.LivekitAgentDBAgentDatabase) []string {
	id := storeText(d.DatabaseId)
	kind := "Standalone"
	if strings.HasPrefix(id, "AT_") {
		kind = "Thread"
	}
	return []string{id, kind, storeText(d.Region), cmp.Or(storeText(d.Tip), "0"), storeTime(d.CreatedAt), storeTime(d.ExpiresAt)}
}

func CreatedDatabaseRow(d oapi.LivekitPublicapiDatabasesV1DatabasesCreateResponse) []string {
	return []string{storeText(d.DatabaseId), storeTime(d.ExpiresAt)}
}

func ThreadRow(t oapi.LivekitAgentAgentThreadThread) []string {
	var pairs []string
	for k, v := range util.Deref(t.Attributes) {
		pairs = append(pairs, k+"="+v)
	}
	slices.Sort(pairs)
	attrs := strings.Join(pairs, ", ")
	return []string{storeText(t.ThreadId), storeText(t.Scope), storeTime(t.LastActive), storeTime(t.ExpiresAt), storeText(&attrs)}
}

func ThreadTaskRow(t oapi.LivekitAgentAgentTaskTask) []string {
	return []string{storeText(t.TaskId), storeText(t.Name), strings.ToLower(StripControls(string(util.Deref(t.Status)))), storeTime(t.UpdatedAt)}
}

func ThreadItemRow(i oapi.LivekitAgentAgentThreadItem) []string {
	kind, text := threadContent(util.Deref(i.Item))
	return []string{cmp.Or(storeText(i.Seq), "0"), storeText(i.Agent), kind, storeText(&text)}
}

// Show text and function names only. Raw tool arguments, content and agent
// settings stay out of the table. --json preserves every item as sent.
func threadContent(item oapi.LivekitAgentChatContextChatItem) (string, string) {
	if m, err := item.AsLivekitAgentChatContextChatItem4(); err == nil && m.Message != nil {
		role := strings.ToLower(StripControls(string(util.Deref(m.Message.Role))))
		if role == "system" || role == "developer" {
			return role, ""
		}
		var b strings.Builder
		for _, part := range util.Deref(m.Message.Content) {
			s, _ := part.AsLivekitAgentChatMessageChatContent0()
			b.WriteString(util.Deref(s.Text))
		}
		return role, b.String()
	}
	if call, _ := item.AsLivekitAgentChatContextChatItem2(); call.FunctionCall != nil {
		return "tool", util.Deref(call.FunctionCall.Name)
	}
	if output, _ := item.AsLivekitAgentChatContextChatItem3(); output.FunctionCallOutput != nil {
		return "result", util.Deref(output.FunctionCallOutput.Name)
	}
	if h, _ := item.AsLivekitAgentChatContextChatItem1(); h.AgentHandoff != nil {
		return "handoff", util.Deref(h.AgentHandoff.NewAgentId)
	}
	if c, _ := item.AsLivekitAgentChatContextChatItem0(); c.AgentConfigUpdate != nil {
		return "config", ""
	}
	return "unknown", ""
}

func snapshotDetails(p *util.Printer, tip *string, truncated *bool) {
	p.Statusf("Snapshot at tip %s", cmp.Or(storeText(tip), "0"))
	if util.Deref(truncated) {
		p.Warnf("The server truncated this snapshot result. Narrow your selection.")
	}
}

func AgentDatabaseSchema(p *util.Printer, asJSON bool, s *oapi.LivekitPublicapiDatabasesV1DatabasesSchemaResponse) error {
	if asJSON {
		return util.PrintJSONTo(p.ResultWriter(), s)
	}
	snapshotDetails(p, s.Tip, s.Truncated)
	if state := storeText(s.ThreadSchemaState); state != "" {
		p.Statusf("Thread schema %s · %s", cmp.Or(storeText(s.ThreadSchemaVersion), "unknown version"), strings.ReplaceAll(state, "_", " "))
	}
	return util.RenderList(p, false, util.Deref(s.Tables), "No tables.", []string{"Table", "Columns"}, func(t oapi.LivekitPublicapiDatabasesV1DatabaseTable) []string {
		var cols []string
		for _, c := range util.Deref(t.Columns) {
			cols = append(cols, strings.TrimSpace(storeText(c.Name)+" "+storeText(c.Type)))
		}
		return []string{storeText(t.Name), strings.Join(cols, "\n")}
	})
}

func AgentDatabaseQuery(p *util.Printer, asJSON bool, q *oapi.LivekitPublicapiDatabasesV1DatabasesQueryResponse) error {
	if asJSON {
		return util.PrintJSONTo(p.ResultWriter(), q)
	}
	snapshotDetails(p, q.Tip, q.Truncated)
	clean := func(v string) string { return storeText(&v) }
	return util.RenderList(p, false, util.Deref(q.Rows), "No rows.", util.MapStrings(util.Deref(q.Columns), clean), func(r oapi.LivekitPublicapiDatabasesV1DatabaseRow) []string {
		return util.MapStrings(util.Deref(r.Values), clean)
	})
}

// ThreadDiagnostics summarizes a single page without exposing tool inputs or outputs.
func ThreadDiagnostics(p *util.Printer, asJSON bool, d *oapi.LivekitPublicapiThreadsV1ThreadsDiagnosticsResponse, cursor string) error {
	calls := util.Deref(d.Items)
	if asJSON {
		return util.PrintJSONTo(p.ResultWriter(), struct {
			util.Page[oapi.LivekitPublicapiThreadsV1ThreadsDiagnosticsCall]
			ScannedItems int32 `json:"scannedItems"`
			Handoffs     int32 `json:"handoffs"`
		}{util.NewPage(calls, cursor), util.Deref(d.ScannedItems), util.Deref(d.Handoffs)})
	}
	p.Statusf("Scanned %d events · %d handoffs", util.Deref(d.ScannedItems), util.Deref(d.Handoffs))
	return util.RenderPage(p, false, calls, cursor, "No calls on this page.", []string{"Seq", "Kind", "Outcome on this page"}, func(call oapi.LivekitPublicapiThreadsV1ThreadsDiagnosticsCall) []string {
		kind := "Tool"
		if util.Deref(call.DelegationMarker) {
			kind = "Delegation"
		}
		outcome := "No output in page"
		if util.Deref(call.IsError) {
			outcome = "Error"
		} else if util.Deref(call.HasOutput) {
			outcome = "Output recorded"
		}
		return []string{cmp.Or(storeText(call.Seq), "0"), kind, outcome}
	})
}
