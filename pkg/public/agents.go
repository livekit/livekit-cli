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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
	"github.com/livekit/protocol/livekit"
)

// Agent is an agent as AgentService returns it. Its Cloud is LiveKit's own
// livekit.AgentInfo, which the API sends as protojson, so it decodes as
// TelephonyService's messages do (see telephony.go): lk's agent commands
// already print that type, and the round trip keeps every field.
type Agent struct {
	// AgentID is the ID of the agent (CA_...).
	AgentID string
	// AgentName is the name that the agent registers under, or "" when
	// LiveKit doesn't know it.
	AgentName string
	// Kind is where the agent runs.
	Kind oapi.LivekitPublicapiAgentsV1AgentKind
	// Status is the status of the agent: for a cloud agent, the status of
	// its production deployment.
	Status oapi.LivekitPublicapiAgentsV1AgentStatus
	// AgentBuilderID is the ID of the Agent Builder agent that runs as this
	// agent, or "" for an agent deployed from code.
	AgentBuilderID string
	// Cloud is the cloud agent, with a deployment for each region where it
	// runs, or nil when the API sent none: it is the one member of the
	// Agent's info oneof today. The API leaves out a version, agent name or
	// deploy time that LiveKit doesn't know, and the secrets.
	Cloud *livekit.AgentInfo
}

// agentJSON is Agent as the API sends it.
type agentJSON struct {
	AgentID        string                                   `json:"agentId"`
	AgentName      string                                   `json:"agentName"`
	Kind           oapi.LivekitPublicapiAgentsV1AgentKind   `json:"kind"`
	Status         oapi.LivekitPublicapiAgentsV1AgentStatus `json:"status"`
	AgentBuilderID string                                   `json:"agentBuilderId"`
	Cloud          json.RawMessage                          `json:"cloud"`
}

func (a agentJSON) decode() (*Agent, error) {
	agent := &Agent{AgentID: a.AgentID, AgentName: a.AgentName, Kind: a.Kind, Status: a.Status, AgentBuilderID: a.AgentBuilderID}
	if a.Cloud == nil {
		return agent, nil
	}
	agent.Cloud = new(livekit.AgentInfo)
	if err := telephonyUnmarshal.Unmarshal(a.Cloud, agent.Cloud); err != nil {
		return nil, err
	}
	return agent, nil
}

// ListAgents returns the project's agents, in ID order. The list is always
// one page.
func (c *Client) ListAgents(ctx context.Context, projectID string) ([]*Agent, error) {
	resp, err := c.gen.AgentServiceListAgentsWithResponse(ctx, projectID, &oapi.AgentServiceListAgentsParams{})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode() != http.StatusOK {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	var env struct {
		Items    []agentJSON `json:"items"`
		PageInfo struct {
			HasMore bool `json:"hasMore"`
		} `json:"pageInfo"`
	}
	if err := json.Unmarshal(resp.Body, &env); err != nil {
		return nil, fmt.Errorf("unexpected response from server: %w", err)
	}
	if env.PageInfo.HasMore {
		return nil, errors.New("unexpected response from server: the list has more than one page")
	}
	out := make([]*Agent, 0, len(env.Items))
	for _, item := range env.Items {
		agent, err := item.decode()
		if err != nil {
			return nil, err
		}
		out = append(out, agent)
	}
	return out, nil
}

// GetAgent returns the project's agent agentID. An agent the project
// doesn't have is NotFound "agent not found" (see IsAgentNotFound).
func (c *Client) GetAgent(ctx context.Context, projectID, agentID string) (*Agent, error) {
	resp, err := c.gen.AgentServiceGetAgentWithResponse(ctx, projectID, agentID)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode() != http.StatusOK {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	var env struct {
		Agent *agentJSON `json:"agent"`
	}
	if err := json.Unmarshal(resp.Body, &env); err != nil {
		return nil, fmt.Errorf("unexpected response from server: %w", err)
	}
	if env.Agent == nil {
		return nil, errors.New("unexpected response from server: missing agent")
	}
	return env.Agent.decode()
}

// agentNotFound is the message of AgentService's NotFound for an agent the
// project doesn't have.
const agentNotFound = "agent not found"

// IsAgentNotFound reports whether err is AgentService's NotFound for an
// agent, not for the project.
func IsAgentNotFound(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound && apiErr.Message == agentNotFound
}

// ListAgentVersions returns the versions of the project's cloud agent
// agentID, newest first. The list is always one page.
func (c *Client) ListAgentVersions(ctx context.Context, projectID, agentID string) ([]*livekit.AgentVersion, error) {
	resp, err := c.gen.AgentServiceListAgentVersionsWithResponse(ctx, projectID, agentID, &oapi.AgentServiceListAgentVersionsParams{})
	if err != nil {
		return nil, err
	}
	return decodeOnePage[livekit.AgentVersion](resp.StatusCode(), resp.Body)
}

// ListAgentSecrets returns the secrets of the project's cloud agent agentID,
// in name order, without their values. The list is always one page.
func (c *Client) ListAgentSecrets(ctx context.Context, projectID, agentID string) ([]*livekit.AgentSecret, error) {
	resp, err := c.gen.AgentServiceListAgentSecretsWithResponse(ctx, projectID, agentID, &oapi.AgentServiceListAgentSecretsParams{})
	if err != nil {
		return nil, err
	}
	return decodeOnePage[livekit.AgentSecret](resp.StatusCode(), resp.Body)
}

// BuildLog is the build log of one version of a cloud agent.
type BuildLog struct {
	// Text is the log as plain text, or its end, from the start of a line,
	// when Truncated.
	Text string
	// Truncated is true when the log is longer than the API returns.
	Truncated bool
}

// GetAgentBuildLog returns the build log of version of the project's cloud
// agent agentID. The log exists once the build ends: before that, and for a
// version without one, it is NotFound "build log not found".
func (c *Client) GetAgentBuildLog(ctx context.Context, projectID, agentID, version string) (*BuildLog, error) {
	resp, err := c.gen.AgentServiceGetAgentBuildLogWithResponse(ctx, projectID, agentID, version)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode() != http.StatusOK {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	if resp.JSON200 == nil {
		return nil, errors.New("unexpected response from server: not JSON")
	}
	log := &BuildLog{}
	if resp.JSON200.Text != nil {
		log.Text = *resp.JSON200.Text
	}
	if resp.JSON200.Truncated != nil {
		log.Truncated = *resp.JSON200.Truncated
	}
	return log, nil
}

// GetAgentClientSettings returns the settings that lk reads before it
// creates or deploys a cloud agent in the project, such as the regions where
// the project can deploy one.
func (c *Client) GetAgentClientSettings(ctx context.Context, projectID string) (*livekit.ClientSettingsResponse, error) {
	resp, err := c.gen.AgentServiceGetAgentClientSettingsWithResponse(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode() != http.StatusOK {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	// The response is {"params": [livekit.SettingsParam]}, the shape of
	// livekit.ClientSettingsResponse.
	settings := new(livekit.ClientSettingsResponse)
	if err := telephonyUnmarshal.Unmarshal(resp.Body, settings); err != nil {
		return nil, fmt.Errorf("unexpected response from server: %w", err)
	}
	return settings, nil
}
