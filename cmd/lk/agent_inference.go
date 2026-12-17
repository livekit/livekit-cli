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
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/livekit/protocol/auth"
)

var sessionInferenceFlag = &cli.BoolFlag{
	Name:  "inference-token",
	Usage: "Use a one-hour LiveKit Inference token from the signed-in project without creating an API key. Restart to renew.",
}

type inferenceSession struct {
	server, token string
	local         bool
}

func signedInference(ctx context.Context, cmd *cli.Command) (inferenceSession, error) {
	if err := requireUserAuth(cmd); err != nil {
		return inferenceSession{}, err
	}
	pc, err := loadSessionProject(ctx, cmd)
	if err != nil {
		return inferenceSession{}, err
	}
	grants := &auth.ClaimGrants{Inference: &auth.InferenceGrant{Perform: true}}
	token, err := fetchSessionToken(ctx, pc, grants, time.Hour)
	if err != nil {
		return inferenceSession{}, fmt.Errorf("could not authorize inference in project %s: %w", pc.ProjectId, err)
	}
	local := localAgentAPI()
	out.Statusf("Authorized inference for project %s for one hour. Restart the session to renew.", pc.ProjectId)
	if local {
		out.Status("Local project. External inference is disabled. Use local providers.")
	}
	return inferenceSession{server: pc.URL, token: token, local: local}, nil
}

// The beta SDK signs gateway requests with a key pair. Give it a random
// pair valid only for this process, verify its signature on loopback and
// substitute the short-lived inference grant. The Cloud sign-in and actual
// inference bearer stay out of the agent's environment.
func (s inferenceSession) start() ([]string, func(), error) {
	host, _ := cloudProject(s.server)
	base := inferenceURL
	if host == "cloud.staging.livekit.io" {
		base = inferenceStageURL
	}
	if !s.local && host != "cloud.staging.livekit.io" && host != "cloud.livekit.io" {
		return nil, nil, errors.New("the project has no known LiveKit Inference endpoint")
	}
	u, err := url.Parse(base)
	if err != nil {
		return nil, nil, err
	}
	u.Path = ""
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	key, secret := "lk-"+rand.Text(), rand.Text()+rand.Text()
	proxy := &httputil.ReverseProxy{Rewrite: func(pr *httputil.ProxyRequest) {
		pr.SetURL(u)
		pr.Out.Header.Del("Cookie")
		pr.Out.Header.Del("X-LiveKit-Worker-Token")
		pr.Out.Header.Set("Authorization", "Bearer "+s.token)
	}, FlushInterval: -1}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.local {
			http.Error(w, "external inference disabled for local projects", http.StatusServiceUnavailable)
			return
		}
		switch r.URL.EscapedPath() {
		case "/v1/tts", "/v1/stt", "/v1/eot":
			if r.Method != http.MethodGet {
				http.Error(w, "websocket required", http.StatusMethodNotAllowed)
				return
			}
		case "/v1/chat/completions", "/v1/responses":
			if r.Method != http.MethodPost {
				http.Error(w, "POST required", http.StatusMethodNotAllowed)
				return
			}
		default:
			http.NotFound(w, r)
			return
		}
		raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		v, err := auth.ParseAPIToken(raw)
		if !ok || err != nil || v.APIKey() != key {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, g, err := v.Verify(secret)
		if err != nil || g.Inference == nil || !g.Inference.Perform {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		proxy.ServeHTTP(w, r)
	})
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute}
	go srv.Serve(ln)
	env := []string{"LIVEKIT_URL=" + s.server, "LIVEKIT_API_KEY=", "LIVEKIT_API_SECRET=", "LIVEKIT_TOKEN=", "LIVEKIT_WORKER_TOKEN=",
		"LIVEKIT_INFERENCE_URL=http://" + ln.Addr().String() + "/v1", "LIVEKIT_INFERENCE_API_KEY=" + key, "LIVEKIT_INFERENCE_API_SECRET=" + secret}
	return env, func() { _ = srv.Close() }, nil
}
