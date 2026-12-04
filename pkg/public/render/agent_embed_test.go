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

package render

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
	"github.com/livekit/livekit-cli/v2/pkg/util"
)

// renderAgentEmbed returns what AgentEmbed prints on stdout and on stderr.
func renderAgentEmbed(t *testing.T, asJSON bool, e oapi.LivekitPublicapiAgentsV1AgentEmbed) (stdout, stderr string) {
	t.Helper()
	var o, s bytes.Buffer
	require.NoError(t, AgentEmbed(util.NewPrinter(&o, &s, false), asJSON, e))
	return o.String(), s.String()
}

// Each setting has a line. A setting that is off reads "no", not a dash: off
// is a value that an update sets. A setting with no value reads as a dash.
func TestAgentEmbedSettings(t *testing.T) {
	stdout, stderr := renderAgentEmbed(t, false, oapi.LivekitPublicapiAgentsV1AgentEmbed{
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
	})
	assert.Equal(t, `Agent ID:        CA_1
Enabled:         yes
Allowed origins: https://example.com, https://*.example.com
Agent name:      support
Theme:           dark
Color:           #002cf2
Logo URL:        https://example.com/logo.svg
Chat:            yes
Camera:          no
Screen share:    yes
Updated:         -
`, stdout)
	assert.Empty(t, stderr)

	stdout, _ = renderAgentEmbed(t, false, oapi.LivekitPublicapiAgentsV1AgentEmbed{
		AgentId:        ptr("CA_1"),
		Enabled:        ptr(false),
		AllowedOrigins: &[]string{},
		AgentName:      ptr(""),
		Theme:          ptr(oapi.EMBEDTHEMESYSTEM),
		Color:          ptr(""),
		LogoUrl:        ptr(""),
	})
	assert.Equal(t, `Agent ID:        CA_1
Enabled:         no
Allowed origins: -
Agent name:      -
Theme:           system
Color:           -
Logo URL:        -
Chat:            no
Camera:          no
Screen share:    no
Updated:         -
`, stdout)
	assert.Equal(t, "-", embedTheme(nil))
	assert.Equal(t, "-", embedTheme(ptr(oapi.EMBEDTHEMEUNSPECIFIED)))
}

// The script tag follows the settings on stdout, so that it can be copied or
// redirected, and only when the API sends one. --json prints the settings
// alone.
func TestAgentEmbedPrintsTheScriptTag(t *testing.T) {
	const snippet = "<script\n  src=\"https://cloud.livekit.io/embed-popup.js\"\n  data-lk-agent=\"CA_1\"\n></script>"
	stdout, stderr := renderAgentEmbed(t, false, oapi.LivekitPublicapiAgentsV1AgentEmbed{AgentId: ptr("CA_1"), Enabled: ptr(true), Snippet: ptr(snippet)})
	assert.Contains(t, stdout, "CA_1")
	assert.True(t, strings.HasSuffix(stdout, snippet+"\n"), "stdout ends with the script tag: %q", stdout)
	assert.Equal(t, "Paste this script tag into a page on an allowed origin:\n", stderr)

	stdout, _ = renderAgentEmbed(t, false, oapi.LivekitPublicapiAgentsV1AgentEmbed{AgentId: ptr("CA_1"), Snippet: ptr("<script\n\x1b[2J></script>")})
	assert.True(t, strings.HasSuffix(stdout, "<script\n[2J></script>\n"), "the script tag keeps its newlines and loses its control characters: %q", stdout)

	stdout, stderr = renderAgentEmbed(t, false, oapi.LivekitPublicapiAgentsV1AgentEmbed{AgentId: ptr("CA_1"), Snippet: ptr("")})
	assert.NotContains(t, stdout, "script")
	assert.Empty(t, stderr)

	stdout, stderr = renderAgentEmbed(t, true, oapi.LivekitPublicapiAgentsV1AgentEmbed{AgentId: ptr("CA_1"), Snippet: ptr(snippet)})
	assert.JSONEq(t, `{"agentId":"CA_1","snippet":"<script\n  src=\"https://cloud.livekit.io/embed-popup.js\"\n  data-lk-agent=\"CA_1\"\n></script>"}`, stdout)
	assert.Empty(t, stderr)
}
