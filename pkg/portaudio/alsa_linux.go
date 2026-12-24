//go:build !portaudio_system

package portaudio

// Point alsa-lib at the system's ALSA configuration and plugins.
//
// The Linux release binaries link alsa-lib statically: scripts/setup-cross.sh
// builds it under .cross/<target>, and alsa-lib's configure compiles its
// --prefix into the library as both the directory holding alsa.conf and the
// directory holding PCM plugins. That prefix is the build machine's checkout,
// so on a user's machine neither path exists, and two things go wrong:
//
//   - With no configuration there are no device definitions at all, so
//     `lk agent console` starts without a microphone and --list-devices prints
//     an empty table.
//   - alsa-lib consults its compiled-in plugin directory only after trying to
//     derive one from the address of its own code: snd_dlpath() calls
//     snd_dlinfo_origin(), which asks dlinfo(RTLD_DI_ORIGIN) for the directory
//     of the object that holds alsa-lib. Linked statically, that object is the
//     executable itself, whose link map carries an empty name, and glibc
//     segfaults copying it. So opening any PCM that needs an external plugin
//     (pipewire, pulse) kills the process instead of failing to open.
//
// alsa-lib reads both directories from the environment before falling back to
// those compiled-in paths, so exporting them here — before the first alsa-lib
// call — fixes both. The second one is fixed by ALSA_PLUGIN_DIR being set at
// all: any non-empty value keeps snd_dlinfo_origin() from running, and a
// directory that doesn't exist simply means the plugin doesn't load.
//
// Only the dynamically linked builds (a plain `go build` resolves -lasound to
// the system libasound.so) reach none of this, and for them these values match
// what alsa-lib would have found on its own.

import (
	"os"
	"path/filepath"
	"runtime"
)

// alsaConfigDir is where every mainstream distribution installs alsa.conf, and
// upstream alsa-lib's own documented default.
const alsaConfigDir = "/usr/share/alsa"

// alsaPluginDirs lists the candidate plugin directories, most specific first.
// Debian's multiarch path and the lib64 path name the architecture, so a 32-bit
// compatibility tree can't be mistaken for them; /usr/lib/alsa-lib (Arch,
// Alpine) doesn't, so it comes last.
func alsaPluginDirs() []string {
	var dirs []string
	switch runtime.GOARCH {
	case "amd64":
		dirs = append(dirs, "/usr/lib/x86_64-linux-gnu/alsa-lib")
	case "arm64":
		dirs = append(dirs, "/usr/lib/aarch64-linux-gnu/alsa-lib")
	}
	return append(dirs, "/usr/lib64/alsa-lib", "/usr/lib/alsa-lib")
}

// configureALSA exports the ALSA directories that this build can't know at
// compile time. Variables already in the environment are left alone, so the
// ALSA_CONFIG_DIR and ALSA_PLUGIN_DIR overrides keep working.
func configureALSA() {
	configDir, pluginDir := resolveALSADirs(isFile, isDir)
	setenvIfUnset("ALSA_CONFIG_DIR", configDir)
	setenvIfUnset("ALSA_PLUGIN_DIR", pluginDir)
}

// resolveALSADirs picks the directories to export, returning "" for one that
// should be left to alsa-lib. isFile and isDir report what exists on this
// machine; they are parameters so the choice can be tested off the host's
// filesystem.
func resolveALSADirs(isFile, isDir func(string) bool) (configDir, pluginDir string) {
	if isFile(filepath.Join(alsaConfigDir, "alsa.conf")) {
		configDir = alsaConfigDir
	}
	candidates := alsaPluginDirs()
	for _, dir := range candidates {
		if isDir(dir) {
			return configDir, dir
		}
	}
	// No plugin directory to name. Leaving the variable unset is only safe
	// while nothing opens a PCM, which needs configuration, so when there is
	// configuration name a directory regardless to keep snd_dlinfo_origin()
	// from segfaulting. The last candidate is the most widely used spelling.
	if configDir != "" {
		pluginDir = candidates[len(candidates)-1]
	}
	return configDir, pluginDir
}

func setenvIfUnset(key, value string) {
	if value == "" {
		return
	}
	if _, ok := os.LookupEnv(key); ok {
		return
	}
	os.Setenv(key, value)
}

func isFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}
