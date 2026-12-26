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
	"encoding/json"
	"strconv"

	"github.com/livekit/livekit-cli/v3/pkg/public/oapi"
	"github.com/livekit/livekit-cli/v3/pkg/util"
)

// SIPCallPcapURL prints the URL that downloads a SIP call's PCAP. As text it
// is the bare URL on stdout, so it pipes into curl, with its expiry as a
// status line; as JSON it is the API's response.
func SIPCallPcapURL(p *util.Printer, asJSON bool, r oapi.LivekitPublicapiTelephonyV1SIPCallsGetPcapURLResponse) error {
	if asJSON {
		return util.PrintJSONTo(p.ResultWriter(), r)
	}
	p.Result(util.Deref(r.Url))
	p.Statusf("The URL expires %s", util.FormatTime(r.ExpiresAt))
	return nil
}

// SavedSIPCallPcap is a SIP call's PCAP downloaded to a file.
type SavedSIPCallPcap struct {
	SIPCallID string
	File      string
	Bytes     int64
}

// SIPCallPcapSaved prints the URL a PCAP was downloaded from on stdout, as
// SIPCallPcapURL does, since it is the command's primary output either way,
// and says on stderr where the PCAP was saved.
func SIPCallPcapSaved(p *util.Printer, r oapi.LivekitPublicapiTelephonyV1SIPCallsGetPcapURLResponse, s SavedSIPCallPcap) error {
	p.Result(util.Deref(r.Url))
	p.Statusf("Saved the PCAP of SIP call %s to %s (%s)", s.SIPCallID,
		util.Accented(s.File), util.FormatBytes(json.RawMessage(strconv.FormatInt(s.Bytes, 10))))
	return nil
}
