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
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/livekit/protocol/auth"
	agent "github.com/livekit/protocol/livekit/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/agentfs"
	"github.com/livekit/livekit-cli/v3/pkg/config"
	"github.com/livekit/livekit-cli/v3/pkg/ipc"
	"github.com/livekit/livekit-cli/v3/pkg/tokenauth"
)

// fakeTokenSource hands out the tokens in results, in order, as of now.
type fakeTokenSource struct {
	now     func() time.Time
	results []error // nil is a token "tN", valid for an hour
	calls   int
	grants  *auth.ClaimGrants
}

func (f *fakeTokenSource) Fetch(_ context.Context, grants *auth.ClaimGrants, ttl time.Duration) (string, time.Time, error) {
	f.calls++
	f.grants = grants
	if err := f.results[f.calls-1]; err != nil {
		return "", time.Time{}, err
	}
	return "t" + string(rune('0'+f.calls)), f.now().Add(ttl), nil
}

// A refresh comes at half of the token's lifetime; a failed one warns and is
// tried again after workerTokenRetry, without pushing; a new token is pushed.
func TestWorkerTokenKeepFresh(t *testing.T) {
	_, stderr := captureOut(t)
	now := time.Unix(1_000_000, 0)
	clock := func() time.Time { return now }
	src := &fakeTokenSource{now: clock, results: []error{nil, errors.New("api down"), nil}}
	waits := make(chan time.Duration)
	fire := make(chan time.Time)
	wt := newWorkerToken(src, "wss://one.test")
	wt.now = clock
	wt.after = func(d time.Duration) <-chan time.Time { waits <- d; return fire }
	require.NoError(t, wt.fetch(context.Background()))
	assert.Equal(t, "t1", wt.current())

	pushed := make(chan string, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { wt.keepFresh(ctx, func() { pushed <- wt.current() }); close(done) }()

	assert.Equal(t, 30*time.Minute, <-waits, "half of the hour-long token")
	now = now.Add(30 * time.Minute)
	fire <- now

	assert.Equal(t, workerTokenRetry, <-waits, "a failed refresh is tried again soon")
	assert.Contains(t, stderr.String(), "Couldn't refresh the agent's worker token")
	assert.Contains(t, stderr.String(), "api down")
	assert.Equal(t, "t1", wt.current(), "the agent keeps the current token")
	now = now.Add(workerTokenRetry)
	fire <- now

	assert.Equal(t, "t3", <-pushed)
	assert.Equal(t, 30*time.Minute, <-waits, "half of the new token's lifetime")
	cancel()
	<-done
	assert.Equal(t, 3, src.calls)
	assert.Equal(t, &auth.ClaimGrants{
		Video: &auth.VideoGrant{Agent: true},
	}, src.grants, "only what the worker uses itself; jobs get theirs from the server")

	creds := wt.credentials().GetCredentials()
	assert.Equal(t, "wss://one.test", creds.GetUrl())
	assert.Equal(t, "t3", creds.GetToken())
	assert.Equal(t, now.Add(time.Hour).Unix(), creds.GetExpiresAt())
}

// readCredentials reads the next dev message, which must be Credentials.
func readCredentials(t *testing.T, conn net.Conn) *agent.Credentials {
	t.Helper()
	require.NoError(t, conn.SetDeadline(time.Now().Add(2*time.Second)))
	msg := &agent.AgentDevMessage{}
	require.NoError(t, ipc.ReadProto(conn, msg))
	require.NotNil(t, msg.GetCredentials(), "got %v", msg)
	return msg.GetCredentials()
}

func serverInfo(supportsTokenMode bool) *agent.AgentDevMessage {
	return &agent.AgentDevMessage{Message: &agent.AgentDevMessage_ServerInfo{
		ServerInfo: &agent.ServerInfo{AgentName: "a", Url: "wss://one.test", SupportsTokenMode: supportsTokenMode},
	}}
}

func newTestTokenMode(t *testing.T, token string) *devTokenMode {
	t.Helper()
	wt := newWorkerToken(nil, "wss://one.test")
	wt.token, wt.expiresAt = token, time.Unix(2_000_000, 0)
	tm := newDevTokenMode(wt, AgentStartConfig{ProjectType: agentfs.ProjectTypePythonUV})
	tm.version = func() string {
		t.Error("the SDK version is checked only when the agent exits before it reports")
		return ""
	}
	return tm
}

// An agent that supports token mode gets the current token when it connects
// (its environment may hold an older one), then each refreshed one. lk
// doesn't check the SDK version.
func TestDevTokenMode_SendsCredentials(t *testing.T) {
	tm := newTestTokenMode(t, "current")
	rs := &devServer{tokenMode: tm, savedJobs: &agent.GetRunningAgentJobsResponse{}}
	cliConn, agentConn := net.Pipe()
	defer cliConn.Close()
	defer agentConn.Close()
	go rs.newSession(cliConn).run()

	writeMsg(t, agentConn, serverInfo(true))
	assert.Equal(t, "current", readCredentials(t, agentConn).GetToken())

	// The reload handshake still works after the credentials.
	writeMsg(t, agentConn, jobsRequest())
	resp := &agent.AgentDevMessage{}
	require.NoError(t, ipc.ReadProto(agentConn, resp))
	require.NotNil(t, resp.GetGetRunningJobsResponse())

	tm.token.mu.Lock()
	tm.token.token = "refreshed"
	tm.token.mu.Unlock()
	go tm.push()
	creds := readCredentials(t, agentConn)
	assert.Equal(t, "refreshed", creds.GetToken())
	assert.Equal(t, int64(2_000_000), creds.GetExpiresAt())
	assert.NoError(t, tm.exitError())
}

// An agent whose SDK says it doesn't support token mode gets no token, and
// its run ends in errSDKTooOld (lk falls back to an API key), without a
// version check.
func TestDevTokenMode_UnsupportedSDK(t *testing.T) {
	tm := newTestTokenMode(t, "current")
	rs := &devServer{tokenMode: tm}
	cliConn, agentConn := net.Pipe()
	defer cliConn.Close()
	defer agentConn.Close()
	go rs.newSession(cliConn).run()

	writeMsg(t, agentConn, serverInfo(false))
	writeMsg(t, agentConn, jobsRequest()) // answered only once ServerInfo is handled
	require.NoError(t, agentConn.SetDeadline(time.Now().Add(2*time.Second)))
	resp := &agent.AgentDevMessage{}
	require.NoError(t, ipc.ReadProto(agentConn, resp))
	assert.NotNil(t, resp.GetGetRunningJobsResponse(), "no Credentials for an SDK without token mode")

	select {
	case <-tm.unsupportedCh():
	default:
		t.Fatal("unsupported isn't closed")
	}
	assert.ErrorIs(t, tm.exitError(), errSDKTooOld)
	tm.push() // no agent supports token mode: nothing is sent
}

// When the worker exits before reporting token support, explain the next
// step for its SDK version without falling back to a project key.
func TestDevTokenMode_ExitBeforeReport(t *testing.T) {
	tm := newTestTokenMode(t, "current")
	// lk can't tell the installed version: it asks for an upgrade.
	for _, version := range []string{"", "not-a-version"} {
		checked := false
		tm.version = func() string { checked = true; return version }
		err := tm.exitError()
		assert.True(t, checked, "version %q", version)
		require.Error(t, err)
		assert.NotErrorIs(t, err, errSDKTooOld, "version %q", version)
		assert.True(t, strings.HasPrefix(err.Error(), "upgrade livekit-agents (Python) to "+tokenModeMinPython+" or later"), "%s", err)
		assert.Contains(t, err.Error(), "exited before it reported")
	}
	// The first token-capable 1.x version needs no upgrade.
	tm.version = func() string { return tokenModeMinPython }
	assert.EqualError(t, tm.exitError(), "the agent exited before it started; see its output above")

	// A 2.x version alone cannot confirm support for worker tokens.
	for _, version := range []string{"2.0.0b2", "2.0.0"} {
		tm.version = func() string { return version }
		err := tm.exitError()
		require.Error(t, err)
		assert.NotErrorIs(t, err, errSDKTooOld, "version %q", version)
		assert.ErrorContains(t, err, "livekit-agents "+version+" exited before confirming worker token support")
		assert.ErrorContains(t, err, "No API key was used")
		assert.ErrorContains(t, err, "--use-existing-project-key")
	}
	// An installed SDK older than the first token-mode release is too old.
	tm.version = func() string { return "1.0.0" }
	assert.ErrorIs(t, tm.exitError(), errSDKTooOld)
	assert.Nil(t, (*devTokenMode)(nil).unsupportedCh(), "no token mode: never ready")
}

// In token mode the agent gets the worker token, and an empty key and secret
// so its env file can't set them.
func TestAgentCredentialsEnv_TokenMode(t *testing.T) {
	wt := newWorkerToken(nil, "wss://one.test")
	wt.token = "worker-token"
	env := agentCredentials{url: "wss://one.test", workerToken: wt}.env()
	assert.Equal(t, []string{
		"LIVEKIT_URL=wss://one.test",
		"LIVEKIT_API_KEY=",
		"LIVEKIT_API_SECRET=",
		"LIVEKIT_TOKEN=worker-token",
	}, env)

	// A key keeps its env as it was.
	env = agentCredentials{url: "wss://one.test", apiKey: "APIk", apiSecret: "s"}.env()
	assert.Equal(t, []string{"LIVEKIT_URL=wss://one.test", "LIVEKIT_API_KEY=APIk", "LIVEKIT_API_SECRET=s"}, env)
}

// An SDK too old for token mode runs on a key that exists: one in the agent's
// env file, or one saved in the CLI config. Without one, lk asks for an SDK
// upgrade, and creates no key.
func TestOldSDKUsesExistingKey(t *testing.T) {
	clearLiveKitEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	prev := cliConfig
	t.Cleanup(func() { cliConfig = prev })
	cliConfig = nil
	upgrade := errors.New("upgrade the SDK")
	fallback := &tokenFallback{upgrade: upgrade}

	// A key in the agent's env file.
	dir := t.TempDir()
	writeEnvFile(t, dir, ".env.local", "LIVEKIT_URL=wss://one.test\nLIVEKIT_API_KEY=APIfile\nLIVEKIT_API_SECRET=secretfile\n")
	var (
		creds agentCredentials
		err   error
	)
	app := &cli.Command{
		Name:  "lk",
		Flags: credentialFlags(),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			creds, err = agentCredentialsChain(ctx, cmd, dir, false, false, fallback)
			return nil
		},
	}
	require.NoError(t, app.Run(context.Background(), []string{"lk"}))
	require.NoError(t, err)
	assert.Equal(t, "APIfile", creds.apiKey)
	assert.Nil(t, creds.workerToken)

	// No key: the upgrade error, before lk would create one.
	pc := &config.ProjectConfig{Name: "one", ProjectId: "p_1", URL: "wss://one.test",
		APIKey: tokenauth.PlaceholderAPIKey, APISecret: tokenauth.PlaceholderAPISecret}
	req := keyRequest{dir: dir, purpose: "to run the agent with", fallback: fallback}
	runWithProjectFlag(t, nil, func(ctx context.Context, cmd *cli.Command) error {
		creds, err = projectKey(ctx, cmd, pc, req)
		return nil
	})
	assert.ErrorIs(t, err, upgrade)

	// A key saved in the CLI config.
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".livekit"), 0o700))
	writeEnvFile(t, filepath.Join(home, ".livekit"), "cli-config.yaml",
		"projects:\n  - name: one\n    project_id: p_1\n    url: wss://one.test\n    api_key: APIsaved\n    api_secret: secretsaved\n")
	runWithProjectFlag(t, nil, func(ctx context.Context, cmd *cli.Command) error {
		creds, err = projectKey(ctx, cmd, pc, req)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, "APIsaved", creds.apiKey)
}

// The fallback from token mode keeps the project that the token-mode run
// picked, and resolves none again. Here nothing names a project and the user
// has two, which is where the first run asks which one: asking again could
// restart the agent on the other.
func TestFallbackKeepsThePickedProject(t *testing.T) {
	clearLiveKitEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	prev := cliConfig
	t.Cleanup(func() { cliConfig = prev })
	cliConfig = nil
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".livekit"), 0o700))
	writeEnvFile(t, filepath.Join(home, ".livekit"), "cli-config.yaml", `default_user: u_1
users:
  - id: u_1
    email: dev@example.com
    session_token: st_1
    api_url: http://publicapi.test
    projects:
      - project_id: p_1
        name: one
        url: wss://one.test
      - project_id: p_2
        name: two
        url: wss://two.test
projects:
  - name: two
    project_id: p_2
    url: wss://two.test
    api_key: APItwo
    api_secret: secrettwo
`)
	dir := t.TempDir()
	session := func(name, id string) *config.ProjectConfig {
		return &config.ProjectConfig{Name: name, ProjectId: id, URL: "wss://" + name + ".test",
			APIKey: tokenauth.PlaceholderAPIKey, APISecret: tokenauth.PlaceholderAPISecret}
	}
	chain := func(t *testing.T, fallback *tokenFallback) (creds agentCredentials, err error) {
		t.Helper()
		app := &cli.Command{
			Name:  "lk",
			Flags: credentialFlags(),
			Action: func(ctx context.Context, cmd *cli.Command) error {
				creds, err = agentCredentialsChain(ctx, cmd, dir, false, false, fallback)
				return nil
			},
		}
		require.NoError(t, app.Run(context.Background(), []string{"lk"}))
		return creds, err
	}
	upgrade := errors.New("upgrade the SDK")

	// Resolving a project here would ask, and can't.
	_, err := chain(t, nil)
	require.ErrorIs(t, err, errSetProject)

	// The fallback doesn't: it looks for a key for the project it was given.
	creds, err := chain(t, &tokenFallback{project: session("two", "p_2"), upgrade: upgrade})
	require.NoError(t, err)
	assert.Equal(t, agentCredentials{url: "wss://two.test", apiKey: "APItwo", apiSecret: "secrettwo"}, creds)

	// No key exists for the other project: the upgrade error, not project
	// two's key.
	_, err = chain(t, &tokenFallback{project: session("one", "p_1"), upgrade: upgrade})
	require.ErrorIs(t, err, upgrade)

	// A key in the environment runs the agent on the picked project too.
	t.Setenv("LIVEKIT_API_KEY", "APIenv")
	t.Setenv("LIVEKIT_API_SECRET", "secretenv")
	creds, err = chain(t, &tokenFallback{project: session("one", "p_1"), upgrade: upgrade})
	require.NoError(t, err)
	assert.Equal(t, agentCredentials{url: "wss://one.test", apiKey: "APIenv", apiSecret: "secretenv"}, creds)
}
