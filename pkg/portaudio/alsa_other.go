//go:build !linux || portaudio_system

package portaudio

// configureALSA does nothing where alsa-lib isn't the host API, or where a
// system libportaudio supplies it. See alsa_linux.go.
func configureALSA() {}
