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
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/livekit/livekit-cli/v3/pkg/public/oapi"
	"github.com/livekit/livekit-cli/v3/pkg/util"
)

const sipCallPcapURLResponse = `{"url":"https://store.example/p/tok/o/SCL_1.pcap","expiresAt":"2026-12-11T12:15:00Z"}`

// TestSIPCallPcapURL checks the text output is the bare URL on stdout, with
// its expiry on stderr, and --json is the API's response.
func TestSIPCallPcapURL(t *testing.T) {
	var resp oapi.LivekitPublicapiTelephonyV1SIPCallsGetPcapURLResponse
	require.NoError(t, json.Unmarshal([]byte(sipCallPcapURLResponse), &resp))

	var stdout, stderr bytes.Buffer
	require.NoError(t, SIPCallPcapURL(util.NewPrinter(&stdout, &stderr, false), false, resp))
	assert.Equal(t, "https://store.example/p/tok/o/SCL_1.pcap\n", stdout.String())
	assert.Contains(t, stderr.String(), "The URL expires")

	stdout.Reset()
	stderr.Reset()
	require.NoError(t, SIPCallPcapURL(util.NewPrinter(&stdout, &stderr, false), true, resp))
	assert.JSONEq(t, sipCallPcapURLResponse, stdout.String())
	assert.Empty(t, stderr.String())
}

// TestSIPCallPcapSaved checks a download prints the URL on stdout, the
// primary output, and on stderr where the PCAP was saved.
func TestSIPCallPcapSaved(t *testing.T) {
	var resp oapi.LivekitPublicapiTelephonyV1SIPCallsGetPcapURLResponse
	require.NoError(t, json.Unmarshal([]byte(sipCallPcapURLResponse), &resp))
	saved := SavedSIPCallPcap{SIPCallID: "SCL_1", File: "SCL_1-1.pcap", Bytes: 2048}

	var stdout, stderr bytes.Buffer
	require.NoError(t, SIPCallPcapSaved(util.NewPrinter(&stdout, &stderr, false), resp, saved))
	assert.Equal(t, "https://store.example/p/tok/o/SCL_1.pcap\n", stdout.String())
	assert.Contains(t, stderr.String(), "Saved the PCAP of SIP call SCL_1 to SCL_1-1.pcap (2.0 KB)")
}
