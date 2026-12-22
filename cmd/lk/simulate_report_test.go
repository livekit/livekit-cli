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
	"testing"

	"github.com/livekit/protocol/livekit"
	"github.com/stretchr/testify/require"
)

func TestSimulateConfigWarnings(t *testing.T) {
	const fallback = "usim-v1 only supports English. Scenarios where the caller or agent speaks another language will use general."
	for _, tc := range []struct {
		mode simulateMode
		n    int32
		want []string
	}{
		{modeGenerateFromSource, 0, nil},
		{modeGenerateFromSource, 2, nil},
		{modeScenarios, 0, nil},
		{modeScenarios, 2, []string{numSimulationsIgnoredWarning}},
	} {
		for _, model := range []string{"", "general"} {
			require.Equal(t, tc.want, simulateConfigWarnings(tc.mode, tc.n, model))
		}
		require.Equal(t, append(tc.want, fallback), simulateConfigWarnings(tc.mode, tc.n, "usim-v1"))
	}
}

func TestSimLogQuotaExceeded_NoteAndClosingLine(t *testing.T) {
	var buf bytes.Buffer
	l := newSimLog(&buf, &buf)

	l.QuotaExceeded("LLM tokens-per-minute rate limit", 5)
	require.Contains(t, buf.String(), "LLM tokens-per-minute rate limit")
	require.Contains(t, buf.String(), "--concurrency 5")

	// Results repeats the note as a closing line after the per-job output.
	buf.Reset()
	l.Results(&livekit.SimulationRun{}, nil)
	require.Contains(t, buf.String(), "--concurrency 5")
}

func TestSimLogResults_NoQuotaNoteByDefault(t *testing.T) {
	var buf bytes.Buffer
	l := newSimLog(&buf, &buf)
	l.Results(&livekit.SimulationRun{}, nil)
	require.NotContains(t, buf.String(), "--concurrency")
}

// ::group::, ::endgroup:: and ::error:: are commands of the GitHub Actions
// log. A report printed anywhere else has the same sections under plain
// headings.
func TestSimLogMarkersOnlyInGitHubActions(t *testing.T) {
	run := &livekit.SimulationRun{Jobs: []*livekit.SimulationRun_Job{
		{Id: "J_1", Label: "books a table", Status: livekit.SimulationRun_Job_STATUS_FAILED, Error: "no table\nwas booked"},
	}}
	report := func() string {
		var buf bytes.Buffer
		l := newSimLog(&buf, &buf)
		l.BeginSetup()
		l.EndSetup()
		l.Results(run, nil)
		return buf.String()
	}

	t.Setenv("GITHUB_ACTIONS", "")
	plain := report()
	require.NotContains(t, plain, "::")
	require.Contains(t, plain, "Setup\n")
	require.Contains(t, plain, "✗ books a table (J_1)\n")

	t.Setenv("GITHUB_ACTIONS", "true")
	marked := report()
	require.Contains(t, marked, "::group::Setup\n::endgroup::\n")
	require.Contains(t, marked, "::group::✗ books a table (J_1)\n")
	require.Contains(t, marked, "::error::Job 1 failed: no table\n")
}
