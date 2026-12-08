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
	"fmt"
	"time"

	"github.com/livekit/livekit-cli/v3/pkg/portaudio"
	"github.com/livekit/livekit-cli/v3/pkg/wrapped"
)

// wrappedSinkFrames is how many samples of each channel the sound output
// takes at once.
const wrappedSinkFrames = 1024

// wrappedSink is the default sound output, as the music of LiveKit Wrapped
// plays on it.
type wrappedSink struct {
	stream  *portaudio.Stream
	latency time.Duration
}

// openWrappedSink opens the default sound output for music of a sample rate
// and a number of channels.
func openWrappedSink(rate, channels int) (wrapped.Sink, error) {
	if err := portaudio.Initialize(); err != nil {
		return nil, fmt.Errorf("the sound system didn't start: %w", err)
	}
	device, err := portaudio.DefaultOutputDevice()
	if err != nil {
		_ = portaudio.Terminate()
		return nil, err
	}
	stream, err := portaudio.OpenOutputStream(device, rate, channels, wrappedSinkFrames)
	if err != nil {
		_ = portaudio.Terminate()
		return nil, err
	}
	if err := stream.Start(); err != nil {
		_ = stream.Close()
		_ = portaudio.Terminate()
		return nil, err
	}
	return &wrappedSink{stream: stream, latency: stream.Info().OutputLatency}, nil
}

func (s *wrappedSink) Write(samples []int16) error { return s.stream.Write(samples) }

func (s *wrappedSink) Latency() time.Duration { return s.latency }

// Close ends the music at once, without playing out what is buffered.
func (s *wrappedSink) Close() error {
	_ = s.stream.Abort()
	err := s.stream.Close()
	_ = portaudio.Terminate()
	return err
}
