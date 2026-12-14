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

package public

import (
	"context"

	"github.com/livekit/livekit-cli/v3/pkg/public/oapi"
)

func (c *Client) ListDatabases(ctx context.Context, projectID string, page PageOptions) ([]oapi.LivekitAgentDBAgentDatabase, string, error) {
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	size, cursor := page.params()
	resp, err := c.gen.DatabaseServiceListDatabasesWithResponse(ctx, projectID, &oapi.DatabaseServiceListDatabasesParams{
		PageCursor: cursor, PagePageSize: size,
	})
	if err != nil {
		return nil, "", err
	}
	if resp.JSON200 == nil {
		return nil, "", responseError(resp.StatusCode(), resp.Body)
	}
	return items(resp.JSON200.Items), pageCursor(resp.JSON200.PageInfo), nil
}

func (c *Client) ListThreads(ctx context.Context, projectID string, scope string, page PageOptions) ([]oapi.LivekitAgentAgentThreadThread, string, error) {
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	size, cursor := page.params()
	resp, err := c.gen.ThreadServiceListThreadsWithResponse(ctx, projectID, &oapi.ThreadServiceListThreadsParams{
		Scope: &scope, PageCursor: cursor, PagePageSize: size,
	})
	if err != nil {
		return nil, "", err
	}
	if resp.JSON200 == nil {
		return nil, "", responseError(resp.StatusCode(), resp.Body)
	}
	return items(resp.JSON200.Items), pageCursor(resp.JSON200.PageInfo), nil
}

func (c *Client) GetThreadTasks(ctx context.Context, projectID string, id string, status *oapi.LivekitAgentAgentTaskStatus, page PageOptions) ([]oapi.LivekitAgentAgentTaskTask, string, error) {
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	size, cursor := page.params()
	resp, err := c.gen.ThreadServiceGetThreadTasksWithResponse(ctx, projectID, id, &oapi.ThreadServiceGetThreadTasksParams{
		Status: status, PageCursor: cursor, PagePageSize: size,
	})
	if err != nil {
		return nil, "", err
	}
	if resp.JSON200 == nil {
		return nil, "", responseError(resp.StatusCode(), resp.Body)
	}
	return items(resp.JSON200.Items), pageCursor(resp.JSON200.PageInfo), nil
}

func (c *Client) GetThreadItems(ctx context.Context, projectID string, id string, agent string, order oapi.LivekitPublicapiCommonV1SortOrder, page PageOptions) ([]oapi.LivekitAgentAgentThreadItem, string, error) {
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	size, cursor := page.params()
	resp, err := c.gen.ThreadServiceGetThreadItemsWithResponse(ctx, projectID, id, &oapi.ThreadServiceGetThreadItemsParams{
		Agent: &agent, SortOrder: &order, PageCursor: cursor, PagePageSize: size,
	})
	if err != nil {
		return nil, "", err
	}
	if resp.JSON200 == nil {
		return nil, "", responseError(resp.StatusCode(), resp.Body)
	}
	return items(resp.JSON200.Items), pageCursor(resp.JSON200.PageInfo), nil
}

func (c *Client) GetThread(ctx context.Context, projectID string, id string) (*oapi.LivekitAgentAgentThreadThread, error) {
	resp, err := c.gen.ThreadServiceGetThreadWithResponse(ctx, projectID, id)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return requirePayload(resp.JSON200.Thread, "thread")
}

func (c *Client) GetDatabase(ctx context.Context, projectID string, id string) (*oapi.LivekitAgentDBAgentDatabase, error) {
	resp, err := c.gen.DatabaseServiceGetDatabaseWithResponse(ctx, projectID, id)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return requirePayload(resp.JSON200.Database, "database")
}

func (c *Client) CreateThread(ctx context.Context, projectID string, body oapi.ThreadServiceCreateThreadJSONRequestBody) (*oapi.LivekitAgentAgentThreadThread, error) {
	resp, err := c.gen.ThreadServiceCreateThreadWithResponse(ctx, projectID, body)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return requirePayload(resp.JSON200.Thread, "thread")
}

func (c *Client) UpdateThread(ctx context.Context, projectID string, id string, body oapi.ThreadServiceUpdateThreadJSONRequestBody) (*oapi.LivekitAgentAgentThreadThread, error) {
	resp, err := c.gen.ThreadServiceUpdateThreadWithResponse(ctx, projectID, id, body)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return requirePayload(resp.JSON200.Thread, "thread")
}

func (c *Client) CreateDatabase(ctx context.Context, projectID string, body oapi.DatabaseServiceCreateDatabaseJSONRequestBody) (*oapi.LivekitPublicapiDatabasesV1DatabasesCreateResponse, error) {
	resp, err := c.gen.DatabaseServiceCreateDatabaseWithResponse(ctx, projectID, body)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return resp.JSON200, nil
}

func (c *Client) DeleteThread(ctx context.Context, projectID string, id string) error {
	resp, err := c.gen.ThreadServiceDeleteThreadWithResponse(ctx, projectID, id)
	if err != nil {
		return err
	}
	return okOrError(resp.StatusCode(), resp.Body)
}

func (c *Client) DeleteDatabase(ctx context.Context, projectID string, id string) error {
	resp, err := c.gen.DatabaseServiceDeleteDatabaseWithResponse(ctx, projectID, id)
	if err != nil {
		return err
	}
	return okOrError(resp.StatusCode(), resp.Body)
}

func (c *Client) GetAgentCapabilities(ctx context.Context, projectID string, name, deployment string) (*oapi.LivekitPublicapiAgentsV1AgentCapabilitiesGetResponse, error) {
	resp, err := c.gen.AgentServiceGetAgentCapabilitiesWithResponse(ctx, projectID, &oapi.AgentServiceGetAgentCapabilitiesParams{AgentName: &name, Deployment: &deployment})
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return resp.JSON200, nil
}

func (c *Client) DownloadDatabase(ctx context.Context, projectID string, id string) (*oapi.LivekitPublicapiDatabasesV1DatabasesDownloadResponse, error) {
	resp, err := c.gen.DatabaseServiceDownloadDatabaseWithResponse(ctx, projectID, id)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return resp.JSON200, nil
}

func (c *Client) GetDatabaseSchema(ctx context.Context, projectID string, id string) (*oapi.LivekitPublicapiDatabasesV1DatabasesSchemaResponse, error) {
	resp, err := c.gen.DatabaseServiceGetDatabaseSchemaWithResponse(ctx, projectID, id)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return resp.JSON200, nil
}

func (c *Client) QueryDatabase(ctx context.Context, projectID string, id, sql string, limit int32) (*oapi.LivekitPublicapiDatabasesV1DatabasesQueryResponse, error) {
	resp, err := c.gen.DatabaseServiceQueryDatabaseWithResponse(ctx, projectID, id, oapi.DatabaseServiceQueryDatabaseJSONRequestBody{Sql: &sql, Limit: &limit})
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return resp.JSON200, nil
}

// GetThreadDiagnostics reads exactly one page of thread events. A page may
// contain no tool calls but still have handoffs and a cursor for more events.
func (c *Client) GetThreadDiagnostics(ctx context.Context, projectID, id, agent string, page PageOptions) (*oapi.LivekitPublicapiThreadsV1ThreadsDiagnosticsResponse, string, error) {
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	size, cursor := page.params()
	resp, err := c.gen.ThreadServiceGetThreadDiagnosticsWithResponse(ctx, projectID, id, &oapi.ThreadServiceGetThreadDiagnosticsParams{
		Agent: &agent, PageCursor: cursor, PagePageSize: size,
	})
	if err != nil {
		return nil, "", err
	}
	if resp.JSON200 == nil {
		return nil, "", responseError(resp.StatusCode(), resp.Body)
	}
	return resp.JSON200, pageCursor(resp.JSON200.PageInfo), nil
}
