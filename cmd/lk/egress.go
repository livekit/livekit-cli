// Copyright 2022-2024 LiveKit, Inc.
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
	"net/url"
	"os"
	"os/signal"
	"reflect"
	"strings"
	"syscall"
	"time"

	"github.com/pkg/browser"
	"github.com/urfave/cli/v3"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/livekit/protocol/egress"
	"github.com/livekit/protocol/livekit"
	lksdk "github.com/livekit/server-sdk-go/v2"

	"github.com/livekit/livekit-cli/v3/pkg/loadtester"
	"github.com/livekit/livekit-cli/v3/pkg/util"
)

type egressType string

const (
	EgressTypeRoomComposite  egressType = "room-composite"
	EgressTypeParticipant    egressType = "participant"
	EgressTypeTrack          egressType = "track"
	EgressTypeTrackComposite egressType = "track-composite"
	EgressTypeWeb            egressType = "web"
)

var (
	egressStartDescription = `Initiates a new egress.

REQUEST_JSON is a ` + reflect.TypeFor[livekit.StartEgressRequest]().Name() + `, whose source is a
layout template, a web page, or media tracks from a room.

TYPE selects a deprecated per-type request instead:
	- "room-composite" composes multiple participant tracks into a single output stream, as ` + reflect.TypeFor[livekit.RoomCompositeEgressRequest]().Name() + `
	- "participant" captures a single participant, as ` + reflect.TypeFor[livekit.ParticipantEgressRequest]().Name() + `
	- "track" captures a single track without transcoding, as ` + reflect.TypeFor[livekit.TrackEgressRequest]().Name() + `
	- "track-composite" captures an audio and a video track, as ` + reflect.TypeFor[livekit.TrackCompositeEgressRequest]().Name() + `
	- "web" captures any website, with a lifecycle detached from LiveKit rooms, as ` + reflect.TypeFor[livekit.WebEgressRequest]().Name() + `

See cmd/lk/examples`
)

var (
	EgressCommands = []*cli.Command{
		{
			Name:  "egress",
			Usage: "Record or stream media from LiveKit to elsewhere",
			Commands: []*cli.Command{
				{
					Name:        "start",
					Usage:       "Start egresses of various types",
					Description: egressStartDescription,
					Before:      createEgressClient,
					Action:      handleEgressStart,
					Flags: []cli.Flag{
						&cli.StringFlag{
							Name:  "type",
							Usage: "Specify `TYPE` of egress (see above)",
						},
					},
					ArgsUsage: "REQUEST_JSON",
				},
				{
					Name:   "list",
					Usage:  "List and search active egresses",
					Before: createEgressClient,
					Action: listEgress,
					Flags: []cli.Flag{
						&cli.StringSliceFlag{
							Name:  "id",
							Usage: "List a specific egress `ID`, can be used multiple times",
						},
						&cli.StringFlag{
							Name:  "room",
							Usage: "Limits list to a certain room `NAME`",
						},
						&cli.BoolFlag{
							Name:    "active",
							Aliases: []string{"a"},
							Usage:   "Lists only active egresses",
						},
						&cli.IntFlag{
							Name:  "limit",
							Usage: "maximum number of items to return. If unset, defaults to API page size",
						},
						jsonFlag,
					},
				},
				{
					Name:   "stop",
					Usage:  "Stop an active egress",
					Before: createEgressClient,
					Action: stopEgress,
					Flags: []cli.Flag{
						&cli.StringSliceFlag{
							Name:     "id",
							Usage:    "Egress ID to stop, can be specified multiple times",
							Required: true,
						},
					},
				},
				{
					Name:   "test-template",
					Usage:  "See what your egress template will look like in a recording",
					Action: testEgressTemplate,
					Flags: []cli.Flag{
						&cli.StringFlag{
							Name:     "base-url",
							Usage:    "Base template `URL` (e.g. https://recorder.livekit.io/#)",
							Required: true,
						},
						&cli.StringFlag{
							Name:  "layout",
							Usage: "Layout `TYPE`",
						},
						&cli.IntFlag{
							Name:     "publishers",
							Usage:    "`NUMBER` of publishers",
							Required: true,
						},
						&cli.StringFlag{
							Name:     "room",
							Usage:    "`NAME` of the room",
							Required: false,
						},
					},
				},
				{
					Name:   "update-layout",
					Usage:  "Updates layout for a live room composite egress",
					Before: createEgressClient,
					Action: updateLayout,
					Flags: []cli.Flag{
						&cli.StringFlag{
							Name:     "id",
							Usage:    "Egress ID",
							Required: true,
						},
						&cli.StringFlag{
							Name:     "layout",
							Usage:    "new web layout",
							Required: true,
						},
					},
				},
				{
					Name:   "update-stream",
					Usage:  "Adds or removes RTMP output urls from a live stream",
					Before: createEgressClient,
					Action: updateStream,
					Flags: []cli.Flag{
						&cli.StringFlag{
							Name:     "id",
							Usage:    "Egress ID",
							Required: true,
						},
						&cli.StringSliceFlag{
							Name:     "add-urls",
							Usage:    "urls to add",
							Required: false,
						},
						&cli.StringSliceFlag{
							Name:     "remove-urls",
							Usage:    "urls to remove",
							Required: false,
						},
					},
				},
			},
			HideHelpCommand: true,
		},

		// Deprecated commands kept for compatibility
		{
			Hidden: true, // deprecated: use `egress start --room-composite`
			Name:   "start-room-composite-egress",
			Usage:  "Start room composite egress",
			Before: createEgressClient,
			Action: _deprecatedStartRoomCompositeEgress,
			Flags: []cli.Flag{
				&cli.StringFlag{
					Name:     "request",
					Usage:    RequestDesc[livekit.RoomCompositeEgressRequest](),
					Required: true,
				},
			},
		},
		{
			Hidden: true, // deprecated: use `egress start --web`
			Name:   "start-web-egress",
			Usage:  "Start web egress",
			Before: createEgressClient,
			Action: _deprecatedStartWebEgress,
			Flags: []cli.Flag{
				&cli.StringFlag{
					Name:     "request",
					Usage:    "WebEgressRequest as json file (see cmd/lk/examples)",
					Required: true,
				},
			},
		},
		{
			Hidden: true, // deprecated: use `egress start --participant`
			Name:   "start-participant-egress",
			Usage:  "Start participant egress",
			Before: createEgressClient,
			Action: _deprecatedStartParticipantEgress,
			Flags: []cli.Flag{
				&cli.StringFlag{
					Name:     "request",
					Usage:    "ParticipantEgressRequest as json file (see cmd/lk/examples)",
					Required: true,
				},
			},
		},
		{
			Hidden: true, // deprecated: use `egress start --track-composite`
			Name:   "start-track-composite-egress",
			Usage:  "Start track composite egress",
			Before: createEgressClient,
			Action: _deprecatedStartTrackCompositeEgress,
			Flags: []cli.Flag{
				&cli.StringFlag{
					Name:     "request",
					Usage:    "TrackCompositeEgressRequest as json file (see cmd/lk/examples)",
					Required: true,
				},
			},
		},
		{
			Hidden: true, // deprecated: use `egress start --track`
			Name:   "start-track-egress",
			Usage:  "Start track egress",
			Before: createEgressClient,
			Action: _deprecatedStartTrackEgress,
			Flags: []cli.Flag{
				&cli.StringFlag{
					Name:     "request",
					Usage:    "TrackEgressRequest as json file (see cmd/lk/examples)",
					Required: true,
				},
			},
		},
		{
			Hidden: true, // deprecated: use `egress list`
			Name:   "list-egress",
			Usage:  "List all active egress",
			Before: createEgressClient,
			Action: listEgress,
			Flags: []cli.Flag{
				&cli.StringSliceFlag{
					Name:  "id",
					Usage: "list a specific egress id, can be used multiple times",
				},
				&cli.StringFlag{
					Name:  "room",
					Usage: "limits list to a certain room name",
				},
				&cli.BoolFlag{
					Name:  "active",
					Usage: "lists only active egresses",
				},
			},
		},
		{
			Hidden: true, // deprecated: use `egress update-layout`
			Name:   "update-layout",
			Usage:  "Updates layout for a live room composite egress",
			Before: createEgressClient,
			Action: updateLayout,
			Flags: []cli.Flag{
				&cli.StringFlag{
					Name:     "id",
					Usage:    "Egress ID",
					Required: true,
				},
				&cli.StringFlag{
					Name:     "layout",
					Usage:    "new web layout",
					Required: true,
				},
			},
		},
		{
			Hidden: true, // deprecated: use `egress update-stream`
			Name:   "update-stream",
			Usage:  "Adds or removes rtmp output urls from a live stream",
			Before: createEgressClient,
			Action: updateStream,
			Flags: []cli.Flag{
				&cli.StringFlag{
					Name:     "id",
					Usage:    "Egress ID",
					Required: true,
				},
				&cli.StringSliceFlag{
					Name:     "add-urls",
					Usage:    "urls to add",
					Required: false,
				},
				&cli.StringSliceFlag{
					Name:     "remove-urls",
					Usage:    "urls to remove",
					Required: false,
				},
			},
		},
		{
			Hidden: true, // deprecated: use `egress stop`
			Name:   "stop-egress",
			Usage:  "Stop egress",
			Before: createEgressClient,
			Action: stopEgress,
			Flags: []cli.Flag{
				&cli.StringSliceFlag{
					Name:     "id",
					Usage:    "Egress ID to stop, can be specified multiple times",
					Required: true,
				},
			},
		},
		{
			Hidden: true, // deprecated: use `egress test-template`
			Name:   "test-egress-template",
			Usage:  "See what your egress template will look like in a recording",
			Action: testEgressTemplate,
			Flags: []cli.Flag{
				&cli.StringFlag{
					Name:     "base-url",
					Usage:    "Base template `URL` (e.g. https://recorder.livekit.io/#)",
					Required: true,
				},
				&cli.StringFlag{
					Name:  "layout",
					Usage: "Layout `TYPE`",
				},
				&cli.IntFlag{
					Name:     "publishers",
					Usage:    "`NUMBER` of publishers",
					Required: true,
				},
				&cli.StringFlag{
					Name:     "room",
					Usage:    "`NAME` of the room",
					Required: false,
				},
			},
			SkipFlagParsing:        false,
			HideHelp:               false,
			HideHelpCommand:        false,
			UseShortOptionHandling: false,
			CustomHelpTemplate:     "",
		},
	}

	egressClient *lksdk.EgressClient
)

func createEgressClient(ctx context.Context, cmd *cli.Command) (context.Context, error) {
	pc, err := loadProjectForSDK(ctx, cmd)
	if err != nil {
		return nil, err
	}

	egressClient = lksdk.NewEgressClient(pc.URL, pc.APIKey, pc.APISecret, withDefaultClientOpts(pc)...)
	return nil, nil
}

func handleEgressStart(ctx context.Context, cmd *cli.Command) error {
	switch cmd.String("type") {
	case "":
		return startEgress(ctx, cmd)
	case string(EgressTypeRoomComposite):
		return startRoomCompositeEgress(ctx, cmd)
	case string(EgressTypeWeb):
		return startWebEgress(ctx, cmd)
	case string(EgressTypeParticipant):
		return startParticipantEgress(ctx, cmd)
	case string(EgressTypeTrack):
		return startTrackEgress(ctx, cmd)
	case string(EgressTypeTrackComposite):
		return startTrackCompositeEgress(ctx, cmd)
	default:
		return errors.New("unrecognized egress type " + util.WrapWith("\"")(cmd.String("type")))
	}
}

func startRoomCompositeEgress(ctx context.Context, cmd *cli.Command) error {
	_ = ctx
	req, err := ReadRequestArg[livekit.RoomCompositeEgressRequest](cmd)
	if err != nil {
		return err
	}

	info, err := egressClient.StartRoomCompositeEgress(ctx, req)
	if err != nil {
		return err
	}

	printInfo(cmd, info)
	return nil
}

func _deprecatedStartRoomCompositeEgress(ctx context.Context, cmd *cli.Command) error {
	req := &livekit.RoomCompositeEgressRequest{}
	if err := unmarshalEgressRequest(cmd, req); err != nil {
		return err
	}

	info, err := egressClient.StartRoomCompositeEgress(ctx, req)
	if err != nil {
		return err
	}

	printInfo(cmd, info)
	return nil
}

func startWebEgress(ctx context.Context, cmd *cli.Command) error {
	req, err := ReadRequestArg[livekit.WebEgressRequest](cmd)
	if err != nil {
		return err
	}

	info, err := egressClient.StartWebEgress(ctx, req)
	if err != nil {
		return err
	}

	printInfo(cmd, info)
	return nil
}

func _deprecatedStartWebEgress(ctx context.Context, cmd *cli.Command) error {
	req := &livekit.WebEgressRequest{}
	if err := unmarshalEgressRequest(cmd, req); err != nil {
		return err
	}

	info, err := egressClient.StartWebEgress(ctx, req)
	if err != nil {
		return err
	}

	printInfo(cmd, info)
	return nil
}

func startParticipantEgress(ctx context.Context, cmd *cli.Command) error {
	req, err := ReadRequestArg[livekit.ParticipantEgressRequest](cmd)
	if err != nil {
		return err
	}

	info, err := egressClient.StartParticipantEgress(ctx, req)
	if err != nil {
		return err
	}

	printInfo(cmd, info)
	return nil
}

func _deprecatedStartParticipantEgress(ctx context.Context, cmd *cli.Command) error {
	req := &livekit.ParticipantEgressRequest{}
	if err := unmarshalEgressRequest(cmd, req); err != nil {
		return err
	}

	info, err := egressClient.StartParticipantEgress(ctx, req)
	if err != nil {
		return err
	}

	printInfo(cmd, info)
	return nil
}

func startTrackCompositeEgress(ctx context.Context, cmd *cli.Command) error {
	req, err := ReadRequestArg[livekit.TrackCompositeEgressRequest](cmd)
	if err != nil {
		return err
	}

	info, err := egressClient.StartTrackCompositeEgress(ctx, req)
	if err != nil {
		return err
	}

	printInfo(cmd, info)
	return nil
}

func _deprecatedStartTrackCompositeEgress(ctx context.Context, cmd *cli.Command) error {
	req := &livekit.TrackCompositeEgressRequest{}
	if err := unmarshalEgressRequest(cmd, req); err != nil {
		return err
	}

	info, err := egressClient.StartTrackCompositeEgress(ctx, req)
	if err != nil {
		return err
	}

	printInfo(cmd, info)
	return nil
}

func startTrackEgress(ctx context.Context, cmd *cli.Command) error {
	req, err := ReadRequestArg[livekit.TrackEgressRequest](cmd)
	if err != nil {
		return err
	}

	info, err := egressClient.StartTrackEgress(ctx, req)
	if err != nil {
		return err
	}

	printInfo(cmd, info)
	return nil
}

func _deprecatedStartTrackEgress(ctx context.Context, cmd *cli.Command) error {
	req := &livekit.TrackEgressRequest{}
	if err := unmarshalEgressRequest(cmd, req); err != nil {
		return err
	}

	info, err := egressClient.StartTrackEgress(ctx, req)
	if err != nil {
		return err
	}

	printInfo(cmd, info)
	return nil
}

func startEgress(ctx context.Context, cmd *cli.Command) error {
	req, err := ReadRequestArg[livekit.StartEgressRequest](cmd)
	if err != nil {
		return err
	}

	info, err := egressClient.StartEgress(ctx, req)
	if err != nil {
		return err
	}

	printInfo(cmd, info)
	return nil
}

func unmarshalEgressRequest(cmd *cli.Command, req proto.Message) error {
	reqBytes, err := os.ReadFile(cmd.String("request"))
	if err != nil {
		return err
	}
	if err = protojson.Unmarshal(reqBytes, req); err != nil {
		return err
	}

	if cmd.Bool("verbose") {
		util.PrintJSON(req)
	}
	return nil
}

func listEgress(ctx context.Context, cmd *cli.Command) error {
	var items []*livekit.EgressInfo
	if cmd.IsSet("id") {
		for _, id := range cmd.StringSlice("id") {
			res, err := egressClient.ListEgress(ctx, &livekit.ListEgressRequest{
				EgressId: id,
			})
			if err != nil {
				return err
			}
			items = append(items, res.Items...)
		}
	} else {
		limit := cmd.Int("limit")
		var err error
		var res *livekit.ListEgressResponse
		for res == nil || (len(items) < limit && res.NextPageToken.GetToken() != "") {
			req := &livekit.ListEgressRequest{
				RoomName: cmd.String("room"),
				Active:   cmd.Bool("active"),
			}

			if res != nil {
				req.PageToken = &livekit.TokenPagination{Token: res.NextPageToken.GetToken()}
			}

			res, err = egressClient.ListEgress(ctx, req)
			if err != nil {
				return err
			}

			resItems := res.Items
			if remaining := limit - len(items); limit > 0 && len(resItems) > remaining {
				resItems = resItems[len(resItems)-remaining:]
			}

			// each page has older items than the previous one, but ordering within each page is newest last
			items = append(resItems, items...)
		}
	}

	if cmd.Bool("json") {
		return util.PrintJSONTo(cmd.Root().Writer, items)
	} else {
		table := util.CreateTable().
			Headers("EgressID", "Status", "Type", "Source", "Started At", "Error")
		for _, item := range items {
			var startedAt string
			if item.StartedAt != 0 {
				startedAt = fmt.Sprint(time.Unix(0, item.StartedAt))
			}
			var egressType, egressSource string
			switch req := item.Request.(type) {
			case *livekit.EgressInfo_RoomComposite:
				egressType = "room_composite"
				egressSource = req.RoomComposite.RoomName
			case *livekit.EgressInfo_Web:
				egressType = "web"
				egressSource = req.Web.Url
			case *livekit.EgressInfo_Participant:
				egressType = "participant"
				egressSource = fmt.Sprintf("%s/%s", req.Participant.RoomName, req.Participant.Identity)
			case *livekit.EgressInfo_TrackComposite:
				egressType = "track_composite"
				trackIDs := make([]string, 0)
				if req.TrackComposite.VideoTrackId != "" {
					trackIDs = append(trackIDs, req.TrackComposite.VideoTrackId)
				}
				if req.TrackComposite.AudioTrackId != "" {
					trackIDs = append(trackIDs, req.TrackComposite.AudioTrackId)
				}
				egressSource = fmt.Sprintf("%s/%s", req.TrackComposite.RoomName, strings.Join(trackIDs, ","))
			case *livekit.EgressInfo_Track:
				egressType = "track"
				egressSource = fmt.Sprintf("%s/%s", req.Track.RoomName, req.Track.TrackId)
			}
			table.Row(
				item.EgressId,
				item.Status.String(),
				egressType,
				egressSource,
				startedAt,
				item.Error,
			)
		}
		out.Result(table)
	}

	return nil
}

func updateLayout(ctx context.Context, cmd *cli.Command) error {
	egressId := cmd.String("id")
	if egressId == "" {
		egressId = cmd.Args().First()
	}
	info, err := egressClient.UpdateLayout(ctx, &livekit.UpdateLayoutRequest{
		EgressId: egressId,
		Layout:   cmd.String("layout"),
	})
	if err != nil {
		return err
	}

	printInfo(cmd, info)
	return nil
}

func updateStream(ctx context.Context, cmd *cli.Command) error {
	egressId := cmd.String("id")
	if egressId == "" {
		egressId = cmd.Args().First()
	}
	info, err := egressClient.UpdateStream(ctx, &livekit.UpdateStreamRequest{
		EgressId:         egressId,
		AddOutputUrls:    cmd.StringSlice("add-urls"),
		RemoveOutputUrls: cmd.StringSlice("remove-urls"),
	})
	if err != nil {
		return err
	}

	printInfo(cmd, info)
	return nil
}

func stopEgress(ctx context.Context, cmd *cli.Command) error {
	ids := cmd.StringSlice("id")
	var errors []error
	// With --json, the egresses that stopped, as lk egress list --json
	// prints them: a list, since --id can be given more than once.
	stopped := []*livekit.EgressInfo{}
	for _, id := range ids {
		info, err := egressClient.StopEgress(ctx, &livekit.StopEgressRequest{
			EgressId: id,
		})
		if err != nil {
			errors = append(errors, err)
			out.Warnf("Error stopping Egress %s: %v", id, err)
		} else {
			stopped = append(stopped, info)
			if !cmd.Bool("json") {
				out.Statusf("Stopping Egress %s", id)
			}
		}
	}
	if cmd.Bool("json") {
		if err := util.PrintJSONTo(out.ResultWriter(), stopped); err != nil {
			return err
		}
	}
	if len(errors) != 0 {
		return errors[0]
	}
	return nil
}

func testEgressTemplate(ctx context.Context, cmd *cli.Command) error {
	done := make(chan os.Signal, 1)
	signal.Notify(done, syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT)

	numPublishers := int(cmd.Int("publishers"))
	rooms := make([]*lksdk.Room, 0, numPublishers)
	defer func() {
		for _, room := range rooms {
			room.Disconnect()
		}
	}()

	roomName := cmd.String("room")
	if roomName == "" {
		roomName = fmt.Sprintf("layout-demo-%v", time.Now().Unix())
	}

	pc, err := loadProjectForSDK(ctx, cmd)
	if err != nil {
		return err
	}
	tokens := sessionTokenSource(pc)

	serverURL := pc.URL
	apiKey := pc.APIKey
	apiSecret := pc.APISecret

	var testers []*loadtester.LoadTester
	for i := range numPublishers {
		lt := loadtester.NewLoadTester(loadtester.TesterParams{
			URL:            serverURL,
			APIKey:         apiKey,
			APISecret:      apiSecret,
			TokenSource:    tokens,
			Room:           roomName,
			IdentityPrefix: "demo-publisher",
			Sequence:       i,
		})

		err := lt.Start()
		if err != nil {
			return err
		}

		testers = append(testers, lt)
		if _, err = lt.PublishSimulcastTrack("demo-video", "high", ""); err != nil {
			return err
		}
	}

	token, err := egress.BuildEgressToken("template_test", apiKey, apiSecret, roomName)
	if err == nil && tokens != nil {
		token, err = tokens.Exchange(ctx, token, 24*time.Hour)
	}
	if err != nil {
		return err
	}

	templateURL := fmt.Sprintf(
		"%s/?url=%s&layout=%s&token=%s",
		cmd.String("base-url"), url.QueryEscape(serverURL), cmd.String("layout"), token,
	)
	if err := browser.OpenURL(templateURL); err != nil {
		return err
	}

	sim := loadtester.NewSpeakerSimulator(loadtester.SpeakerSimulatorParams{
		Testers: testers,
	})
	sim.Start()
	out.Status("simulating speakers...")

	<-done

	sim.Stop()
	for _, lt := range testers {
		lt.Stop()
	}
	return nil
}

// printInfo prints an egress that a command started or changed: its ID and
// status on a line, or with --json the egress as the server returned it.
func printInfo(cmd *cli.Command, info *livekit.EgressInfo) {
	if cmd.Bool("json") {
		util.PrintJSON(info)
		return
	}
	if info.Error == "" {
		out.Resultf("EgressID: %v Status: %v\n", info.EgressId, info.Status)
	} else {
		out.Resultf("EgressID: %v Error: %v\n", info.EgressId, info.Error)
	}
}
