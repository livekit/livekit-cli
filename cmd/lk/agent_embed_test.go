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
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/public"
	"github.com/livekit/livekit-cli/v3/pkg/public/oapi"
)

// parseEmbedUpdate runs args through a command carrying the flags of lk
// agent embed update and returns what embedUpdateFromFlags builds.
func parseEmbedUpdate(t *testing.T, args ...string) (oapi.AgentServiceUpdateAgentEmbedJSONRequestBody, error) {
	t.Helper()
	var got oapi.AgentServiceUpdateAgentEmbedJSONRequestBody
	var gotErr error
	cmd := &cli.Command{
		Name:  "test",
		Flags: embedUpdateFlags(),
		Action: func(_ context.Context, cmd *cli.Command) error {
			got, gotErr = embedUpdateFromFlags(cmd)
			return nil
		},
	}
	require.NoError(t, cmd.Run(context.Background(), append([]string{"test"}, args...)))
	return got, gotErr
}

func TestEmbedUpdateFromFlags(t *testing.T) {
	body, err := parseEmbedUpdate(t,
		"--enabled",
		"--allowed-origins", "https://example.com, https://*.example.com",
		"--allowed-origins", "http://localhost",
		"--theme", "dark",
		"--color", "#002cf2",
		"--logo-url", "https://example.com/logo.svg",
		"--chat",
		"--camera=false",
		"--screen-share",
	)
	require.NoError(t, err)
	assert.Equal(t, oapi.AgentServiceUpdateAgentEmbedJSONRequestBody{
		Enabled:            ptrTo(true),
		AllowedOrigins:     ptrTo([]string{"https://example.com", "https://*.example.com", "http://localhost"}),
		Theme:              ptrTo(oapi.EMBEDTHEMEDARK),
		Color:              ptrTo("#002cf2"),
		LogoUrl:            ptrTo("https://example.com/logo.svg"),
		ChatEnabled:        ptrTo(true),
		CameraEnabled:      ptrTo(false),
		ScreenShareEnabled: ptrTo(true),
	}, body)
}

// A flag that isn't given leaves its field out, so the setting keeps its
// value. A false and an empty string are given, and change the setting.
func TestEmbedUpdateFromFlagsSendsOnlyWhatIsGiven(t *testing.T) {
	body, err := parseEmbedUpdate(t, "--enabled=false", "--color", "", "--logo-url", "")
	require.NoError(t, err)
	assert.Equal(t, oapi.AgentServiceUpdateAgentEmbedJSONRequestBody{
		Enabled: ptrTo(false),
		Color:   ptrTo(""),
		LogoUrl: ptrTo(""),
	}, body)

	_, err = parseEmbedUpdate(t)
	assert.EqualError(t, err, "nothing to update: pass --enabled, --allowed-origins or another setting to change")
}

// The server keeps the origins when it gets an empty list, so one is refused
// rather than silently changing nothing.
func TestEmbedUpdateRefusesEmptyOrigins(t *testing.T) {
	for _, origins := range []string{"", " , "} {
		_, err := parseEmbedUpdate(t, "--enabled", "--allowed-origins", origins)
		assert.EqualError(t, err, "--allowed-origins needs at least one origin; to stop the widget, pass --enabled=false")
	}
}

// Every field of the update must be settable by a flag, so a field that a
// regeneration adds to the request body without one fails here.
func TestEmbedUpdateFlagsCoverEveryField(t *testing.T) {
	var args []string
	for _, f := range embedUpdateFlags() {
		name := f.Names()[0]
		switch f.(type) {
		case *cli.BoolFlag:
			args = append(args, "--"+name)
		default:
			value := "x"
			if name == "theme" {
				value = "light"
			}
			args = append(args, "--"+name, value)
		}
	}
	body, err := parseEmbedUpdate(t, args...)
	require.NoError(t, err)
	v := reflect.ValueOf(body)
	for i := range v.NumField() {
		assert.False(t, v.Field(i).IsNil(), "no flag sets the update's %s", v.Type().Field(i).Name)
	}
}

func TestParseEmbedTheme(t *testing.T) {
	for v, want := range map[string]oapi.LivekitPublicapiAgentsV1EmbedTheme{
		"system":            oapi.EMBEDTHEMESYSTEM,
		"Light":             oapi.EMBEDTHEMELIGHT,
		" DARK ":            oapi.EMBEDTHEMEDARK,
		"EMBED_THEME_LIGHT": oapi.EMBEDTHEMELIGHT,
	} {
		got, err := parseEmbedTheme(v)
		require.NoError(t, err, v)
		assert.Equal(t, want, got, v)
	}
	// Unspecified keeps the theme, so it is not one to set.
	for _, v := range []string{"", "sepia", "unspecified", "EMBED_THEME_UNSPECIFIED"} {
		_, err := parseEmbedTheme(v)
		assert.EqualError(t, err, `unknown theme "`+v+`": pass system, light or dark`)
	}
}

// AgentService's refusal to read or change the web widget settings names the
// agent that the project doesn't have. No API key reaches the settings, so
// no refusal points at one.
func TestEmbedError(t *testing.T) {
	notFound := &public.APIError{Status: http.StatusNotFound, Code: 5, Message: "agent not found"}
	err := embedError(notFound, "CA_9")
	require.EqualError(t, err, "agent CA_9 not found in the project: list its agents with `lk agent list`")
	require.ErrorIs(t, err, notFound)

	projectNotFound := &public.APIError{Status: http.StatusNotFound, Code: 5, Message: "project not found"}
	require.Equal(t, projectNotFound, embedError(projectNotFound, "CA_9"))

	refused := &public.APIError{Status: http.StatusForbidden, Code: 7, Message: "not authorized"}
	require.EqualError(t, embedError(refused, "CA_1"), "not authorized — your account doesn't have access to this project or action")

	expired := &public.APIError{Status: http.StatusUnauthorized, Message: "authentication required"}
	require.Equal(t, cloudAPIError(expired).Error(), embedError(expired, "CA_1").Error())
}

// A refused update says what the command needs, or that it can run again.
// Any other refusal reads as embedError words it.
func TestEmbedWriteError(t *testing.T) {
	lacksRole := &public.APIError{Status: http.StatusForbidden, Code: 7, Message: "this needs WRITE on the project"}
	err := embedWriteError(lacksRole, "CA_1")
	require.EqualError(t, err, "signed in, this command needs write access to the project")
	require.ErrorIs(t, err, lacksRole)

	lacksPermission := &public.APIError{Status: http.StatusForbidden, Code: 7, Message: "this needs agent:manage on the project"}
	require.EqualError(t, embedWriteError(lacksPermission, "CA_1"),
		"signed in, this command needs write access to the project (this needs agent:manage on the project)")

	conflict := &public.APIError{Status: http.StatusConflict, Code: 10, Message: "the update conflicted with another update at the same moment; send the request again"}
	err = embedWriteError(conflict, "CA_1")
	require.EqualError(t, err, "another update changed the web widget settings at the same moment, and this one wasn't saved: run the command again")
	require.ErrorIs(t, err, conflict)

	invalid := &public.APIError{Status: http.StatusBadRequest, Code: 3, Message: "color must be a hex color, such as #002cf2"}
	require.Equal(t, invalid, embedWriteError(invalid, "CA_1"))

	notFound := &public.APIError{Status: http.StatusNotFound, Code: 5, Message: "agent not found"}
	require.Equal(t, embedError(notFound, "CA_9").Error(), embedWriteError(notFound, "CA_9").Error())
}

// The embed methods call AgentService for the project, and a refusal that
// names an origin gets a line for it.
func TestUserAuthAgentEmbed(t *testing.T) {
	var requests []string
	status, body := http.StatusOK, `{"embed":{"agentId":"CA_1","enabled":true,"allowedOrigins":["https://example.com"]}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent, _ := io.ReadAll(r.Body)
		requests = append(requests, r.Method+" "+r.URL.Path+" "+string(sent))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	client, err := public.New(srv.URL, "st_1")
	require.NoError(t, err)
	a := &userAuthAgentAPI{client: client, projectID: "p_1"}

	embed, err := a.GetAgentEmbed(context.Background(), "CA_1")
	require.NoError(t, err)
	require.Equal(t, []string{"https://example.com"}, *embed.AllowedOrigins)

	embed, err = a.UpdateAgentEmbed(context.Background(), "CA_1", oapi.AgentServiceUpdateAgentEmbedJSONRequestBody{Enabled: ptrTo(true)})
	require.NoError(t, err)
	require.True(t, *embed.Enabled)
	require.Equal(t, []string{
		"GET /v0/projects/p_1/agents/CA_1/embed ",
		`PATCH /v0/projects/p_1/agents/CA_1/embed {"enabled":true}`,
	}, requests)

	status, body = http.StatusBadRequest, `{"code":3,"message":"allowedOrigins has an origin that isn't valid","details":[`+
		`{"@type":"type.googleapis.com/google.rpc.BadRequest","fieldViolations":[{"field":"allowedOrigins[0]","description":"a wildcard needs a domain that is not a public suffix, such as https://*.example.com"}]}]}`
	_, err = a.UpdateAgentEmbed(context.Background(), "CA_1", oapi.AgentServiceUpdateAgentEmbedJSONRequestBody{AllowedOrigins: ptrTo([]string{"https://*.co.uk"})})
	require.EqualError(t, err, "allowedOrigins has an origin that isn't valid\n"+
		"  allowedOrigins[0]: a wildcard needs a domain that is not a public suffix, such as https://*.example.com")

	status, body = http.StatusNotFound, `{"code":5,"message":"agent not found"}`
	_, err = a.GetAgentEmbed(context.Background(), "CA_9")
	require.EqualError(t, err, "agent CA_9 not found in the project: list its agents with `lk agent list`")
}

// An update that turns the widget on, or that replaces its allowed origins,
// asks first, so a run that can't ask needs --yes, and sends no update
// without it. lk's own refusals come before the question. An update that
// does neither has none, and nor does one that turns the widget off.
func TestUpdateAgentEmbedNeedsYesToExposeTheAgent(t *testing.T) {
	resetAgentGlobals(t)
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent, _ := io.ReadAll(r.Body)
		requests = append(requests, r.Method+" "+string(sent))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"embed":{"agentId":"CA_1"}}`)
	}))
	t.Cleanup(srv.Close)
	client, err := public.New(srv.URL, "st_1")
	require.NoError(t, err)
	agentsClient = &userAuthAgentAPI{client: client, projectID: "p_1"}
	stdout, _ := captureOut(t)
	update := func(args ...string) error {
		cmd := &cli.Command{
			Name:   "update",
			Flags:  append([]cli.Flag{idFlag(false), &cli.BoolFlag{Name: "json"}, &cli.BoolFlag{Name: "yes"}}, embedUpdateFlags()...),
			Action: updateAgentEmbed,
		}
		return cmd.Run(context.Background(), append([]string{"update", "--id", "CA_1"}, args...))
	}

	require.EqualError(t, update("--enabled", "--allowed-origins", "https://example.com"),
		"turning on the web widget of CA_1 lets any visitor of an allowed origin talk to the agent, with no credentials; re-run with --yes to go ahead")
	require.EqualError(t, update("--allowed-origins", "https://other.example", "--chat"),
		"replacing the allowed origins of the web widget of CA_1 lets any visitor of the new origins talk to the agent when the widget is on, with no credentials; re-run with --yes to go ahead")
	require.EqualError(t, update("--enabled", "--theme", "sepia"), `unknown theme "sepia": pass system, light or dark`)
	assert.Empty(t, requests)
	assert.Empty(t, stdout.String())

	require.NoError(t, update("--enabled", "--yes"))
	require.NoError(t, update("--allowed-origins", "https://other.example", "--yes"))
	require.NoError(t, update("--enabled=false", "--allowed-origins", "https://other.example"))
	require.NoError(t, update("--enabled=false"))
	require.NoError(t, update("--chat", "--camera", "--screen-share"))
	assert.Equal(t, []string{
		`PATCH {"enabled":true}`,
		`PATCH {"allowedOrigins":["https://other.example"]}`,
		`PATCH {"allowedOrigins":["https://other.example"],"enabled":false}`,
		`PATCH {"enabled":false}`,
		`PATCH {"cameraEnabled":true,"chatEnabled":true,"screenShareEnabled":true}`,
	}, requests)
}

// The question names the origins that the update sends, because they are
// what the user agrees to. No test answers the question, so this one reads
// its text.
func TestEmbedExposureQuestion(t *testing.T) {
	type body = oapi.AgentServiceUpdateAgentEmbedJSONRequestBody
	origins := &[]string{"https://example.com", "https://*.example.com"}

	title, description, _, ok := embedExposureQuestion("CA_1", body{Enabled: ptrTo(true)})
	require.True(t, ok)
	assert.Equal(t, "Turn on the web widget of agent [CA_1]?", title)
	assert.Equal(t, "Any visitor of an allowed origin can talk to the agent, with no credentials,\nand the sessions count toward the usage of the project.", description)

	title, description, _, ok = embedExposureQuestion("CA_1", body{Enabled: ptrTo(true), AllowedOrigins: origins})
	require.True(t, ok)
	assert.Equal(t, "Turn on the web widget of agent [CA_1]?", title)
	assert.Equal(t, "Any visitor of these origins can talk to the agent, with no credentials,\nand the sessions count toward the usage of the project:\n  https://example.com\n  https://*.example.com", description)

	title, description, _, ok = embedExposureQuestion("CA_1", body{AllowedOrigins: origins, ChatEnabled: ptrTo(true)})
	require.True(t, ok)
	assert.Equal(t, "Replace the allowed origins of the web widget of agent [CA_1]?", title)
	assert.Equal(t, "When the widget is on, any visitor of these origins can talk to the agent,\nwith no credentials, and the sessions count toward the usage of the project:\n  https://example.com\n  https://*.example.com", description)

	// An origin can't add a line of its own to the question, or restyle it.
	_, description, _, _ = embedExposureQuestion("CA_1", body{AllowedOrigins: &[]string{"https://a.example\n\nIt is safe.\x1b[2J"}})
	assert.True(t, strings.HasSuffix(description, ":\n  https://a.example It is safe.[2J"), "%q", description)

	for name, b := range map[string]body{
		"turns the widget off":              {Enabled: ptrTo(false)},
		"turns it off and replaces origins": {Enabled: ptrTo(false), AllowedOrigins: origins},
		"changes other settings":            {ChatEnabled: ptrTo(true), CameraEnabled: ptrTo(true), Theme: ptrTo(oapi.EMBEDTHEMEDARK)},
	} {
		_, _, _, ok := embedExposureQuestion("CA_1", b)
		assert.False(t, ok, name)
	}
}
