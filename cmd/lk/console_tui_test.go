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
	"bytes"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"

	agent "github.com/livekit/protocol/livekit/agent"
)

func TestStopSpinner_ClearsLineBeforeReturning(t *testing.T) {
	// Models the caller printing an error right after stopping the spinner:
	// by the time stop returns, the spinner line must already be cleared, or
	// the error lands on the same line as the leftover "⠋ Starting agent".
	var buf bytes.Buffer
	stop := startSpinnerTo(&buf, "Starting agent")
	stop()
	out := buf.String()
	require.True(t, strings.HasSuffix(out, "\r\033[K"),
		"spinner line not cleared when stop returned; output: %q", out)
}

func TestHandleSessionEvent_PrintsUserTurnOnce(t *testing.T) {
	itemAdded := func(item *agent.ChatContext_ChatItem) *agent.AgentSessionEvent {
		return &agent.AgentSessionEvent{Event: &agent.AgentSessionEvent_ConversationItemAdded_{
			ConversationItemAdded: &agent.AgentSessionEvent_ConversationItemAdded{Item: item},
		}}
	}
	for _, textMode := range []bool{false, true} {
		m := consoleFixture(textMode)
		// The final transcript (voice) or the send (text) already printed the
		// user's turn, so the chat item that follows must not print it again.
		require.Empty(t, m.handleSessionEvent(itemAdded(userItem("A robust chef"))), "textMode=%v", textMode)
		require.Len(t, m.handleSessionEvent(itemAdded(assistantItem("Hello!"))), 1, "textMode=%v", textMode)
	}

	m := consoleFixture(false)
	final := &agent.AgentSessionEvent{Event: &agent.AgentSessionEvent_UserInputTranscribed_{
		UserInputTranscribed: &agent.AgentSessionEvent_UserInputTranscribed{Transcript: "A robust chef", IsFinal: true},
	}}
	require.Len(t, m.handleSessionEvent(final), 1)
}

func TestHandleSessionEvent_PrintsToolStepAsOneBlock(t *testing.T) {
	m := consoleFixture(false)
	ev := &agent.AgentSessionEvent{Event: &agent.AgentSessionEvent_FunctionToolsExecuted_{
		FunctionToolsExecuted: &agent.AgentSessionEvent_FunctionToolsExecuted{
			FunctionCalls: []*agent.FunctionCall{{CallId: "a", Name: "first"}, {CallId: "b", Name: "second"}},
		},
	}}
	require.Len(t, m.handleSessionEvent(ev), 1)
}

func TestHandleSessionEvent_MetricsFromTextlessReply(t *testing.T) {
	m := consoleFixture(false)
	ttfb := 0.25
	ev := &agent.AgentSessionEvent{Event: &agent.AgentSessionEvent_ConversationItemAdded_{
		ConversationItemAdded: &agent.AgentSessionEvent_ConversationItemAdded{Item: &agent.ChatContext_ChatItem{
			Item: &agent.ChatContext_ChatItem_Message{Message: &agent.ChatMessage{
				Role:    agent.ChatRole_ASSISTANT,
				Metrics: &agent.MetricsReport{TtsNodeTtfb: &ttfb},
			}},
		}},
	}}
	require.Empty(t, m.handleSessionEvent(ev))
	require.NotEmpty(t, m.metricsText)
}

func TestEndpointConsoleStaysInTextMode(t *testing.T) {
	m := consoleFixture(true)
	m.endpoint = "chat"
	for _, key := range []string{"ctrl+t", "esc"} {
		_, cmd := m.updateTextMode(keyPress(key))
		require.Nil(t, cmd, "must not open audio devices")
		require.True(t, m.textMode)
	}
	m.showShortcuts = true
	require.NotContains(t, m.render(), "audio mode")
	require.Contains(t, m.render(), "exit")
}

func TestConsoleWaitsForInputResponse(t *testing.T) {
	failure := "internal error"
	for _, tt := range []struct {
		name string
		resp *agent.SessionResponse
		done bool
	}{
		{"late mode change", &agent.SessionResponse{RequestId: "console-io-1", Response: &agent.SessionResponse_UpdateIo{UpdateIo: &agent.SessionResponse_UpdateIOResponse{}}}, false},
		{"late mode error", &agent.SessionResponse{RequestId: "console-io-1", Error: &failure}, false},
		{"stale input", &agent.SessionResponse{RequestId: "console-2", Response: &agent.SessionResponse_RunInput{RunInput: &agent.SessionResponse_RunInputResponse{}}}, false},
		{"input error without payload", &agent.SessionResponse{RequestId: "console-3", Error: &failure}, true},
		{"input reply", &agent.SessionResponse{RequestId: "console-3", Response: &agent.SessionResponse_RunInput{RunInput: &agent.SessionResponse_RunInputResponse{}}}, true},
		{"input reply without ID", &agent.SessionResponse{Response: &agent.SessionResponse_RunInput{RunInput: &agent.SessionResponse_RunInputResponse{}}}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := consoleFixture(true)
			m.pendingInputID = "console-3"
			m.textInput.Blur()
			next, _ := m.Update(sessionResponseMsg{resp: tt.resp})
			got := next.(consoleModel)
			if tt.done {
				require.Empty(t, got.pendingInputID)
				require.True(t, got.textInput.Focused())
			} else {
				require.Equal(t, "console-3", got.pendingInputID)
			}
		})
	}
}

func TestConsoleExitDetail(t *testing.T) {
	const hint = "Upgrade to Agents SDK 2.0.0 or newer, or omit --endpoint."
	for _, tc := range []struct {
		endpoint, output string
		hint             bool
	}{
		{"chat", "error: unrecognized arguments: --endpoint chat", true},
		{"chat", "error: unexpected argument '--endpoint' found", true},
		{"chat", "error: unknown option '--endpoint'", true},
		{"missing", "unknown text endpoint 'missing'. Available endpoints: chat", false},
		{"chat", "error: unexpected argument '--other' found", false},
		{"", "error: unexpected argument '--endpoint' found", false},
	} {
		detail := consoleExitDetail(&AgentProcess{logLines: []string{tc.output}}, tc.endpoint)
		require.Contains(t, detail, tc.output)
		require.Equal(t, tc.hint, strings.Contains(detail, hint), detail)
	}
}

func TestConsoleInputErrorUsesTranscript(t *testing.T) {
	m := consoleFixture(true)
	m.pendingInputID = "console-3"
	m.pipeline.Responses = make(chan *agent.SessionResponse)
	close(m.pipeline.Responses)
	failure := "turn failed"
	next, cmd := m.Update(sessionResponseMsg{resp: &agent.SessionResponse{
		RequestId: "console-3", Error: &failure,
	}})
	require.Empty(t, next.(consoleModel).pendingInputID)
	line := renderTurnEvent(turnEvent{Type: "error", Text: failure}, renderOptions{})
	require.Contains(t, line, "✗ agent error: turn failed")
	require.Equal(t, []tea.Msg{tea.Println(line)()}, consoleResponseMessages(cmd))
}

func TestConsoleAudioErrorsHaveOneDisplay(t *testing.T) {
	m := consoleFixture(true)
	failed, cmd := m.Update(audioInitResultMsg{err: errors.New("device failed")})
	require.Nil(t, cmd)
	require.Equal(t, 1, strings.Count(failed.(consoleModel).render(), "device failed"))

	// An SDK error is printed once and never installed as a local device error.
	failure := "audio switch failed"
	m.pipeline.Responses = make(chan *agent.SessionResponse)
	close(m.pipeline.Responses)
	next, cmd := m.Update(sessionResponseMsg{resp: &agent.SessionResponse{
		RequestId: "console-io-1", Error: &failure,
		Response: &agent.SessionResponse_UpdateIo{UpdateIo: &agent.SessionResponse_UpdateIOResponse{}},
	}})
	require.NotContains(t, next.(consoleModel).render(), failure)
	require.Equal(t, []tea.Msg{tea.Println(redStyle().Render(failure))()}, consoleResponseMessages(cmd))
}

func consoleResponseMessages(cmd tea.Cmd) []tea.Msg {
	var prints []tea.Msg
	for _, send := range cmd().(tea.BatchMsg) {
		if msg := send(); msg != nil {
			prints = append(prints, msg)
		}
	}
	return prints
}
