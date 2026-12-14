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
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/public"
	"github.com/livekit/livekit-cli/v3/pkg/public/render"
	"github.com/livekit/livekit-cli/v3/pkg/util"
	"github.com/livekit/protocol/auth"
)

func init() {
	AgentCommands[0].Commands = append(AgentCommands[0].Commands, &cli.Command{
		Name:        "chat",
		Metadata:    userAuthOnly,
		Usage:       "Send a message to an agent's A2A text endpoint",
		Description: "Start a new conversation with --scope or resume one with --thread-id. Requires a registered A2A text endpoint (default chat). Use the returned thread ID to inspect items or continue by voice with lk dispatch create --thread-id. On interruption, inspect the task and history before sending again. With --json, check the exit code and the outcome field on failure.",
		ArgsUsage:   "MESSAGE",
		Flags: append(targetFlags(true),
			&cli.StringFlag{Name: "scope", Usage: "Scope for a new conversation"},
			&cli.StringFlag{Name: "thread-id", Usage: "Continue this thread (AT_…)"},
			&cli.StringFlag{Name: "task-id", Usage: "Answer an input-required A2A task on --thread-id"},
		),
		Action: projectRead(chatOptions, sendAgentMessage),
	})
}

type chatRequest struct {
	agentTarget
	text, scope, thread, task string
}

func chatOptions(cmd *cli.Command) (chatRequest, error) {
	target, err := targetOptions(cmd)
	if err != nil {
		return chatRequest{}, err
	}
	if target.endpoint == "" {
		target.endpoint = "chat"
	}
	o := chatRequest{agentTarget: target, text: strings.TrimSpace(strings.Join(cmd.Args().Slice(), " ")), scope: cmd.String("scope"), thread: cmd.String("thread-id")}
	if cmd.IsSet("task-id") {
		o.task = cmd.String("task-id")
		if o.thread == "" || !taskIDPattern.MatchString(o.task) {
			return o, errors.New("use a valid --task-id with --thread-id")
		}
	}
	if o.text == "" {
		return o, errors.New("provide a message")
	}
	if (o.scope == "") == (o.thread == "") {
		return o, errors.New("provide exactly one of --scope or --thread-id")
	}
	if o.thread != "" && (!storeID.MatchString(o.thread) || !strings.HasPrefix(o.thread, "AT_")) {
		return o, errors.New("invalid thread ID")
	}
	if len(o.scope) > 256 || (o.scope != "" && strings.TrimSpace(o.scope) == "") {
		return o, errors.New("invalid scope")
	}
	return o, nil
}

func sendAgentMessage(ctx context.Context, c *public.Client, project string, o chatRequest, asJSON bool) error {
	if o.task != "" {
		current, err := currentAgentTask(ctx, c, project, o)
		if err != nil {
			return chatFailure(project, o, agentReply{}, err, asJSON)
		}
		if current.Status != "input_required" {
			err := fmt.Errorf("task %s is %s. Only an input-required task can take a follow-up", o.task, current.Status)
			return chatFailure(project, o, agentReply{Status: current.Status}, err, asJSON)
		}
	}
	if !asJSON {
		out.Statusf("%s · %s", render.StripControls(o.name), render.StripControls(o.deployment))
	}
	result, err := agentMessage(ctx, c, project, o, func(s string) {
		if !asJSON {
			out.Resultf("%s", render.StripControls(s))
		}
	})
	if !asJSON {
		out.Resultf("\n")
		if err == nil {
			out.Resultf("Thread %s · task %s · %s\n", result.ThreadID, cmpOr(result.TaskID, "unknown"), result.Status)
		}
	}
	if err != nil {
		return chatFailure(project, o, result, err, asJSON)
	}
	if asJSON {
		return util.PrintJSONTo(out.ResultWriter(), result)
	}
	return nil
}

// Never infer rejection from a broken connection. The endpoint may have
// persisted a turn before we saw its first event.
var errChatUnconfirmed = errors.New("message outcome unconfirmed")
var errChatTaskEnded = errors.New("task ended with status")

func chatFailure(project string, o chatRequest, result agentReply, err error, asJSON bool) error {
	result.ThreadID = cmpOr(result.ThreadID, o.thread)
	result.TaskID = cmpOr(result.TaskID, o.task)
	result.Text = "" // Partial text is not a completed answer.
	outcome := "not_submitted"
	if errors.Is(err, errChatUnconfirmed) {
		outcome = "unconfirmed"
	} else if errors.Is(err, errChatTaskEnded) {
		outcome = "task_error"
	}
	guidance := "Before sending again, run these read-only commands with the same lk prefix, project and API environment."
	reads := chatRecoveryReads(o, result)
	if asJSON {
		failure := struct {
			agentReply
			ProjectID string   `json:"projectId"`
			Outcome   string   `json:"outcome"`
			Guidance  string   `json:"guidance"`
			Reads     []string `json:"reads"`
		}{result, project, outcome, guidance, reads}
		if writeErr := util.PrintJSONTo(out.ResultWriter(), failure); writeErr != nil {
			err = errors.Join(err, writeErr)
		}
	}
	return fmt.Errorf("%w\n%s · project %s · message %s · thread %s · task %s\n%s\n  %s",
		err, outcome, project, cmpOr(result.MessageID, "none"), cmpOr(result.ThreadID, "unknown"),
		cmpOr(result.TaskID, "unknown"), guidance, strings.Join(reads, "\n  "))
}

// Show only read operations. Do not copy the original command, which can
// contain credentials and the user's message.
func chatRecoveryReads(o chatRequest, result agentReply) []string {
	quote := func(s string) string {
		if s != render.StripControls(s) || strings.ContainsAny(s, "\n\t") {
			return "'<use original value>'"
		}
		return util.ShellQuote(s)
	}
	if result.ThreadID == "" {
		return []string{"agent thread list --json --scope=" + quote(o.scope), "agent thread items --json --newest-first THREAD_ID"}
	}
	var reads []string
	if result.TaskID != "" {
		cmd := "agent task get --json --agent-name=" + quote(o.name) + " --deployment=" + quote(cmpDeployment(o.deployment)) + " --endpoint=" + quote(o.endpoint)
		if o.local || localAgentAPI() {
			cmd += " --local-k8s"
		}
		reads = append(reads, cmd+" --thread-id="+result.ThreadID+" --task-id="+result.TaskID)
	}
	return append(reads, "agent thread items --json --newest-first "+result.ThreadID)
}

// Live message traffic goes to the agent transport. Only the short-lived
// endpoint and thread grants cross this boundary. Never send the user's API session.
func agentRPC(ctx context.Context, c *public.Client, project string, o chatRequest, method string, params map[string]any) (io.ReadCloser, error) {
	if localAgentAPI() && !o.local {
		return nil, errors.New("use --local-k8s when testing a local project")
	}
	caps, err := o.resolve(ctx, c, project)
	if err != nil {
		return nil, err
	}
	route, err := o.route(caps)
	if err != nil {
		return nil, err
	}
	grant := &auth.AgentThreadGrant{Write: method != "GetTask"}
	if o.thread != "" {
		grant.Read = true
		grant.ThreadIDs = []string{o.thread}
	} else {
		grant.Create = true
		grant.Scope = o.scope
	}
	source := publicAPITokenSource{client: c, projectID: project}
	// A private route requires permission at the front door as well as a
	// thread grant inside the worker. The unnamed production deployment
	// has no distinct grant selector (an empty field covers all deployments).
	endpoint := &auth.AgentEndpointGrant{Call: true, AgentName: o.name}
	if o.deployment != productionDeployment {
		endpoint.Deployment = o.deployment
	}
	token, _, err := source.Fetch(ctx, &auth.ClaimGrants{AgentEndpoint: endpoint, AgentThread: grant}, 2*time.Minute)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, route+"/v1", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("A2A-Version", "1.0")
	req.Header.Set("Content-Type", "application/json")
	if method == "SendStreamingMessage" {
		req.Header.Set("Accept", "text/event-stream")
	} else {
		req.Header.Set("Accept", "application/json")
	}
	client := http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if o.local {
		transport := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", "127.0.0.1:8443")
		}}
		transport.DisableKeepAlives = true
		client.Transport = transport
	}
	resp, err := client.Do(req)
	if err == nil && resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		err = fmt.Errorf("HTTP %d. Check the deployment, endpoint and thread permissions", resp.StatusCode)
	}
	if err != nil {
		if method == "SendStreamingMessage" {
			return nil, fmt.Errorf("%w: %w", errChatUnconfirmed, err)
		}
		return nil, fmt.Errorf("%s: %w", method, err)
	}
	return resp.Body, nil
}

func agentMessage(ctx context.Context, c *public.Client, project string, o chatRequest, emit func(string)) (agentReply, error) {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return agentReply{}, err
	}
	messageID := fmt.Sprintf("%x", id)
	message := map[string]any{"role": "ROLE_USER", "messageId": messageID, "parts": []map[string]string{{"text": o.text}}}
	if o.thread != "" {
		message["contextId"] = o.thread
	}
	if o.task != "" {
		message["taskId"] = o.task
	}
	body, err := agentRPC(ctx, c, project, o, "SendStreamingMessage", map[string]any{"message": message})
	if err != nil {
		return agentReply{ThreadID: o.thread, TaskID: o.task, MessageID: messageID}, err
	}
	defer body.Close()
	return agentStreamReply(body, o, messageID, emit)
}

func agentStreamReply(body io.Reader, o chatRequest, messageID string, emit func(string)) (agentReply, error) {
	result, err := readAgentReply(body, o.thread, o.task, emit)
	result.MessageID = messageID
	if err != nil {
		result.ThreadID = cmpOr(result.ThreadID, o.thread)
		result.TaskID = cmpOr(result.TaskID, o.task)
		if !errors.Is(err, errChatTaskEnded) {
			err = fmt.Errorf("%w: %w", errChatUnconfirmed, err)
		}
		return result, err
	}
	return result, nil
}

type agentReply struct {
	ThreadID  string `json:"threadId"`
	MessageID string `json:"messageId"`
	TaskID    string `json:"taskId,omitempty"`
	Status    string `json:"status"`
	Text      string `json:"text"`
}

type agentText struct{ Parts []struct{ Text string } }
type agentTextEvent struct {
	ID, TaskID, ContextID string
	Artifact              agentText
	Status                struct {
		State   string
		Message agentText
	}
}

func readAgentReply(r io.Reader, thread, task string, emit func(string)) (agentReply, error) {
	var doc agentReply
	var answer strings.Builder
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		data, ok := strings.CutPrefix(scanner.Text(), "data:")
		if !ok {
			continue
		}
		var frame struct {
			Result struct{ Task, ArtifactUpdate, StatusUpdate *agentTextEvent }
			Error  *struct{ Code int }
		}
		if err := json.Unmarshal([]byte(data), &frame); err != nil {
			return doc, fmt.Errorf("read A2A event: %w", err)
		}
		if frame.Error != nil {
			return doc, fmt.Errorf("A2A request failed (code %d)", frame.Error.Code)
		}
		event := frame.Result.Task
		if event == nil {
			event = frame.Result.ArtifactUpdate
		}
		if event == nil {
			event = frame.Result.StatusUpdate
		}
		if event == nil {
			continue
		}
		if id := event.ContextID; id != "" {
			if !storeID.MatchString(id) || !strings.HasPrefix(id, "AT_") || (thread != "" && thread != id) || (doc.ThreadID != "" && doc.ThreadID != id) {
				return doc, errors.New("unexpected conversation ID in reply")
			}
			doc.ThreadID = id
		}
		if id := cmpOr(event.TaskID, event.ID); id != "" {
			if !taskIDPattern.MatchString(id) || (task != "" && id != task) || (doc.TaskID != "" && id != doc.TaskID) {
				return doc, errors.New("unexpected task ID in reply")
			}
			doc.TaskID = id
		}
		if state := event.Status.State; state != "" {
			doc.Status = strings.ToLower(strings.TrimPrefix(render.StripControls(state), "TASK_STATE_"))
		}
		parts := event.Artifact.Parts
		if len(parts) == 0 && answer.Len() == 0 && doc.Status != "working" && doc.Status != "submitted" {
			parts = event.Status.Message.Parts
		}
		for _, part := range parts {
			if answer.Len()+len(part.Text) > 1<<20 {
				return doc, errors.New("reply exceeds 1 MiB")
			}
			answer.WriteString(part.Text)
			emit(part.Text)
		}
	}
	if err := scanner.Err(); err != nil {
		return doc, err
	}
	doc.Text = answer.String()
	if task != "" && doc.TaskID != task {
		return doc, errors.New("the text endpoint did not confirm the requested task")
	}
	if doc.ThreadID == "" {
		return doc, errors.New("no thread returned by the text endpoint")
	}
	switch doc.Status {
	case "completed", "input_required":
		return doc, nil
	case "failed", "canceled", "cancelled", "rejected", "auth_required":
		return doc, fmt.Errorf("%w %s", errChatTaskEnded, doc.Status)
	default:
		return doc, errors.New("stream closed before a terminal task status")
	}
}
