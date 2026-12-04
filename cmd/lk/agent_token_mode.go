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
	"sync"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v2/pkg/agentfs"
	"github.com/livekit/livekit-cli/v2/pkg/config"
	"github.com/livekit/livekit-cli/v2/pkg/tokenauth"
	"github.com/livekit/livekit-cli/v2/pkg/util"
	"github.com/livekit/protocol/auth"
	agent "github.com/livekit/protocol/livekit/agent"
	"github.com/livekit/protocol/logger"
)

// Token mode for `lk agent dev`.
//
// Under --user-auth, `lk agent dev` always runs the agent on a worker token,
// for every role, and also when an API key exists: lk gets the token from the
// Public API (ProjectService.CreateToken) as the signed-in user and starts the
// agent with LIVEKIT_URL and LIVEKIT_TOKEN, and no LIVEKIT_API_KEY or
// LIVEKIT_API_SECRET. lk creates no key for it. The worker registers with the
// token, and its jobs get their tokens from the server. Before the token
// expires, lk gets a new one and sends it to the agent over the dev channel
// (AgentDevMessage.Credentials).
//
// An SDK older than tokenModeMinPython or tokenModeMinNode runs on an API key
// that already exists (steps 1-3 of the chain in app_credentials.go); without
// one, lk asks for an SDK upgrade. When lk can't tell the installed version,
// it uses token mode, and the agent's ServerInfo says whether its SDK supports
// it; when it does not, lk asks for an SDK upgrade.

const (
	// workerTokenTTL is how long a worker token is valid.
	workerTokenTTL = time.Hour
	// workerTokenRetry is the wait before lk tries again after a failed
	// refresh.
	workerTokenRetry = 30 * time.Second

	// The first releases of the agent SDKs that support token mode.
	// TODO: placeholders; set them when the SDKs are released.
	tokenModeMinPython = "X.Y.Z"
	tokenModeMinNode   = "X.Y.Z"
)

// workerTokenGrants are the grants of a worker token: the worker uses it only
// to register. Jobs get their own tokens from the server
// (CreateJobTokenRequest), the ones for LiveKit Inference and telemetry too.
func workerTokenGrants() *auth.ClaimGrants {
	return &auth.ClaimGrants{
		Video: &auth.VideoGrant{Agent: true},
	}
}

// workerToken is the worker token an agent runs on in token mode. lk keeps it
// fresh (keepFresh). Safe for concurrent use.
type workerToken struct {
	source tokenauth.TokenSource
	url    string
	// now and after are time.Now and time.After, replaced in tests.
	now   func() time.Time
	after func(time.Duration) <-chan time.Time

	mu        sync.Mutex
	token     string
	expiresAt time.Time
}

func newWorkerToken(source tokenauth.TokenSource, url string) *workerToken {
	return &workerToken{source: source, url: url, now: time.Now, after: time.After}
}

// fetch gets a new token from source.
func (w *workerToken) fetch(ctx context.Context) error {
	token, expiresAt, err := w.source.Fetch(ctx, workerTokenGrants(), workerTokenTTL)
	if err != nil {
		return err
	}
	w.mu.Lock()
	w.token, w.expiresAt = token, expiresAt
	w.mu.Unlock()
	// Shown with --verbose. The token itself is never logged.
	logger.Debugw("token mode: got a worker token from the Public API",
		"url", w.url, "expiresAt", expiresAt.Format(time.RFC3339), "validFor", expiresAt.Sub(w.now()).Round(time.Second))
	return nil
}

// current returns the current token.
func (w *workerToken) current() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.token
}

// credentials returns the current token as a dev-channel message.
func (w *workerToken) credentials() *agent.AgentDevMessage {
	w.mu.Lock()
	defer w.mu.Unlock()
	return &agent.AgentDevMessage{Message: &agent.AgentDevMessage_Credentials{
		Credentials: &agent.Credentials{Url: w.url, Token: w.token, ExpiresAt: w.expiresAt.Unix()},
	}}
}

// refreshDelay is the wait until the next refresh: half of the current
// token's remaining lifetime, which leaves the other half for retries.
func (w *workerToken) refreshDelay() time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	return max(w.expiresAt.Sub(w.now())/2, 0)
}

// keepFresh gets a new token at half of the current one's lifetime, and
// gives each new one to push, until ctx ends. A failed refresh warns and
// tries again after workerTokenRetry; the agent keeps running on the current
// token.
func (w *workerToken) keepFresh(ctx context.Context, push func()) {
	wait := w.refreshDelay()
	logger.Debugw("token mode: next worker token refresh", "in", wait.Round(time.Second))
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.after(wait):
		}
		if err := w.fetch(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			w.mu.Lock()
			expiresAt := w.expiresAt
			w.mu.Unlock()
			out.Warnf("Couldn't refresh the agent's worker token, which expires at %s; trying again in %s: %v",
				expiresAt.Format(time.Kitchen), workerTokenRetry, err)
			wait = workerTokenRetry
			continue
		}
		push()
		wait = w.refreshDelay()
		logger.Debugw("token mode: next worker token refresh", "in", wait.Round(time.Second))
	}
}

// tokenModeSDK returns the agent SDK of projectType, and its first release
// with token mode.
func tokenModeSDK(projectType agentfs.ProjectType) (sdk, minVersion string) {
	if projectType.IsNode() {
		return "@livekit/agents (Node.js)", tokenModeMinNode
	}
	return "livekit-agents (Python)", tokenModeMinPython
}

// sdkUpgradeError returns the error that asks for an upgrade of sdk to
// minVersion when the installed version is older. It returns nil when version
// supports token mode, or when lk can't compare the two (version unknown, or
// minVersion not set yet).
func sdkUpgradeError(sdk, minVersion, version string) error {
	if ok, err := agentfs.IsVersionSatisfied(version, minVersion); err != nil || ok {
		return nil
	}
	return fmt.Errorf("upgrade %s to %s or later: lk agent dev runs the agent without an API key (token mode), "+
		"which %s doesn't support, and lk found no API key to use instead", sdk, minVersion, version)
}

// workerTokenCredentials returns token-mode credentials for session project
// pc: its URL and a worker token, fetched as the signed-in user.
func workerTokenCredentials(ctx context.Context, cmd *cli.Command, pc *config.ProjectConfig) (agentCredentials, error) {
	client, _, _, err := newCloudAPIClient(cmd)
	if err != nil {
		return agentCredentials{}, err
	}
	// Not the session's caching source: each refresh needs a new token.
	wt := newWorkerToken(&publicAPITokenSource{client: client, projectID: pc.ProjectId}, pc.URL)
	if err := wt.fetch(ctx); err != nil {
		return agentCredentials{}, fmt.Errorf("couldn't get a worker token to run the agent with: %w", err)
	}
	out.Statusf("Running the agent without an API key, on a worker token for project [%s] that lk refreshes", util.Accented(pc.Name))
	return agentCredentials{url: pc.URL, workerToken: wt}, nil
}

// devTokenMode is the token-mode side of the dev channel: it gives the agent
// the current worker token, and checks that the agent's SDK supports token
// mode.
type devTokenMode struct {
	token       *workerToken
	projectType agentfs.ProjectType

	mu sync.Mutex
	// session is the latest session whose agent supports token mode: the one
	// a refreshed token goes to.
	session *devSession
	// reported records that an agent sent ServerInfo.
	reported bool
}

// onServerInfo handles an agent's ServerInfo on session s: an agent that
// supports token mode gets the current token at once, since its environment
// can hold an older one; for one that does not, lk says how to fix it.
func (t *devTokenMode) onServerInfo(s *devSession, supportsTokenMode bool) {
	t.mu.Lock()
	t.reported = true
	if supportsTokenMode {
		t.session = s
	}
	t.mu.Unlock()
	logger.Debugw("token mode: the agent reported its SDK support", "supportsTokenMode", supportsTokenMode)
	if !supportsTokenMode {
		out.Warnf("%s", upperFirst(t.unsupportedMessage(true)))
		return
	}
	if err := s.write(t.token.credentials()); err != nil {
		out.Warnf("Couldn't send the worker token to the agent: %v", err)
		return
	}
	logger.Debugw("token mode: sent the worker token to the agent")
}

// push sends the current token to the agent that supports token mode.
func (t *devTokenMode) push() {
	t.mu.Lock()
	s := t.session
	t.mu.Unlock()
	if s == nil {
		logger.Debugw("token mode: no agent to send the refreshed worker token to")
		return
	}
	if err := s.write(t.token.credentials()); err != nil {
		out.Warnf("Couldn't send the refreshed worker token to the agent: %v", err)
		return
	}
	logger.Debugw("token mode: sent the refreshed worker token to the agent")
}

// exitError returns an error when the agent exited without ever reporting
// over the dev channel: an SDK without token mode can fail on the missing API
// key before it connects. It returns nil when an agent reported (an SDK
// without support was already reported in onServerInfo).
func (t *devTokenMode) exitError() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.reported {
		return nil
	}
	return fmt.Errorf("%s", t.unsupportedMessage(false))
}

// unsupportedMessage asks for an SDK upgrade, for an agent whose SDK does not
// support token mode (sure), or may not (the agent exited before it said).
func (t *devTokenMode) unsupportedMessage(sure bool) string {
	sdk, minVersion := tokenModeSDK(t.projectType)
	why := "its SDK release doesn't support that"
	if !sure {
		why = "it exited before it reported that its SDK supports that. " +
			"If its output says that an API key or secret is required, the SDK doesn't"
	}
	return fmt.Sprintf("upgrade %s to %s or later, which can run without an API key (token mode): "+
		"lk started the agent on a worker token, and %s.", sdk, minVersion, why)
}
