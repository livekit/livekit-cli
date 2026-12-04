// Copyright 2023-2024 LiveKit, Inc.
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
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/urfave/cli/v3"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/livekit/livekit-cli/v3/pkg/util"
	"github.com/livekit/protocol/livekit"
	lksdk "github.com/livekit/server-sdk-go/v2"
)

//lint:file-ignore SA1019 we still support older APIs for compatibility

var (
	SIPCommands = []*cli.Command{
		{
			Name:  "sip",
			Usage: "Manage SIP Trunks, Dispatch Rules, and Participants",
			Commands: []*cli.Command{
				{
					Name:    "inbound",
					Aliases: []string{"in", "inbound-trunk"},
					Usage:   "Inbound SIP Trunk management",
					Commands: []*cli.Command{
						{
							Name:   "list",
							Usage:  "List all inbound SIP Trunks",
							Action: listSipInboundTrunk,
							Flags:  []cli.Flag{jsonFlag},
						},
						{
							Name:      "get",
							Usage:     "Get an inbound SIP Trunk",
							Action:    getSIPInboundTrunk,
							ArgsUsage: "SIPTrunk ID to get",
							Flags:     []cli.Flag{jsonFlag},
						},
						{
							Name:      "create",
							Usage:     "Create an inbound SIP Trunk",
							Action:    createSIPInboundTrunk,
							ArgsUsage: RequestDesc[livekit.CreateSIPInboundTrunkRequest](),
							Flags: appendSIPMediaFlags([]cli.Flag{
								&cli.StringFlag{
									Name:  "name",
									Usage: "Sets a new name for the trunk",
								},
								&cli.StringSliceFlag{
									Name:  "numbers",
									Usage: "Sets a list of numbers for the trunk",
								},
								&cli.StringFlag{
									Name:  "auth-user",
									Usage: "Set username for authentication",
								},
								&cli.StringFlag{
									Name:  "auth-pass",
									Usage: "Set password for authentication",
								},
							}),
						},
						{
							Name:      "update",
							Usage:     "Update an inbound SIP Trunk",
							Action:    updateSIPInboundTrunk,
							ArgsUsage: RequestDesc[livekit.UpdateSIPInboundTrunkRequest](),
							Flags: appendSIPMediaFlags([]cli.Flag{
								&cli.StringFlag{
									Name:  "id",
									Usage: "ID for the trunk to update",
								},
								&cli.StringFlag{
									Name:  "name",
									Usage: "Sets a new name for the trunk",
								},
								&cli.StringSliceFlag{
									Name:  "numbers",
									Usage: "Sets a new list of numbers for the trunk",
								},
								&cli.StringFlag{
									Name:  "auth-user",
									Usage: "Set username for authentication",
								},
								&cli.StringFlag{
									Name:  "auth-pass",
									Usage: "Set password for authentication",
								},
							}),
						},
						{
							Name:      "delete",
							Usage:     "Delete a SIP Trunk",
							Action:    deleteSIPTrunk,
							ArgsUsage: "SIPTrunk ID to delete",
						},
					},
				},
				{
					Name:    "outbound",
					Aliases: []string{"out", "outbound-trunk"},
					Usage:   "Outbound SIP Trunk management",
					Commands: []*cli.Command{
						{
							Name:   "list",
							Usage:  "List all outbound SIP Trunk",
							Action: listSipOutboundTrunk,
							Flags:  []cli.Flag{jsonFlag},
						},
						{
							Name:      "get",
							Usage:     "Get an outbound SIP Trunk",
							Action:    getSIPOutboundTrunk,
							ArgsUsage: "SIPTrunk ID to get",
							Flags:     []cli.Flag{jsonFlag},
						},
						{
							Name:      "create",
							Usage:     "Create an outbound SIP Trunk",
							Action:    createSIPOutboundTrunk,
							ArgsUsage: RequestDesc[livekit.CreateSIPOutboundTrunkRequest](),
							Flags: appendSIPMediaFlags([]cli.Flag{
								&cli.StringFlag{
									Name:  "name",
									Usage: "Sets a new name for the trunk",
								},
								&cli.StringFlag{
									Name:  "address",
									Usage: "Sets a destination address for the trunk",
								},
								&cli.StringFlag{
									Name:  "transport",
									Usage: "Sets a transport for the trunk",
								},
								&cli.StringFlag{
									Name:  "destination-country",
									Usage: "Sets a destination country for the trunk as ISO 3166-1 alpha-2 (https://en.wikipedia.org/wiki/ISO_3166-1_alpha-2)",
								},
								&cli.StringSliceFlag{
									Name:  "numbers",
									Usage: "Sets a list of numbers for the trunk",
								},
								&cli.StringFlag{
									Name:  "auth-user",
									Usage: "Set username for authentication",
								},
								&cli.StringFlag{
									Name:  "auth-pass",
									Usage: "Set password for authentication",
								},
							}),
						},
						{
							Name:      "update",
							Usage:     "Update an outbound SIP Trunk",
							Action:    updateSIPOutboundTrunk,
							ArgsUsage: RequestDesc[livekit.UpdateSIPOutboundTrunkRequest](),
							Flags: appendSIPMediaFlags([]cli.Flag{
								&cli.StringFlag{
									Name:  "id",
									Usage: "ID for the trunk to update",
								},
								&cli.StringFlag{
									Name:  "name",
									Usage: "Sets a new name for the trunk",
								},
								&cli.StringFlag{
									Name:  "address",
									Usage: "Sets a new destination address for the trunk",
								},
								&cli.StringFlag{
									Name:  "transport",
									Usage: "Sets a new transport for the trunk",
								},
								&cli.StringFlag{
									Name:  "destination-country",
									Usage: "Sets a destination country for the trunk as ISO 3166-1 alpha-2 (https://en.wikipedia.org/wiki/ISO_3166-1_alpha-2)",
								},
								&cli.StringSliceFlag{
									Name:  "numbers",
									Usage: "Sets a new list of numbers for the trunk",
								},
								&cli.StringFlag{
									Name:  "auth-user",
									Usage: "Set username for authentication",
								},
								&cli.StringFlag{
									Name:  "auth-pass",
									Usage: "Set password for authentication",
								},
							}),
						},
						{
							Name:      "delete",
							Usage:     "Delete SIP Trunk",
							Action:    deleteSIPTrunk,
							ArgsUsage: "SIPTrunk ID to delete",
						},
					},
				},
				{
					Name:    "dispatch",
					Usage:   "SIP Dispatch Rule management",
					Aliases: []string{"dispatch-rule"},
					Commands: []*cli.Command{
						{
							Name:   "list",
							Usage:  "List all SIP Dispatch Rule",
							Action: listSipDispatchRule,
							Flags:  []cli.Flag{jsonFlag},
						},
						{
							Name:      "get",
							Usage:     "Get a SIP Dispatch Rule",
							Action:    getSIPDispatchRule,
							ArgsUsage: "SIPDispatchRule ID to get",
							Flags:     []cli.Flag{jsonFlag},
						},
						{
							Name:      "create",
							Usage:     "Create a SIP Dispatch Rule",
							Action:    createSIPDispatchRule,
							ArgsUsage: RequestDesc[livekit.CreateSIPDispatchRuleRequest](),
							Flags: appendSIPMediaFlags([]cli.Flag{
								&cli.StringFlag{
									Name:  "name",
									Usage: "Sets a new name for the dispatch rule",
								},
								&cli.StringSliceFlag{
									Name:  "trunks",
									Usage: "Trunk and phone number IDs (ST_..., PN_...) the rule applies to. Without it, the rule applies to every trunk and phone number in the project",
								},
							}),
							MutuallyExclusiveFlags: []cli.MutuallyExclusiveFlags{
								{
									Flags: [][]cli.Flag{
										{
											&cli.StringFlag{
												Name:  "direct",
												Usage: "Sets a direct dispatch to a specified room",
											},
										},
										{
											&cli.StringFlag{
												Name:    "caller",
												Aliases: []string{"individual"},
												Usage:   "Sets a individual caller dispatch to a new room with a specific prefix",
											},
										},
										{
											&cli.StringFlag{
												Name:  "callee",
												Usage: "Sets a callee number dispatch to a new room with a specific prefix",
											},
											&cli.BoolFlag{
												Name:  "randomize",
												Usage: "Randomize room name",
											},
										},
									},
								},
							},
						},
						{
							Name:      "update",
							Usage:     "Update a SIP Dispatch Rule",
							Action:    updateSIPDispatchRule,
							ArgsUsage: RequestDesc[livekit.UpdateSIPDispatchRuleRequest](),
							Flags: appendSIPMediaFlags([]cli.Flag{
								&cli.StringFlag{
									Name:  "id",
									Usage: "ID for the rule to update",
								},
								&cli.StringFlag{
									Name:  "name",
									Usage: "Sets a new name for the rule",
								},
								&cli.StringSliceFlag{
									Name:  "trunks",
									Usage: "Sets a new list of trunk and phone number IDs (ST_..., PN_...). An empty list makes the rule apply to every trunk and phone number in the project",
								},
							}),
							MutuallyExclusiveFlags: []cli.MutuallyExclusiveFlags{
								{
									Flags: [][]cli.Flag{
										{
											&cli.StringFlag{
												Name:  "direct",
												Usage: "Sets a direct dispatch to a specified room",
											},
										},
										{
											&cli.StringFlag{
												Name:    "caller",
												Aliases: []string{"individual"},
												Usage:   "Sets a individual caller dispatch to a new room with a specific prefix",
											},
										},
										{
											&cli.StringFlag{
												Name:  "callee",
												Usage: "Sets a callee number dispatch to a new room with a specific prefix",
											},
											&cli.BoolFlag{
												Name:  "randomize",
												Usage: "Randomize room name",
											},
										},
									},
								},
							},
						},
						{
							Name:      "delete",
							Usage:     "Delete SIP Dispatch Rule",
							Action:    deleteSIPDispatchRule,
							ArgsUsage: "SIPDispatchRule ID to delete",
						},
					},
				},
				{
					Name:  "participant",
					Usage: "SIP Participant management",
					Commands: []*cli.Command{
						{
							Name:      "create",
							Usage:     "Create a SIP Participant",
							Action:    createSIPParticipant,
							ArgsUsage: RequestDesc[livekit.CreateSIPParticipantRequest](),
							Flags: appendSIPMediaFlags([]cli.Flag{
								optional(roomFlag),
								optional(identityFlag),
								&cli.StringFlag{
									Name:  "trunk",
									Usage: "`SIP_TRUNK_ID` to use for the call (overrides json config)",
								},
								&cli.StringFlag{
									Name:    "from",
									Aliases: []string{"number"},
									Usage:   "`SIP_NUMBER` to use for the call (overrides json config)",
								},
								&cli.StringFlag{
									Name:    "to",
									Aliases: []string{"call"},
									Usage:   "`SIP_CALL_TO` phone number or SIP user to call (overrides json config)",
								},
								&cli.StringFlag{
									Name:  "name",
									Usage: "`PARTICIPANT_NAME` to use (overrides json config)",
								},
								&cli.StringFlag{
									Name:  "display-name",
									Usage: "`DISPLAY_NAME` for the 'From' SIP header (overrides json config)",
								},
								&cli.BoolFlag{
									Name:  "no-display-name",
									Usage: "Avoid defaulting the display name, and do a CNAM lookup instead (overrides display-name setting)",
								},
								&cli.BoolFlag{
									Name:  "wait",
									Usage: "wait for the call to dial (overrides json config)",
								},
								&cli.DurationFlag{
									Name:  "timeout",
									Usage: "timeout for the call to dial (at most 75s with --wait as a signed-in user)",
									Value: 80 * time.Second,
								},
								&cli.StringSliceFlag{
									Name:  "header",
									Usage: "Custom SIP header in format 'Key:Value' (can be specified multiple times)",
								},
								&cli.StringFlag{
									Name:  "agent-name",
									Usage: "`AGENT_NAME` to dispatch into the call's room before dialing (generates a room if --room is not set)",
								},
								&cli.StringFlag{
									Name:  "agent-metadata",
									Usage: "`METADATA` to send to the dispatched agent (requires --agent-name)",
								},
								&cli.StringFlag{
									Name:  "agent-deployment",
									Usage: "`DEPLOYMENT` of the agent to dispatch to, leave empty for production (requires --agent-name)",
								},
								&cli.StringFlag{
									Name:  "thread-id",
									Usage: "Agent thread the dispatched call reads and writes (requires --agent-name)",
								},
							}),
						},
						{
							Name:   "transfer",
							Usage:  "Transfer a SIP Participant",
							Action: transferSIPParticipant,
							Flags: []cli.Flag{
								roomFlag,
								identityFlag,
								&cli.StringFlag{
									Name:     "to",
									Required: true,
									Usage:    "`SIP URL` to transfer the call to. Use 'tel:<phone number>' to transfer to a phone",
								},
								&cli.BoolFlag{
									Name:  "play-dialtone",
									Usage: "if set, a dial tone will be played to the SIP participant while the transfer is being attempted",
								},
							},
						},
					},
				},
			},
		},

		// Deprecated commands kept for compatibility
		{
			Hidden: true, // deprecated: use `sip trunk list`
			Name:   "list-sip-trunk",
			Usage:  "List all SIP trunk",
			Before: refuseUnderUserAuth("lk sip inbound list and lk sip outbound list"),
			Action: listSipTrunk,
		},
		{
			Hidden: true, // deprecated: use `sip trunk delete`
			Name:   "delete-sip-trunk",
			Usage:  "Delete SIP Trunk",
			Before: refuseUnderUserAuth("lk sip inbound delete or lk sip outbound delete"),
			Action: deleteSIPTrunkLegacy,
			Flags: []cli.Flag{
				&cli.StringFlag{
					Name:     "id",
					Usage:    "SIPTrunk ID",
					Required: true,
				},
			},
		},
		{
			Hidden: true, // deprecated: use `sip dispatch create`
			Name:   "create-sip-dispatch-rule",
			Usage:  "Create a SIP Dispatch Rule",
			Before: refuseUnderUserAuth("lk sip dispatch create"),
			Action: createSIPDispatchRuleLegacy,
			Flags: []cli.Flag{
				RequestFlag[livekit.CreateSIPDispatchRuleRequest](),
			},
		},
		{
			Hidden: true, // deprecated: use `sip dispatch list`
			Name:   "list-sip-dispatch-rule",
			Usage:  "List all SIP Dispatch Rule",
			Before: refuseUnderUserAuth("lk sip dispatch list"),
			Action: listSipDispatchRule,
		},
		{
			Hidden: true, // deprecated: use `sip dispatch delete`
			Name:   "delete-sip-dispatch-rule",
			Usage:  "Delete SIP Dispatch Rule",
			Before: refuseUnderUserAuth("lk sip dispatch delete"),
			Action: deleteSIPDispatchRuleLegacy,
			Flags: []cli.Flag{
				&cli.StringFlag{
					Name:     "id",
					Usage:    "SIPDispatchRule ID",
					Required: true,
				},
			},
		},
		{
			Hidden: true, // deprecated: use `sip participant create`
			Name:   "create-sip-participant",
			Usage:  "Create a SIP Participant",
			Before: refuseUnderUserAuth("lk sip participant create"),
			Action: createSIPParticipantLegacy,
			Flags: []cli.Flag{
				RequestFlag[livekit.CreateSIPParticipantRequest](),
			},
		},
	}
)

func listUpdateFlag(cmd *cli.Command, setName string) *livekit.ListUpdate {
	if !cmd.IsSet(setName) {
		return nil
	}
	val := cmd.StringSlice(setName)
	if len(val) == 1 && val[0] == "" {
		val = []string{}
	}
	return &livekit.ListUpdate{Set: val}
}

func listSetFlag(cmd *cli.Command, setName string) ([]string, bool) {
	if !cmd.IsSet(setName) {
		return nil, false
	}
	val := cmd.StringSlice(setName)
	if len(val) == 1 && val[0] == "" {
		val = nil
	}
	return val, true
}

func optBoolFlag(cmd *cli.Command, setName string) (bool, bool) {
	if !cmd.IsSet(setName) {
		return false, false
	}
	return cmd.Bool(setName), true
}

func appendSIPMediaFlags(flags []cli.Flag) []cli.Flag {
	flags = append(flags,
		&cli.StringFlag{
			Name:  "media-enc",
			Usage: "Sets media encryption for calls",
		},
		&cli.BoolFlag{
			Name:  "no-default-codecs",
			Usage: "Disables a builtin list of default SIP codecs, so only those in --codecs are used. Has no effect without --codecs",
		},
		&cli.StringSliceFlag{
			Name:  "codecs",
			Usage: "Sets a list of SIP codecs for calls",
		},
	)
	return flags
}

func parseSIPMediaEnc(cmd *cli.Command) (*livekit.SIPMediaEncryption, error) {
	val := cmd.String("media-enc")
	if val == "" {
		return nil, nil
	}
	val = strings.ToUpper(val)
	v, ok := livekit.SIPMediaEncryption_value[val]
	if !ok {
		v, ok = livekit.SIPMediaEncryption_value["SIP_MEDIA_ENCRYPT_"+val]
	}
	if !ok {
		return nil, fmt.Errorf("invalid value for SIP media encryption: %q", val)
	}
	return new(livekit.SIPMediaEncryption(v)), nil
}

func parseSIPCodecs(vals []string) ([]*livekit.SIPCodec, error) {
	var out []*livekit.SIPCodec
	for _, s := range vals {
		sub := strings.SplitN(s, "/", 3)
		if len(sub) > 2 {
			return out, fmt.Errorf("invalid media codec: %q, expected: <name> or <name>/<sample-rate>", s)
		}
		name := sub[0]
		if name == "" {
			return out, fmt.Errorf("invalid media codec: %q: empty name", s)
		}
		var rate uint64
		if len(sub) >= 2 {
			var err error
			rate, err = strconv.ParseUint(sub[1], 10, 32)
			if err != nil {
				return out, fmt.Errorf("invalid media codec: %q: %w", s, err)
			}
		}
		out = append(out, &livekit.SIPCodec{
			Name: name,
			Rate: uint32(rate),
		})
	}
	return out, nil
}

func parseSIPMediaConfig(cmd *cli.Command) (*livekit.SIPMediaConfig, error) {
	var m *livekit.SIPMediaConfig
	getMedia := func() *livekit.SIPMediaConfig {
		if m == nil {
			m = new(livekit.SIPMediaConfig)
		}
		return m
	}
	if enc, err := parseSIPMediaEnc(cmd); err == nil && enc != nil {
		getMedia().Encryption = enc
	} else if err != nil {
		return nil, err
	}
	if vals, ok := listSetFlag(cmd, "codecs"); ok {
		codecs, err := parseSIPCodecs(vals)
		if err != nil {
			return nil, err
		}
		m := getMedia()
		m.Codecs = codecs
		if val, ok := optBoolFlag(cmd, "no-default-codecs"); ok {
			m.OnlyListedCodecs = val
		}
	}
	return m, nil
}

// createSIPClient returns the SIP API: server-sdk-go's client with an API
// key, or the Public API as a signed-in user.
func createSIPClient(ctx context.Context, cmd *cli.Command) (sipAPI, error) {
	if userAuthEnabled(cmd) {
		client, projectID, err := telephonyProject(ctx, cmd)
		if err != nil {
			return nil, err
		}
		return &publicSIP{client: client, projectID: projectID}, nil
	}
	return createSIPSDKClient(ctx, cmd)
}

// createSIPSDKClient returns server-sdk-go's SIP client, for the hidden
// legacy commands, which refuse a signed-in user.
func createSIPSDKClient(ctx context.Context, cmd *cli.Command) (*lksdk.SIPClient, error) {
	_, err := requireProjectForSDK(ctx, cmd)
	if err != nil {
		return nil, err
	}
	return lksdk.NewSIPClient(project.URL, project.APIKey, project.APISecret, withDefaultClientOpts(project)...), nil
}

func createSIPInboundTrunk(ctx context.Context, cmd *cli.Command) error {
	cli, err := createSIPClient(ctx, cmd)
	if err != nil {
		return err
	}
	return createAndPrintReqs(ctx, cmd, func(req *livekit.CreateSIPInboundTrunkRequest) error {
		if req.Trunk == nil {
			req.Trunk = new(livekit.SIPInboundTrunkInfo)
		}
		p := req.Trunk
		if val := cmd.String("name"); val != "" {
			p.Name = val
		}
		if val, ok := listSetFlag(cmd, "numbers"); ok {
			p.Numbers = val
		}
		if m, err := parseSIPMediaConfig(cmd); err == nil {
			p.Media = m
		} else if err != nil {
			return err
		}
		if enc, err := parseSIPMediaEnc(cmd); err == nil && enc != nil {
			p.MediaEncryption = *enc
		} else if err != nil {
			return err
		}
		if val := cmd.String("auth-user"); val != "" {
			p.AuthUsername = val
		}
		if val := cmd.String("auth-pass"); val != "" {
			p.AuthPassword = val
		}
		return nil
	}, cli.CreateSIPInboundTrunk, printSIPInboundTrunkID)
}

func updateSIPInboundTrunk(ctx context.Context, cmd *cli.Command) error {
	cli, err := createSIPClient(ctx, cmd)
	if err != nil {
		return err
	}
	id := cmd.String("id")
	if cmd.Args().Len() > 1 {
		return errors.New("expected one JSON file or flags")
	}
	if cmd.Args().Len() == 1 {
		// Update from the JSON
		req, err := ReadRequestFileOrLiteral[livekit.SIPInboundTrunkInfo](cmd.Args().First())
		if err != nil {
			return fmt.Errorf("could not read request: %w", err)
		}
		if id == "" {
			id = req.SipTrunkId
		}
		req.SipTrunkId = ""
		if id == "" {
			return errors.New("no ID specified, use flag or set it in JSON")
		}
		info, err := cli.UpdateSIPInboundTrunk(ctx, &livekit.UpdateSIPInboundTrunkRequest{
			SipTrunkId: id,
			Action: &livekit.UpdateSIPInboundTrunkRequest_Replace{
				Replace: req,
			},
		})
		if err != nil {
			return err
		}
		printOrJSON(cmd, printSIPInboundTrunkID)(info)
		return err
	}
	// Update from flags
	if id == "" {
		return errors.New("no ID specified")
	}
	req := &livekit.SIPInboundTrunkUpdate{}
	if val := cmd.String("name"); val != "" {
		req.Name = &val
	}
	if val := cmd.String("auth-user"); val != "" {
		req.AuthUsername = &val
	}
	if val := cmd.String("auth-pass"); val != "" {
		req.AuthPassword = &val
	}
	if m, err := parseSIPMediaConfig(cmd); err == nil {
		req.Media = m
	} else if err != nil {
		return err
	}
	if enc, err := parseSIPMediaEnc(cmd); err == nil && enc != nil {
		req.MediaEncryption = enc
	} else if err != nil {
		return err
	}
	req.Numbers = listUpdateFlag(cmd, "numbers")
	info, err := cli.UpdateSIPInboundTrunk(ctx, &livekit.UpdateSIPInboundTrunkRequest{
		SipTrunkId: id,
		Action: &livekit.UpdateSIPInboundTrunkRequest_Update{
			Update: req,
		},
	})
	if err != nil {
		return err
	}
	printOrJSON(cmd, printSIPInboundTrunkID)(info)
	return err
}

func createSIPOutboundTrunk(ctx context.Context, cmd *cli.Command) error {
	cli, err := createSIPClient(ctx, cmd)
	if err != nil {
		return err
	}
	return createAndPrintReqs(ctx, cmd, func(req *livekit.CreateSIPOutboundTrunkRequest) error {
		if req.Trunk == nil {
			req.Trunk = new(livekit.SIPOutboundTrunkInfo)
		}
		p := req.Trunk
		if val := cmd.String("name"); val != "" {
			p.Name = val
		}
		if val := cmd.String("address"); val != "" {
			p.Address = val
		}
		if val := cmd.String("transport"); val != "" {
			val = strings.ToUpper(val)
			v, ok := livekit.SIPTransport_value[val]
			if !ok {
				v, ok = livekit.SIPTransport_value["SIP_TRANSPORT_"+val]
			}
			if !ok {
				return fmt.Errorf("invalid value for SIP transport: %q", val)
			}
			p.Transport = livekit.SIPTransport(v)
		}
		if val := cmd.String("destination-country"); val != "" {
			p.DestinationCountry = val
		}
		if m, err := parseSIPMediaConfig(cmd); err == nil {
			p.Media = m
		} else if err != nil {
			return err
		}
		if enc, err := parseSIPMediaEnc(cmd); err == nil && enc != nil {
			p.MediaEncryption = *enc
		} else if err != nil {
			return err
		}
		if val, ok := listSetFlag(cmd, "numbers"); ok {
			p.Numbers = val
		}
		if val := cmd.String("auth-user"); val != "" {
			p.AuthUsername = val
		}
		if val := cmd.String("auth-pass"); val != "" {
			p.AuthPassword = val
		}
		return nil
	}, cli.CreateSIPOutboundTrunk, printSIPOutboundTrunkID)
}

func updateSIPOutboundTrunk(ctx context.Context, cmd *cli.Command) error {
	cli, err := createSIPClient(ctx, cmd)
	if err != nil {
		return err
	}
	id := cmd.String("id")
	if cmd.Args().Len() > 1 {
		return errors.New("expected one JSON file or flags")
	}
	if cmd.Args().Len() == 1 {
		// Update from the JSON
		req, err := ReadRequestFileOrLiteral[livekit.SIPOutboundTrunkInfo](cmd.Args().First())
		if err != nil {
			return fmt.Errorf("could not read request: %w", err)
		}
		if id == "" {
			id = req.SipTrunkId
		}
		req.SipTrunkId = ""
		if id == "" {
			return errors.New("no ID specified, use flag or set it in JSON")
		}
		info, err := cli.UpdateSIPOutboundTrunk(ctx, &livekit.UpdateSIPOutboundTrunkRequest{
			SipTrunkId: id,
			Action: &livekit.UpdateSIPOutboundTrunkRequest_Replace{
				Replace: req,
			},
		})
		if err != nil {
			return err
		}
		printOrJSON(cmd, printSIPOutboundTrunkID)(info)
		return err
	}
	// Update from flags
	if id == "" {
		return errors.New("no ID specified")
	}
	req := &livekit.SIPOutboundTrunkUpdate{}
	if val := cmd.String("name"); val != "" {
		req.Name = &val
	}
	if val := cmd.String("address"); val != "" {
		req.Address = &val
	}
	if val := cmd.String("transport"); val != "" {
		val = strings.ToUpper(val)
		if !strings.HasPrefix(val, "SIP_TRANSPORT_") {
			val = "SIP_TRANSPORT_" + val
		}
		trv, ok := livekit.SIPTransport_value[val]
		if !ok {
			return fmt.Errorf("unsupported transport: %q", val)
		}
		tr := livekit.SIPTransport(trv)
		req.Transport = &tr
	}
	if val := cmd.String("destination-country"); val != "" {
		req.DestinationCountry = &val
	}
	if val := cmd.String("auth-user"); val != "" {
		req.AuthUsername = &val
	}
	if val := cmd.String("auth-pass"); val != "" {
		req.AuthPassword = &val
	}
	if m, err := parseSIPMediaConfig(cmd); err == nil {
		req.Media = m
	} else if err != nil {
		return err
	}
	if enc, err := parseSIPMediaEnc(cmd); err == nil && enc != nil {
		req.MediaEncryption = enc
	} else if err != nil {
		return err
	}
	req.Numbers = listUpdateFlag(cmd, "numbers")
	info, err := cli.UpdateSIPOutboundTrunk(ctx, &livekit.UpdateSIPOutboundTrunkRequest{
		SipTrunkId: id,
		Action: &livekit.UpdateSIPOutboundTrunkRequest_Update{
			Update: req,
		},
	})
	if err != nil {
		return err
	}
	printOrJSON(cmd, printSIPOutboundTrunkID)(info)
	return err
}

func userPass(user string, hasPass bool) string {
	if user == "" && !hasPass {
		return ""
	}
	passStr := ""
	if hasPass {
		passStr = "****"
	}
	return user + " / " + passStr
}

func printHeaders(m map[string]string) string {
	if len(m) == 0 {
		return ""
	}
	keys := slices.Collect(maps.Keys(m))
	slices.Sort(keys)
	var buf strings.Builder
	for i, key := range keys {
		if i != 0 {
			buf.WriteString("\n")
		}
		v := m[key]
		buf.WriteString(key)
		buf.WriteString("=")
		buf.WriteString(v)
	}
	return buf.String()
}

func printHeaderMaps(arr ...map[string]string) string {
	var out []string
	for _, m := range arr {
		s := printHeaders(m)
		if s == "" {
			continue
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "\n\n")
}

func listSipTrunk(ctx context.Context, cmd *cli.Command) error {
	cli, err := createSIPSDKClient(ctx, cmd)
	if err != nil {
		return err
	}
	//lint:ignore SA1019 we still support it
	return listAndPrint(ctx, cmd, cli.ListSIPTrunk, &livekit.ListSIPTrunkRequest{}, []string{
		"SipTrunkID", "Name", "Kind", "Number",
		"AllowAddresses", "AllowNumbers", "InboundAuth",
		"OutboundAddress", "OutboundAuth",
		"Metadata",
	}, func(item *livekit.SIPTrunkInfo) []string {
		inboundNumbers := item.InboundNumbers
		for _, re := range item.InboundNumbersRegex {
			inboundNumbers = append(inboundNumbers, "regexp("+re+")")
		}
		return []string{
			item.SipTrunkId, item.Name, strings.TrimPrefix(item.Kind.String(), "TRUNK_"), item.OutboundNumber,
			strings.Join(item.InboundAddresses, ","), strings.Join(inboundNumbers, ","), userPass(item.InboundUsername, item.InboundPassword != ""),
			item.OutboundAddress, userPass(item.OutboundUsername, item.OutboundPassword != ""),
			item.Metadata,
		}
	})
}

func listSipInboundTrunk(ctx context.Context, cmd *cli.Command) error {
	cli, err := createSIPClient(ctx, cmd)
	if err != nil {
		return err
	}
	return listAndPrint(ctx, cmd, cli.ListSIPInboundTrunk, &livekit.ListSIPInboundTrunkRequest{}, sipInboundTrunkColumns, sipInboundTrunkRow)
}

var sipInboundTrunkColumns = []string{
	"SipTrunkID", "Name", "Numbers",
	"AllowedAddresses", "AllowedNumbers",
	"Authentication",
	"Encryption",
	"Headers",
	"Metadata",
}

func sipInboundTrunkRow(item *livekit.SIPInboundTrunkInfo) []string {
	return []string{
		item.SipTrunkId, item.Name, strings.Join(item.Numbers, ","),
		strings.Join(item.AllowedAddresses, ","), strings.Join(item.AllowedNumbers, ","),
		userPass(item.AuthUsername, item.AuthPassword != ""),
		strings.TrimPrefix(item.MediaEncryption.String(), "SIP_MEDIA_ENCRYPT_"),
		printHeaderMaps(item.Headers, item.HeadersToAttributes),
		item.Metadata,
	}
}

func getSIPInboundTrunk(ctx context.Context, cmd *cli.Command) error {
	cli, err := createSIPClient(ctx, cmd)
	if err != nil {
		return err
	}
	return forEachID(ctx, cmd, func(ctx context.Context, id string) error {
		trunk, err := getOne(ctx, id, "inbound trunk", cli.GetSIPInboundTrunksByIDs)
		if err != nil {
			return err
		}
		if trunk.AuthPassword != "" {
			trunk.AuthPassword = redactedPassword
		}
		printOne(cmd, trunk, sipInboundTrunkColumns, sipInboundTrunkRow)
		return nil
	})
}

func listSipOutboundTrunk(ctx context.Context, cmd *cli.Command) error {
	cli, err := createSIPClient(ctx, cmd)
	if err != nil {
		return err
	}
	return listAndPrint(ctx, cmd, cli.ListSIPOutboundTrunk, &livekit.ListSIPOutboundTrunkRequest{}, sipOutboundTrunkColumns, sipOutboundTrunkRow)
}

var sipOutboundTrunkColumns = []string{
	"SipTrunkID", "Name",
	"Address", "Transport",
	"Numbers",
	"Authentication",
	"Encryption",
	"Headers",
	"Metadata",
}

func sipOutboundTrunkRow(item *livekit.SIPOutboundTrunkInfo) []string {
	return []string{
		item.SipTrunkId, item.Name,
		item.Address, strings.TrimPrefix(item.Transport.String(), "SIP_TRANSPORT_"),
		strings.Join(item.Numbers, ","),
		userPass(item.AuthUsername, item.AuthPassword != ""),
		strings.TrimPrefix(item.MediaEncryption.String(), "SIP_MEDIA_ENCRYPT_"),
		printHeaderMaps(item.Headers, item.HeadersToAttributes),
		item.Metadata,
	}
}

func getSIPOutboundTrunk(ctx context.Context, cmd *cli.Command) error {
	cli, err := createSIPClient(ctx, cmd)
	if err != nil {
		return err
	}
	return forEachID(ctx, cmd, func(ctx context.Context, id string) error {
		trunk, err := getOne(ctx, id, "outbound trunk", cli.GetSIPOutboundTrunksByIDs)
		if err != nil {
			return err
		}
		if trunk.AuthPassword != "" {
			trunk.AuthPassword = redactedPassword
		}
		printOne(cmd, trunk, sipOutboundTrunkColumns, sipOutboundTrunkRow)
		return nil
	})
}

// redactedPassword is what lk sip inbound|outbound get print for a trunk's
// password, when it has one. With an API key, server-sdk-go has no Get by
// ID, and GetSIP...TrunksByIDs reads through the SIP API's list, which lk
// doesn't rely on to leave out the password; as a signed-in user the Public
// API's Get answers with this placeholder. lk redacts it itself in both
// modes, so neither prints a password.
const redactedPassword = "********"

// getOne returns the item with id that get found. With an API key, get
// leaves a nil slot for an ID the SIP API doesn't have, and getOne names what
// it didn't find, as the Public API does.
func getOne[T any](ctx context.Context, id, what string, get func(context.Context, []string) ([]*T, error)) (*T, error) {
	items, err := get(ctx, []string{id})
	if err != nil {
		return nil, err
	}
	if len(items) != 1 || items[0] == nil {
		return nil, errors.New(what + " not found")
	}
	return items[0], nil
}

// printOne prints the one item a get returned: as JSON with --json, or else
// as its list's table, with one row.
func printOne[T proto.Message](cmd *cli.Command, item T, header []string, row func(T) []string) {
	if cmd.Bool("json") {
		util.PrintJSON(item)
		return
	}
	out.Result(util.CreateTable().Headers(header...).Row(row(item)...))
}

func deleteSIPTrunk(ctx context.Context, cmd *cli.Command) error {
	cli, err := createSIPClient(ctx, cmd)
	if err != nil {
		return err
	}
	const key = "sipTrunkId"
	return forEachIDResult(cmd, func(id string) (map[string]any, error) {
		info, err := cli.DeleteSIPTrunk(ctx, &livekit.DeleteSIPTrunkRequest{
			SipTrunkId: id,
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{key: info.GetSipTrunkId(), "deleted": true}, nil
	}, func(deleted map[string]any) {
		out.Resultf("SIP Trunk [%s] deleted\n", util.Accented(fmt.Sprint(deleted[key])))
	})
}

func deleteSIPTrunkLegacy(ctx context.Context, cmd *cli.Command) error {
	cli, err := createSIPSDKClient(ctx, cmd)
	if err != nil {
		return err
	}
	info, err := cli.DeleteSIPTrunk(ctx, &livekit.DeleteSIPTrunkRequest{
		SipTrunkId: cmd.String("id"),
	})
	if err != nil {
		return err
	}
	out.Resultf("SIP Trunk [%s] deleted\n", util.Accented(info.GetSipTrunkId()))
	return nil
}

func printSIPInboundTrunkID(info *livekit.SIPInboundTrunkInfo) {
	out.Resultf("SIPTrunkID: %v\n", info.GetSipTrunkId())
}

func printSIPOutboundTrunkID(info *livekit.SIPOutboundTrunkInfo) {
	out.Resultf("SIPTrunkID: %v\n", info.GetSipTrunkId())
}

func createSIPDispatchRule(ctx context.Context, cmd *cli.Command) error {
	cli, err := createSIPClient(ctx, cmd)
	if err != nil {
		return err
	}
	return createAndPrintReqs(ctx, cmd, func(req *livekit.CreateSIPDispatchRuleRequest) error {
		if req.DispatchRule == nil {
			req.DispatchRule = new(livekit.SIPDispatchRuleInfo)
		}
		p := req.DispatchRule
		if val := cmd.String("name"); val != "" {
			p.Name = val
		}
		if val, ok := listSetFlag(cmd, "trunks"); ok {
			p.TrunkIds = val
		}
		if m, err := parseSIPMediaConfig(cmd); err == nil {
			p.Media = m
		} else if err != nil {
			return err
		}
		if enc, err := parseSIPMediaEnc(cmd); err == nil && enc != nil {
			p.MediaEncryption = *enc
		} else if err != nil {
			return err
		}
		if val := cmd.String("direct"); val != "" {
			if p.Rule != nil {
				return fmt.Errorf("only one dispatch rule type is allowed")
			}
			p.Rule = &livekit.SIPDispatchRule{
				Rule: &livekit.SIPDispatchRule_DispatchRuleDirect{
					DispatchRuleDirect: &livekit.SIPDispatchRuleDirect{
						RoomName: val,
					},
				},
			}
		}
		if val := cmd.String("caller"); val != "" {
			if p.Rule != nil {
				return fmt.Errorf("only one dispatch rule type is allowed")
			}
			p.Rule = &livekit.SIPDispatchRule{
				Rule: &livekit.SIPDispatchRule_DispatchRuleIndividual{
					DispatchRuleIndividual: &livekit.SIPDispatchRuleIndividual{
						RoomPrefix: val,
					},
				},
			}
		}
		if val := cmd.String("callee"); val != "" {
			if p.Rule != nil {
				return fmt.Errorf("only one dispatch rule type is allowed")
			}
			p.Rule = &livekit.SIPDispatchRule{
				Rule: &livekit.SIPDispatchRule_DispatchRuleCallee{
					DispatchRuleCallee: &livekit.SIPDispatchRuleCallee{
						RoomPrefix: val,
						Randomize:  cmd.Bool("randomize"),
					},
				},
			}
		}
		return nil
	}, cli.CreateSIPDispatchRule, printSIPDispatchRuleID)
}

func createSIPDispatchRuleLegacy(ctx context.Context, cmd *cli.Command) error {
	cli, err := createSIPSDKClient(ctx, cmd)
	if err != nil {
		return err
	}
	return createAndPrintLegacy(ctx, cmd, cli.CreateSIPDispatchRule, printOrJSON(cmd, printSIPDispatchRuleID))
}

func updateSIPDispatchRule(ctx context.Context, cmd *cli.Command) error {
	cli, err := createSIPClient(ctx, cmd)
	if err != nil {
		return err
	}
	id := cmd.String("id")
	if cmd.Args().Len() > 1 {
		return errors.New("expected one JSON file or flags")
	}
	if cmd.Args().Len() == 1 {
		// Update from the JSON
		req, err := ReadRequestFileOrLiteral[livekit.SIPDispatchRuleInfo](cmd.Args().First())
		if err != nil {
			return fmt.Errorf("could not read request: %w", err)
		}
		if id == "" {
			id = req.SipDispatchRuleId
		}
		req.SipDispatchRuleId = ""
		if id == "" {
			return errors.New("no ID specified, use flag or set it in JSON")
		}
		info, err := cli.UpdateSIPDispatchRule(ctx, &livekit.UpdateSIPDispatchRuleRequest{
			SipDispatchRuleId: id,
			Action: &livekit.UpdateSIPDispatchRuleRequest_Replace{
				Replace: req,
			},
		})
		if err != nil {
			return err
		}
		printOrJSON(cmd, printSIPDispatchRuleID)(info)
		return err
	}
	// Update from flags
	if id == "" {
		return errors.New("no ID specified")
	}
	req := &livekit.SIPDispatchRuleUpdate{}
	if val := cmd.String("name"); val != "" {
		req.Name = &val
	}
	req.TrunkIds = listUpdateFlag(cmd, "trunks")
	if m, err := parseSIPMediaConfig(cmd); err == nil {
		req.Media = m
	} else if err != nil {
		return err
	}
	if enc, err := parseSIPMediaEnc(cmd); err == nil && enc != nil {
		req.MediaEncryption = enc
	} else if err != nil {
		return err
	}
	if val := cmd.String("direct"); val != "" {
		if req.Rule != nil {
			return fmt.Errorf("only one dispatch rule type is allowed")
		}
		req.Rule = &livekit.SIPDispatchRule{
			Rule: &livekit.SIPDispatchRule_DispatchRuleDirect{
				DispatchRuleDirect: &livekit.SIPDispatchRuleDirect{
					RoomName: val,
				},
			},
		}
	}
	if val := cmd.String("caller"); val != "" {
		if req.Rule != nil {
			return fmt.Errorf("only one dispatch rule type is allowed")
		}
		req.Rule = &livekit.SIPDispatchRule{
			Rule: &livekit.SIPDispatchRule_DispatchRuleIndividual{
				DispatchRuleIndividual: &livekit.SIPDispatchRuleIndividual{
					RoomPrefix: val,
				},
			},
		}
	}
	if val := cmd.String("callee"); val != "" {
		if req.Rule != nil {
			return fmt.Errorf("only one dispatch rule type is allowed")
		}
		req.Rule = &livekit.SIPDispatchRule{
			Rule: &livekit.SIPDispatchRule_DispatchRuleCallee{
				DispatchRuleCallee: &livekit.SIPDispatchRuleCallee{
					RoomPrefix: val,
					Randomize:  cmd.Bool("randomize"),
				},
			},
		}
	}
	info, err := cli.UpdateSIPDispatchRule(ctx, &livekit.UpdateSIPDispatchRuleRequest{
		SipDispatchRuleId: id,
		Action: &livekit.UpdateSIPDispatchRuleRequest_Update{
			Update: req,
		},
	})
	if err != nil {
		return err
	}
	printOrJSON(cmd, printSIPDispatchRuleID)(info)
	return err
}

func listSipDispatchRule(ctx context.Context, cmd *cli.Command) error {
	cli, err := createSIPClient(ctx, cmd)
	if err != nil {
		return err
	}
	return listAndPrint(ctx, cmd, cli.ListSIPDispatchRule, &livekit.ListSIPDispatchRuleRequest{}, sipDispatchRuleColumns, sipDispatchRuleRow)
}

var sipDispatchRuleColumns = []string{
	"SipDispatchRuleID", "Name", "SipTrunks", "Type", "RoomName", "Pin",
	"Attributes", "Agents",
}

func sipDispatchRuleRow(item *livekit.SIPDispatchRuleInfo) []string {
	var room, typ, pin string
	switch r := item.GetRule().GetRule().(type) {
	case *livekit.SIPDispatchRule_DispatchRuleDirect:
		room = r.DispatchRuleDirect.RoomName
		pin = r.DispatchRuleDirect.Pin
		typ = "Direct"
	case *livekit.SIPDispatchRule_DispatchRuleIndividual:
		room = r.DispatchRuleIndividual.RoomPrefix + "_<caller>_<random>"
		pin = r.DispatchRuleIndividual.Pin
		typ = "Individual (Caller)"
	case *livekit.SIPDispatchRule_DispatchRuleCallee:
		room = r.DispatchRuleCallee.RoomPrefix + "<callee>"
		if r.DispatchRuleCallee.Randomize {
			room += "_<random>"
		}
		pin = r.DispatchRuleCallee.Pin
		typ = "Callee"
	}
	trunks := strings.Join(item.TrunkIds, ",")
	if trunks == "" {
		trunks = "<any>"
	}
	var agents []string
	if item.RoomConfig != nil {
		for _, agent := range item.RoomConfig.Agents {
			agents = append(agents, agent.AgentName)
		}
	}
	return []string{
		item.SipDispatchRuleId, item.Name, trunks, typ, room, pin,
		fmt.Sprintf("%v", item.Attributes), strings.Join(agents, ","),
	}
}

func getSIPDispatchRule(ctx context.Context, cmd *cli.Command) error {
	cli, err := createSIPClient(ctx, cmd)
	if err != nil {
		return err
	}
	return forEachID(ctx, cmd, func(ctx context.Context, id string) error {
		rule, err := getOne(ctx, id, "dispatch rule", cli.GetSIPDispatchRulesByIDs)
		if err != nil {
			return err
		}
		printOne(cmd, rule, sipDispatchRuleColumns, sipDispatchRuleRow)
		return nil
	})
}

func deleteSIPDispatchRule(ctx context.Context, cmd *cli.Command) error {
	cli, err := createSIPClient(ctx, cmd)
	if err != nil {
		return err
	}
	const key = "sipDispatchRuleId"
	return forEachIDResult(cmd, func(id string) (map[string]any, error) {
		info, err := cli.DeleteSIPDispatchRule(ctx, &livekit.DeleteSIPDispatchRuleRequest{
			SipDispatchRuleId: id,
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{key: info.GetSipDispatchRuleId(), "deleted": true}, nil
	}, func(deleted map[string]any) {
		out.Resultf("SIP Dispatch Rule [%s] deleted\n", util.Accented(fmt.Sprint(deleted[key])))
	})
}

func deleteSIPDispatchRuleLegacy(ctx context.Context, cmd *cli.Command) error {
	cli, err := createSIPSDKClient(ctx, cmd)
	if err != nil {
		return err
	}
	info, err := cli.DeleteSIPDispatchRule(ctx, &livekit.DeleteSIPDispatchRuleRequest{
		SipDispatchRuleId: cmd.String("id"),
	})
	if err != nil {
		return err
	}
	out.Resultf("SIP Dispatch Rule [%s] deleted\n", util.Accented(info.GetSipDispatchRuleId()))
	return nil
}

func printSIPDispatchRuleID(info *livekit.SIPDispatchRuleInfo) {
	out.Resultf("SIPDispatchRuleID: %v\n", info.SipDispatchRuleId)
}

func createSIPParticipant(ctx context.Context, cmd *cli.Command) error {
	cli, err := createSIPClient(ctx, cmd)
	if err != nil {
		return err
	}
	waitTimeout, waitErr := sipWaitTimeout(cmd.Duration("timeout"), cmd.IsSet("timeout"), userAuthEnabled(cmd))
	agentName := cmd.String("agent-name")
	var dispatchCli *lksdk.AgentDispatchClient
	if agentName != "" {
		// Agent dispatch has no Public API RPC, so as a signed-in user it goes
		// through the session's token bridge, to the project the call uses.
		// Resolving the project again could prompt again, and pick another.
		if p, ok := cli.(*publicSIP); ok {
			pc, err := loadSessionProjectRef(ctx, cmd, p.projectID)
			if err != nil {
				return err
			}
			project = pc
		}
		dispatchCli = lksdk.NewAgentDispatchServiceClient(project.URL, project.APIKey, project.APISecret, withDefaultClientOpts(project)...)
	}
	return createAndPrintReqs(ctx, cmd, func(req *livekit.CreateSIPParticipantRequest) error {
		if v := cmd.String("trunk"); v != "" {
			req.SipTrunkId = v
		}
		if v := cmd.String("from"); v != "" {
			req.SipNumber = v
		}
		if v := cmd.String("to"); v != "" {
			req.SipCallTo = v
		}
		if v := cmd.String("room"); v != "" {
			req.RoomName = v
		}
		if agentName == "" {
			if cmd.String("agent-metadata") != "" || cmd.String("agent-deployment") != "" || cmd.String("thread-id") != "" {
				return errors.New("--agent-metadata/--agent-deployment/--thread-id require --agent-name")
			}
		} else if req.RoomName == "" {
			req.RoomName = newRoomName()
		}
		if v := cmd.String("identity"); v != "" {
			req.ParticipantIdentity = v
		}
		if v := cmd.String("name"); v != "" {
			req.ParticipantName = v
		}
		if cmd.Bool("no-display-name") {
			emptyStr := ""
			req.DisplayName = &emptyStr
		} else if v := cmd.String("display-name"); v != "" {
			req.DisplayName = &v
		} else {
			req.DisplayName = nil
		}
		if cmd.Bool("wait") {
			req.WaitUntilAnswered = true
		}
		if req.WaitUntilAnswered && waitErr != nil {
			return waitErr
		}
		if m, err := parseSIPMediaConfig(cmd); err == nil {
			req.Media = m
		} else if err != nil {
			return err
		}
		if enc, err := parseSIPMediaEnc(cmd); err == nil && enc != nil {
			req.MediaEncryption = *enc
		} else if err != nil {
			return err
		}

		// Parse headers from repeatable "header" flag
		if headers := cmd.StringSlice("header"); len(headers) > 0 {
			if req.Headers == nil {
				req.Headers = make(map[string]string)
			}
			for _, header := range headers {
				parts := strings.SplitN(header, ":", 2)
				if len(parts) != 2 {
					return fmt.Errorf("invalid header format '%s', expected 'Key:Value'", header)
				}
				key := strings.TrimSpace(parts[0])
				value := strings.TrimSpace(parts[1])
				if key == "" {
					return fmt.Errorf("header key cannot be empty in '%s'", header)
				}
				req.Headers[key] = value
			}
		}

		return req.Validate()
	}, func(ctx context.Context, req *livekit.CreateSIPParticipantRequest) (*livekit.SIPParticipantInfo, error) {
		var dispatchID string
		if agentName != "" {
			dreq := &livekit.CreateAgentDispatchRequest{
				Room:       req.RoomName,
				AgentName:  agentName,
				Metadata:   cmd.String("agent-metadata"),
				Deployment: cmd.String("agent-deployment"),
				ThreadId:   cmd.String("thread-id"),
			}
			if cmd.Bool("verbose") {
				util.PrintJSON(dreq)
			}
			info, err := dispatchCli.CreateDispatch(ctx, dreq)
			if err != nil {
				return nil, fmt.Errorf("failed to dispatch agent %q to room %q: %w", dreq.AgentName, dreq.Room, err)
			}
			dispatchID = info.Id
			// With --json, stdout is the call alone.
			if cmd.Bool("json") {
				out.Statusf("AgentDispatchID: %v", dispatchID)
			} else {
				out.Resultf("AgentDispatchID: %v\n", dispatchID)
			}
		}

		// CreateSIPParticipant will wait for LiveKit Participant to be created and that can take some time.
		// Default deadline is too short, thus, we must set a higher deadline for it.
		timeout := 30 * time.Second
		if req.WaitUntilAnswered {
			timeout = waitTimeout
			req.RingingTimeout = durationpb.New(timeout - 500*time.Millisecond)
		} else {
			// For async API we should use a default timeout for the RPC,
			// and set a ringing timeout for the call instead.
			if dt := cmd.Duration("timeout"); dt != 0 {
				req.RingingTimeout = durationpb.New(dt)
			}
		}
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		resp, err := cli.CreateSIPParticipant(ctx, req)
		if e := lksdk.SIPStatusFrom(err); e != nil {
			msg := e.Status
			if msg == "" {
				msg = e.Code.ShortName()
			}
			if cmd.Bool("json") {
				out.Warnf("SIPStatusCode: %d", e.Code)
				out.Warnf("SIPStatus: %s", msg)
			} else {
				out.Resultf("SIPStatusCode: %d\n", e.Code)
				out.Resultf("SIPStatus: %s\n", msg)
			}
		}
		if err != nil && dispatchID != "" {
			err = fmt.Errorf("SIP call failed (agent dispatch %s in room %q was created): %w", dispatchID, req.RoomName, err)
		}
		return resp, err
	}, printSIPParticipantInfo)
}

// publicAPIMaxRinging is the longest ringing timeout that the Public API
// accepts for a call placed with waitUntilAnswered.
const publicAPIMaxRinging = 75 * time.Second

// sipWaitTimeout is how long lk waits for a call placed with --wait: the
// --timeout flag, or 30s if it is zero. The call rings for 0.5s less. As a signed-in user, it is at most publicAPIMaxRinging: an explicit --timeout over
// that is refused before any request, and the 80s default is lowered to it.
func sipWaitTimeout(flag time.Duration, set, userAuth bool) (time.Duration, error) {
	timeout := flag
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	if userAuth && timeout > publicAPIMaxRinging {
		if set {
			return 0, fmt.Errorf("as a signed-in user, --wait waits at most %s for an answer: set --timeout to %s or less", publicAPIMaxRinging, publicAPIMaxRinging)
		}
		timeout = publicAPIMaxRinging
	}
	return timeout, nil
}

func createSIPParticipantLegacy(ctx context.Context, cmd *cli.Command) error {
	cli, err := createSIPSDKClient(ctx, cmd)
	if err != nil {
		return err
	}
	return createAndPrintLegacy(ctx, cmd, func(ctx context.Context, req *livekit.CreateSIPParticipantRequest) (*livekit.SIPParticipantInfo, error) {
		// CreateSIPParticipant will wait for LiveKit Participant to be created and that can take some time.
		// Default deadline is too short, thus, we must set a higher deadline for it.
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()

		return cli.CreateSIPParticipant(ctx, req)
	}, printOrJSON(cmd, printSIPParticipantInfo))
}

func transferSIPParticipant(ctx context.Context, cmd *cli.Command) error {
	roomName, identity := participantInfoFromArgOrFlags(cmd)
	to := cmd.String("to")
	dialtone := cmd.Bool("play-dialtone")

	req := livekit.TransferSIPParticipantRequest{
		RoomName:            roomName,
		ParticipantIdentity: identity,
		TransferTo:          to,
		PlayDialtone:        dialtone,
	}

	cli, err := createSIPClient(ctx, cmd)
	if err != nil {
		return err
	}

	_, err = cli.TransferSIPParticipant(ctx, &req)
	if err != nil {
		return err
	}

	return renderDone(cmd, fmt.Sprintf("Transferred participant %s of room %s to %s", identity, roomName, to),
		"transferred", "room", roomName, "identity", identity, "to", to)
}

func printSIPParticipantInfo(info *livekit.SIPParticipantInfo) {
	out.Resultf("SIPCallID: %v\n", info.SipCallId)
	out.Resultf("ParticipantID: %v\n", info.ParticipantId)
	out.Resultf("ParticipantIdentity: %v\n", info.ParticipantIdentity)
	out.Resultf("RoomName: %v\n", info.RoomName)
}
