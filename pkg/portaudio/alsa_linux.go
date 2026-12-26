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
// None of this applies to a dynamically linked build (a plain `go build`
// resolves -lasound to the system libasound.so), whose compiled-in paths are
// the distribution's own, so configureALSA detects that case and does nothing.

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
)

// alsaConfigDir is where every mainstream distribution installs alsa.conf, and
// upstream alsa-lib's own documented default.
const alsaConfigDir = "/usr/share/alsa"

// debianMultiarch maps this build's architecture to Debian's multiarch
// directory name. Naming the architecture is what keeps a 32-bit compatibility
// tree from being mistaken for the real one, so the mapping has to cover every
// architecture rather than just the two the release builds target: an
// unmapped one falls through to the architecture-neutral candidates below,
// which on a multiarch distribution don't exist at all.
//
// 32-bit ARM ships two ABIs under different names and the kernel reports no
// usable difference, so both are listed, hard-float first — it is the one every
// current Debian and Raspberry Pi OS release builds.
var debianMultiarch = map[string][]string{
	"amd64":    {"x86_64-linux-gnu"},
	"arm64":    {"aarch64-linux-gnu"},
	"386":      {"i386-linux-gnu"},
	"arm":      {"arm-linux-gnueabihf", "arm-linux-gnueabi"},
	"riscv64":  {"riscv64-linux-gnu"},
	"ppc64le":  {"powerpc64le-linux-gnu"},
	"s390x":    {"s390x-linux-gnu"},
	"mips64le": {"mips64el-linux-gnuabi64"},
	"loong64":  {"loongarch64-linux-gnu"},
}

// alsaPluginDirs lists the candidate plugin directories, most specific first.
// Debian's multiarch path and the lib64 path name the architecture; the plain
// /usr/lib/alsa-lib (Arch, Alpine) doesn't, so it comes last.
func alsaPluginDirs() []string {
	var dirs []string
	for _, triplet := range debianMultiarch[runtime.GOARCH] {
		dirs = append(dirs, "/usr/lib/"+triplet+"/alsa-lib")
	}
	return append(dirs, "/usr/lib64/alsa-lib", "/usr/lib/alsa-lib")
}

// configureALSA exports the ALSA directories that this build can't know at
// compile time. Variables already in the environment are left alone, so the
// ALSA_CONFIG_DIR and ALSA_PLUGIN_DIR overrides keep working.
//
// A build that links alsa-lib as a shared library gets the distribution's own
// compiled-in directories, which are right by construction, so it is left
// untouched: guessing could only replace a correct path with a worse one.
func configureALSA() {
	if alsaIsShared(selfMaps) {
		return
	}
	configDir, pluginDir := resolveALSADirs(isFile, isDir)
	setenvIfUnset("ALSA_CONFIG_DIR", configDir)
	setenvIfUnset("ALSA_PLUGIN_DIR", pluginDir)
}

// alsaIsShared reports whether alsa-lib is mapped into this process as a shared
// library. The dynamic loader maps everything in DT_NEEDED before main runs, so
// by the time this is called the answer is already final. readMaps supplies
// /proc/self/maps; it is a parameter so the decision can be tested off the host.
func alsaIsShared(readMaps func() ([]byte, error)) bool {
	maps, err := readMaps()
	if err != nil {
		// Nothing to go on. The statically linked release binaries are the ones
		// that are broken without the overrides, and a shared build only loses
		// the guesses it didn't need, so err towards setting them.
		return false
	}
	return bytes.Contains(maps, []byte("libasound.so"))
}

func selfMaps() ([]byte, error) {
	return os.ReadFile("/proc/self/maps")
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
