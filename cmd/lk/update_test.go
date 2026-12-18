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
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Masterminds/semver/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMajorUpdateNotice checks that an update to a later major version says
// so and links that version's migration guide, and that any other update says
// nothing.
func TestMajorUpdateNotice(t *testing.T) {
	notice := func(current, latest string) string {
		_, stderr := captureOut(t)
		majorUpdateNotice(semver.MustParse(current), semver.MustParse(latest))
		return stderr.String()
	}
	assert.Equal(t, "lk 3 is a major update: some commands and defaults change, which can break scripts and CI. "+
		"Read https://docs.livekit.io/reference/developer-tools/livekit-cli/migrate-to-v3/ before you update.\n", notice("2.20.3", "v3.0.0"))
	assert.Contains(t, notice("2.20.3", "4.1.0"), "/migrate-to-v4/")
	assert.Empty(t, notice("2.20.3", "2.21.0"))
	assert.Empty(t, notice("3.0.0", "3.0.1"))
	assert.Empty(t, notice("3.0.0", "2.20.3"))
}

func TestUpdateCommandFor(t *testing.T) {
	cases := []struct {
		exe  string
		want []string
	}{
		{"/opt/homebrew/Cellar/livekit-cli/2.18.4/bin/lk", []string{"brew", "upgrade", "livekit-cli"}},
		{"/home/linuxbrew/.linuxbrew/Cellar/livekit-cli/2.18.4/bin/lk", []string{"brew", "upgrade", "livekit-cli"}},
		{`C:\Users\me\AppData\Local\Microsoft\WinGet\Packages\LiveKit.LiveKitCLI_Microsoft.Winget.Source_8wekyb3d8bbwe\lk.exe`, []string{"winget", "upgrade", "--id", "LiveKit.LiveKitCLI", "--exact"}},
		{"/usr/local/bin/lk", []string{"bash", "-c", "curl -sSL https://get.livekit.io/cli | env -u LK_INSTALL_VERSION bash"}},
		{"/Users/me/go/bin/lk", nil},
		{"/Users/me/code/livekit-cli/bin/lk", nil},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, updateCommandFor(c.exe), c.exe)
	}
}

// The installer honours LK_INSTALL_VERSION, so a pin left in the caller's
// environment would turn `lk update` into a silent downgrade.
func TestUpdateCommandIgnoresVersionPin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the install-cli.sh update path is Unix-only")
	}
	// A stand-in for curl whose "installer" reports the pin it was given.
	dir := t.TempDir()
	fakeCurl := "#!/bin/sh\necho 'echo \"pin=${LK_INSTALL_VERSION:-none}\"'\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "curl"), []byte(fakeCurl), 0o755))

	args := updateCommandFor("/usr/local/bin/lk")
	c := exec.Command(args[0], args[1:]...)
	c.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "LK_INSTALL_VERSION=2.18.6")
	got, err := c.Output()
	require.NoError(t, err)
	assert.Equal(t, "pin=none\n", string(got))
}
