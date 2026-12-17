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
	"strings"
	"sync"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/agentfs"
	"github.com/livekit/livekit-cli/v3/pkg/config"
	"github.com/livekit/livekit-cli/v3/pkg/tokenauth"
	"github.com/livekit/livekit-cli/v3/pkg/util"
	"github.com/livekit/protocol/auth"
	agent "github.com/livekit/protocol/livekit/agent"
	"github.com/livekit/protocol/logger"
)

// Token mode for `lk agent dev`.
//
// By default, as a signed-in user, `lk agent dev` runs the agent on a worker token,
// for every role, and also when an API key exists: lk gets the token from the
// Public API (ProjectService.CreateToken) as the signed-in user and starts the
// agent with LIVEKIT_URL and LIVEKIT_TOKEN, and no LIVEKIT_API_KEY or
// LIVEKIT_API_SECRET. lk creates no key for it. The worker registers with the
// token, and its jobs get their tokens from the server. Before the token
// expires, lk gets a new one and sends it to the agent over the dev channel
// (AgentDevMessage.Credentials).
//
// lk starts the agent in token mode at once. Only when that fails does lk
// check the SDK: the agent's ServerInfo says that its SDK doesn't support
// token mode, or the agent exits before it reports, and the installed SDK is
// older than tokenModeMinPython or tokenModeMinNode. For an SDK too old, lk
// restarts the agent on an API key that already exists (steps 1-3 of the
// chain in app_credentials.go); without one, lk asks for an SDK upgrade. For
// another SDK, lk reports the failure and uses no key.

const (
	// workerTokenTTL is how long a worker token is valid.
	workerTokenTTL = time.Hour
	// workerTokenRetry is the wait before lk tries again after a failed
	// refresh.
	workerTokenRetry = 30 * time.Second

	// The first releases of the agent SDKs that support token mode.
	tokenModeMinPython = "1.9.1"
	tokenModeMinNode   = "1.11.1"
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

// errSDKTooOld is the end of a token-mode run whose agent SDK is too old for
// token mode: lk falls back to an API key that exists.
var errSDKTooOld = errors.New("the agent's SDK doesn't support token mode")

func previewTokenError(version, reason string) error {
	return fmt.Errorf("livekit-agents %s %s. No API key was used. Check the agent output and install a build that supports worker tokens, or pass --use-existing-project-key for an existing key bound to the selected project", version, reason)
}

// upgradeError asks for an upgrade of sdk to minVersion, when its SDK is too
// old for token mode and lk found no API key to use instead.
func upgradeError(sdk, minVersion string) error {
	return fmt.Errorf("upgrade %s to %s or later: lk agent dev runs the agent without an API key (token mode), "+
		"which the agent's SDK release doesn't support, and lk found no API key to use instead", sdk, minVersion)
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
	// version returns the installed SDK version. It is called only when token
	// mode fails, since it starts the agent's runtime.
	version func() string
	// unsupported is closed when an agent reports that its SDK doesn't
	// support token mode.
	unsupported chan struct{}

	mu sync.Mutex
	// session is the latest session whose agent supports token mode: the one
	// a refreshed token goes to.
	session *devSession
	// reported records that an agent sent ServerInfo.
	reported bool
}

func newDevTokenMode(token *workerToken, cfg AgentStartConfig) *devTokenMode {
	return &devTokenMode{
		token:       token,
		projectType: cfg.ProjectType,
		version: func() string {
			return agentfs.ResolveInstalledSDKVersion(cfg.Dir, cfg.Entrypoint, cfg.ProjectType)
		},
		unsupported: make(chan struct{}),
	}
}

// unsupportedCh returns unsupported, or nil (never ready) without token mode.
func (t *devTokenMode) unsupportedCh() <-chan struct{} {
	if t == nil {
		return nil
	}
	return t.unsupported
}

// onServerInfo handles an agent's ServerInfo on session s: an agent that
// supports token mode gets the current token at once, since its environment
// can hold an older one; for one that does not, unsupported is closed.
func (t *devTokenMode) onServerInfo(s *devSession, supportsTokenMode bool) {
	t.mu.Lock()
	first := !t.reported
	t.reported = true
	if supportsTokenMode {
		t.session = s
	}
	t.mu.Unlock()
	logger.Debugw("token mode: the agent reported its SDK support", "supportsTokenMode", supportsTokenMode)
	if !supportsTokenMode {
		if first {
			close(t.unsupported)
		}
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

// exitError returns, when the agent exited or was stopped in token mode:
//   - errSDKTooOld when its SDK reported that it doesn't support token mode,
//     or it exited before it reported and the installed SDK is older than the
//     minimum (an SDK without token mode can fail on the missing API key
//     before it connects);
//   - an error that points to the agent's output when it exited before it
//     reported and the installed SDK supports token mode;
//   - an error that asks for an SDK upgrade when it exited before it reported
//     and lk can't tell the installed SDK version;
//   - nil when an agent reported that it supports token mode.
//
// Only the case without a report checks the installed version.
func (t *devTokenMode) exitError() error {
	t.mu.Lock()
	reported, supported := t.reported, t.session != nil
	t.mu.Unlock()
	if reported {
		if supported {
			return nil
		}
		return errSDKTooOld
	}
	sdk, minVersion := tokenModeSDK(t.projectType)
	// version is "" when lk can't tell. IsVersionSatisfied accepts "", so
	// check it first.
	if version := t.version(); version != "" {
		if t.projectType.IsPython() && strings.HasPrefix(version, "2.") {
			return previewTokenError(version, "exited before confirming worker token support")
		}
		if ok, err := agentfs.IsVersionSatisfied(version, minVersion); err == nil {
			if !ok {
				return errSDKTooOld
			}
			// The SDK supports token mode: the agent failed for another reason.
			return errors.New("the agent exited before it started; see its output above")
		}
	}
	return fmt.Errorf("upgrade %s to %s or later, which can run without an API key (token mode): "+
		"lk started the agent on a worker token, and it exited before it reported that its SDK supports that. "+
		"If its output says that an API key or secret is required, the SDK doesn't", sdk, minVersion)
}
