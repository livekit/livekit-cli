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
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/livekit/server-sdk-go/v2/pkg/cloudagents"
)

func TestArchiveSizeLimit(t *testing.T) {
	source := fstest.MapFS{"Dockerfile": {Data: []byte("FROM scratch")}}
	archive, err := sourceTarball(source, nil)
	require.NoError(t, err)
	size := int64(archive.Len())
	for _, tt := range []struct {
		name  string
		limit int64
		large bool
	}{
		{name: "below threshold", limit: size + 1},
		{name: "at threshold", limit: size},
		{name: "above threshold", limit: size - 1, large: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := cloudagents.CreateSourceTarball(source, nil, &archiveSizeWriter{remaining: tt.limit})
			if tt.large {
				require.ErrorIs(t, err, errLargeAgentArchive)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
