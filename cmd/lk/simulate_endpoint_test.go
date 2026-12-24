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
	"testing"

	"github.com/livekit/protocol/livekit"
	"github.com/stretchr/testify/require"
)

func TestValidateEndpointFlag(t *testing.T) {
	for _, tc := range []struct {
		name         string
		endpoint     string
		agentNameSet bool
		agentName    string
		wantErr      bool
	}{
		{"empty", "", false, "", false},
		{"empty with empty agent name", "", true, "", false},
		{"local spawn chat", "chat", false, "", false},
		{"live agent custom endpoint", "travel-desk", true, "desk", false},
		{"empty live agent name", "chat", true, "", true},
		{"slash", "a/b", true, "desk", true},
		{"dotdot", "..", true, "desk", true},
		{"whitespace", "my chat", true, "desk", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateEndpointFlag(tc.endpoint, tc.agentNameSet, tc.agentName)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestBuildCreateSimulationRunRequest_Endpoint(t *testing.T) {
	req := buildCreateSimulationRunRequest(&simulateConfig{
		simulationMode: livekit.SimulationMode_SIMULATION_MODE_TEXT,
		agentName:      "desk",
		deployment:     "staging",
		endpoint:       "scheduling",
	})
	require.Equal(t, "scheduling", req.GetEndpoint())
	require.Equal(t, "desk", req.GetAgentName())
	require.Equal(t, "staging", req.GetDeployment())
}

func TestSimulateEndpointFlagOnlyOnTextCommand(t *testing.T) {
	hasFlag := func(names []string, target string) bool {
		for _, n := range names {
			if n == target {
				return true
			}
		}
		return false
	}
	var textHas, audioHas bool
	for _, f := range simulateTextCommand.Flags {
		if hasFlag(f.Names(), "endpoint") {
			textHas = true
		}
	}
	for _, f := range simulateAudioCommand.Flags {
		if hasFlag(f.Names(), "endpoint") {
			audioHas = true
		}
	}
	require.True(t, textHas)
	require.False(t, audioHas)
}
