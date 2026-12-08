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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"
)

// The show plays the built-in track unless --music or LK_WRAPPED_MUSIC names
// another, and none when either is set to nothing.
func TestWrappedMusicOf(t *testing.T) {
	musicOf := func(t *testing.T, args ...string) (music wrappedMusic) {
		t.Helper()
		var flags []cli.Flag
		for _, f := range analyticsWrappedCommand.Flags {
			if f.Names()[0] == "music" {
				// A new flag for each run: a flag remembers that it was set.
				flags = append(flags, &cli.StringFlag{Name: "music", Sources: cli.EnvVars("LK_WRAPPED_MUSIC")})
			}
		}
		require.Len(t, flags, 1)
		app := &cli.Command{Name: "wrapped", Flags: flags, Action: func(_ context.Context, cmd *cli.Command) error {
			music = wrappedMusicOf(cmd)
			return nil
		}}
		require.NoError(t, app.Run(context.Background(), append([]string{"wrapped"}, args...)))
		return music
	}

	assert.Equal(t, wrappedMusic{builtin: true}, musicOf(t))
	assert.Equal(t, wrappedMusic{source: "song.mp3"}, musicOf(t, "--music", "song.mp3"))
	assert.Equal(t, wrappedMusic{}, musicOf(t, "--music", ""))

	t.Setenv("LK_WRAPPED_MUSIC", "https://example.com/song.wav")
	assert.Equal(t, wrappedMusic{source: "https://example.com/song.wav"}, musicOf(t))
	assert.Equal(t, wrappedMusic{source: "song.mp3"}, musicOf(t, "--music", "song.mp3"))
	t.Setenv("LK_WRAPPED_MUSIC", "")
	assert.Equal(t, wrappedMusic{}, musicOf(t))
}
