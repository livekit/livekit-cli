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

	"github.com/stretchr/testify/assert"

	"github.com/livekit/protocol/livekit"
)

func TestSIPDispatchRuleAgents(t *testing.T) {
	target := func(name, deployment string, weight uint32) *livekit.SIPAgentSplitTarget {
		return &livekit.SIPAgentSplitTarget{
			Agent:  &livekit.RoomAgentDispatch{AgentName: name, Deployment: deployment},
			Weight: weight,
		}
	}
	split := func(targets ...*livekit.SIPAgentSplitTarget) *livekit.SIPDispatchRuleInfo {
		return &livekit.SIPDispatchRuleInfo{AgentSplit: &livekit.SIPAgentSplit{Targets: targets}}
	}

	tests := []struct {
		name string
		rule *livekit.SIPDispatchRuleInfo
		want []string
	}{
		{name: "no agents", rule: &livekit.SIPDispatchRuleInfo{}},
		{
			name: "room config agents",
			rule: &livekit.SIPDispatchRuleInfo{RoomConfig: &livekit.RoomConfiguration{
				Agents: []*livekit.RoomAgentDispatch{{AgentName: "a"}, {AgentName: "b"}},
			}},
			want: []string{"a", "b"},
		},
		{
			name: "split between two agents",
			rule: split(target("stable", "", 90), target("canary", "", 10)),
			want: []string{"stable 90%", "canary 10%"},
		},
		{
			name: "split between deployments of one agent",
			rule: split(target("bot", "", 3), target("bot", "next", 1)),
			want: []string{"bot 75%", "bot (next) 25%"},
		},
		{
			// Weights are relative, and a weight of zero keeps a stopped target in the rule.
			name: "uneven weights and a stopped target",
			rule: split(target("a", "", 1), target("b", "", 2), target("c", "", 0)),
			want: []string{"a 33.3%", "b 66.7%", "c 0%"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, sipDispatchRuleAgents(tt.rule))
		})
	}
}
