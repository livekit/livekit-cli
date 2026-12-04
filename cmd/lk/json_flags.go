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

// These commands print one result and predate --json: a script that passed
// it got the usage and a failure. Each now takes it (see addJSONFlag).
func init() {
	// room create printed the room as JSON whether asked to or not. It now
	// prints it as room list does, and as JSON only with --json.
	addJSONFlag(RoomCommands,
		"room create",
		"room participants list",
	)
	// room update and room participants get printed JSON whether asked to
	// or not, and room participants update printed its request. They now
	// print a table, the participant's details and a line, and JSON only
	// with --json. The others print a line, and with --json say what they
	// did (see renderDone), or print what the server returned.
	addJSONFlag(RoomCommands,
		"room update",
		"room delete",
		"room participants get",
		"room participants update",
		"room participants remove",
		"room participants forward",
		"room participants move",
		"room mute-track",
		"room update-subscriptions",
		"room send-data",
		// The deprecated spellings of the commands above run the same
		// code.
		"get-participant",
		"remove-participant",
		"update-participant",
		"mute-track",
		"update-subscriptions",
		"send-data",
	)
	addJSONFlag(EgressCommands,
		"egress start",
		"egress stop",
		"egress update-layout",
		"egress update-stream",
	)
	addJSONFlag(IngressCommands,
		"ingress create",
		"ingress update",
		"ingress delete",
	)
	addJSONFlag(PhoneNumberCommands, "number release")
	addJSONFlag(SIPCommands,
		"sip inbound create", "sip inbound update", "sip inbound delete",
		"sip outbound create", "sip outbound update", "sip outbound delete",
		"sip dispatch create", "sip dispatch update", "sip dispatch delete",
		"sip participant create",
		"sip participant transfer",
	)
	addJSONFlag(AgentCommands,
		"agent create",
		"agent deploy",
		"agent update",
		"agent restart",
		"agent rollback",
		"agent promote",
		"agent delete",
		"agent update-secrets",
	)
}
