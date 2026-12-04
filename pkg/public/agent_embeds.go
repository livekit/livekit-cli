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
	"errors"
	"net/http"

	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
)

// GetAgentEmbed returns the web widget settings of the project's cloud agent
// agentID, or the defaults, with the widget off, when it has none saved. An
// agent the project doesn't have is NotFound (see IsAgentNotFound).
func (c *Client) GetAgentEmbed(ctx context.Context, projectID, agentID string) (*oapi.LivekitPublicapiAgentsV1AgentEmbed, error) {
	resp, err := c.gen.AgentServiceGetAgentEmbedWithResponse(ctx, projectID, agentID)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode() != http.StatusOK {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	if resp.JSON200 == nil || resp.JSON200.Embed == nil {
		return nil, errors.New("unexpected response from server: missing embed")
	}
	return resp.JSON200.Embed, nil
}

// UpdateAgentEmbed changes the web widget settings of the project's cloud
// agent agentID that body sets, and returns the settings after the change. A
// nil field, an empty AllowedOrigins and an unspecified Theme keep their
// value. Settings the API finds invalid are InvalidArgument, with a
// FieldViolation for an origin that isn't valid. An update that conflicts
// with another one at the same moment is Aborted (see IsAborted): the same
// request again makes it.
func (c *Client) UpdateAgentEmbed(ctx context.Context, projectID, agentID string, body oapi.AgentServiceUpdateAgentEmbedJSONRequestBody) (*oapi.LivekitPublicapiAgentsV1AgentEmbed, error) {
	resp, err := c.gen.AgentServiceUpdateAgentEmbedWithResponse(ctx, projectID, agentID, body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode() != http.StatusOK {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	if resp.JSON200 == nil || resp.JSON200.Embed == nil {
		return nil, errors.New("unexpected response from server: missing embed")
	}
	return resp.JSON200.Embed, nil
}
