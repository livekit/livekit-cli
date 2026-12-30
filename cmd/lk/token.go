// Copyright 2021-2024 LiveKit, Inc.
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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"charm.land/huh/v2"
	"github.com/urfave/cli/v3"

	"github.com/livekit/protocol/auth"
	"github.com/livekit/protocol/livekit"

	"github.com/livekit/livekit-cli/v3/pkg/util"
)

const (
	usageCreate    = "Ability to create or delete rooms"
	usageList      = "Ability to list rooms"
	usageJoin      = "Ability to join a room (requires --room and --identity)"
	usageAdmin     = "Ability to moderate a room (requires --room)"
	usageEgress    = "Ability to interact with Egress services"
	usageIngress   = "Ability to interact with Ingress services"
	usageMetadata  = "Ability to update their own name and metadata"
	usageInference = "Ability to perform inference (AI endpoints)"
	usageGrantJSON = " as a `JSON` literal, file path or \"-\" for stdin"
)

var (
	tokenOnlyFlag = &cli.BoolFlag{
		Name:  "token-only",
		Usage: "Output only the access token",
	}

	tokenOutputMutuallyExclusiveFlags = []cli.MutuallyExclusiveFlags{{
		Flags: [][]cli.Flag{{
			jsonFlag,
		}, {
			tokenOnlyFlag,
		}},
	}}

	TokenCommands = []*cli.Command{
		{
			Name:   "token",
			Usage:  "Create access tokens with granular capabilities",
			Before: loadProjectConfig,
			Commands: []*cli.Command{
				{
					Name:   "create",
					Usage:  "Creates an access token",
					Action: createToken,
					Flags: []cli.Flag{
						optional(roomFlag),
						optional(identityFlag),
						openFlag,
						&cli.BoolFlag{
							Name:  "create",
							Usage: usageCreate,
						},
						&cli.BoolFlag{
							Name:  "list",
							Usage: usageList,
						},
						&cli.BoolFlag{
							Name:  "join",
							Usage: usageJoin,
						},
						&cli.BoolFlag{
							Name:  "admin",
							Usage: usageAdmin,
						},
						&cli.BoolFlag{
							Name:  "egress",
							Usage: usageEgress,
						},
						&cli.BoolFlag{
							Name:  "ingress",
							Usage: usageIngress,
						},
						&cli.BoolFlag{
							Name:  "inference",
							Usage: usageInference,
						},
						&cli.BoolFlag{
							Name:  "allow-update-metadata",
							Usage: usageMetadata,
						},
						&cli.StringSliceFlag{
							Name:  "allow-source",
							Usage: "Restrict publishing to only `SOURCE` types (e.g. --allow-source camera,microphone), defaults to all",
						},
						&TemplateStringFlag{
							Name:    "name",
							Aliases: []string{"n"},
							Usage:   "`NAME` of the participant, used with --join (defaults to identity) (supports templates)",
						},
						&cli.StringFlag{
							Name:  "metadata",
							Usage: "`JSON` metadata to encode in the token, will be passed to participant",
						},
						&cli.StringSliceFlag{
							Name:  "attribute",
							Usage: "set attributes in key=value format, can be used multiple times",
						},
						&cli.StringFlag{
							Name:      "attribute-file",
							Usage:     "read attributes from a `JSON` file",
							TakesFile: true,
						},
						&cli.StringFlag{
							Name:  "valid-for",
							Usage: "`TIME` that the token is valid for, e.g. \"5m\", \"1h10m\" (s: seconds, m: minutes, h: hours). At most 24h as a signed-in user.",
							Value: "5m",
						},
						&cli.StringFlag{
							Name:  "grant",
							Usage: "Additional `VIDEO_GRANT` fields. It'll be merged with other arguments (JSON formatted)",
						},
						&cli.StringFlag{
							Name:     "agent-endpoint-grant",
							Usage:    "Agent HTTP access" + usageGrantJSON + ", e.g. '{\"call\":true,\"agentName\":\"support\"}'. Omitted agentName or deployment matches all",
							OnlyOnce: true,
						},
						&cli.StringFlag{
							Name:     "agent-thread-grant",
							Usage:    "Thread permissions" + usageGrantJSON + ", e.g. '{\"scope\":\"user:42\",\"create\":true,\"write\":true}'. Scope is an app-defined label used to group threads. It is independent of --identity.",
							OnlyOnce: true,
						},
						&cli.StringFlag{
							Name:     "agent-database-grant",
							Usage:    "Standalone database permissions" + usageGrantJSON + ", e.g. '{\"databaseIds\":[\"DB_123\"],\"read\":true}'",
							OnlyOnce: true,
						},
						&cli.StringFlag{
							Name:  "agent",
							Usage: "Agent name for room dispatch or --open console",
						},
						&cli.StringFlag{
							Name:    "deployment",
							Usage:   "Agent deployment for room dispatch or --open console (leave empty for production)",
							Aliases: []string{"d"},
						},
						&cli.StringFlag{
							Name:  "job-metadata",
							Usage: "Metadata attached to job dispatched to the agent (ctx.job.metadata)",
						},
						&cli.StringFlag{
							Name:  "thread-id",
							Usage: "Agent thread for the dispatched call. Use --agent-thread-grant for thread permissions",
						},
					},
					MutuallyExclusiveFlags: tokenOutputMutuallyExclusiveFlags,
				},
			},
		},
	}
)

// agentTokenGrants reads only the requested grants. In particular, dispatching
// a call to an agent or thread doesn't give the caller access to its data.
func agentTokenGrants(c *cli.Command) (*auth.ClaimGrants, error) {
	var grants auth.ClaimGrants
	flags := []struct {
		name string
		dest any
	}{
		{"agent-endpoint-grant", &grants.AgentEndpoint},
		{"agent-thread-grant", &grants.AgentThread},
		{"agent-database-grant", &grants.AgentDatabase},
	}
	var stdinFlag string
	for _, flag := range flags {
		if c.String(flag.name) != "-" {
			continue
		}
		if stdinFlag != "" {
			return nil, fmt.Errorf("stdin can only be used once. Use '-' for either --%s or --%s", stdinFlag, flag.name)
		}
		stdinFlag = flag.name
	}
	for _, flag := range flags {
		if !c.IsSet(flag.name) {
			continue
		}
		var fields map[string]any
		raw, err := ReadJSONFileOrLiteral(c.String(flag.name), &fields)
		if err != nil {
			return nil, fmt.Errorf("--%s: %w", flag.name, err)
		}
		if fields == nil {
			return nil, fmt.Errorf("--%s must be a JSON object", flag.name)
		}
		// A typo or an empty endpoint filter could turn an intended
		// restriction into access to every agent or deployment.
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(flag.dest); err != nil {
			return nil, fmt.Errorf("--%s: %w", flag.name, err)
		}
		if flag.name == "agent-endpoint-grant" {
			for key, value := range fields {
				if s, ok := value.(string); value == nil || (ok && strings.TrimSpace(s) == "") {
					return nil, fmt.Errorf("--%s: %s cannot be empty", flag.name, key)
				}
			}
		}
	}
	if grants.AgentEndpoint == nil && grants.AgentThread == nil && grants.AgentDatabase == nil {
		return nil, nil
	}
	blankID := func(id string) bool { return strings.TrimSpace(id) == "" }
	if g := grants.AgentEndpoint; g != nil && !g.Call {
		return nil, errors.New(`--agent-endpoint-grant requires "call":true`)
	}
	if g := grants.AgentThread; g != nil {
		switch {
		case !g.Create && !g.List && !g.Read && !g.Write && !g.Delete && !g.SQL:
			return nil, errors.New("--agent-thread-grant requires at least one permission")
		case slices.ContainsFunc(g.ThreadIDs, blankID):
			return nil, errors.New("--agent-thread-grant requires non-empty threadIds")
		case !g.All && strings.TrimSpace(g.Scope) == "" && len(g.ThreadIDs) == 0:
			return nil, errors.New("--agent-thread-grant requires scope, threadIds or all")
		case (g.List || g.Create) && !g.All && strings.TrimSpace(g.Scope) == "":
			return nil, errors.New("--agent-thread-grant list and create require scope or all")
		case g.SQL && !g.All && len(g.ThreadIDs) == 0:
			return nil, errors.New("--agent-thread-grant sql requires threadIds or all")
		}
	}
	if g := grants.AgentDatabase; g != nil {
		switch {
		case !g.Create && !g.List && !g.Read && !g.Write && !g.Delete:
			return nil, errors.New("--agent-database-grant requires at least one permission")
		case slices.ContainsFunc(g.DatabaseIDs, blankID):
			return nil, errors.New("--agent-database-grant requires non-empty databaseIds")
		case (g.Read || g.Write || g.Delete) && len(g.DatabaseIDs) == 0:
			return nil, errors.New("--agent-database-grant read, write and delete require databaseIds")
		}
	}
	return &grants, nil
}

func createToken(ctx context.Context, c *cli.Command) error {
	tokenOnly := c.Bool("token-only")
	jsonOutput := c.Bool("json")
	stdout := c.Root().Writer
	stderr := c.Root().ErrWriter

	name := c.String("name")
	metadata := c.String("metadata")
	validFor := c.String("valid-for")
	roomPreset := c.String("room-configuration")
	agentGrants, err := agentTokenGrants(c)
	if err != nil {
		return err
	}
	participantAttributes, err := parseKeyValuePairs(c, "attribute")
	if err != nil {
		return fmt.Errorf("failed to parse participant attributes: %w", err)
	}

	if attrFile := c.String("attribute-file"); attrFile != "" {
		fileData, err := os.ReadFile(attrFile)
		if err != nil {
			return fmt.Errorf("failed to read attribute file: %w", err)
		}

		var fileAttrs map[string]string
		if err := json.Unmarshal(fileData, &fileAttrs); err != nil {
			return fmt.Errorf("failed to parse attribute file as JSON: %w", err)
		}

		if participantAttributes == nil {
			participantAttributes = make(map[string]string)
		}
		maps.Copy(participantAttributes, fileAttrs)
	}

	// required only for join, will be generated if not provided
	participant := c.String("identity")
	if participant == "" {
		participant = util.ExpandTemplate("participant-%x")
		if !tokenOnly && !jsonOutput {
			fmt.Fprintf(stderr, "Using generated participant identity [%s]\n", util.Accented(participant))
		}
	}

	grant := &auth.VideoGrant{
		RoomCreate:   c.Bool("create"),
		RoomJoin:     c.Bool("join"),
		RoomAdmin:    c.Bool("admin"),
		RoomList:     c.Bool("list"),
		RoomRecord:   c.Bool("egress"),
		IngressAdmin: c.Bool("ingress"),
	}
	hasVideo := grant.RoomCreate || grant.RoomJoin || grant.RoomAdmin || grant.RoomList ||
		grant.RoomRecord || grant.IngressAdmin || c.String("grant") != ""
	inferenceGrant := c.Bool("inference")
	if c.IsSet("allow-source") {
		sourcesStr := c.StringSlice("allow-source")
		sources := make([]livekit.TrackSource, 0, len(sourcesStr))
		for _, s := range sourcesStr {
			var source livekit.TrackSource
			switch s {
			case "camera":
				source = livekit.TrackSource_CAMERA
			case "microphone":
				source = livekit.TrackSource_MICROPHONE
			case "screen_share":
				source = livekit.TrackSource_SCREEN_SHARE
			case "screen_share_audio":
				source = livekit.TrackSource_SCREEN_SHARE_AUDIO
			default:
				return fmt.Errorf("invalid source: %s", s)
			}
			sources = append(sources, source)
		}
		grant.SetCanPublishSources(sources)
	}
	if c.Bool("allow-update-metadata") {
		grant.SetCanUpdateOwnMetadata(true)
	}

	// Even an otherwise empty video grant with a room name requires
	// room:join at the Public API. Don't add one to an agent-only token.
	room := c.String("room")
	if agentGrants != nil && !hasVideo && room == "" && !c.IsSet("allow-source") && !c.Bool("allow-update-metadata") {
		grant = nil
	} else if room == "" {
		room = util.ExpandTemplate("room-%t")
		if !tokenOnly && !jsonOutput {
			fmt.Fprintf(stderr, "Using generated room name [%s]\n", util.Accented(room))
		}
	}
	if grant != nil {
		grant.Room = room
	}
	if str := c.String("grant"); str != "" {
		if err := json.Unmarshal([]byte(str), grant); err != nil {
			return err
		}
	}

	if agentGrants != nil {
		// Console takes the agent and deployment from the URL. Only room
		// dispatch uses --thread-id. None of these flags restrict a grant.
		open := c.String("open")
		canJoin := grant != nil && grant.RoomJoin && grant.Room != ""
		target := c.IsSet("agent") || c.IsSet("deployment")
		needsDispatch := c.IsSet("thread-id") || (target && open != string(util.OpenTargetConsole))
		if needsDispatch && (!canJoin || c.String("agent") == "") {
			return errors.New("agent dispatch requires --join and --agent. Set access restrictions in --agent-endpoint-grant or --agent-thread-grant")
		}
		if open == string(util.OpenTargetMeet) && !canJoin {
			return errors.New("--open meet requires a room join grant. Add --join or omit --open meet")
		}
	}

	if !hasVideo && !inferenceGrant && agentGrants == nil {
		if SkipPrompts(c) {
			return errors.New("non-interactive mode: specify permissions via flags (e.g. --create, --join, --admin)")
		}
		type permission uint

		const (
			pCreate permission = iota
			pList
			pJoin
			pAdmin
			pEgress
			pIngress
			pInference
			pMetadata
		)

		permissions := make([]permission, 0)

		permissionOptions := []huh.Option[permission]{
			huh.NewOption("Create", pCreate),
			huh.NewOption("List", pList),
			huh.NewOption("Join", pJoin),
			huh.NewOption("Admin", pAdmin),
			huh.NewOption("Egress", pEgress),
			huh.NewOption("Ingress", pIngress),
			huh.NewOption("Inference", pInference),
			huh.NewOption("Update metadata", pMetadata),
		}

		if err := huh.NewForm(
			huh.NewGroup(huh.NewMultiSelect[permission]().
				Options(permissionOptions...).
				Title("Token Permissions").
				Description("See https://docs.livekit.io/home/get-started/authentication/#Video-grant").
				// A multi-select with no explicit height still subtracts its
				// title and description rows from the option list in huh v2, so
				// the last two permissions would scroll out of sight. Ask for
				// the options plus the two rows they'd otherwise displace.
				Height(len(permissionOptions) + 2).
				Value(&permissions).
				WithTheme(util.FormTheme()))).
			Run(); err != nil || len(permissions) == 0 {
			return errors.New("no permissions were given in this grant, see --help")
		} else {
			grant.RoomCreate = slices.Contains(permissions, pCreate)
			if slices.Contains(permissions, pJoin) {
				grant.RoomJoin = true
			}
			grant.RoomAdmin = slices.Contains(permissions, pAdmin)
			grant.RoomList = slices.Contains(permissions, pList)
			if slices.Contains(permissions, pEgress) {
				grant.RoomRecord = true
			}
			grant.SetCanUpdateOwnMetadata(slices.Contains(permissions, pMetadata))
			inferenceGrant = slices.Contains(permissions, pInference)
		}
	}

	// As a signed-in user, the token is minted by the Public API; the
	// project carries placeholder credentials and everything below still
	// assembles the grants on an AccessToken.
	_, err = requireProjectForSDK(ctx, c, ignoreURL)
	if err != nil {
		return err
	}

	at := accessToken(project.APIKey, project.APISecret, grant, participant)

	if agentGrants != nil {
		at.SetAgentEndpointGrant(agentGrants.AgentEndpoint)
		at.SetAgentThreadGrant(agentGrants.AgentThread)
		at.SetAgentDatabaseGrant(agentGrants.AgentDatabase)
	}
	if inferenceGrant {
		at.SetInferenceGrant(&auth.InferenceGrant{Perform: true})
	}

	agent := c.String("agent")
	agentDeployment := c.String("deployment")
	jobMetadata := c.String("job-metadata")
	threadID := c.String("thread-id")
	if grant != nil && grant.RoomJoin {
		if agent != "" {
			at.SetRoomConfig(&livekit.RoomConfiguration{
				Agents: []*livekit.RoomAgentDispatch{
					{
						AgentName:  agent,
						Deployment: agentDeployment,
						Metadata:   jobMetadata,
						ThreadId:   threadID,
					},
				},
			})
		}
	}
	if metadata != "" {
		at.SetMetadata(metadata)
	}
	if len(participantAttributes) != 0 {
		at.SetAttributes(participantAttributes)
	}
	if roomPreset != "" {
		at.SetRoomPreset(roomPreset)
	}
	if name == "" {
		name = participant
	}
	at.SetName(name)
	var ttl time.Duration
	if validFor != "" {
		if dur, err := time.ParseDuration(validFor); err == nil {
			if !tokenOnly && !jsonOutput {
				fmt.Fprintf(stderr, "valid for (mins): %d\n", int(dur/time.Minute))
			}
			at.SetValidFor(dur)
			ttl = dur
		} else {
			return err
		}
	}

	var token string
	if isSessionProject(project) {
		if ttl > maxSessionTokenTTL {
			return fmt.Errorf("--valid-for %s is longer than the %s that a signed-in user's token can last; shorten it, or use an API key (--legacy-auth), which has no limit", validFor, maxSessionTokenTTL)
		}
		token, err = fetchSessionToken(ctx, project, at.GetGrants(), ttl)
	} else {
		token, err = at.ToJWT()
	}
	if err != nil {
		return err
	}

	if err = printTokenCreateOutput(stdout, tokenOnly, jsonOutput, tokenCreateOutput{
		AccessToken: token,
		ProjectURL:  project.URL,
		Identity:    participant,
		Name:        name,
		Room:        room,
		Grants:      at.GetGrants(),
	}); err != nil {
		return err
	}

	if c.IsSet("open") {
		switch c.String("open") {
		case string(util.OpenTargetMeet):
			if err := util.OpenInMeet(project.URL, token); err != nil {
				return err
			}
		case string(util.OpenTargetConsole):
			if err := util.OpenInConsole(dashboardURL, project.ProjectId, &util.ConsoleURLParams{
				AgentName:   agent,
				Deployment:  agentDeployment,
				JobMetadata: jobMetadata,
				Identity:    participant,
				RoomName:    room,
				Metadata:    metadata,
				Attributes:  participantAttributes,
				Hidden:      false,
				AutoStart:   true,
			}); err != nil {
				return err
			}
		}
	}

	return nil
}

func accessToken(apiKey, apiSecret string, grant *auth.VideoGrant, identity string) *auth.AccessToken {
	if apiKey == "" && apiSecret == "" {
		// not provided, don't sign request
		return nil
	}
	at := auth.NewAccessToken(apiKey, apiSecret).
		SetVideoGrant(grant).
		SetIdentity(identity)
	return at
}

type tokenCreateOutput struct {
	AccessToken string            `json:"access_token"`
	ProjectURL  string            `json:"project_url,omitempty"`
	Identity    string            `json:"identity"`
	Name        string            `json:"name"`
	Room        string            `json:"room"`
	Grants      *auth.ClaimGrants `json:"grants"`
}

func printTokenCreateOutput(w io.Writer, tokenOnly, jsonOutput bool, out tokenCreateOutput) error {
	switch {
	case tokenOnly:
		_, _ = fmt.Fprintln(w, out.AccessToken)
	case jsonOutput:
		return util.PrintJSONTo(w, out)
	default:
		_, _ = fmt.Fprintln(w, "Token grants:")
		if err := util.PrintJSONTo(w, out.Grants); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(w)
		if out.ProjectURL != "" {
			_, _ = fmt.Fprintln(w, "Project URL:", out.ProjectURL)
		}
		_, _ = fmt.Fprintln(w, "Access token:", out.AccessToken)
	}

	return nil
}
