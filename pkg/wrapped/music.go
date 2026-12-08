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

package wrapped

import _ "embed"

// builtinTrack is the music of the show when none is named: "Neon Drive
// Horizon", synthwave by Alex Morgan, as an MP3 file. It is part of the
// binary, so the show has music without fetching any.
//
//go:embed music/neon-drive-horizon.mp3
var builtinTrack []byte

// builtinCredit is the credit of the track that is built in.
const builtinCredit = "Neon Drive Horizon · Alex Morgan"

// BuiltinTrack decodes the track that is built in.
func BuiltinTrack() (*Track, error) {
	t, err := DecodeTrack(builtinTrack)
	if err != nil {
		return nil, err
	}
	t.Credit = builtinCredit
	return t, nil
}
