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
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/livekit/livekit-cli/v3/pkg/public"
	"github.com/livekit/livekit-cli/v3/pkg/tokenauth"
	"github.com/livekit/protocol/auth"
)

// Job processes and the worker can both open storage before any RTC job exists.
// Keep the user session in lk. The child gets a capability for this run only.
func startDevTokenBroker(cfg *AgentStartConfig, worker *workerToken) (func(), error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	secret, proof := rand.Text(), rand.Text()
	// Cache per grant for this run only. Worker registration always fetches a fresh token.
	source := tokenauth.NewCachingTokenSource(worker.source)
	server := &http.Server{
		Handler:        &devTokenBroker{secret: secret, proof: proof, source: source, project: worker.url},
		ReadTimeout:    5 * time.Second,
		WriteTimeout:   15 * time.Second,
		IdleTimeout:    30 * time.Second,
		MaxHeaderBytes: 8192,
	}
	cfg.Env = append(cfg.Env, fmt.Sprintf("LIVEKIT_DEV_TOKEN_BROKER=%d:%s:%s", listener.Addr().(*net.TCPAddr).Port, secret, proof))
	go server.Serve(listener)
	return func() { _ = server.Close() }, nil
}

type devTokenBroker struct {
	proof   string
	secret  string
	source  tokenauth.TokenSource
	project string
}

// Accept only the operations the SDK needs, never arbitrary JWT claims.
type devTokenRequest struct {
	Inference  bool                   `json:"inference"`
	Project    string                 `json:"project"`
	Thread     *auth.AgentThreadGrant `json:"thread"`
	DatabaseID string                 `json:"databaseId"`
	Delegate   *struct {
		Agent      string `json:"agent"`
		Card       bool   `json:"card"`
		Deployment string `json:"deployment"`
		ThreadID   string `json:"threadId"`
		Scope      string `json:"scope"`
	} `json:"delegate"`
}

func (r devTokenRequest) grants() *auth.ClaimGrants {
	if r.Inference {
		if r.Thread != nil || r.DatabaseID != "" || r.Delegate != nil {
			return nil
		}
		return &auth.ClaimGrants{Identity: "agent", Inference: &auth.InferenceGrant{Perform: true}}
	}
	if d := r.Delegate; d != nil {
		if r.Thread != nil || r.DatabaseID != "" || d.Agent == "" || d.Deployment == "" {
			return nil
		}
		// The gateway maps _ to the unnamed deployment. An empty deployment
		// grant covers every deployment of this named agent.
		deployment := d.Deployment
		if deployment == "_" {
			deployment = ""
		}
		grants := &auth.ClaimGrants{
			Identity:      "delegate",
			AgentEndpoint: &auth.AgentEndpointGrant{Call: true, AgentName: d.Agent, Deployment: deployment},
		}
		if d.Card && d.Scope == "" && d.ThreadID == "" {
			return grants
		}
		if d.Card || (d.ThreadID == "") == (d.Scope == "") {
			return nil
		}
		thread := &auth.AgentThreadGrant{Read: true, Write: true}
		if d.ThreadID != "" {
			thread.ThreadIDs = []string{d.ThreadID}
		} else {
			thread.Scope = d.Scope
			thread.Create = true
		}
		grants.AgentThread = thread
		return grants
	}
	if r.DatabaseID != "" && r.Thread == nil {
		return &auth.ClaimGrants{AgentDatabase: &auth.AgentDatabaseGrant{DatabaseIDs: []string{r.DatabaseID}, Read: true, Write: true}}
	}
	if t := r.Thread; t != nil && r.DatabaseID == "" {
		// Scope and all are only needed for creation and listing. Data operations name one thread.
		if t.Create || t.List {
			if t.All == (t.Scope != "") || len(t.ThreadIDs) != 0 || t.Read || t.Write || t.Delete || t.SQL {
				return nil
			}
		} else if t.All || t.Scope != "" || len(t.ThreadIDs) != 1 || t.ThreadIDs[0] == "" {
			return nil
		} else if !t.Read && !t.Write && !t.Delete && !t.SQL {
			return nil
		}
		return &auth.ClaimGrants{AgentThread: t}
	}
	return nil
}

func (b *devTokenBroker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" || r.URL.Path != "/v1/token" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+b.secret)) != 1 {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var req devTokenRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF || req.Project != b.project {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	grants := req.grants()
	if grants == nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	token, _, err := b.source.Fetch(ctx, grants, tokenauth.DefaultTTL)
	if err != nil || token == "" {
		status := http.StatusBadGateway
		var api *public.APIError
		if errors.As(err, &api) && api.Status >= 400 && api.Status < 500 {
			status = api.Status
		}
		// Keep Cloud diagnostics in the CLI, outside the child protocol.
		if err != nil {
			out.Warnf("Couldn't issue an agent dev token: %v", err)
		} else {
			out.Warnf("Cloud returned an empty agent dev token")
		}
		w.WriteHeader(status)
		return
	}
	w.Header().Set("X-LiveKit-Broker", b.proof)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/plain")
	_, _ = io.WriteString(w, token)
}
