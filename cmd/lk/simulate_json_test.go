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
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/livekit/protocol/livekit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWriteSimulationRunJSONRejectsInvalidSummary(t *testing.T) {
	run := &livekit.SimulationRun{
		Id:          "run_123",
		Status:      livekit.SimulationRun_STATUS_COMPLETED,
		SummaryZstd: []byte("not a zstd frame"),
	}
	var output bytes.Buffer

	err := writeSimulationRunJSON(&output, run)

	require.ErrorContains(t, err, "decode simulation run summary")
	require.Empty(t, output.String())
}

func TestAwaitTerminalRun(t *testing.T) {
	running := &livekit.SimulationRun{Id: "SR_1", Status: livekit.SimulationRun_STATUS_RUNNING}
	cancelled := &livekit.SimulationRun{Id: "SR_1", Status: livekit.SimulationRun_STATUS_CANCELLED}

	t.Run("returns the run once it has ended", func(t *testing.T) {
		fetches := 0
		got := awaitTerminalRun(context.Background(), running, time.Second, time.Millisecond, func(context.Context) (*livekit.SimulationRun, error) {
			fetches++
			switch fetches {
			case 1:
				return nil, errors.New("unavailable")
			case 2:
				return running, nil
			}
			return cancelled, nil
		})
		assert.Same(t, cancelled, got)
		assert.Equal(t, 3, fetches)
	})

	t.Run("gives up after the wait with the newest snapshot", func(t *testing.T) {
		newer := &livekit.SimulationRun{Id: "SR_1", Status: livekit.SimulationRun_STATUS_RUNNING}
		got := awaitTerminalRun(context.Background(), running, 20*time.Millisecond, time.Millisecond, func(context.Context) (*livekit.SimulationRun, error) {
			return newer, nil
		})
		assert.Same(t, newer, got)
	})

	t.Run("keeps the last snapshot when no fetch succeeds", func(t *testing.T) {
		got := awaitTerminalRun(context.Background(), running, 20*time.Millisecond, time.Millisecond, func(context.Context) (*livekit.SimulationRun, error) {
			return nil, errors.New("unavailable")
		})
		assert.Same(t, running, got)
	})
}
