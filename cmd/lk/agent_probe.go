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
	"crypto/rand"
	"errors"
	"fmt"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/public"
	"github.com/livekit/livekit-cli/v3/pkg/public/oapi"
	"github.com/livekit/livekit-cli/v3/pkg/public/render"
	"github.com/livekit/livekit-cli/v3/pkg/util"
)

func init() {
	AgentCommands[0].Commands = append(AgentCommands[0].Commands, &cli.Command{
		Name: "probe", Metadata: userAuthOnly,
		Usage:       "Check A2A continuity in a fresh test thread",
		Description: "Sends two real messages, checks a fact from the first turn and reopens stored history. The thread has a one-hour idle TTL. This diagnostic never submits an evaluation. Supply a test deployment or confirm the production target explicitly.",
		Flags: append(targetFlags(true),
			&cli.StringFlag{Name: "revision", Required: true, Usage: "Revision under test (operator-supplied label)"},
			&cli.StringFlag{Name: "message", Required: true, Usage: "First test turn, containing a unique fact"},
			&cli.StringFlag{Name: "follow-up", Required: true, Usage: "Ask for the fact without repeating it"},
			&cli.StringFlag{Name: "expect", Required: true, Usage: "Fact to recall in the second reply"},
		),
		Action: projectRead(probeOptions, runAgentProbe),
	})
}

type probeRequest struct {
	agentTarget
	revision, message, followUp, expect string
	yes                                 bool
}

func probeOptions(cmd *cli.Command) (probeRequest, error) {
	t, err := targetOptions(cmd)
	if err != nil {
		return probeRequest{}, err
	}
	if t.endpoint == "" {
		t.endpoint = "chat"
	}
	o := probeRequest{agentTarget: t, revision: strings.TrimSpace(cmd.String("revision")), message: strings.TrimSpace(cmd.String("message")), followUp: strings.TrimSpace(cmd.String("follow-up")), expect: strings.TrimSpace(cmd.String("expect")), yes: cmd.Bool("yes")}
	if o.name == "" || o.revision == "" || len(o.revision) > 128 || o.message == "" || o.followUp == "" || o.expect == "" {
		return o, errors.New("provide a named agent, revision (up to 128 bytes), two test turns and an expected fact")
	}
	if !strings.Contains(o.message, o.expect) || strings.Contains(strings.ToLower(o.followUp), strings.ToLower(o.expect)) {
		return o, errors.New("--expect must appear in --message and be absent from --follow-up")
	}
	return o, requireYesIfCantAsk(cmd, "the probe sends two real messages in a fresh scope")
}

type continuityEvidence struct {
	Project           string       `json:"projectId"`
	Agent             string       `json:"agentName"`
	Deployment        string       `json:"deployment"`
	Revision          string       `json:"revisionLabel"`
	Scope             string       `json:"scope"`
	Thread            string       `json:"threadId"`
	Replies           []agentReply `json:"replies"`
	Recall            bool         `json:"recall"`
	Restored          bool         `json:"historyRestored"`
	ProductionScoring bool         `json:"productionScoring"`
	Passed            bool         `json:"passed"`
}

func runAgentProbe(ctx context.Context, c *public.Client, project string, o probeRequest, asJSON bool) error {
	if localAgentAPI() && !o.local {
		return errors.New("use --local-k8s when testing a local project")
	}
	caps, err := o.resolve(ctx, c, project)
	if err != nil {
		return err
	}
	if !util.Deref(caps.CanCallEndpoints) || !util.Deref(caps.CanReadThreads) || !util.Deref(caps.CanManageDatabases) {
		return errors.New("the probe requires endpoint call, AgentDB read and manage permissions")
	}
	if _, err := o.route(caps); err != nil {
		return err
	}
	title := fmt.Sprintf("Send two test messages to %s · %s in %s?", o.name, o.deployment, project)
	if err := confirmAction(ctx, o.yes, title, "Creates one test thread with a one-hour idle TTL. The handler and its tools will run.", "probe cancelled"); err != nil {
		return err
	}
	e := continuityEvidence{Project: project, Agent: o.name, Deployment: o.deployment, Revision: o.revision}
	e.Scope, e.Thread, err = newProbeThread(ctx, c, project, map[string]string{"purpose": "a2a-continuity-test", "revision": o.revision})
	if err != nil {
		return err
	}
	if !asJSON {
		out.Statusf("A2A test · %s · %s · revision label %s\nScope %s · %s · no production scoring", o.name, o.deployment, render.StripControls(o.revision), e.Scope, e.Thread)
	}
	probeErr := checkProbe(ctx, c, o, &e, asJSON)
	e.Passed = probeErr == nil
	if asJSON {
		if err := util.PrintJSONTo(out.ResultWriter(), e); err != nil {
			return err
		}
	} else {
		out.Resultf("Recalled fact: %t · restored history: %t · passed: %t\n", e.Recall, e.Restored, e.Passed)
	}
	return probeErr
}

func checkProbe(ctx context.Context, c *public.Client, o probeRequest, e *continuityEvidence, asJSON bool) error {
	var expected []string
	for i, message := range []string{o.message, o.followUp} {
		reply, err := agentMessage(ctx, c, e.Project, chatRequest{agentTarget: o.agentTarget, text: message, thread: e.Thread}, func(string) {})
		e.Replies = append(e.Replies, reply)
		if err != nil {
			return err
		}
		if !asJSON {
			out.Resultf("Turn %d · %s · %s\n", i+1, render.StripControls(reply.TaskID), render.StripControls(reply.Text))
		}
		if reply.Status != "completed" || reply.Text == "" || reply.TaskID == "" || (i == 1 && reply.TaskID == e.Replies[0].TaskID) {
			return errors.New("missing distinct completed task evidence for this turn")
		}
		expected = append(expected, message, reply.Text)
	}
	e.Recall = strings.Contains(e.Replies[1].Text, o.expect)
	// Read persisted messages independently. A returned context ID alone
	// cannot establish that the agent saved either turn.
	items, _, err := readPages(public.PageOptions{Limit: 100}, func(page public.PageOptions) ([]oapi.LivekitAgentAgentThreadItem, string, error) {
		return c.GetThreadItems(ctx, e.Project, e.Thread, "", oapi.SORTORDERASC, page)
	})
	if err != nil {
		return cloudOnlyAPIError(err)
	}
	for _, item := range items {
		chat, _ := util.Deref(item.Item).AsLivekitAgentChatContextChatItem4()
		if chat.Message == nil {
			continue
		}
		role := strings.ToLower(string(util.Deref(chat.Message.Role)))
		if (len(expected)%2 == 0 && role != "user") || (len(expected)%2 == 1 && role != "assistant") {
			continue
		}
		var text strings.Builder
		for _, part := range util.Deref(chat.Message.Content) {
			t, _ := part.AsLivekitAgentChatMessageChatContent0()
			text.WriteString(util.Deref(t.Text))
		}
		if strings.TrimSpace(text.String()) == strings.TrimSpace(expected[0]) {
			expected = expected[1:]
			if len(expected) == 0 {
				e.Restored = true
				break
			}
		}
	}
	if !e.Restored {
		return errors.New("could not restore both turns in the first 100 stored events")
	}
	if !e.Recall {
		return errors.New("the follow-up reply did not contain the expected fact")
	}
	return nil
}

// Each probe uses its own scope, even when two runs target the same worker.
// The idle TTL protects against retaining abandoned test conversations.
func newProbeThread(ctx context.Context, c *public.Client, project string, attrs map[string]string) (scope, threadID string, err error) {
	scope = "lk-probe-" + rand.Text()
	ttl := "3600s"
	thread, err := c.CreateThread(ctx, project, oapi.ThreadServiceCreateThreadJSONRequestBody{Scope: &scope, IdleTtl: &ttl, Attributes: &attrs})
	if err != nil {
		return scope, "", cloudOnlyAPIError(err)
	}
	threadID = util.Deref(thread.ThreadId)
	if !storeID.MatchString(threadID) || !strings.HasPrefix(threadID, "AT_") || util.Deref(thread.Scope) != scope {
		return scope, "", errors.New("the API did not return a thread in the requested test scope")
	}
	return scope, threadID, nil
}
