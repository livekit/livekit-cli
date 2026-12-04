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

	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/public"
	"github.com/livekit/livekit-cli/v3/pkg/public/render"
	"github.com/livekit/livekit-cli/v3/pkg/util"
)

// init appends the Public-API-only API key subcommands to `lk project`. Like
// member/invite, they run only as a signed-in user; the project
// comes from the global --project flag (or a cached alias).
func init() {
	keyCommand := &cli.Command{
		Name:     "key",
		Usage:    "Manage API keys of a LiveKit Cloud project",
		Metadata: userAuthOnly,
		Commands: []*cli.Command{
			{
				Name:      "list",
				Usage:     "List project API keys",
				UsageText: "lk project key list [--mine] [--include-agent-keys] --project PROJECT",
				Action:    listProjectKeys,
				Flags: []cli.Flag{
					&cli.BoolFlag{Name: "mine", Usage: "Only list keys owned by you"},
					&cli.BoolFlag{Name: "include-agent-keys", Usage: "Include keys created for cloud agents"},
					jsonFlag,
				},
			},
			{
				Name:      "create",
				Usage:     "Generate a new API key and secret",
				UsageText: "lk project key create [--description TEXT] [--service-account] --project PROJECT",
				Action:    createProjectKey,
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "description", Usage: "Human-readable `DESCRIPTION` for the key"},
					&cli.BoolFlag{Name: "service-account", Usage: "Create a project-owned key that is not tied to your user"},
					jsonFlag,
				},
			},
			{
				Name:      "delete",
				Usage:     "Revoke an API key",
				UsageText: "lk project key delete API_KEY --project PROJECT",
				ArgsUsage: "API_KEY",
				Action:    deleteProjectKey,
				Flags:     []cli.Flag{jsonFlag},
			},
		},
	}

	// ProjectCommands[0] is the `project` command.
	ProjectCommands[0].Commands = append(ProjectCommands[0].Commands, keyCommand)
}

func listProjectKeys(ctx context.Context, cmd *cli.Command) error {
	client, conf, user, err := requireCloudClient(cmd)
	if err != nil {
		return err
	}
	projectID, err := resolveProjectRef(ctx, cmd, conf, user, "")
	if err != nil {
		return err
	}
	filter := public.KeyFilter{IncludeAgentKeys: cmd.Bool("include-agent-keys")}
	if cmd.Bool("mine") {
		if filter.IncludeAgentKeys {
			return errors.New("--mine and --include-agent-keys cannot be combined")
		}
		// The Public API's id for the signed-in user, which the stored session
		// may not record.
		me, err := client.GetCurrentUser(ctx)
		if err != nil {
			return cloudOnlyAPIError(err)
		}
		// An empty owner would list everyone's keys.
		if filter.OwnerID = util.Deref(me.Id); filter.OwnerID == "" {
			return errors.New("unexpected response from server: missing user id")
		}
	}
	keys, err := client.ListKeys(ctx, projectID, filter)
	if err != nil {
		return cloudOnlyAPIError(err)
	}
	return render.AccessKeys(out, cmd.Bool("json"), keys)
}

func createProjectKey(ctx context.Context, cmd *cli.Command) error {
	client, conf, user, err := requireCloudClient(cmd)
	if err != nil {
		return err
	}
	projectID, err := resolveProjectRef(ctx, cmd, conf, user, "")
	if err != nil {
		return err
	}
	key, err := client.GenerateKey(ctx, projectID, cmd.String("description"), cmd.Bool("service-account"))
	if err != nil {
		return cloudOnlyAPIError(err)
	}
	if cmd.Bool("json") {
		util.PrintJSON(key)
		return nil
	}
	out.Status("Created API key. Store the secret now; it cannot be retrieved again.")
	out.Resultf("API Key:    %s\n", util.Accented(util.Deref(key.ApiKey)))
	out.Resultf("API Secret: %s\n", util.Accented(util.Deref(key.Secret)))
	return nil
}

func deleteProjectKey(ctx context.Context, cmd *cli.Command) error {
	client, conf, user, err := requireCloudClient(cmd)
	if err != nil {
		return err
	}
	apiKey, err := requireArg(cmd, "API key")
	if err != nil {
		return err
	}
	projectID, err := resolveProjectRef(ctx, cmd, conf, user, "")
	if err != nil {
		return err
	}
	if err := confirmDestroy(ctx, cmd, fmt.Sprintf("Revoke API key %s? Anything using it will stop working.", apiKey),
		fmt.Sprintf("this revokes API key %s, and anything using it stops working", apiKey)); err != nil {
		return err
	}
	if err := client.DeleteKey(ctx, projectID, apiKey); err != nil {
		return cloudOnlyAPIError(err)
	}
	return util.RenderAction(out, cmd.Bool("json"), "apiKey", apiKey, "deleted", fmt.Sprintf("Revoked API key %s", util.Accented(apiKey)))
}
