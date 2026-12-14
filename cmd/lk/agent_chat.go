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
		Description: "Start a new conversation with --scope or resume one with --thread-id. Requires a registered A2A text endpoint (default chat). Use the returned thread ID to inspect items or continue by voice with lk dispatch create --thread-id.",
		ArgsUsage:   "MESSAGE",
		Flags: append(targetFlags(true),
			&cli.StringFlag{Name: "scope", Usage: "Scope for a new conversation"},
			&cli.StringFlag{Name: "thread-id", Usage: "Continue this thread (AT_…)"},
		),
		Action: projectRead(chatOptions, sendAgentMessage),
	})
}

type chatRequest struct {
	agentTarget
	text, scope, thread string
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
		if result.ThreadID != "" {
			out.Resultf("Thread %s · %s\n", result.ThreadID, result.Status)
		}
	}
	if err != nil {
		return err
	}
	if asJSON {
		return util.PrintJSONTo(out.ResultWriter(), result)
	}
	return nil
}

// Live message traffic goes to the agent transport. Only the short-lived
// endpoint and thread grants cross this boundary. Never send the user's API session.
func agentMessage(ctx context.Context, c *public.Client, project string, o chatRequest, emit func(string)) (agentReply, error) {
	if localAgentAPI() && !o.local {
		return agentReply{}, errors.New("use --local-k8s when testing a local project")
	}
	caps, err := o.resolve(ctx, c, project)
	if err != nil {
		return agentReply{}, err
	}
	route, err := o.route(caps)
	if err != nil {
		return agentReply{}, err
	}
	grant := &auth.AgentThreadGrant{Write: true}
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
		return agentReply{}, err
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return agentReply{}, err
	}
	messageID := fmt.Sprintf("%x", id)
	message := map[string]any{"role": "ROLE_USER", "messageId": messageID, "parts": []map[string]string{{"text": o.text}}}
	if o.thread != "" {
		message["contextId"] = o.thread
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "SendStreamingMessage", "params": map[string]any{"message": message}})
	if err != nil {
		return agentReply{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, route+"/v1", bytes.NewReader(body))
	if err != nil {
		return agentReply{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("A2A-Version", "1.0")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	client := http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if o.local {
		transport := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", "127.0.0.1:8443")
		}}
		defer transport.CloseIdleConnections()
		client.Transport = transport
	}
	resp, err := client.Do(req)
	if err != nil {
		return agentReply{}, fmt.Errorf("send message %s: %w", messageID, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return agentReply{}, fmt.Errorf("text endpoint returned HTTP %d for message %s. Check the deployment, endpoint and thread permissions", resp.StatusCode, messageID)
	}
	result, err := readAgentReply(resp.Body, o.thread, emit)
	result.MessageID = messageID
	if err != nil {
		return result, fmt.Errorf("message %s: %w", messageID, err)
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

func readAgentReply(r io.Reader, thread string, emit func(string)) (agentReply, error) {
	doc := agentReply{ThreadID: thread}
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
			Error  *struct{ Message string }
		}
		if err := json.Unmarshal([]byte(data), &frame); err != nil {
			return doc, fmt.Errorf("read A2A event: %w", err)
		}
		if frame.Error != nil {
			return doc, errors.New(render.StripControls(frame.Error.Message))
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
			if !storeID.MatchString(id) || !strings.HasPrefix(id, "AT_") || (doc.ThreadID != "" && doc.ThreadID != id) {
				return doc, errors.New("unexpected conversation ID in reply")
			}
			doc.ThreadID = id
		}
		if event.TaskID != "" {
			doc.TaskID = event.TaskID
		} else if event.ID != "" {
			doc.TaskID = event.ID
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
	if doc.ThreadID == "" {
		return doc, errors.New("no thread returned by the text endpoint")
	}
	switch doc.Status {
	case "completed", "input_required":
		return doc, nil
	case "failed", "canceled", "cancelled", "rejected", "auth_required":
		return doc, fmt.Errorf("task ended with status %s", doc.Status)
	default:
		return doc, errors.New("stream closed before a terminal task status. Check thread history before resending")
	}
}
