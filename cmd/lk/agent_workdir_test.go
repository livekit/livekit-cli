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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v2/pkg/config"
	"github.com/livekit/protocol/livekit"
	"github.com/livekit/server-sdk-go/v2/pkg/cloudagents"
)

// resetAgentGlobals restores the package-level state agent commands set.
func resetAgentGlobals(t *testing.T) {
	t.Helper()
	prevDir, prevConfig, prevProject, prevCLI, prevClient := workingDir, lkConfig, project, cliConfig, agentsClient
	t.Cleanup(func() {
		workingDir, lkConfig, project, cliConfig, agentsClient = prevDir, prevConfig, prevProject, prevCLI, prevClient
	})
	workingDir, lkConfig, project, cliConfig = ".", nil, nil, nil
}

// fakeCloudAgent answers UpdateAgent, recording the agent it was for. Other
// methods panic through the nil embedded interface.
type fakeCloudAgent struct {
	livekit.CloudAgent
	updated []string
}

func (f *fakeCloudAgent) UpdateAgent(_ context.Context, req *livekit.UpdateAgentRequest) (*livekit.UpdateAgentResponse, error) {
	f.updated = append(f.updated, req.AgentId)
	return &livekit.UpdateAgentResponse{Success: true}, nil
}

// toServer sends every request to srv, whatever host it names.
func toServer(srv *httptest.Server) http.RoundTripper {
	return roundTripFunc(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.URL.Scheme, r.URL.Host = "http", srv.Listener.Addr().String()
		return http.DefaultTransport.RoundTrip(r)
	})
}

// TestUpdateAgentLeavesConfigFiles checks that `lk agent update DIR`, run
// from another agent's directory, updates DIR's agent and leaves both
// livekit.toml files as they were.
func TestUpdateAgentLeavesConfigFiles(t *testing.T) {
	resetAgentGlobals(t)
	root := t.TempDir()
	here, there := filepath.Join(root, "agent-a"), filepath.Join(root, "agent-b")
	hereTOML := "[project]\nsubdomain = \"one\"\n\n[agent]\nid = \"CA_A\"\n"
	thereTOML := "[project]\nsubdomain = \"two\"\n\n[agent]\nid = \"CA_B\"\n"
	for dir, content := range map[string]string{here: hereTOML, there: thereTOML} {
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, config.LiveKitTOMLFile), []byte(content), 0o600))
	}
	t.Chdir(here)

	fake := &fakeCloudAgent{}
	srv := httptest.NewServer(livekit.NewCloudAgentServer(fake))
	defer srv.Close()
	var err error
	agentsClient, err = cloudagents.New(
		cloudagents.WithProject("wss://two.livekit.cloud", "APIkey", "secret"),
		cloudagents.WithHTTPClient(&http.Client{Transport: toServer(srv)}),
	)
	require.NoError(t, err)

	workingDir = there
	cmd := &cli.Command{Name: "update", Flags: []cli.Flag{secretsFlag, secretsFileFlag, secretsMountFlag, ignoreEmptySecretsFlag}, Action: updateAgent}
	require.NoError(t, cmd.Run(context.Background(), []string{"update", "--secrets", "FEATURE=on"}))

	assert.Equal(t, []string{"CA_B"}, fake.updated)
	for path, want := range map[string]string{filepath.Join(here, config.LiveKitTOMLFile): hereTOML, filepath.Join(there, config.LiveKitTOMLFile): thereTOML} {
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, want, string(got), path)
	}
}

// TestInitAgentUsesCurrentDirProject checks that `lk agent init NAME` takes
// its project from the current directory's livekit.toml, as before, and then
// works in NAME without carrying that livekit.toml (another agent's) along.
func TestInitAgentUsesCurrentDirProject(t *testing.T) {
	resetAgentGlobals(t)
	home := t.TempDir()
	setHome(t, home)
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".livekit"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".livekit", "cli-config.yaml"), []byte(`default_project: two
projects:
  - name: one
    project_id: p_1
    url: wss://one.livekit.cloud
    api_key: APIone
    api_secret: secretone
  - name: two
    project_id: p_2
    url: wss://two.livekit.cloud
    api_key: APItwo
    api_secret: secrettwo
`), 0o600))
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, config.LiveKitTOMLFile), []byte("[project]\nsubdomain = \"one\"\n\n[agent]\nid = \"CA_A\"\n"), 0o600))
	t.Chdir(dir)
	for _, name := range []string{"LIVEKIT_URL", "LIVEKIT_API_KEY", "LIVEKIT_API_SECRET", legacyAuthEnv} {
		t.Setenv(name, "")
	}

	app := &cli.Command{
		Name:  "lk",
		Flags: globalFlags,
		Commands: []*cli.Command{{
			Name:   "init",
			Before: createInitAgentClient,
			Action: func(context.Context, *cli.Command) error { return nil },
		}},
	}
	require.NoError(t, app.Run(context.Background(), []string{"lk", "init", "voice-bot"}))

	require.NotNil(t, project)
	assert.Equal(t, "one", project.Name, "the current directory's livekit.toml picks the project")
	assert.Equal(t, "voice-bot", workingDir)
	assert.Nil(t, lkConfig, "the current directory's agent config isn't the new agent's")
}
