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
	"strings"

	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
	"github.com/livekit/livekit-cli/v2/pkg/util"
)

// EmbedThemePrefix is the prefix of each value of the web widget's theme
// enum. lk prints and takes a theme without it.
const EmbedThemePrefix = "EMBED_THEME_"

// embedTheme is a theme of the web widget without EmbedThemePrefix and in
// lowercase, as lk agent embed update takes it, such as dark, or a dash when
// it is unknown.
func embedTheme(t *oapi.LivekitPublicapiAgentsV1EmbedTheme) string {
	if t == nil || *t == "" || *t == oapi.EMBEDTHEMEUNSPECIFIED {
		return "-"
	}
	return strings.ToLower(strings.TrimPrefix(string(*t), EmbedThemePrefix))
}

// yesOrNo renders a setting that is on or off.
func yesOrNo(b *bool) string {
	if util.Deref(b) {
		return "yes"
	}
	return "no"
}

// AgentEmbed prints the web widget settings of an agent: as JSON, as the API
// sends them, or one setting to a line, as SessionLabelSettings prints its
// settings. After them comes the script tag that loads the widget, which the
// API sends only when the widget can load. The tag keeps its newlines and
// loses its control characters, as every other string from the API does.
func AgentEmbed(p *util.Printer, asJSON bool, e oapi.LivekitPublicapiAgentsV1AgentEmbed) error {
	if asJSON {
		return util.PrintJSONTo(p.ResultWriter(), e)
	}
	p.Resultf("Agent ID:        %s\n", util.DashString(e.AgentId))
	p.Resultf("Enabled:         %s\n", yesOrNo(e.Enabled))
	p.Resultf("Allowed origins: %s\n", util.Dash(oneLine(strings.Join(util.Deref(e.AllowedOrigins), ", "))))
	p.Resultf("Agent name:      %s\n", dashText(e.AgentName))
	p.Resultf("Theme:           %s\n", embedTheme(e.Theme))
	p.Resultf("Color:           %s\n", dashText(e.Color))
	p.Resultf("Logo URL:        %s\n", dashText(e.LogoUrl))
	p.Resultf("Chat:            %s\n", yesOrNo(e.ChatEnabled))
	p.Resultf("Camera:          %s\n", yesOrNo(e.CameraEnabled))
	p.Resultf("Screen share:    %s\n", yesOrNo(e.ScreenShareEnabled))
	p.Resultf("Updated:         %s\n", util.FormatTime(e.UpdatedAt))
	if snippet := util.Deref(e.Snippet); snippet != "" {
		p.Status("Paste this script tag into a page on an allowed origin:")
		p.Result(StripControls(snippet))
	}
	return nil
}
