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
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/livekit/livekit-cli/v3/pkg/public"
	"github.com/livekit/protocol/auth"
	"github.com/stretchr/testify/require"
)

func TestDevTokenBroker(t *testing.T) {
	endpoint := &auth.AgentEndpointGrant{Call: true, AgentName: "dentist", Deployment: "dev-1"}
	for _, tt := range []struct {
		name, request string
		want          *auth.ClaimGrants
	}{
		{"inference", `"inference":true`, &auth.ClaimGrants{Identity: "agent", Inference: &auth.InferenceGrant{Perform: true}}},
		{"unnamed", `"delegate":{"agent":"dentist","deployment":"_","card":true}`, &auth.ClaimGrants{Identity: "delegate", AgentEndpoint: &auth.AgentEndpointGrant{Call: true, AgentName: "dentist"}}},
		{"card", `"delegate":{"agent":"dentist","deployment":"dev-1","card":true}`, &auth.ClaimGrants{Identity: "delegate", AgentEndpoint: endpoint}},
		{"new thread", `"delegate":{"agent":"dentist","deployment":"dev-1","scope":"dev-session"}`, &auth.ClaimGrants{Identity: "delegate", AgentEndpoint: endpoint, AgentThread: &auth.AgentThreadGrant{Scope: "dev-session", Create: true, Read: true, Write: true}}},
		{"shared thread", `"delegate":{"agent":"dentist","deployment":"dev-1","threadId":"AT_one"}`, &auth.ClaimGrants{Identity: "delegate", AgentEndpoint: endpoint, AgentThread: &auth.AgentThreadGrant{ThreadIDs: []string{"AT_one"}, Read: true, Write: true}}},
		{"sql", `"thread":{"threadIds":["AT_one"],"sql":true}`, &auth.ClaimGrants{AgentThread: &auth.AgentThreadGrant{ThreadIDs: []string{"AT_one"}, SQL: true}}},
		{"create", `"thread":{"scope":"dev-session","create":true}`, &auth.ClaimGrants{AgentThread: &auth.AgentThreadGrant{Scope: "dev-session", Create: true}}},
		{"read", `"thread":{"threadIds":["AT_one"],"read":true}`, &auth.ClaimGrants{AgentThread: &auth.AgentThreadGrant{ThreadIDs: []string{"AT_one"}, Read: true}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			src := &fakeTokenSource{now: time.Now, results: []error{nil}}
			b := &devTokenBroker{secret: "secret", proof: "proof", project: "project", source: src}
			req := httptest.NewRequest("POST", "/v1/token", strings.NewReader(`{"project":"project",`+tt.request+"}"))
			req.Header.Set("Authorization", "Bearer secret")
			w := httptest.NewRecorder()
			b.ServeHTTP(w, req)
			require.Equal(t, 200, w.Code)
			require.Equal(t, "t1", w.Body.String())
			require.Equal(t, "proof", w.Header().Get("X-LiveKit-Broker"))
			require.Equal(t, tt.want, src.grants)
		})
	}
}

func TestDevTokenBrokerRefusesInvalidRequestsBeforeMinting(t *testing.T) {
	src := &fakeTokenSource{now: time.Now, results: []error{errors.New("private upstream error")}}
	b := &devTokenBroker{secret: "secret", proof: "proof", project: "project", source: src}
	const valid = `{"project":"project","thread":{"scope":"a","create":true}}`
	for _, tt := range []struct {
		secret, body string
		status       int
	}{
		{"wrong", valid, 401},
		{"secret", `{"project":"project","databaseId":"DB_one"}`, 400},
		{"secret", `{"project":"project","thread":{"all":true,"create":true}}`, 400},
		{"secret", `{"project":"project","thread":{"create":true}}`, 400},
		{"secret", `{"project":"project","thread":{"scope":"s","list":true}}`, 400},
		{"secret", `{"project":"project","thread":{"all":true,"list":true}}`, 400},
		{"secret", `{"project":"project","thread":{"threadIds":["AT_one"],"delete":true}}`, 400},
		{"secret", `{"project":"project","thread":{"threadIds":["AT_one"],"read":true,"delete":true}}`, 400},
		{"secret", `{"project":"project","inference":true,"databaseId":"DB_one"}`, 400},
		{"secret", `{"project":"project","inference":true,"thread":{"all":true,"create":true}}`, 400},
		{"secret", `{"project":"project","inference":true,"delegate":{"agent":"a","deployment":"d","card":true}}`, 400},
		{"secret", strings.Replace(valid, "project\",", "wrong\",", 1), 400},
		{"secret", `{"project":"project","video":{"roomAdmin":true}}`, 400},
		{"secret", `{"project":"project","thread":{"all":true,"sql":true}}`, 400},
		{"secret", `{"project":"project","delegate":{"agent":"dentist","scope":"s"}}`, 400},
		{"secret", `{"project":"project","delegate":{"agent":"dentist","deployment":"d","scope":"s","threadId":"AT_one"}}`, 400},
		{"secret", valid + valid, 400},
		{"secret", valid, 502},
	} {
		req := httptest.NewRequest("POST", "/v1/token", strings.NewReader(tt.body))
		req.Header.Set("Authorization", "Bearer "+tt.secret)
		w := httptest.NewRecorder()
		b.ServeHTTP(w, req)
		require.Equal(t, tt.status, w.Code, tt.body)
		require.Empty(t, w.Body.String())
		require.Empty(t, w.Header().Get("X-LiveKit-Broker"))
	}
	require.Equal(t, 1, src.calls)
}

func TestDevTokenBrokerCachesByGrant(t *testing.T) {
	src := &fakeTokenSource{now: time.Now, results: []error{nil, nil, nil}}
	cfg := &AgentStartConfig{}
	worker := newWorkerToken(src, "project")
	closeBroker, err := startDevTokenBroker(cfg, worker)
	require.NoError(t, err)
	defer closeBroker()
	parts := strings.Split(strings.TrimPrefix(cfg.Env[0], "LIVEKIT_DEV_TOKEN_BROKER="), ":")
	fetch := func(id string) string {
		body := strings.NewReader(`{"project":"project","thread":{"threadIds":["` + id + `"],"sql":true}}`)
		req, err := http.NewRequestWithContext(t.Context(), "POST", "http://127.0.0.1:"+parts[0]+"/v1/token", body)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+parts[1])
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return string(data)
	}
	require.Equal(t, "t1", fetch("AT_one"))
	require.Equal(t, "t1", fetch("AT_one"))
	require.Equal(t, "t2", fetch("AT_two"))
	require.Equal(t, 2, src.calls)
}

func TestDevTokenBrokerReturnsCloudRefusalWithoutDetails(t *testing.T) {
	_, stderr := captureOut(t)
	src := &fakeTokenSource{now: time.Now, results: []error{&public.APIError{Status: 403, Message: "missing permission"}}}
	b := &devTokenBroker{secret: "secret", project: "project", source: src}
	req := httptest.NewRequest("POST", "/v1/token", strings.NewReader(`{"project":"project","inference":true}`))
	req.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	b.ServeHTTP(w, req)
	require.Equal(t, 403, w.Code)
	require.Empty(t, w.Body.String())
	require.Contains(t, stderr.String(), "missing permission")
}
