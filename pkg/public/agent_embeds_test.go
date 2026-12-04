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
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
)

// agentEmbedJSON is an agent's web widget settings as the API sends them,
// with every field set.
const agentEmbedJSON = `{"agentId":"CA_1","enabled":true,"allowedOrigins":["https://example.com","https://*.example.com"],` +
	`"agentName":"support","theme":"EMBED_THEME_DARK","color":"#002cf2","logoUrl":"https://example.com/logo.svg",` +
	`"chatEnabled":true,"cameraEnabled":false,"screenShareEnabled":true,` +
	`"snippet":"<script\n  src=\"https://cloud.livekit.io/embed-popup.js\"\n  data-lk-agent=\"CA_1\"\n></script>",` +
	`"updatedAt":"2026-11-23T10:00:00Z"}`

func wantAgentEmbed() *oapi.LivekitPublicapiAgentsV1AgentEmbed {
	return &oapi.LivekitPublicapiAgentsV1AgentEmbed{
		AgentId:            ptr("CA_1"),
		Enabled:            ptr(true),
		AllowedOrigins:     &[]string{"https://example.com", "https://*.example.com"},
		AgentName:          ptr("support"),
		Theme:              ptr(oapi.EMBEDTHEMEDARK),
		Color:              ptr("#002cf2"),
		LogoUrl:            ptr("https://example.com/logo.svg"),
		ChatEnabled:        ptr(true),
		CameraEnabled:      ptr(false),
		ScreenShareEnabled: ptr(true),
		Snippet:            ptr("<script\n  src=\"https://cloud.livekit.io/embed-popup.js\"\n  data-lk-agent=\"CA_1\"\n></script>"),
		UpdatedAt:          ptr(time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)),
	}
}

func TestGetAgentEmbed(t *testing.T) {
	c, got := telephonyServer(t, http.StatusOK, `{"embed":`+agentEmbedJSON+`}`)
	embed, err := c.GetAgentEmbed(context.Background(), "p_1", "CA_1")
	require.NoError(t, err)
	assert.Equal(t, wantAgentEmbed(), embed)
	assert.Equal(t, http.MethodGet, got.method)
	assert.Equal(t, "/v0/projects/p_1/agents/CA_1/embed", got.path)
	assert.Empty(t, got.body)

	c, _ = telephonyServer(t, http.StatusOK, `{}`)
	_, err = c.GetAgentEmbed(context.Background(), "p_1", "CA_1")
	require.EqualError(t, err, "unexpected response from server: missing embed")

	c, _ = telephonyServer(t, http.StatusNotFound, `{"code":5,"message":"agent not found"}`)
	_, err = c.GetAgentEmbed(context.Background(), "p_1", "CA_9")
	require.EqualError(t, err, "agent not found")
	assert.True(t, IsAgentNotFound(err))
}

// UpdateAgentEmbed sends only the fields that the body sets: a false and an
// empty string are set, and change the setting.
func TestUpdateAgentEmbed(t *testing.T) {
	c, got := telephonyServer(t, http.StatusOK, `{"embed":`+agentEmbedJSON+`}`)
	embed, err := c.UpdateAgentEmbed(context.Background(), "p_1", "CA_1", oapi.AgentServiceUpdateAgentEmbedJSONRequestBody{
		Enabled:            ptr(true),
		AllowedOrigins:     &[]string{"https://example.com", "https://*.example.com"},
		Theme:              ptr(oapi.EMBEDTHEMEDARK),
		Color:              ptr("#002cf2"),
		LogoUrl:            ptr("https://example.com/logo.svg"),
		ChatEnabled:        ptr(true),
		CameraEnabled:      ptr(false),
		ScreenShareEnabled: ptr(true),
	})
	require.NoError(t, err)
	assert.Equal(t, wantAgentEmbed(), embed)
	assert.Equal(t, http.MethodPatch, got.method)
	assert.Equal(t, "/v0/projects/p_1/agents/CA_1/embed", got.path)
	assert.JSONEq(t, `{"enabled":true,"allowedOrigins":["https://example.com","https://*.example.com"],"theme":"EMBED_THEME_DARK",`+
		`"color":"#002cf2","logoUrl":"https://example.com/logo.svg","chatEnabled":true,"cameraEnabled":false,"screenShareEnabled":true}`, got.body)

	c, got = telephonyServer(t, http.StatusOK, `{"embed":`+agentEmbedJSON+`}`)
	_, err = c.UpdateAgentEmbed(context.Background(), "p_1", "CA_1", oapi.AgentServiceUpdateAgentEmbedJSONRequestBody{
		Enabled: ptr(false),
		Color:   ptr(""),
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"enabled":false,"color":""}`, got.body)

	c, _ = telephonyServer(t, http.StatusOK, `{}`)
	_, err = c.UpdateAgentEmbed(context.Background(), "p_1", "CA_1", oapi.AgentServiceUpdateAgentEmbedJSONRequestBody{Enabled: ptr(false)})
	require.EqualError(t, err, "unexpected response from server: missing embed")
}

// The API's refusals of an update keep their message, and what tells them
// apart: the violation that names an origin, and the Aborted code of an
// update that conflicted with another one.
func TestUpdateAgentEmbedRefusals(t *testing.T) {
	c, _ := telephonyServer(t, http.StatusBadRequest, `{"code":3,"message":"allowedOrigins has an origin that isn't valid","details":[`+
		`{"@type":"type.googleapis.com/google.rpc.BadRequest","fieldViolations":[{"field":"allowedOrigins[1]","description":"a wildcard must be the leftmost label, such as https://*.example.com"}]}]}`)
	_, err := c.UpdateAgentEmbed(context.Background(), "p_1", "CA_1", oapi.AgentServiceUpdateAgentEmbedJSONRequestBody{
		AllowedOrigins: &[]string{"https://a.com", "https://a.*.example.com"},
	})
	require.EqualError(t, err, "allowedOrigins has an origin that isn't valid")
	assert.Equal(t, []FieldViolation{{Field: "allowedOrigins[1]", Description: "a wildcard must be the leftmost label, such as https://*.example.com"}}, FieldViolations(err))

	c, _ = telephonyServer(t, http.StatusConflict, `{"code":10,"message":"the update conflicted with another update at the same moment; send the request again"}`)
	_, err = c.UpdateAgentEmbed(context.Background(), "p_1", "CA_1", oapi.AgentServiceUpdateAgentEmbedJSONRequestBody{Enabled: ptr(false)})
	require.EqualError(t, err, "the update conflicted with another update at the same moment; send the request again")
	assert.True(t, IsAborted(err))

	c, _ = telephonyServer(t, http.StatusForbidden, `{"code":7,"message":"this needs WRITE on the project"}`)
	_, err = c.UpdateAgentEmbed(context.Background(), "p_1", "CA_1", oapi.AgentServiceUpdateAgentEmbedJSONRequestBody{Enabled: ptr(false)})
	require.EqualError(t, err, "this needs WRITE on the project")
	assert.True(t, IsPermissionDenied(err))
}
