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
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/twitchtv/twirp"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/livekit/livekit-cli/v2/pkg/config"
	"github.com/livekit/livekit-cli/v2/pkg/public"
	"github.com/livekit/livekit-cli/v2/pkg/tokenauth"
	"github.com/livekit/protocol/auth"
	"github.com/livekit/protocol/livekit"
)

const wantAdminRefusal = "signed in, this command needs a project admin. " +
	"A project API key also works: pass --legacy-auth"

// When the Public API refuses the token bridge the Agent.Admin grant, a
// call through the bridge, a Twirp call or a stream alike, says the command
// needs a project admin, and sends nothing to cloud agents.
func TestUserAuthAgentAPIRefusalNeedsAdmin(t *testing.T) {
	var mu sync.Mutex
	var grants []*auth.ClaimGrants
	var others []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method != http.MethodPost || r.URL.Path != "/v0/projects/p_1/tokens" {
			others = append(others, r.Method+" "+r.URL.Path)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		var req struct {
			Grants *auth.ClaimGrants `json:"grants"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		grants = append(grants, req.Grants)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"code":7,"message":"this needs ADMIN on the project"}`)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("LK_AGENTS_URL", srv.URL)

	client, err := public.New(srv.URL, "st_1")
	require.NoError(t, err)
	pc := &config.ProjectConfig{
		ProjectId: "p_1",
		URL:       srv.URL,
		APIKey:    tokenauth.PlaceholderAPIKey,
		APISecret: tokenauth.PlaceholderAPISecret,
	}
	sessionTokenSources[pc.ProjectId] = tokenauth.NewCachingTokenSource(&publicAPITokenSource{client: client, projectID: pc.ProjectId})
	t.Cleanup(func() { delete(sessionTokenSources, pc.ProjectId) })
	bridge, err := newAgentsClient(pc)
	require.NoError(t, err)
	a := &userAuthAgentAPI{client: client, projectID: pc.ProjectId, bridge: bridge}

	_, err = a.RegisterAgent(context.Background(), nil, []string{"us-east"})
	require.EqualError(t, err, wantAdminRefusal)
	require.True(t, public.IsPermissionDenied(err), "the Public API's refusal stays the cause")

	err = a.StreamLogs(context.Background(), "deploy", "CA_1", "", io.Discard, "")
	require.EqualError(t, err, wantAdminRefusal)

	mu.Lock()
	defer mu.Unlock()
	require.Empty(t, others, "nothing reached cloud agents")
	require.Len(t, grants, 2)
	for _, g := range grants {
		require.NotNil(t, g.Agent)
		require.True(t, g.Agent.Admin, "the bridge asks for Agent.Admin")
	}
}

// Any other error from a call through the bridge comes back as it is, so
// the commands still read a Twirp error's message, and a lapsed session
// still says how to sign in again.
func TestBridgeErrorPassesOtherErrorsThrough(t *testing.T) {
	twerr := twirp.NewError(twirp.PermissionDenied, "agent belongs to another project")
	require.Equal(t, twerr, bridgeError(twerr))

	expired := cloudAPIError(&public.APIError{Status: http.StatusUnauthorized, Message: "authentication required"})
	require.Equal(t, expired, bridgeError(expired))

	plain := errors.New("connection refused")
	require.Equal(t, plain, bridgeError(plain))

	require.NoError(t, bridgeError(nil))
}

// cloudAgentsInfo puts back the placeholders cloud agents lists for a
// version or deploy time it doesn't know, and keeps the values it knows.
func TestCloudAgentsInfo(t *testing.T) {
	deployedAt := timestamppb.New(time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC))
	got := cloudAgentsInfo(&livekit.AgentInfo{
		AgentId: "CA_1",
		AgentDeployments: []*livekit.AgentDeployment{
			{Region: "us-east"},
			{Region: "eu-central", Version: "v2", Deployment: "staging"},
		},
	})
	want := &livekit.AgentInfo{
		AgentId:    "CA_1",
		Version:    "---",
		DeployedAt: timestamppb.New(time.Time{}),
		AgentDeployments: []*livekit.AgentDeployment{
			{Region: "us-east", Version: "---"},
			{Region: "eu-central", Version: "v2", Deployment: "staging"},
		},
	}
	require.True(t, proto.Equal(want, got), "got %v", got)

	known := &livekit.AgentInfo{AgentId: "CA_2", AgentName: "support", Version: "v1", DeployedAt: deployedAt}
	require.True(t, proto.Equal(proto.Clone(known), cloudAgentsInfo(known)))
}

// Only an agent the project doesn't have reads as an empty list. Any other
// refusal of a get is an error, worded as every Public API refusal is.
func TestUserAuthListAgentsErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		want   string
	}{
		"project not found": {http.StatusNotFound, `{"code":5,"message":"project not found"}`, "project not found"},
		"refused": {http.StatusForbidden, `{"code":7,"message":"not authorized"}`,
			"not authorized — your account doesn't have access to this project or action. Ask a project admin for access, or re-run with `--legacy-auth` to use an API key instead"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(srv.Close)
			client, err := public.New(srv.URL, "st_1")
			require.NoError(t, err)
			a := &userAuthAgentAPI{client: client, projectID: "p_1"}

			res, err := a.ListAgents(context.Background(), &livekit.ListAgentsRequest{AgentId: "CA_1"})
			require.EqualError(t, err, tc.want)
			require.Nil(t, res)
		})
	}
}

// An agent without a cloud agent is left out, as cloud agents lists only
// cloud agents.
func TestUserAuthListAgentsCloudOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"items":[{"agentId":"CA_2"},{"agentId":"CA_1","kind":"AGENT_KIND_CLOUD","cloud":{"agentId":"CA_1"}}],"pageInfo":{}}`)
	}))
	t.Cleanup(srv.Close)
	client, err := public.New(srv.URL, "st_1")
	require.NoError(t, err)
	a := &userAuthAgentAPI{client: client, projectID: "p_1"}

	res, err := a.ListAgents(context.Background(), &livekit.ListAgentsRequest{})
	require.NoError(t, err)
	require.Len(t, res.Agents, 1)
	require.Equal(t, "CA_1", res.Agents[0].AgentId)
}

// The build log lk reads is the one cloud agents streams when lk names no
// version: that of the version the deployment runs, or for production, the
// agent's version.
func TestDeployedVersion(t *testing.T) {
	info := &livekit.AgentInfo{
		Version: "v3",
		AgentDeployments: []*livekit.AgentDeployment{
			{Region: "us-east", Version: "v2"},
			{Region: "us-east", Deployment: "staging"},
			{Region: "eu-central", Deployment: "staging", Version: "v4"},
			{Region: "eu-central", Deployment: "production", Version: "v2"},
		},
	}
	for deployment, want := range map[string]string{
		"":           "v2",
		"production": "v2",
		"staging":    "v4",
		"canary":     "",
	} {
		require.Equal(t, want, deployedVersion(info, deployment), "deployment %q", deployment)
	}
	require.Equal(t, "v3", deployedVersion(&livekit.AgentInfo{Version: "v3"}, ""), "production falls back to the agent's version")
	require.Empty(t, deployedVersion(&livekit.AgentInfo{Version: "v3"}, "staging"))
}

// AgentService's refusal of a member whose role is too low names who the
// command needs. Any other error is worded as cloudAPIError words it.
func TestAgentServiceError(t *testing.T) {
	lacksRole := &public.APIError{Status: http.StatusForbidden, Message: "this needs ADMIN on the project"}
	err := agentServiceError(lacksRole, projectAdmin)
	require.EqualError(t, err, "signed in, this command needs a project admin. "+
		"A project API key also works: pass --legacy-auth")
	require.ErrorIs(t, err, lacksRole)

	// The refusal is quoted when it says more than who: the permissions, or a
	// role other than the one who names.
	lacksPermission := &public.APIError{Status: http.StatusForbidden, Message: "this needs agent:delete on the project"}
	require.EqualError(t, agentServiceError(lacksPermission, projectAdmin),
		"signed in, this command needs a project admin (this needs agent:delete on the project). "+
			"A project API key also works: pass --legacy-auth")
	require.EqualError(t, agentServiceError(lacksRole, projectWriter),
		"signed in, this command needs write access to the project (this needs ADMIN on the project). "+
			"A project API key also works: pass --legacy-auth")

	suspended := &public.APIError{Status: http.StatusForbidden, Message: "this project is suspended"}
	require.Equal(t, cloudAPIError(suspended).Error(), agentServiceError(suspended, projectAdmin).Error())

	notFound := &public.APIError{Status: http.StatusNotFound, Message: "agent not found"}
	require.Equal(t, notFound, agentServiceError(notFound, projectAdmin))

	require.NoError(t, agentServiceError(nil, projectAdmin))
}

// recordingPublicAPI is a Public API that answers every request with 200
// {}, and records the method, path and body of each.
func recordingPublicAPI(t *testing.T) (*public.Client, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, r.Method+" "+r.URL.Path+" "+string(b))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(srv.Close)
	client, err := public.New(srv.URL, "st_1")
	require.NoError(t, err)
	return client, &got
}

// update-secrets and update send the secrets lk read, with their values and
// kinds, and remove what lk asks to remove. update with no secrets restarts
// the agent, as cloud agents' UpdateAgent does.
func TestUserAuthUpdateAgentSecrets(t *testing.T) {
	client, got := recordingPublicAPI(t)
	a := &userAuthAgentAPI{client: client, projectID: "p_1"}
	ctx := context.Background()
	secrets := []*livekit.AgentSecret{
		{Name: "API_TOKEN", Value: []byte("s3cr3t"), Kind: livekit.AgentSecretKind_AGENT_SECRET_KIND_ENVIRONMENT},
		{Name: "creds.json", Value: []byte("{}"), Kind: livekit.AgentSecretKind_AGENT_SECRET_KIND_FILE},
	}

	res, err := a.UpdateAgentSecrets(ctx, &livekit.UpdateAgentSecretsRequest{AgentId: "CA_1", Secrets: secrets, Remove: []string{"OLD"}})
	require.NoError(t, err)
	require.True(t, res.Success)
	updated, err := a.UpdateAgent(ctx, &livekit.UpdateAgentRequest{AgentId: "CA_1", Secrets: secrets[:1]})
	require.NoError(t, err)
	require.True(t, updated.Success)
	updated, err = a.UpdateAgent(ctx, &livekit.UpdateAgentRequest{AgentId: "CA_1"})
	require.NoError(t, err)
	require.True(t, updated.Success)

	require.Equal(t, []string{
		`PATCH /v0/projects/p_1/agents/CA_1/secrets {"remove":["OLD"],"set":[` +
			`{"kind":"AGENT_SECRET_KIND_ENVIRONMENT","name":"API_TOKEN","value":"czNjcjN0"},` +
			`{"kind":"AGENT_SECRET_KIND_FILE","name":"creds.json","value":"e30="}]}`,
		`PATCH /v0/projects/p_1/agents/CA_1/secrets {"set":[{"kind":"AGENT_SECRET_KIND_ENVIRONMENT","name":"API_TOKEN","value":"czNjcjN0"}]}`,
		`POST /v0/projects/p_1/agents/CA_1:restart `,
	}, *got)
}

// An overwrite goes to AgentService too, as overwrite and with no remove,
// which cloud agents ignores on an overwrite. This API has no bridge: a call
// to it would panic.
func TestUserAuthUpdateAgentSecretsOverwrite(t *testing.T) {
	client, got := recordingPublicAPI(t)
	a := &userAuthAgentAPI{client: client, projectID: "p_1"}

	res, err := a.UpdateAgentSecrets(context.Background(), &livekit.UpdateAgentSecretsRequest{
		AgentId: "CA_1", Overwrite: true, Remove: []string{"OLD"},
		Secrets: []*livekit.AgentSecret{{Name: "API_TOKEN", Value: []byte("v"), Kind: livekit.AgentSecretKind_AGENT_SECRET_KIND_ENVIRONMENT}},
	})
	require.NoError(t, err)
	require.True(t, res.Success)
	require.Equal(t, []string{
		`PATCH /v0/projects/p_1/agents/CA_1/secrets {"overwrite":true,"set":[{"kind":"AGENT_SECRET_KIND_ENVIRONMENT","name":"API_TOKEN","value":"dg=="}]}`,
	}, *got)
}

// lk promotes only to production today, but a target that a caller names
// reaches AgentService, with no bridge: a call to it would panic.
func TestUserAuthPromoteAgent(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.Path+" "+string(b))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"version":"v2"}`)
	}))
	t.Cleanup(srv.Close)
	client, err := public.New(srv.URL, "st_1")
	require.NoError(t, err)
	a := &userAuthAgentAPI{client: client, projectID: "p_1"}
	ctx := context.Background()

	require.NoError(t, a.PromoteAgent(ctx, "CA_1", "staging", ""))
	require.NoError(t, a.PromoteAgent(ctx, "CA_1", "staging", "canary"))
	require.Equal(t, []string{
		`POST /v0/projects/p_1/agents/CA_1:promote {"sourceDeployment":"staging"}`,
		`POST /v0/projects/p_1/agents/CA_1:promote {"sourceDeployment":"staging","targetDeployment":"canary"}`,
	}, got)
}

// Each field violation names the secret, not its index in the request.
func TestSecretsError(t *testing.T) {
	set := []*livekit.AgentSecret{{Name: "1KEY"}, {Name: "EMPTY"}}
	remove := []string{"API_TOKEN"}
	refusal := &public.APIError{Status: http.StatusBadRequest, Message: "secrets are invalid"}
	err := secretsError(refusal, []public.FieldViolation{
		{Field: "set[0].name", Description: "must have only letters, digits and _, and must not start with a digit"},
		{Field: "set[1].value", Description: "is required"},
		{Field: "remove[0]", Description: "names a secret that set names"},
		{Field: "set[7].name", Description: "is required"},
		{Field: "set[0]", Description: "is odd"},
		{Field: "remove[0].name", Description: "is odd"},
		{Field: "agent_id", Description: "is required"},
	}, set, remove)
	require.EqualError(t, err, "invalid secrets:\n"+
		"  secret 1KEY: name must have only letters, digits and _, and must not start with a digit\n"+
		"  secret EMPTY: value is required\n"+
		"  secret API_TOKEN to remove: name names a secret that set names\n"+
		"  set[7].name: is required\n"+
		"  set[0]: is odd\n"+
		"  remove[0].name: is odd\n"+
		"  agent_id: is required")
	require.ErrorIs(t, err, refusal)
}

// Violations that read the same, such as one for each copy of a secret set
// twice, or one the API sends twice, print once, in the order the API sent
// them.
func TestSecretsErrorPrintsEachLineOnce(t *testing.T) {
	set := []*livekit.AgentSecret{{Name: "1KEY"}, {Name: "1KEY"}, {Name: "OK"}}
	refusal := &public.APIError{Status: http.StatusBadRequest, Message: "secrets are invalid"}
	err := secretsError(refusal, []public.FieldViolation{
		{Field: "set[0].name", Description: "must not start with a digit"},
		{Field: "set[2].value", Description: "is required"},
		{Field: "set[1].name", Description: "must not start with a digit"},
		{Field: "set[2].value", Description: "is required"},
		{Field: "agent_id", Description: "is required"},
		{Field: "agent_id", Description: "is required"},
	}, set, nil)
	require.EqualError(t, err, "invalid secrets:\n"+
		"  secret 1KEY: name must not start with a digit\n"+
		"  secret OK: value is required\n"+
		"  agent_id: is required")
}

// A write to an Agent Builder agent points at the lk agent builder command
// that makes it. Other errors read as agentServiceError words them.
func TestAgentWriteError(t *testing.T) {
	// The Public API names the Agent Builder agent in a ResourceInfo detail.
	err := agentWriteError(builderRefusal(t, "agent is an Agent Builder agent; delete it with AgentBuilderService.DeleteAgent", "AB_1"), "CA_1", projectAdmin, builderDelete)
	require.EqualError(t, err, "agent CA_1 is Agent Builder agent AB_1; delete it with `lk agent builder delete AB_1`")
	require.True(t, public.IsAgentBuilderAgent(err))

	// Without the detail, lk names no ID.
	builder := &public.APIError{Status: http.StatusBadRequest, Code: 9, Message: "agent is an Agent Builder agent; delete it with AgentBuilderService.DeleteAgent"}
	err = agentWriteError(builder, "CA_1", projectAdmin, builderDelete)
	require.EqualError(t, err, "agent CA_1 is Agent Builder agent AGENT_ID; delete it with `lk agent builder delete AGENT_ID`")
	require.ErrorIs(t, err, builder)

	lacksRole := &public.APIError{Status: http.StatusForbidden, Message: "this needs WRITE on the project"}
	require.EqualError(t, agentWriteError(lacksRole, "CA_1", projectWriter, builderRestart),
		"signed in, this command needs write access to the project. "+
			"A project API key also works: pass --legacy-auth")

	failed := &public.APIError{Status: http.StatusBadRequest, Message: "version is not available: its build failed or did not finish"}
	require.Equal(t, failed, agentWriteError(failed, "CA_1", projectWriter, builderDeployVersion))
}

// builderRefusal is AgentService's refusal, with msg, of a write to an
// Agent Builder agent, which names the Agent Builder agent id, as the
// Public API sends it.
func builderRefusal(t *testing.T, msg, id string) error {
	t.Helper()
	body, err := json.Marshal(map[string]any{"code": 9, "message": msg, "details": []any{map[string]any{
		"@type": "type.googleapis.com/google.rpc.ResourceInfo", "resourceType": "Agent Builder agent", "resourceName": id,
	}}})
	require.NoError(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	c, err := public.New(srv.URL, "st_1")
	require.NoError(t, err)
	return c.DeleteAgent(context.Background(), "p_1", "CA_1", "")
}
