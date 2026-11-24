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
	"strings"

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

// RestartAgent restarts the project's cloud agent agentID. It keeps its
// version and its secrets.
func (c *Client) RestartAgent(ctx context.Context, projectID, agentID string) error {
	resp, err := c.gen.AgentServiceRestartAgentWithResponse(ctx, projectID, agentID)
	if err != nil {
		return err
	}
	return okOrError(resp.StatusCode(), resp.Body)
}

// RollbackAgent points the production deployment of the project's cloud
// agent agentID at version, which the API requires. A version the agent
// doesn't have is NotFound, and one whose build didn't succeed is
// FailedPrecondition.
func (c *Client) RollbackAgent(ctx context.Context, projectID, agentID, version string) error {
	resp, err := c.gen.AgentServiceRollbackAgentWithResponse(ctx, projectID, agentID,
		oapi.AgentServiceRollbackAgentJSONRequestBody{Version: &version})
	if err != nil {
		return err
	}
	return okOrError(resp.StatusCode(), resp.Body)
}

// PromoteAgent points the deployment target of the project's cloud agent
// agentID, production when target is "", at the version that the deployment
// source runs, and returns that version. The API refuses production as the
// source, and one deployment as both.
func (c *Client) PromoteAgent(ctx context.Context, projectID, agentID, source, target string) (string, error) {
	body := oapi.AgentServicePromoteAgentJSONRequestBody{SourceDeployment: &source}
	if target != "" {
		body.TargetDeployment = &target
	}
	resp, err := c.gen.AgentServicePromoteAgentWithResponse(ctx, projectID, agentID, body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode() != http.StatusOK {
		return "", responseError(resp.StatusCode(), resp.Body)
	}
	if resp.JSON200 == nil || resp.JSON200.Version == nil {
		return "", errors.New("unexpected response from server: missing version")
	}
	return *resp.JSON200.Version, nil
}

// DeleteAgent deletes the project's cloud agent agentID, or only its
// deployment when deployment is set.
func (c *Client) DeleteAgent(ctx context.Context, projectID, agentID, deployment string) error {
	params := &oapi.AgentServiceDeleteAgentParams{}
	if deployment != "" {
		params.Deployment = &deployment
	}
	resp, err := c.gen.AgentServiceDeleteAgentWithResponse(ctx, projectID, agentID, params)
	if err != nil {
		return err
	}
	return okOrError(resp.StatusCode(), resp.Body)
}

// UpdateAgentSecrets sets the name, value and kind of each secret in set,
// and removes the secrets named in remove, on the project's cloud agent
// agentID. The agent's other secrets keep their values. A request the API
// finds invalid is InvalidArgument, with a FieldViolation for each problem.
func (c *Client) UpdateAgentSecrets(ctx context.Context, projectID, agentID string, set []*livekit.AgentSecret, remove []string) error {
	body := oapi.AgentServiceUpdateAgentSecretsJSONRequestBody{Set: secretValues(set)}
	if len(remove) > 0 {
		body.Remove = &remove
	}
	resp, err := c.gen.AgentServiceUpdateAgentSecretsWithResponse(ctx, projectID, agentID, body)
	if err != nil {
		return err
	}
	return okOrError(resp.StatusCode(), resp.Body)
}

// ReplaceAgentSecrets sets the secrets in set on the project's cloud agent
// agentID, and removes each of the agent's secrets that set doesn't name.
// The API refuses a set that would leave the agent no secret: an empty one,
// or one with only names that LiveKit Cloud sets on each agent itself. A
// request that fails can have removed some of the secrets and kept the
// others: the same request again finishes it.
func (c *Client) ReplaceAgentSecrets(ctx context.Context, projectID, agentID string, set []*livekit.AgentSecret) error {
	overwrite := true
	resp, err := c.gen.AgentServiceUpdateAgentSecretsWithResponse(ctx, projectID, agentID,
		oapi.AgentServiceUpdateAgentSecretsJSONRequestBody{Set: secretValues(set), Overwrite: &overwrite})
	if err != nil {
		return err
	}
	return okOrError(resp.StatusCode(), resp.Body)
}

// secretValues returns secrets as the API takes them, or nil for none.
func secretValues(secrets []*livekit.AgentSecret) *[]oapi.LivekitPublicapiAgentsV1AgentSecretValue {
	if len(secrets) == 0 {
		return nil
	}
	values := make([]oapi.LivekitPublicapiAgentsV1AgentSecretValue, len(secrets))
	for i, secret := range secrets {
		kind := oapi.LivekitAgentSecretKind(secret.GetKind().String())
		values[i] = oapi.LivekitPublicapiAgentsV1AgentSecretValue{Name: &secret.Name, Value: &secret.Value, Kind: &kind}
	}
	return &values
}

// CreateAgent creates a cloud agent in the project, in region, with secrets
// and nothing deployed, and returns its ID. region must be one of the
// regions that GetAgentClientSettings lists in available_regions. To deploy
// the agent's source, call DeployAgent.
func (c *Client) CreateAgent(ctx context.Context, projectID, region string, secrets []*livekit.AgentSecret) (string, error) {
	resp, err := c.gen.AgentServiceCreateAgentWithResponse(ctx, projectID,
		oapi.AgentServiceCreateAgentJSONRequestBody{Region: &region, Secrets: secretValues(secrets)})
	if err != nil {
		return "", err
	}
	if resp.StatusCode() != http.StatusOK {
		return "", responseError(resp.StatusCode(), resp.Body)
	}
	if resp.JSON200 == nil || resp.JSON200.AgentId == nil || *resp.JSON200.AgentId == "" {
		return "", errors.New("unexpected response from server: missing agent ID")
	}
	return *resp.JSON200.AgentId, nil
}

// SourceDeploy is a deploy that DeployAgent started: where to upload the
// source, and the tag of the version that its build makes.
type SourceDeploy struct {
	// Tag is the tag of the version that the build makes, which
	// StartAgentBuild takes.
	Tag string
	// UploadURL and UploadFields are a presigned POST: send the source as a
	// gzipped tarball in a multipart form, first each of UploadFields, then
	// the tarball in a field named "file".
	UploadURL    string
	UploadFields map[string]string
}

// DeployAgent starts a deploy of new source to deployment of the project's
// cloud agent agentID, or to production when deployment is "", and sets
// secrets on the agent. Upload the source as the returned SourceDeploy
// says, then call StartAgentBuild with its Tag.
func (c *Client) DeployAgent(ctx context.Context, projectID, agentID, deployment string, secrets []*livekit.AgentSecret) (*SourceDeploy, error) {
	body := oapi.AgentServiceDeployAgentJSONRequestBody{Secrets: secretValues(secrets)}
	if deployment != "" {
		body.Deployment = &deployment
	}
	resp, err := c.gen.AgentServiceDeployAgentWithResponse(ctx, projectID, agentID, body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode() != http.StatusOK {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	r := resp.JSON200
	if r == nil || r.Tag == nil || *r.Tag == "" || r.Upload == nil || r.Upload.Url == nil || *r.Upload.Url == "" {
		return nil, errors.New("unexpected response from server: missing tag or upload")
	}
	d := &SourceDeploy{Tag: *r.Tag, UploadURL: *r.Upload.Url, UploadFields: map[string]string{}}
	if r.Upload.Fields != nil {
		d.UploadFields = *r.Upload.Fields
	}
	return d, nil
}

// StartAgentBuild builds the source uploaded for the deploy that
// DeployAgent started, as the version tag, and deploys the version to
// deployment when the build succeeds. It returns once the build is queued;
// the build continues. Too many builds in a short time are
// ResourceExhausted, and a build that doesn't start is FailedPrecondition.
func (c *Client) StartAgentBuild(ctx context.Context, projectID, agentID, deployment, tag string, attributes map[string]string) error {
	body := oapi.AgentServiceStartAgentBuildJSONRequestBody{Tag: &tag}
	if deployment != "" {
		body.Deployment = &deployment
	}
	if len(attributes) > 0 {
		body.Attributes = &attributes
	}
	resp, err := c.gen.AgentServiceStartAgentBuildWithResponse(ctx, projectID, agentID, body)
	if err != nil {
		return err
	}
	return okOrError(resp.StatusCode(), resp.Body)
}

// agentBuilderAgent starts the message of AgentService's FailedPrecondition
// for a write that an Agent Builder agent refuses.
const agentBuilderAgent = "agent is an Agent Builder agent"

// IsAgentBuilderAgent reports whether err is AgentService's refusal of a
// write to an Agent Builder agent, which Agent Builder manages itself.
func IsAgentBuilderAgent(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusBadRequest && strings.HasPrefix(apiErr.Message, agentBuilderAgent)
}

// AgentBuilderID returns the ID of the Agent Builder agent that err, an
// IsAgentBuilderAgent refusal, names in its google.rpc.ResourceInfo detail,
// or "" when it names none.
func AgentBuilderID(err error) string {
	var info struct {
		ResourceType string `json:"resourceType"`
		ResourceName string `json:"resourceName"`
	}
	if !IsAgentBuilderAgent(err) || !errorDetail(err, "google.rpc.ResourceInfo", &info) || info.ResourceType != "Agent Builder agent" {
		return ""
	}
	return info.ResourceName
}
