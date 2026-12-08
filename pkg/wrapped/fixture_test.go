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
	"fmt"
	"time"

	"github.com/livekit/livekit-cli/v3/pkg/public/oapi"
)

func ptr[T any](v T) *T { return &v }

// fixtureStart and fixtureEnd are a 30-day range that ends at a midnight.
var (
	fixtureStart = time.Date(2026, 11, 7, 0, 0, 0, 0, time.UTC)
	fixtureEnd   = time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
)

// fixtureInput is a busy project: sessions on every day of the range, more
// of them on weekday afternoons, and agents with every kind of number.
func fixtureInput() Input {
	var sessions []oapi.LivekitPublicapiAnalyticsV1Session
	for day := 0; day < 30; day++ {
		date := fixtureStart.AddDate(0, 0, day)
		n := 3 + day%5
		if wd := date.Weekday(); wd == time.Saturday || wd == time.Sunday {
			n = 1
		}
		for i := 0; i < n; i++ {
			started := date.Add(time.Duration(9+(i*3+day)%10)*time.Hour + 15*time.Minute)
			ended := started.Add(time.Duration(4+i*7+day) * time.Minute)
			sessions = append(sessions, oapi.LivekitPublicapiAnalyticsV1Session{
				SessionId:       ptr(fmt.Sprintf("RM_%d_%d", day, i)),
				RoomName:        ptr(fmt.Sprintf("support-%d", (day+i)%12)),
				StartedAt:       &started,
				EndedAt:         &ended,
				NumParticipants: ptr(int32(2 + i%3)),
				Status:          ptr(oapi.SESSIONSTATUSCLOSED),
			})
		}
	}
	latency := func(p50, p95, p99 float64, n string) *oapi.LivekitPublicapiAnalyticsV1LatencyStats {
		return &oapi.LivekitPublicapiAnalyticsV1LatencyStats{P50Ms: &p50, P95Ms: &p95, P99Ms: &p99, Count: &n}
	}
	return Input{
		Project:   "voice-support",
		ProjectID: "p_1",
		Start:     fixtureStart,
		End:       fixtureEnd,
		Sessions:  sessions,
		Location:  time.UTC,
		Insights: oapi.LivekitPublicapiAnalyticsV1AgentInsightsGetResponse{
			Summary: &oapi.LivekitPublicapiAnalyticsV1AgentInsightsSummary{
				Sessions: ptr("86"), Turns: ptr("48201"), Interruptions: ptr("3114"),
				InputTokens: ptr("12400000"), OutputTokens: ptr("3100000"), CachedInputTokens: ptr("5084000"),
				TtsCharacters: ptr("2100000"),
				E2eLatency:    latency(1240, 2310, 3900, "40000"),
				LlmTtft:       latency(420, 980, 1500, "41000"),
				TtsTtfb:       latency(180, 390, 700, "41000"),
				ToolDuration:  latency(650, 2900, 5200, "900"),
			},
			Agents: &[]oapi.LivekitPublicapiAnalyticsV1AgentInsightsAgent{
				{AgentId: ptr("CA_1"), AgentName: ptr("support"), Sessions: ptr("40"), Turns: ptr("21000"), E2eLatency: latency(1200, 2200, 3000, "20000")},
				{AgentId: ptr("CA_1"), AgentName: ptr("support"), DeploymentId: ptr("staging"), Sessions: ptr("12"), Turns: ptr("6000"), E2eLatency: latency(1500, 2600, 3400, "5000")},
				{AgentId: ptr("CA_2"), AgentName: ptr("billing"), Sessions: ptr("30"), Turns: ptr("19000")},
				{AgentName: ptr("self-hosted"), Sessions: ptr("4"), Turns: ptr("2201")},
			},
			Models: &[]oapi.LivekitPublicapiAnalyticsV1AgentInsightsModel{
				{Component: ptr(oapi.MODELCOMPONENTTTS), Provider: ptr("cartesia"), Model: ptr("sonic-3"), Sessions: ptr("86")},
				{Component: ptr(oapi.MODELCOMPONENTLLM), Provider: ptr("openai"), Model: ptr("gpt-4.1-mini"), Sessions: ptr("20"), Requests: ptr("9000")},
				{Component: ptr(oapi.MODELCOMPONENTLLM), Provider: ptr("openai"), Model: ptr("gpt-4.1"), Sessions: ptr("66"), Requests: ptr("39000")},
				{Component: ptr(oapi.MODELCOMPONENTSTT), Provider: ptr("deepgram"), Model: ptr("nova-3"), Sessions: ptr("86")},
			},
		},
	}
}
