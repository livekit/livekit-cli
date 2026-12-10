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
	"fmt"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/public/oapi"
	"github.com/livekit/livekit-cli/v3/pkg/public/render"
	"github.com/livekit/livekit-cli/v3/pkg/util"
	"github.com/livekit/protocol/livekit"
)

var simulateListCommand = &cli.Command{
	Name:            "list",
	Usage:           "List the project's most recent simulation runs",
	HideHelpCommand: true,
	Before: func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
		if err := simulateListModeFlags.validate(cmd); err != nil {
			return nil, err
		}
		if userAuthEnabled(cmd) {
			return nil, nil
		}
		return loadSimulateProject(ctx, cmd)
	},
	Action: listSimulationRuns,
	Flags: []cli.Flag{
		&cli.IntFlag{
			Name:  "limit",
			Usage: "Number `N` of runs to return. If unset, defaults to the API page size. API-key authentication only; not available with --user-auth.",
		},
		// user-auth only: the Public API filters by status and is
		// cursor-paginated.
		&cli.StringFlag{
			Name:  "status",
			Usage: "Filter by `STATUS` (running, completed, failed, cancelled, ...) (signed-in users only; not with an API key)",
		},
		&cli.StringFlag{
			Name:  "cursor",
			Usage: "Page `CURSOR` from a prior --json listing (signed-in users only; not with an API key)",
		},
		jsonFlag,
	},
}

// simulateListModeFlags: --limit walks the API-key endpoint's pages; the Public
// API list instead takes --status and a --cursor.
var simulateListModeFlags = authModeFlags{
	legacyOnly:   []string{"limit"},
	userAuthOnly: []string{"status", "cursor"},
}

// listSimulationRuns prints runs newest first, without jobs. Pass/fail detail
// lives in `view`.
func listSimulationRuns(ctx context.Context, cmd *cli.Command) error {
	if userAuthEnabled(cmd) {
		return cloudListSimulationRuns(ctx, cmd)
	}

	pc := simulateProjectConfig
	client := newSimulationClient(pc)

	limit := cmd.Int("limit")
	var runs []*livekit.SimulationRun
	var resp *livekit.SimulationRun_List_Response
	for resp == nil || (len(runs) < limit && resp.NextPageToken.GetToken() != "") {
		req := &livekit.SimulationRun_List_Request{ProjectId: pc.ProjectId}
		if resp != nil {
			req.PageToken = &livekit.TokenPagination{Token: resp.NextPageToken.GetToken()}
		}
		pageCtx, cancel := context.WithTimeout(ctx, simulationAPITimeout)
		var err error
		resp, err = client.ListSimulationRuns(pageCtx, req)
		cancel()
		if err != nil {
			return fmt.Errorf("unable to list simulation runs: %w", err)
		}
		runs = append(runs, resp.Runs...)
	}
	if limit > 0 && len(runs) > limit {
		runs = runs[:limit]
	}

	if cmd.Bool("json") {
		util.PrintJSON(&livekit.SimulationRun_List_Response{Runs: runs})
		return nil
	}

	if len(runs) == 0 {
		out.Status("No simulation runs found")
		return nil
	}

	var rows [][]string
	for _, run := range runs {
		rows = append(rows, []string{
			run.GetId(),
			util.FormatRFC3339(run.GetCreatedAt().AsTime(), "---"),
			strings.TrimPrefix(run.GetStatus().String(), "STATUS_"),
			strings.TrimPrefix(run.GetMode().String(), "SIMULATION_MODE_"),
			run.GetAgentName(),
			run.GetPersonaModel(),
		})
	}

	t := util.CreateTable().
		Headers("ID", "Created At", "Status", "Mode", "Agent", "Persona Model").
		Rows(rows...)
	out.Result(t)
	fmt.Fprintf(out.StatusWriter(), "To open a run: %s\n", viewCommandHint("<run-id>"))
	return nil
}

func cloudListSimulationRuns(ctx context.Context, cmd *cli.Command) error {
	client, projectID, err := simulationProjectID(ctx, cmd)
	if err != nil {
		return err
	}
	params := &oapi.SimulationServiceListSimulationRunsParams{}
	if status := cmd.String("status"); status != "" {
		s, err := parseSimulationRunStatus(status)
		if err != nil {
			return err
		}
		params.Status = &s
	}
	if cursor := cmd.String("cursor"); cursor != "" {
		params.PageCursor = &cursor
	}
	runs, nextCursor, err := client.ListSimulationRuns(ctx, projectID, params)
	if err != nil {
		return cloudAPIError(err)
	}
	return render.SimulationRunsPage(out, cmd.Bool("json"), runs, nextCursor)
}

// simulationRunStatuses is only the hint in the --status error; Valid decides
// what is accepted.
var simulationRunStatuses = []oapi.LivekitSimulationRunStatus{
	oapi.LivekitSimulationRunStatusSTATUSPENDINGUPLOAD,
	oapi.LivekitSimulationRunStatusSTATUSGENERATING,
	oapi.LivekitSimulationRunStatusSTATUSRUNNING,
	oapi.LivekitSimulationRunStatusSTATUSSUMMARIZING,
	oapi.LivekitSimulationRunStatusSTATUSCOMPLETED,
	oapi.LivekitSimulationRunStatusSTATUSFAILED,
	oapi.LivekitSimulationRunStatusSTATUSCANCELLED,
}

// parseSimulationRunStatus parses a --status value, such as running or
// STATUS_RUNNING.
func parseSimulationRunStatus(name string) (oapi.LivekitSimulationRunStatus, error) {
	status := oapi.LivekitSimulationRunStatus("STATUS_" + strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(name)), "STATUS_"))
	if status.Valid() {
		return status, nil
	}
	valid := make([]string, len(simulationRunStatuses))
	for i, s := range simulationRunStatuses {
		valid[i] = strings.ToLower(strings.TrimPrefix(string(s), "STATUS_"))
	}
	return "", fmt.Errorf("invalid simulation status %q (expected one of: %s)", name, strings.Join(valid, ", "))
}
