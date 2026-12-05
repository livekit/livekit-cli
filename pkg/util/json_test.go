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

package util

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/livekit/protocol/livekit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An empty list prints as [], in the shape that a full one has: a caller
// such as jq '.rooms[]' reads both.
func TestPrintJSONKeepsEmptyLists(t *testing.T) {
	for name, tc := range map[string]struct {
		obj  any
		want string
	}{
		"a message with nothing set":   {&livekit.ListRoomsResponse{}, "{\n  \"rooms\": []\n}\n"},
		"a message with a full list":   {&livekit.ListRoomsResponse{Rooms: []*livekit.Room{{Name: "a"}}}, ""},
		"a message with other fields":  {&livekit.ListEgressResponse{NextPageToken: &livekit.TokenPagination{Token: "t"}}, ""},
		"a nil slice":                  {[]*livekit.EgressInfo(nil), "[]\n"},
		"an empty slice":               {[]string{}, "[]\n"},
		"a nil message":                {(*livekit.ListRoomsResponse)(nil), "{}\n"},
		"a message that has no lists":  {&livekit.DeleteRoomResponse{}, "{}\n"},
		"a map":                        {map[string]any{"id": "x"}, "{\n  \"id\": \"x\"\n}\n"},
		"a struct with an empty slice": {Page[string]{Items: []string{}}, "{\n  \"items\": [],\n  \"pageInfo\": {}\n}\n"},
	} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			require.NoError(t, PrintJSONTo(&buf, tc.obj))
			var parsed any
			require.NoError(t, json.Unmarshal(buf.Bytes(), &parsed), buf.String())
			if tc.want != "" {
				assert.Equal(t, tc.want, buf.String())
			}
		})
	}

	// The keys of the empty lists follow the fields that are set.
	var buf bytes.Buffer
	require.NoError(t, PrintJSONTo(&buf, &livekit.ListEgressResponse{NextPageToken: &livekit.TokenPagination{Token: "t"}}))
	var got map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
	assert.Equal(t, map[string]any{"items": []any{}, "nextPageToken": map[string]any{"token": "t"}}, got)

	// Only the message's own lists: an item keeps what the server set.
	buf.Reset()
	require.NoError(t, PrintJSONTo(&buf, &livekit.ListRoomsResponse{Rooms: []*livekit.Room{{Name: "a"}}}))
	assert.NotContains(t, buf.String(), "enabledCodecs")
}
