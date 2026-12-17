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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/public"
	"github.com/livekit/livekit-cli/v3/pkg/public/oapi"
	"github.com/livekit/livekit-cli/v3/pkg/public/render"
	"github.com/livekit/livekit-cli/v3/pkg/util"
)

var taskIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,256}$`)

func taskFlags() []cli.Flag {
	return append(targetFlags(true),
		&cli.StringFlag{Name: "thread-id", Required: true, Usage: "Thread that owns the task (AT_…)"},
		&cli.StringFlag{Name: "task-id", Required: true, Usage: "Exact task ID returned by the A2A endpoint (AST_…)"},
	)
}

func init() {
	AgentCommands[0].Commands = append(AgentCommands[0].Commands, &cli.Command{
		Name: "task", Usage: "Inspect or cancel live A2A tasks", Metadata: userAuthOnly,
		Description: "Use the same agent, endpoint, deployment, thread and task returned by the original chat. To answer an input request, use lk agent chat --thread-id AT_… --task-id AST_… with a message.",
		Commands: []*cli.Command{
			{Name: "get", Usage: "Read the current state and pending question", Flags: taskFlags(), Action: projectRead(taskOptions, runTaskAction)},
			{Name: "cancel", Usage: "Cancel a submitted, working or waiting task", Flags: append(taskFlags(), &cli.StringFlag{Name: "confirm", Required: true, Usage: "Repeat the task ID to confirm cancellation"}), Action: projectRead(taskOptions, runTaskAction)},
		},
	})
}

type taskAction struct {
	chatRequest
	cancel bool
}

func taskOptions(cmd *cli.Command) (taskAction, error) {
	target, err := targetOptions(cmd)
	if err != nil {
		return taskAction{}, err
	}
	if target.endpoint == "" {
		target.endpoint = "chat"
	}
	o := taskAction{chatRequest: chatRequest{agentTarget: target, thread: cmd.String("thread-id"), task: cmd.String("task-id")}, cancel: cmd.Name == "cancel"}
	if o.name == "" || !storeID.MatchString(o.thread) || !strings.HasPrefix(o.thread, "AT_") || !taskIDPattern.MatchString(o.task) {
		return o, errors.New("provide a named agent, AT_… thread ID and a task ID")
	}
	if o.cancel && cmd.String("confirm") != o.task {
		return o, errors.New("--confirm must exactly match --task-id. Nothing was cancelled")
	}
	return o, nil
}

type agentTaskState struct {
	ThreadID string `json:"threadId"`
	TaskID   string `json:"taskId"`
	Status   string `json:"status"`
	Question string `json:"question,omitempty"`
}

func runTaskAction(ctx context.Context, c *public.Client, project string, o taskAction, asJSON bool) error {
	state, err := currentAgentTask(ctx, c, project, o.chatRequest)
	if err != nil {
		return err
	}
	if o.cancel {
		switch state.Status {
		case "submitted", "working", "input_required":
		default:
			return fmt.Errorf("task %s is %s. Nothing was cancelled", o.task, state.Status)
		}
		state, err = requestAgentTask(ctx, c, project, o.chatRequest, "CancelTask")
		if err != nil {
			return err
		}
		if state.Status != "canceled" {
			return errors.New("cancellation was not confirmed. Recheck with lk agent task get")
		}
	}
	if asJSON {
		return util.PrintJSONTo(out.ResultWriter(), state)
	}
	out.Resultf("%s · %s · %s\nThread %s · task %s · %s\n", project, render.StripControls(o.name), render.StripControls(o.deployment), state.ThreadID, state.TaskID, state.Status)
	if state.Question != "" {
		out.Result(render.StripControls(state.Question))
	}
	return nil
}

func currentAgentTask(ctx context.Context, c *public.Client, project string, o chatRequest) (agentTaskState, error) {
	thread, err := c.GetThread(ctx, project, o.thread)
	if err != nil {
		return agentTaskState{}, cloudOnlyAPIError(err)
	}
	if util.Deref(thread.ThreadId) != o.thread {
		return agentTaskState{}, errors.New("the project did not confirm the selected thread")
	}
	return requestAgentTask(ctx, c, project, o, "GetTask")
}

// A2A task requests carry id and contextId side by side. Unlike persisted
// thread tasks, the endpoint can answer and cancel a live input request.
func requestAgentTask(ctx context.Context, c *public.Client, project string, o chatRequest, method string) (agentTaskState, error) {
	params := map[string]any{"id": o.task, "contextId": o.thread}
	if method == "GetTask" {
		params["historyLength"] = 0
	}
	body, err := agentRPC(ctx, c, project, o, method, params)
	if err != nil {
		return agentTaskState{}, err
	}
	defer body.Close()
	const maxResponse = 1 << 20
	data, err := io.ReadAll(io.LimitReader(body, maxResponse+1))
	if err != nil {
		return agentTaskState{}, err
	}
	if len(data) > maxResponse {
		return agentTaskState{}, errors.New("task response exceeds 1 MiB")
	}
	// Task rows may contain private history, arguments and metadata. Project
	// only the current state and the pending question, even for JSON output.
	var frame struct {
		Result *agentTextEvent
		Error  *struct{ Code int }
	}
	if err := json.Unmarshal(data, &frame); err != nil {
		return agentTaskState{}, errors.New("invalid A2A task response")
	}
	if frame.Error != nil {
		return agentTaskState{}, fmt.Errorf("%s failed (A2A error %d). Check the task and thread on the selected deployment", method, frame.Error.Code)
	}
	t := frame.Result
	if t == nil || t.ContextID != o.thread || t.ID != o.task {
		return agentTaskState{}, errors.New("the endpoint did not confirm the selected task and thread")
	}
	state := oapi.LivekitAgentAgentTaskStatus(strings.TrimPrefix(t.Status.State, "TASK_STATE_"))
	if !state.Valid() || state == oapi.UNSPECIFIED {
		return agentTaskState{}, errors.New("unrecognized A2A task state")
	}
	result := agentTaskState{ThreadID: o.thread, TaskID: o.task, Status: strings.ToLower(string(state))}
	if state == oapi.INPUTREQUIRED {
		var question strings.Builder
		for _, part := range t.Status.Message.Parts {
			question.WriteString(part.Text)
		}
		result.Question = question.String()
	}
	return result, nil
}
