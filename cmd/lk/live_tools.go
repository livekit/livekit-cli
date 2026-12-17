// Copyright 2025 LiveKit, Inc.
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
	"strings"

	"github.com/livekit/protocol/livekit/agent"

	"github.com/livekit/livekit-cli/v3/pkg/public/render"
)

// liveTools belongs to one IPC session. Some SDKs send both the per-call
// lifecycle and FunctionToolsExecuted. Keep the latter for legacy calls only.
// A deferred result can land after the turn that originally called the tool.
type liveTools struct {
	calls map[string]turnEvent
	order []string
}

func (l *liveTools) events(ev *agent.AgentSessionEvent) []turnEvent {
	u := ev.GetToolExecutionUpdated()
	if u == nil {
		if completed := ev.GetFunctionToolsExecuted(); completed != nil && len(l.calls) > 0 {
			results := eventToTurnEvents(ev)
			keep := results[:0]
			for i, fc := range completed.GetFunctionCalls() {
				e, ok := l.calls[fc.GetCallId()]
				if !ok || (fc.GetId() != "" && e.itemID != fc.GetId()) {
					keep = append(keep, results[i])
				}
			}
			return keep
		}
		return eventToTurnEvents(ev)
	}
	var e turnEvent
	switch {
	case u.GetStarted() != nil:
		f := u.GetStarted().GetFunctionCall()
		if f.GetCallId() == "" {
			return nil
		}
		if l.calls == nil {
			l.calls = make(map[string]turnEvent)
		}
		id := f.GetCallId()
		prev, known := l.calls[id]
		if known && prev.itemID == f.GetId() {
			return nil
		}
		if !known {
			if len(l.order) >= recentEventsMax {
				delete(l.calls, l.order[0])
				l.order = l.order[1:]
			}
			l.order = append(l.order, id)
		}
		e = turnEvent{Type: "tool_progress", Status: "running", Name: render.StripControls(f.GetName()), CallID: id, itemID: f.GetId()}
	case u.GetCallUpdated() != nil:
		update := u.GetCallUpdated()
		e = l.calls[update.GetCallId()]
		if e.Type != "tool_progress" || !sameToolItem(e.itemID, update.GetId()) {
			return nil
		}
		e.Status = "progress"
		e.Text = render.StripControls(update.GetMessage())
	case u.GetEnded() != nil:
		end := u.GetEnded()
		e = l.calls[end.GetCallId()]
		if e.Type != "tool_progress" || !sameToolItem(e.itemID, end.GetId()) {
			return nil
		}
		switch end.GetStatus() {
		case agent.ToolCallStatus_TC_DONE:
			e.Status = "done"
		case agent.ToolCallStatus_TC_CANCELLED:
			e.Status = "cancelled"
		case agent.ToolCallStatus_TC_ERROR:
			e.Status = "error"
			e.IsError = true
		default:
			return nil
		}
		e.Type = "tool_call"
		e.Text = ""
		e.Output = render.StripControls(end.GetMessage())
	default:
		return nil
	}
	l.calls[e.CallID] = e
	return []turnEvent{e}
}

// Deferred updates append _update_N and _final to the originating item ID.
func sameToolItem(item, id string) bool {
	return item == "" || id == "" || id == item || id == item+"_final" || strings.HasPrefix(id, item+"_update_")
}

func toolProgressLabel(e turnEvent) string {
	label := e.Status + " [" + oneLine(render.StripControls(e.CallID)) + "]"
	if e.Text != "" {
		label += " · " + oneLine(e.Text)
	}
	if e.Output != "" {
		label += " · " + oneLine(e.Output)
	}
	return label
}
