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

	"github.com/livekit/livekit-cli/v3/pkg/public"
	"github.com/livekit/livekit-cli/v3/pkg/public/render"
)

// sipCallCommand is `lk sip call`: what the Public API serves about one SIP
// call. Its commands run only as a signed-in user: there is no API-key
// implementation (see userAuthOnly).
var sipCallCommand = &cli.Command{
	Name:     "call",
	Usage:    "Read a SIP call's diagnostics",
	Metadata: userAuthOnly,
	Commands: []*cli.Command{
		{
			Name:      "pcap",
			Usage:     "Get or download the PCAP of a SIP call",
			UsageText: "lk sip call pcap SIP_CALL_ID [-o FILE|DIR]",
			Description: "Prints a URL, valid for 15 minutes, that downloads the PCAP of a SIP call: a packet capture of the call's " +
				"SIP signaling and of the headers of its audio packets, without the audio, which Wireshark and tcpdump read. The URL needs no credentials, so treat it as a secret. " +
				"--json prints the API's response instead.\n\n" +
				"-o also downloads the PCAP and prints where it saved it: to a file, replaced if it exists, " +
				"or into a directory, as SIP_CALL_ID.pcap, numbered (SIP_CALL_ID-1.pcap, ...) rather than replacing a file already there. " +
				"Use -o . for the working directory.\n\n" +
				"SIP_CALL_ID is the call's SCL_... ID, which lk sip participant create prints as SIPCallID. " +
				"LiveKit uploads the PCAP a few minutes after the call ends and deletes it 60 days later. " +
				"It keeps none for a call that must be secure, as in a PCI project. Reading a PCAP requires being a project admin.",
			ArgsUsage: "SIP_CALL_ID",
			Action:    actionWithID("SIP call ID", sipCallPcapOptionsFrom, fetchSIPCallPcap),
			Flags: []cli.Flag{
				jsonFlag,
				&cli.StringFlag{
					Name:    "output",
					Aliases: []string{"o"},
					Usage:   "Also download the PCAP to `FILE`, replacing it if it exists, or into a directory as SIP_CALL_ID.pcap, numbered rather than replacing a file",
				},
			},
		},
	},
}

// sipCallPcapOptions is where `sip call pcap` puts the PCAP.
type sipCallPcapOptions struct {
	// Output is where -o downloads the PCAP to: a file, replaced if it
	// exists, or a directory to save under the default name in, which never
	// replaces a file; see downloadDestination. Empty downloads nothing.
	Output string
}

// sipCallPcapOptionsFrom reads the pcap flags. An --output that won't be
// saved to fails here, before the project lookup.
func sipCallPcapOptionsFrom(cmd *cli.Command) (sipCallPcapOptions, error) {
	if cmd.Args().Len() > 1 {
		return sipCallPcapOptions{}, fmt.Errorf("unexpected argument %q; download to a file with -o FILE", cmd.Args().Get(1))
	}
	opts := sipCallPcapOptions{Output: cmd.String("output")}
	if opts.Output != "" && cmd.Bool("json") {
		return sipCallPcapOptions{}, errors.New("--output can't be used with --json, which prints the URL response and downloads nothing")
	}
	return opts, nil
}

// fetchSIPCallPcap asks the Public API for the URL of a SIP call's PCAP and
// prints it, the command's primary output. With -o it also downloads the
// PCAP to a file and says where on stderr. The download goes straight to the
// object store; nothing passes through the API.
func fetchSIPCallPcap(ctx context.Context, client *public.Client, projectID, sipCallID string, opts sipCallPcapOptions, asJSON bool) error {
	res, err := client.GetSIPCallPcapURL(ctx, projectID, sipCallID)
	if err != nil {
		return sipCallPcapError(err, projectID, sipCallID)
	}
	if opts.Output == "" {
		return render.SIPCallPcapURL(out, asJSON, *res)
	}

	path, replace, err := downloadDestination(opts.Output, defaultSIPCallPcapFile(sipCallID))
	if err != nil {
		return err
	}
	path, n, err := saveDownload(ctx, *res.Url, path, replace, public.DownloadSIPCallPcap)
	if err != nil {
		return err
	}
	return render.SIPCallPcapSaved(out, *res, render.SavedSIPCallPcap{SIPCallID: sipCallID, File: path, Bytes: n})
}

// defaultSIPCallPcapFile names a downloaded PCAP in the working directory. A
// path separator in the call ID can't send the file elsewhere.
func defaultSIPCallPcapFile(sipCallID string) string {
	return strings.NewReplacer("/", "_", `\`, "_").Replace(sipCallID) + ".pcap"
}

// sipCallPcapError explains why a SIP call has no PCAP to download, and
// otherwise annotates the error like the other Public API reads.
func sipCallPcapError(err error, projectID, sipCallID string) error {
	if public.IsSIPCallPcapNotFound(err) {
		// The API answers an unknown call, or a mistyped --project, the same
		// way, so say so too and name the project. Another 404, as from a
		// server without the RPC, isn't a call with no PCAP.
		return fmt.Errorf("SIP call %s has no PCAP (%w): it hasn't been uploaded yet (that takes a few minutes after the call ends), "+
			"it was deleted (60 days after the call), or the call keeps none (a call that must be secure, "+
			"or one that ended before any SIP signaling); or there is no such call in project %s", sipCallID, err, projectID)
	}
	return readAPIError(err, "a SIP call's PCAP", projectAdminAccess)
}
