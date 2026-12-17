// Copyright 2024 LiveKit, Inc.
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
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/util"
	"github.com/livekit/protocol/livekit"
	"github.com/livekit/protocol/utils"
	lksdk "github.com/livekit/server-sdk-go/v2"
)

var (
	DispatchCommands = []*cli.Command{
		{
			Name:  "dispatch",
			Usage: "Create, list, and delete agent dispatches",
			Commands: []*cli.Command{
				{
					Name:      "list",
					Usage:     "List all agent dispatches in a room",
					Before:    createDispatchClient,
					Action:    listAgentDispatches,
					Flags:     []cli.Flag{jsonFlag},
					ArgsUsage: "ROOM_NAME",
				},
				{
					Name:      "get",
					Usage:     "Get an agent dispatch by room and ID",
					Before:    createDispatchClient,
					Action:    getAgentDispatch,
					Flags:     []cli.Flag{jsonFlag},
					ArgsUsage: "ROOM_NAME ID",
				},
				{
					Name:   "create",
					Usage:  "Create an agent dispatch",
					Before: createDispatchClient,
					Action: createAgentDispatch,
					Flags: []cli.Flag{
						&cli.StringFlag{
							Name:  "room",
							Usage: "room name",
						},
						&cli.BoolFlag{
							Name:  "new-room",
							Usage: "when set, will generate a unique room name",
						},
						&cli.StringFlag{
							Name:  "agent-name",
							Usage: "agent to dispatch",
						},
						&cli.StringFlag{
							Name:    "deployment",
							Usage:   "deployment of the agent to dispatch to (leave empty for production)",
							Aliases: []string{"d"},
						},
						&cli.StringFlag{
							Name:  "metadata",
							Usage: "metadata to send to agent",
						},
						&cli.StringFlag{
							Name:  "thread-id",
							Usage: "agent thread the dispatched call reads and writes",
						},
						jsonFlag,
					},
				},
				{
					Name:      "delete",
					Usage:     "Delete an agent dispatch",
					Before:    createDispatchClient,
					Action:    deleteAgentDispatch,
					Flags:     []cli.Flag{jsonFlag},
					ArgsUsage: "ROOM_NAME ID",
				},
			},
		},
	}

	dispatchClient *lksdk.AgentDispatchClient
)

func createDispatchClient(ctx context.Context, cmd *cli.Command) (context.Context, error) {
	pc, err := loadProjectForSDK(ctx, cmd)
	if err != nil {
		return nil, err
	}

	// A local signed-in project advertises its in-cluster address, which
	// only the cluster DNS resolves locally. Use the same TLS forward as chat.
	if isSessionProject(pc) && localAgentAPI() {
		sub := localProjectName(pc.URL)
		if sub == "" {
			return nil, errors.New("the local session project has no known local-k8s dispatch route")
		}
		pc.URL = "https://" + sub + ".livekit.localhost:8443"
	}

	dispatchClient = lksdk.NewAgentDispatchServiceClient(pc.URL, pc.APIKey, pc.APISecret, withDefaultClientOpts(pc)...)
	return nil, nil
}

func getAgentDispatch(ctx context.Context, cmd *cli.Command) error {
	if cmd.Args().Len() == 0 {
		return cli.ShowSubcommandHelp(cmd)
	}
	roomName := cmd.Args().First()
	if roomName == "" {
		return errors.New("room name is required")
	}
	id := cmd.Args().Get(1)
	if id == "" {
		return errors.New("dispatch ID is required")
	}

	return listDispatchAndPrint(cmd, &livekit.ListAgentDispatchRequest{
		Room:       roomName,
		DispatchId: id,
	})
}

func listAgentDispatches(ctx context.Context, cmd *cli.Command) error {
	if cmd.Args().Len() == 0 {
		return cli.ShowSubcommandHelp(cmd)
	}
	roomName := cmd.Args().First()
	if roomName == "" {
		return errors.New("room name is required")
	}

	return listDispatchAndPrint(cmd, &livekit.ListAgentDispatchRequest{
		Room: roomName,
	})
}

func listDispatchAndPrint(cmd *cli.Command, req *livekit.ListAgentDispatchRequest) error {
	if cmd.Args().Len() == 0 {
		return cli.ShowSubcommandHelp(cmd)
	}
	printVerboseRequest(cmd, req)
	res, err := dispatchClient.ListDispatch(context.Background(), req)
	if err != nil {
		return err
	}
	if cmd.Bool("json") {
		util.PrintJSON(res)
	} else {
		table := util.CreateTable().
			Headers("DispatchID", "Room", "AgentName", "Deployment", "ThreadID", "Metadata")
		for _, item := range res.AgentDispatches {
			if item == nil {
				continue
			}

			table.Row(
				item.Id,
				item.Room,
				item.AgentName,
				item.Deployment,
				item.ThreadId,
				item.Metadata,
			)
		}
		out.Result(table)
	}
	return nil
}

func createAgentDispatch(ctx context.Context, cmd *cli.Command) error {
	req := &livekit.CreateAgentDispatchRequest{
		Room:       cmd.String("room"),
		AgentName:  cmd.String("agent-name"),
		Deployment: cmd.String("deployment"),
		Metadata:   cmd.String("metadata"),
		ThreadId:   cmd.String("thread-id"),
	}
	if req.ThreadId != "" && (!storeID.MatchString(req.ThreadId) || !strings.HasPrefix(req.ThreadId, "AT_")) {
		return errors.New("expected an AT_… thread ID for --thread-id")
	}
	if req.Deployment == productionDeployment {
		req.Deployment = ""
	}
	if cmd.Bool("new-room") {
		req.Room = newRoomName()
	}
	if req.Room == "" {
		_ = cli.ShowSubcommandHelp(cmd)
		return errors.New("room or new-room is required")
	}
	if req.AgentName == "" {
		_ = cli.ShowSubcommandHelp(cmd)
		return errors.New("agent-name is required")
	}
	printVerboseRequest(cmd, req)

	info, err := dispatchClient.CreateDispatch(context.Background(), req)
	if err != nil {
		return err
	}

	if cmd.Bool("json") {
		util.PrintJSON(info)
	} else {
		out.Resultf("Dispatch created: %v\n", info)
	}

	return nil
}

func deleteAgentDispatch(ctx context.Context, cmd *cli.Command) error {
	if cmd.Args().Len() == 0 {
		return cli.ShowSubcommandHelp(cmd)
	}

	roomName := cmd.Args().First()
	if roomName == "" {
		return errors.New("room name is required")
	}
	id := cmd.Args().Get(1)
	if id == "" {
		return errors.New("dispatch ID is required")
	}

	info, err := dispatchClient.DeleteDispatch(ctx, &livekit.DeleteAgentDispatchRequest{
		Room:       roomName,
		DispatchId: id,
	})
	if err != nil {
		return err
	}

	if cmd.Bool("json") {
		util.PrintJSON(info)
	} else {
		out.Resultf("Dispatch deleted: %v\n", info)
	}
	return nil
}

func newRoomName() string {
	return utils.NewGuid("room-")
}
