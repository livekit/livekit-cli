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
	"errors"
	"fmt"
	"io"
	"math"
	"math/cmplx"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hajimehoshi/go-mp3"
)

// The music of the show: a track that is fetched and decoded whole, a player
// that writes it to the sound card, and the spectrum of what is playing.

const (
	// maxTrackBytes is the largest file FetchTrack reads, and maxTrackSeconds
	// the most of a track that DecodeTrack keeps: it is held in memory.
	maxTrackBytes   = 64 << 20
	maxTrackSeconds = 15 * 60
)

// Track is a piece of music, decoded.
type Track struct {
	// Samples are the samples of every channel in turn: with two channels,
	// left, right, left, right.
	Samples []int16
	// Rate is how many samples of each channel there are to a second.
	Rate int
	// Channels is 1 or 2.
	Channels int
	// Credit is what the show says is playing, on its last row: the name of
	// the track and who made it, or where a track that was fetched came
	// from. Empty says nothing.
	Credit string
}

// Frames is how many samples of each channel the track has.
func (t *Track) Frames() int { return len(t.Samples) / t.Channels }

// FetchTrack reads a track from an http or https URL, or from a file when
// source is a path, and decodes it. progress, when not nil, is called as the
// bytes arrive with how many have and how many there are; the total is 0
// when the server doesn't say. The track's credit is where it came from
// (see sourceCredit).
func FetchTrack(ctx context.Context, source string, progress func(done, total int64)) (*Track, error) {
	t, err := fetchTrack(ctx, source, progress)
	if err != nil {
		return nil, err
	}
	t.Credit = sourceCredit(source)
	return t, nil
}

// sourceCredit is the credit of a track fetched from source: a path as it
// was given, and a URL as its host and path. It leaves out what a URL may
// hold that isn't for the screen, a password or a signature in its query,
// and the scheme, for room.
func sourceCredit(source string) string {
	if !strings.HasPrefix(source, "http://") && !strings.HasPrefix(source, "https://") {
		return source
	}
	u, err := url.Parse(source)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Host + u.EscapedPath()
}

func fetchTrack(ctx context.Context, source string, progress func(done, total int64)) (*Track, error) {
	if !strings.HasPrefix(source, "http://") && !strings.HasPrefix(source, "https://") {
		data, err := os.ReadFile(source)
		if err != nil {
			return nil, err
		}
		if len(data) > maxTrackBytes {
			return nil, fmt.Errorf("%s is larger than %d MB", source, maxTrackBytes>>20)
		}
		return DecodeTrack(data)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, err
	}
	resp, err := (&http.Client{Timeout: 2 * time.Minute}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the server answered %s", resp.Status)
	}
	if resp.ContentLength > maxTrackBytes {
		return nil, fmt.Errorf("the file is larger than %d MB", maxTrackBytes>>20)
	}
	var data bytes.Buffer
	buf := make([]byte, 64<<10)
	for {
		n, err := resp.Body.Read(buf)
		data.Write(buf[:n])
		if data.Len() > maxTrackBytes {
			return nil, fmt.Errorf("the file is larger than %d MB", maxTrackBytes>>20)
		}
		if progress != nil {
			progress(int64(data.Len()), max(resp.ContentLength, 0))
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	return DecodeTrack(data.Bytes())
}

// DecodeTrack decodes an MP3 file, or a WAV file of 16-bit PCM. It tells
// them apart by how they begin.
func DecodeTrack(data []byte) (*Track, error) {
	var t *Track
	var err error
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WAVE" {
		t, err = decodeWAV(data)
	} else if isMP3(data) {
		t, err = decodeMP3(data)
	} else {
		return nil, errors.New("not an MP3 or a WAV file")
	}
	if err != nil {
		return nil, err
	}
	if t.Frames() == 0 {
		return nil, errors.New("the file has no audio in it")
	}
	if most := maxTrackSeconds * t.Rate * t.Channels; len(t.Samples) > most {
		t.Samples = t.Samples[:most]
	}
	return t, nil
}

// isMP3 reports whether data begins as an MP3 file does: with an ID3 tag,
// or with the sync bits of a frame.
func isMP3(data []byte) bool {
	if len(data) >= 3 && string(data[:3]) == "ID3" {
		return true
	}
	return len(data) >= 2 && data[0] == 0xFF && data[1]&0xE0 == 0xE0
}

// decodeMP3 decodes an MP3 file. The decoder's output is always two
// channels of 16 bits.
func decodeMP3(data []byte) (*Track, error) {
	dec, err := mp3.NewDecoder(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("could not read the MP3: %w", err)
	}
	pcm, err := io.ReadAll(io.LimitReader(dec, int64(maxTrackSeconds*dec.SampleRate()*4)))
	if err != nil && len(pcm) == 0 {
		return nil, fmt.Errorf("could not decode the MP3: %w", err)
	}
	return &Track{Samples: samplesOf(pcm), Rate: dec.SampleRate(), Channels: 2}, nil
}

// decodeWAV decodes a WAV file: its fmt chunk says what the data chunk
// holds.
func decodeWAV(data []byte) (*Track, error) {
	var t *Track
	for at := 12; at+8 <= len(data); {
		id := string(data[at : at+4])
		size := int(binary.LittleEndian.Uint32(data[at+4:]))
		body := data[at+8:]
		if size < len(body) {
			body = body[:size]
		}
		switch id {
		case "fmt ":
			if len(body) < 16 {
				return nil, errors.New("the WAV file's format is cut short")
			}
			format := binary.LittleEndian.Uint16(body)
			channels := int(binary.LittleEndian.Uint16(body[2:]))
			rate := int(binary.LittleEndian.Uint32(body[4:]))
			bits := binary.LittleEndian.Uint16(body[14:])
			// 0xFFFE is the extensible format, whose PCM is the same.
			if (format != 1 && format != 0xFFFE) || bits != 16 {
				return nil, errors.New("the WAV file isn't 16-bit PCM")
			}
			if channels < 1 || channels > 2 || rate < 8000 || rate > 192000 {
				return nil, fmt.Errorf("the WAV file has %d channels at %d Hz, and lk plays one or two at 8 to 192 kHz", channels, rate)
			}
			t = &Track{Rate: rate, Channels: channels}
		case "data":
			if t == nil {
				return nil, errors.New("the WAV file has data before its format")
			}
			t.Samples = samplesOf(body)
			t.Samples = t.Samples[:len(t.Samples)/t.Channels*t.Channels]
			return t, nil
		}
		// A chunk of odd size is padded to an even one.
		at += 8 + size + size%2
	}
	return nil, errors.New("the WAV file has no audio data")
}

// samplesOf reads little-endian 16-bit samples.
func samplesOf(pcm []byte) []int16 {
	samples := make([]int16, len(pcm)/2)
	for i := range samples {
		samples[i] = int16(binary.LittleEndian.Uint16(pcm[2*i:]))
	}
	return samples
}

// Sink is where a Player writes sound: an output stream of the sound card.
type Sink interface {
	// Write plays samples, the samples of every channel in turn, and
	// returns when the stream has room for more.
	Write(samples []int16) error
	// Latency is how long a sample takes from Write to the speaker.
	Latency() time.Duration
	Close() error
}

// playerChunk is how many samples of each channel a Player writes at once:
// about 23ms at 44.1 kHz, so that muting and stopping are prompt.
const playerChunk = 1024

// Player plays a track on a sink, over and over, until it is stopped.
type Player struct {
	track *Track
	sink  Sink
	// written is how many samples of each channel have been written.
	written atomic.Int64
	muted   atomic.Bool
	start   sync.Once
	stop    chan struct{}
	done    chan struct{}
}

// NewPlayer returns a player of track on sink. It plays once Start is called.
func NewPlayer(track *Track, sink Sink) *Player {
	return &Player{track: track, sink: sink, stop: make(chan struct{}), done: make(chan struct{})}
}

// Track returns the track that the player plays.
func (p *Player) Track() *Track { return p.track }

// Start starts the music. Only the first call does anything.
func (p *Player) Start() {
	p.start.Do(func() { go p.play() })
}

func (p *Player) play() {
	defer close(p.done)
	channels := p.track.Channels
	frames := p.track.Frames()
	chunk := make([]int16, playerChunk*channels)
	for at := 0; ; {
		select {
		case <-p.stop:
			return
		default:
		}
		// The track goes around: a chunk that reaches its end is finished
		// from its beginning.
		for i := range playerChunk {
			copy(chunk[i*channels:(i+1)*channels], p.track.Samples[at*channels:(at+1)*channels])
			at = (at + 1) % frames
		}
		if p.muted.Load() {
			clear(chunk)
		}
		if err := p.sink.Write(chunk); err != nil {
			// The sound card went away: the show goes on without music.
			return
		}
		p.written.Add(playerChunk)
	}
}

// Frame is the place in the track that is coming out of the speaker now.
func (p *Player) Frame() int {
	heard := p.written.Load() - int64(p.sink.Latency().Seconds()*float64(p.track.Rate))
	if heard < 0 {
		return 0
	}
	return int(heard % int64(p.track.Frames()))
}

// Playing reports whether the music has started.
func (p *Player) Playing() bool { return p.written.Load() > 0 }

// ToggleMute silences the music, or lets it be heard again. It goes on
// playing either way. It returns whether the music is now muted.
func (p *Player) ToggleMute() bool {
	muted := !p.muted.Load()
	p.muted.Store(muted)
	return muted
}

// Muted reports whether the music is muted.
func (p *Player) Muted() bool { return p.muted.Load() }

// Stop ends the music and closes the sink. It is safe to call more than once.
func (p *Player) Stop() {
	select {
	case <-p.stop:
		return
	default:
		close(p.stop)
	}
	neverStarted := false
	p.start.Do(func() { neverStarted = true })
	if !neverStarted {
		// The player was playing: wait for the chunk it is writing.
		select {
		case <-p.done:
		case <-time.After(2 * time.Second):
		}
	}
	_ = p.sink.Close()
}

const (
	// spectrumWindow is how many samples a spectrum is taken over, a power
	// of two: about 93ms at 44.1 kHz.
	spectrumWindow = 4096
	// spectrumLow and spectrumHigh are the lowest and highest frequencies of
	// a spectrum, in Hz, and spectrumFloor how far below full scale, in dB,
	// its quietest level is.
	spectrumLow, spectrumHigh = 45.0, 14000.0
	spectrumFloor             = 66.0
)

// hann is the window that a spectrum's samples are weighted by, so that the
// ends of the window don't ring.
var hann = sync.OnceValue(func() []float64 {
	w := make([]float64, spectrumWindow)
	for i := range w {
		w[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(spectrumWindow-1))
	}
	return w
})

// Spectrum is how loud each of bands bands of frequency is in the track
// around frame: a level from 0 to 1 for each, from spectrumLow at the first
// to spectrumHigh at the last, evenly spaced as pitch is heard, an octave to
// the same number of bands.
func (t *Track) Spectrum(frame, bands int) []float64 {
	levels := make([]float64, bands)
	if bands == 0 || t.Frames() == 0 {
		return levels
	}
	// The window ends at frame: what was just heard.
	window := make([]complex128, spectrumWindow)
	weights := hann()
	for i := range window {
		at := frame - spectrumWindow + 1 + i
		if at < 0 || at >= t.Frames() {
			continue
		}
		sum := 0.0
		for c := range t.Channels {
			sum += float64(t.Samples[at*t.Channels+c])
		}
		window[i] = complex(sum/float64(t.Channels)/32768*weights[i], 0)
	}
	fft(window)

	binHz := float64(t.Rate) / spectrumWindow
	edge := func(band int) float64 {
		return spectrumLow * math.Pow(spectrumHigh/spectrumLow, float64(band)/float64(bands))
	}
	for b := range levels {
		low, high := edge(b)/binHz, edge(b+1)/binHz
		first, last := int(math.Floor(low)), int(math.Ceil(high))
		first, last = max(first, 1), min(max(last, first+1), spectrumWindow/2)
		peak := 0.0
		for bin := first; bin < last; bin++ {
			peak = max(peak, cmplx.Abs(window[bin]))
		}
		// A full-scale sine has a peak of a quarter of the window, under a
		// Hann window.
		db := 20 * math.Log10(peak/(spectrumWindow/4)+1e-12)
		// Music has less in it the higher it goes: tilt the scale by 3 dB
		// an octave, so that the high bands move as much as the low ones.
		db += 3 * math.Log2(edge(b)/spectrumLow)
		levels[b] = min(max((db+spectrumFloor)/spectrumFloor, 0), 1)
	}
	return levels
}

// fft replaces a with its discrete Fourier transform. The length of a is a
// power of two.
func fft(a []complex128) {
	n := len(a)
	// Put the samples in bit-reversed order.
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		step := cmplx.Rect(1, -2*math.Pi/float64(size))
		for start := 0; start < n; start += size {
			w := complex(1, 0)
			for k := range size / 2 {
				even, odd := a[start+k], a[start+k+size/2]*w
				a[start+k], a[start+k+size/2] = even+odd, even-odd
				w *= step
			}
		}
	}
}
