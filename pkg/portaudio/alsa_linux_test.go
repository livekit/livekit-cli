//go:build !portaudio_system

package portaudio

import (
	"os"
	"testing"
)

// fsOf returns isFile/isDir probes answering for exactly the given paths, so a
// test can describe a machine's ALSA layout without touching the real one.
func fsOf(files, dirs []string) (func(string) bool, func(string) bool) {
	has := func(set []string) func(string) bool {
		return func(path string) bool {
			for _, p := range set {
				if p == path {
					return true
				}
			}
			return false
		}
	}
	return has(files), has(dirs)
}

func TestResolveALSADirs(t *testing.T) {
	const conf = alsaConfigDir + "/alsa.conf"
	// The last candidate is what resolveALSADirs falls back to; naming it here
	// keeps the expectations readable.
	candidates := alsaPluginDirs()
	fallback := candidates[len(candidates)-1]

	cases := []struct {
		name       string
		files      []string
		dirs       []string
		wantConfig string
		wantPlugin string
	}{
		{
			name:       "no alsa installed leaves both to alsa-lib",
			wantConfig: "",
			wantPlugin: "",
		},
		{
			name:       "lib64 layout (Fedora, openSUSE)",
			files:      []string{conf},
			dirs:       []string{"/usr/lib64/alsa-lib"},
			wantConfig: alsaConfigDir,
			wantPlugin: "/usr/lib64/alsa-lib",
		},
		{
			name:       "plain lib layout (Arch, Alpine)",
			files:      []string{conf},
			dirs:       []string{"/usr/lib/alsa-lib"},
			wantConfig: alsaConfigDir,
			wantPlugin: "/usr/lib/alsa-lib",
		},
		{
			// A 32-bit compatibility tree can leave /usr/lib/alsa-lib next to
			// the real one, so the architecture-specific path has to win.
			name:       "multiarch wins over a compatibility /usr/lib/alsa-lib",
			files:      []string{conf},
			dirs:       []string{"/usr/lib/alsa-lib", candidates[0]},
			wantConfig: alsaConfigDir,
			wantPlugin: candidates[0],
		},
		{
			// Without this, alsa-lib derives the plugin directory from its own
			// address and segfaults in a statically linked binary.
			name:       "configuration but no plugin directory still names one",
			files:      []string{conf},
			wantConfig: alsaConfigDir,
			wantPlugin: fallback,
		},
		{
			// Nothing can open a PCM without configuration, so there is no
			// plugin lookup to protect and no reason to guess.
			name:       "plugins but no configuration names no plugin directory",
			dirs:       []string{"/usr/lib64/alsa-lib"},
			wantConfig: "",
			wantPlugin: "/usr/lib64/alsa-lib",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isFile, isDir := fsOf(tc.files, tc.dirs)
			configDir, pluginDir := resolveALSADirs(isFile, isDir)
			if configDir != tc.wantConfig {
				t.Errorf("config dir = %q, want %q", configDir, tc.wantConfig)
			}
			if pluginDir != tc.wantPlugin {
				t.Errorf("plugin dir = %q, want %q", pluginDir, tc.wantPlugin)
			}
		})
	}
}

func TestSetenvIfUnsetKeepsAnOverride(t *testing.T) {
	t.Setenv("ALSA_PLUGIN_DIR", "/opt/alsa-lib")
	setenvIfUnset("ALSA_PLUGIN_DIR", "/usr/lib64/alsa-lib")
	if got := os.Getenv("ALSA_PLUGIN_DIR"); got != "/opt/alsa-lib" {
		t.Errorf("ALSA_PLUGIN_DIR = %q, want the override to survive", got)
	}
}

func TestSetenvIfUnsetSkipsAnEmptyValue(t *testing.T) {
	// t.Setenv registers the cleanup that restores the variable; unsetting it
	// afterwards is what puts it in the state being tested.
	t.Setenv("ALSA_CONFIG_DIR", "")
	os.Unsetenv("ALSA_CONFIG_DIR")
	setenvIfUnset("ALSA_CONFIG_DIR", "")
	if _, ok := os.LookupEnv("ALSA_CONFIG_DIR"); ok {
		t.Error("ALSA_CONFIG_DIR was set from an empty value")
	}
}
