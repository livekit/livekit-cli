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

	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
	"github.com/livekit/livekit-cli/v2/pkg/public/render"
	"github.com/livekit/livekit-cli/v2/pkg/util"
)

const embedThemePrefix = "EMBED_THEME_"

// embedBoolSettings maps each boolean flag of lk agent embed update to the
// field it sets. A flag is sent only when given, so --chat=false turns the
// setting off and leaving the flag out keeps its value.
var embedBoolSettings = []struct {
	name  string
	usage string
	field func(*oapi.AgentServiceUpdateAgentEmbedJSONRequestBody) **bool
}{
	{"enabled", "Load the widget on the allowed origins. lk asks first; --yes skips the question. To stop the widget, pass --enabled=false", func(b *oapi.AgentServiceUpdateAgentEmbedJSONRequestBody) **bool { return &b.Enabled }},
	{"chat", "Let a visitor send text messages to the agent", func(b *oapi.AgentServiceUpdateAgentEmbedJSONRequestBody) **bool { return &b.ChatEnabled }},
	{"camera", "Let a visitor share their camera with the agent. Agent Builder agents don't support it", func(b *oapi.AgentServiceUpdateAgentEmbedJSONRequestBody) **bool { return &b.CameraEnabled }},
	{"screen-share", "Let a visitor share their screen with the agent. Agent Builder agents don't support it", func(b *oapi.AgentServiceUpdateAgentEmbedJSONRequestBody) **bool { return &b.ScreenShareEnabled }},
}

// embedUpdateFlags are the flags of lk agent embed update that set a field
// of the update.
func embedUpdateFlags() []cli.Flag {
	var flags []cli.Flag
	for _, b := range embedBoolSettings {
		flags = append(flags, &cli.BoolFlag{Name: b.name, Usage: b.usage})
	}
	return append(flags,
		&cli.StringSliceFlag{
			Name:  "allowed-origins",
			Usage: "`ORIGINS` where the widget can load, such as https://example.com,https://*.example.com. They replace the whole list. lk asks first; --yes skips the question",
		},
		&cli.StringFlag{Name: "theme", Usage: "Color `THEME` of the widget: system, light or dark"},
		&cli.StringFlag{Name: "color", Usage: "Accent `COLOR` of the widget, as a hex color such as #002cf2. Pass \"\" to remove it"},
		&cli.StringFlag{Name: "logo-url", Usage: "`URL` of a logo image that the widget shows. Pass \"\" to remove it"},
	)
}

// init appends lk agent embed to lk agent. The web widget settings are rows
// of the Public API's own database, so every embed command requires
// --user-auth: there is no API-key implementation. Like the other
// Public-API-only groups, it is Hidden until a user signs in (see
// setUserAuthHidden).
func init() {
	embedCommand := &cli.Command{
		Name:     "embed",
		Usage:    "Manage an agent's web widget settings (requires --user-auth)",
		Hidden:   true,
		Metadata: userAuthOnly,
		Description: `The web widget is a voice assistant that a website shows to its visitors.
Its settings say whether the widget is on, where it can load, and how it looks.`,
		Commands: []*cli.Command{
			{
				Name:  "get",
				Usage: "Get an agent's web widget settings, with the script tag that loads the widget",
				Description: `An agent with no saved settings has the defaults, with the widget off. The
script tag is printed only when the widget is on and has an allowed origin.`,
				Before:    createUserAuthAgentClient,
				Action:    getAgentEmbed,
				Flags:     []cli.Flag{idFlag(false), jsonFlag},
				ArgsUsage: "[working-dir]",
			},
			{
				Name:  "update",
				Usage: "Change an agent's web widget settings",
				Description: `Changes the settings that you pass. The other settings keep their values.

When the widget is on, any visitor of an allowed origin can talk to the agent,
with no credentials, and the sessions count toward the usage of the project.
To stop the widget, pass --enabled=false. Deleting the agent doesn't delete
its settings.

An origin is http:// or https://, a host and an optional port, with no path,
such as https://example.com:8443. A wildcard is allowed only as the first
label, such as https://*.example.com.

  lk agent embed update --enabled --allowed-origins https://example.com
  lk agent embed update --theme dark --color "#002cf2" --chat`,
				Before:    createUserAuthAgentClient,
				Action:    updateAgentEmbed,
				Flags:     append([]cli.Flag{idFlag(false), jsonFlag}, embedUpdateFlags()...),
				ArgsUsage: "[working-dir]",
			},
		},
	}
	AgentCommands[0].Commands = append(AgentCommands[0].Commands, embedCommand)
}

// createUserAuthAgentClient is createAgentClient for a command that only the
// Public API serves, so it requires --user-auth, under which agentsClient is
// a *userAuthAgentAPI.
func createUserAuthAgentClient(ctx context.Context, cmd *cli.Command) (context.Context, error) {
	if err := requireUserAuth(cmd); err != nil {
		return ctx, err
	}
	return createAgentClient(ctx, cmd)
}

func getAgentEmbed(ctx context.Context, cmd *cli.Command) error {
	agentID, err := getAgentID(ctx, cmd, workingDir, tomlFilename, false)
	if err != nil {
		return err
	}
	embed, err := agentsClient.(*userAuthAgentAPI).GetAgentEmbed(ctx, agentID)
	if err != nil {
		return err
	}
	return render.AgentEmbed(out, cmd.Bool("json"), *embed)
}

func updateAgentEmbed(ctx context.Context, cmd *cli.Command) error {
	body, err := embedUpdateFromFlags(cmd)
	if err != nil {
		return err
	}
	agentID, err := getAgentID(ctx, cmd, workingDir, tomlFilename, false)
	if err != nil {
		return err
	}
	if title, description, refusal, ok := embedExposureQuestion(agentID, body); ok {
		if err := confirmAction(ctx, cmd.Bool("yes"), title, description, refusal); err != nil {
			return err
		}
	}
	embed, err := agentsClient.(*userAuthAgentAPI).UpdateAgentEmbed(ctx, agentID, body)
	if err != nil {
		return err
	}
	if !cmd.Bool("json") {
		out.Statusf("Updated the web widget settings of agent %s", util.Accented(agentID))
	}
	return render.AgentEmbed(out, cmd.Bool("json"), *embed)
}

// embedExposureQuestion is the question that lk asks before an update that
// lets visitors reach the agent from an origin: one that turns the widget on,
// or one that replaces the allowed origins, which opens a widget that is on
// to the new ones. lk doesn't read the settings first, so it asks for new
// origins whether the widget is on or not, unless the same update turns it
// off. ok is false for an update that needs no question. The description
// lists the origins that the update sends, because they are what the user
// agrees to.
func embedExposureQuestion(agentID string, body oapi.AgentServiceUpdateAgentEmbedJSONRequestBody) (title, description, refusal string, ok bool) {
	const usage = "and the sessions count toward the usage of the project"
	origins := util.Deref(body.AllowedOrigins)
	list := ":"
	for _, o := range origins {
		list += "\n  " + oneLine(render.StripControls(o))
	}
	switch {
	case util.Deref(body.Enabled):
		title = fmt.Sprintf("Turn on the web widget of agent [%s]?", agentID)
		description = "Any visitor of an allowed origin can talk to the agent, with no credentials,\n" + usage + "."
		if len(origins) > 0 {
			description = "Any visitor of these origins can talk to the agent, with no credentials,\n" + usage + list
		}
		refusal = fmt.Sprintf("turning on the web widget of %s lets any visitor of an allowed origin talk to the agent, with no credentials", agentID)
	case len(origins) > 0 && body.Enabled == nil:
		title = fmt.Sprintf("Replace the allowed origins of the web widget of agent [%s]?", agentID)
		description = "When the widget is on, any visitor of these origins can talk to the agent,\nwith no credentials, " + usage + list
		refusal = fmt.Sprintf("replacing the allowed origins of the web widget of %s lets any visitor of the new origins talk to the agent when the widget is on, with no credentials", agentID)
	default:
		return "", "", "", false
	}
	return title, description, refusal, true
}

// embedUpdateFromFlags builds the update to send from the flags that were
// given, which must change something.
func embedUpdateFromFlags(cmd *cli.Command) (oapi.AgentServiceUpdateAgentEmbedJSONRequestBody, error) {
	var body oapi.AgentServiceUpdateAgentEmbedJSONRequestBody
	for _, b := range embedBoolSettings {
		if cmd.IsSet(b.name) {
			*b.field(&body) = ptrTo(cmd.Bool(b.name))
		}
	}
	// The server keeps the list when it gets an empty one, so passing ""
	// would look like it worked while changing nothing.
	if cmd.IsSet("allowed-origins") {
		origins := nonEmpty(cmd.StringSlice("allowed-origins"))
		if len(origins) == 0 {
			return body, errors.New("--allowed-origins needs at least one origin; to stop the widget, pass --enabled=false")
		}
		body.AllowedOrigins = &origins
	}
	if cmd.IsSet("theme") {
		theme, err := parseEmbedTheme(cmd.String("theme"))
		if err != nil {
			return body, err
		}
		body.Theme = &theme
	}
	body.Color = optionalString(cmd, "color")
	body.LogoUrl = optionalString(cmd, "logo-url")
	if body == (oapi.AgentServiceUpdateAgentEmbedJSONRequestBody{}) {
		return body, errors.New("nothing to update: pass --enabled, --allowed-origins or another setting to change")
	}
	return body, nil
}

// parseEmbedTheme accepts a theme by its short name (dark, DARK) or in full
// (EMBED_THEME_DARK).
func parseEmbedTheme(v string) (oapi.LivekitPublicapiAgentsV1EmbedTheme, error) {
	name := strings.ToUpper(strings.TrimSpace(v))
	theme := oapi.LivekitPublicapiAgentsV1EmbedTheme(embedThemePrefix + strings.TrimPrefix(name, embedThemePrefix))
	if !theme.Valid() || theme == oapi.EMBEDTHEMEUNSPECIFIED {
		return "", fmt.Errorf("unknown theme %q: pass system, light or dark", v)
	}
	return theme, nil
}
