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

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// wavFile builds a WAV file of 16-bit PCM.
func wavFile(rate, channels int, samples []int16) []byte {
	var b bytes.Buffer
	le := func(v any) { _ = binary.Write(&b, binary.LittleEndian, v) }
	b.WriteString("RIFF")
	le(uint32(36 + 2*len(samples)))
	b.WriteString("WAVEfmt ")
	le(uint32(16))
	le(uint16(1))
	le(uint16(channels))
	le(uint32(rate))
	le(uint32(rate * channels * 2))
	le(uint16(channels * 2))
	le(uint16(16))
	b.WriteString("data")
	le(uint32(2 * len(samples)))
	le(samples)
	return b.Bytes()
}

// tone is a second of a sine at a frequency, at half of full scale, in
// stereo at 44.1 kHz.
func tone(hz float64) *Track {
	const rate = 44100
	samples := make([]int16, 2*rate)
	for i := range rate {
		v := int16(16384 * math.Sin(2*math.Pi*hz*float64(i)/rate))
		samples[2*i], samples[2*i+1] = v, v
	}
	return &Track{Samples: samples, Rate: rate, Channels: 2}
}

func TestDecodeTrack(t *testing.T) {
	track, err := DecodeTrack(wavFile(22050, 2, []int16{1, -1, 2, -2, 3, -3}))
	require.NoError(t, err)
	require.Equal(t, &Track{Samples: []int16{1, -1, 2, -2, 3, -3}, Rate: 22050, Channels: 2}, track)
	require.Equal(t, 3, track.Frames())

	// A chunk the decoder doesn't know, of odd size, is skipped.
	file := wavFile(8000, 1, []int16{7, 8})
	withList := append(append(append([]byte{}, file[:12]...), "LIST\x03\x00\x00\x00abc\x00"...), file[12:]...)
	track, err = DecodeTrack(withList)
	require.NoError(t, err)
	require.Equal(t, []int16{7, 8}, track.Samples)

	for name, data := range map[string][]byte{
		"not an MP3 or a WAV file":       []byte("<html>not found</html>"),
		"the WAV file has no audio data": wavFile(8000, 1, nil)[:36],
		"the file has no audio in it":    wavFile(8000, 1, nil),
	} {
		_, err := DecodeTrack(data)
		require.EqualError(t, err, name)
	}
	eightBit := wavFile(8000, 1, []int16{1})
	eightBit[34] = 8
	_, err = DecodeTrack(eightBit)
	require.EqualError(t, err, "the WAV file isn't 16-bit PCM")

	require.True(t, isMP3([]byte("ID3\x04")))
	require.True(t, isMP3([]byte{0xFF, 0xFB, 0x90}))
	require.False(t, isMP3([]byte("RIFF")))
}

// TestDecodeMP3 decodes testdata/tone-440.mp3: 0.6 seconds of a 440 Hz
// sine, which ffmpeg encoded in mono at 32 kbit/s.
func TestDecodeMP3(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "tone-440.mp3"))
	require.NoError(t, err)
	track, err := DecodeTrack(data)
	require.NoError(t, err)
	require.Equal(t, 44100, track.Rate)
	require.Equal(t, 2, track.Channels, "the decoder always hands back two channels")
	require.InDelta(t, 0.6, float64(track.Frames())/44100, 0.1)

	const bands = 60
	levels := track.Spectrum(track.Frames()/2, bands)
	loudest := 0
	for i, l := range levels {
		if l > levels[loudest] {
			loudest = i
		}
	}
	want := int(math.Log(440/spectrumLow) / math.Log(spectrumHigh/spectrumLow) * bands)
	require.InDelta(t, want, loudest, 1)
}

func TestFetchTrack(t *testing.T) {
	file := wavFile(44100, 1, make([]int16, 5000))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/song.wav" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(file)))
		_, _ = w.Write(file)
	}))
	defer server.Close()

	var last, total int64
	track, err := FetchTrack(context.Background(), server.URL+"/song.wav", func(done, of int64) { last, total = done, of })
	require.NoError(t, err)
	require.Equal(t, 5000, track.Frames())
	require.EqualValues(t, len(file), last)
	require.EqualValues(t, len(file), total)
	require.Equal(t, strings.TrimPrefix(server.URL, "http://")+"/song.wav", track.Credit)

	_, err = FetchTrack(context.Background(), server.URL+"/missing.wav", nil)
	require.EqualError(t, err, "the server answered 404 Not Found")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = FetchTrack(ctx, server.URL+"/song.wav", nil)
	require.ErrorIs(t, err, context.Canceled)

	// A path is read as a file.
	path := filepath.Join(t.TempDir(), "song.wav")
	require.NoError(t, os.WriteFile(path, file, 0o600))
	track, err = FetchTrack(context.Background(), path, nil)
	require.NoError(t, err)
	require.Equal(t, 5000, track.Frames())
}

func TestSpectrum(t *testing.T) {
	const bands = 60
	// loudest is the band with the most in it.
	loudest := func(levels []float64) int {
		best := 0
		for i, l := range levels {
			if l > levels[best] {
				best = i
			}
		}
		return best
	}
	// bandOf is the band that a frequency falls in.
	bandOf := func(hz float64) int {
		return int(math.Log(hz/spectrumLow) / math.Log(spectrumHigh/spectrumLow) * bands)
	}

	for _, hz := range []float64{110, 440, 1000, 5000} {
		levels := tone(hz).Spectrum(30000, bands)
		require.Len(t, levels, bands)
		require.InDelta(t, bandOf(hz), loudest(levels), 1, "%v Hz", hz)
		require.Greater(t, levels[loudest(levels)], 0.7)
		// Far from the tone there is next to nothing.
		far := (bandOf(hz) + bands/2) % bands
		require.Less(t, levels[far], 0.25, "%v Hz", hz)
	}

	silence := &Track{Samples: make([]int16, 88200), Rate: 44100, Channels: 2}
	for _, level := range silence.Spectrum(30000, bands) {
		require.Zero(t, level)
	}
	// Before the track has played a window's worth, and with no bands.
	require.Len(t, tone(440).Spectrum(0, bands), bands)
	require.Empty(t, tone(440).Spectrum(30000, 0))
}

func TestFFT(t *testing.T) {
	// A cosine of three cycles is all in bins 3 and n-3.
	const n = 64
	a := make([]complex128, n)
	for i := range a {
		a[i] = complex(math.Cos(2*math.Pi*3*float64(i)/n), 0)
	}
	fft(a)
	for bin, v := range a {
		want := 0.0
		if bin == 3 || bin == n-3 {
			want = n / 2
		}
		require.InDelta(t, want, math.Hypot(real(v), imag(v)), 1e-9, "bin %d", bin)
	}
}

// fakeSink is a sound output that keeps what is written to it, and takes
// as long over it as a sound card would at a rate many times faster.
type fakeSink struct {
	mu      sync.Mutex
	written []int16
	closed  int
	latency time.Duration
}

func (s *fakeSink) Write(samples []int16) error {
	s.mu.Lock()
	s.written = append(s.written, samples...)
	s.mu.Unlock()
	time.Sleep(200 * time.Microsecond)
	return nil
}

func (s *fakeSink) Latency() time.Duration { return s.latency }

func (s *fakeSink) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed++
	return nil
}

func (s *fakeSink) samples() []int16 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int16(nil), s.written...)
}

func TestPlayer(t *testing.T) {
	// A track of 1500 frames, each sample its own place in it.
	track := &Track{Rate: 44100, Channels: 2}
	for i := range 1500 {
		track.Samples = append(track.Samples, int16(i), int16(-i))
	}
	sink := &fakeSink{}
	p := NewPlayer(track, sink)
	require.False(t, p.Playing())
	require.Zero(t, p.Frame())
	require.Empty(t, sink.samples(), "nothing plays before Start")

	p.Start()
	p.Start()
	require.Eventually(t, func() bool { return len(sink.samples()) >= 2*4096 }, 5*time.Second, time.Millisecond)
	require.True(t, p.Playing())
	heard := sink.samples()
	for i := range 4096 {
		// The track goes around at its end.
		require.EqualValues(t, i%1500, heard[2*i], "frame %d", i)
		require.EqualValues(t, -(i % 1500), heard[2*i+1])
	}
	require.Less(t, p.Frame(), 1500)

	require.True(t, p.ToggleMute())
	require.True(t, p.Muted())
	before := len(sink.samples())
	require.Eventually(t, func() bool { return len(sink.samples()) >= before+4*2*playerChunk }, 5*time.Second, time.Millisecond)
	muted := sink.samples()[before+2*2*playerChunk : before+4*2*playerChunk]
	require.Equal(t, make([]int16, len(muted)), muted, "a muted player writes silence, and keeps its place")
	require.False(t, p.ToggleMute())

	p.Stop()
	p.Stop()
	require.Equal(t, 1, sink.closed)
	after := len(sink.samples())
	time.Sleep(20 * time.Millisecond)
	require.Equal(t, after, len(sink.samples()), "nothing plays after Stop")

	// What is heard is behind what is written by the sink's latency.
	late := NewPlayer(track, &fakeSink{latency: time.Second})
	late.written.Store(44100 + 700)
	require.Equal(t, 700, late.Frame())
	late.written.Store(100)
	require.Zero(t, late.Frame())

	// A player that never started closes its sink too.
	idle := &fakeSink{}
	NewPlayer(track, idle).Stop()
	require.Equal(t, 1, idle.closed)
}

// TestShowPlaysMusic checks that the show starts the music as soon as the
// loader hands it over, during the splash, shows its spectrum along the
// bottom, and mutes it with m.
func TestShowPlaysMusic(t *testing.T) {
	sink := &fakeSink{}
	player := NewPlayer(tone(440), sink)
	m := NewShow(NewTheme(true), time.UTC, nil)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	spectrum := func() string {
		lines := plainLines(m.render())
		return lines[len(lines)-2]
	}

	require.NotContains(t, ansi.Strip(m.render()), "mute")
	m.Update(playerMsg{player})
	require.True(t, m.loading, "the music plays over the splash")
	require.Eventually(t, player.Playing, 5*time.Second, time.Millisecond)
	require.Eventually(t, func() bool { return player.Frame() > spectrumWindow }, 5*time.Second, time.Millisecond)
	frames(m, &now, 300*time.Millisecond)
	require.Regexp(t, `[▅▆▇█]`, spectrum(), "its spectrum is under the splash")
	require.Contains(t, ansi.Strip(m.render()), "m mute")
	require.Len(t, plainLines(m.render()), 30)
	// A second player isn't taken: the first goes on.
	m.Update(playerMsg{NewPlayer(tone(110), &fakeSink{})})
	require.Same(t, player, m.player)

	m.Update(loadedMsg{loaded: Loaded{Stats: Compute(fixtureInput())}})
	frames(m, &now, 2*time.Second)
	require.False(t, m.loading)

	frames(m, &now, 300*time.Millisecond)
	row := spectrum()
	require.Regexp(t, `[▅▆▇█]`, row, "the tone stands up out of the row")
	require.Contains(t, row, "▁▁▁▁▁▁▁▁", "and the bands far from it are quiet")
	require.Contains(t, ansi.Strip(m.render()), "m mute")

	m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	require.True(t, player.Muted())
	require.Contains(t, ansi.Strip(m.render()), "m unmute")
	frames(m, &now, 2*time.Second)
	require.NotRegexp(t, `[▂▃▄▅▆▇█]`, spectrum(), "muted, the row falls back to nothing")

	player.Stop()

	// A show without music has a quiet row, and no key for it.
	quiet := showAt(fixtureInput(), 100, 30)
	frames(quiet, &now, time.Second)
	lines := plainLines(quiet.render())
	require.NotRegexp(t, `[▂▃▄▅▆▇█]`, lines[len(lines)-2])
	require.NotContains(t, lines[len(lines)-1], "mute")
	quiet.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
}

// The track that is built in decodes: it is the music of a show that names
// none.
func TestBuiltinTrack(t *testing.T) {
	track, err := BuiltinTrack()
	if err != nil {
		t.Fatal(err)
	}
	if track.Rate != 48000 || track.Channels != 2 {
		t.Errorf("got %d Hz, %d channels", track.Rate, track.Channels)
	}
	if seconds := track.Frames() / track.Rate; seconds < 200 || seconds > 220 {
		t.Errorf("got %d seconds of music", seconds)
	}
	if track.Credit != "Neon Drive Horizon · Alex Morgan" {
		t.Errorf("got the credit %q", track.Credit)
	}
}

// TestShowCreditsMusic checks the end of the last row: what is playing, cut
// short to the room there is, and left out when there is too little.
func TestShowCreditsMusic(t *testing.T) {
	lastRow := func(m *Show) string {
		lines := plainLines(m.render())
		return lines[len(lines)-1]
	}
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	show := func(width int, credit string) *Show {
		track := tone(440)
		track.Credit = credit
		m := NewShow(NewTheme(true), time.UTC, nil)
		m.Update(tea.WindowSizeMsg{Width: width, Height: 30})
		m.Update(playerMsg{NewPlayer(track, &fakeSink{})})
		t.Cleanup(m.player.Stop)
		return m
	}
	slides := func(m *Show) {
		m.Update(loadedMsg{loaded: Loaded{Stats: Compute(fixtureInput())}})
		frames(m, &now, 2*time.Second)
		require.False(t, m.loading)
	}

	// Over the splash, at the end of the row.
	m := show(120, builtinCredit)
	row := lastRow(m)
	require.True(t, strings.HasPrefix(row, " b backdrop · m mute · q quit  "), row)
	require.True(t, strings.HasSuffix(row, "  ♪ Neon Drive Horizon · Alex Morgan "), row)
	require.Equal(t, 120, lipgloss.Width(row))

	// Over the slides, before where the show is.
	slides(m)
	row = lastRow(m)
	require.Regexp(t, `q quit +♪ Neon Drive Horizon · Alex Morgan  1 / \d+ $`, row)
	require.Equal(t, 120, lipgloss.Width(row))

	// Cut short to the room between the keys and the count.
	m = show(100, "cdn.example.com/music/a-song-with-a-long-name.mp3")
	slides(m)
	row = lastRow(m)
	require.Regexp(t, `q quit  ♪ cdn\.example\.com/music/…  1 / \d+ $`, row)
	require.Equal(t, 100, lipgloss.Width(row))

	// Left out of a row with too little room, which is as it was.
	m = show(MinWidth, builtinCredit)
	slides(m)
	row = lastRow(m)
	require.NotContains(t, row, "♪")
	require.Regexp(t, `q quit +1 / \d+ $`, row)
	require.Equal(t, MinWidth, lipgloss.Width(row))

	// A track without a credit says nothing.
	m = show(120, "")
	require.Equal(t, " b backdrop · m mute · q quit", lastRow(m))
}

// A track that was fetched is credited with where it came from: a path as
// given, and a URL without its scheme, and without what its query or its
// user may hold.
func TestSourceCredit(t *testing.T) {
	for source, want := range map[string]string{
		"song.mp3":                  "song.mp3",
		"/home/me/Music/song.wav":   "/home/me/Music/song.wav",
		"https://example.com/a.mp3": "example.com/a.mp3",
		"https://user:secret@cdn.example.com:8443/m/a%20b.mp3?sig=abc#t=3": "cdn.example.com:8443/m/a%20b.mp3",
		"http://example.com": "example.com",
	} {
		require.Equal(t, want, sourceCredit(source), source)
	}
}
