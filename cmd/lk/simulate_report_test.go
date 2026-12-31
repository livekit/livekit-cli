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

func TestPersonaModelFallbackWarning(t *testing.T) {
	jobWithModel := func(model string) *livekit.SimulationRun_Job {
		if model == "" {
			return &livekit.SimulationRun_Job{Id: "SRJ_1"}
		}
		return &livekit.SimulationRun_Job{
			Id:      "SRJ_1",
			Metrics: &livekit.SimulationRun_JobMetrics{PersonaModel: model},
		}
	}
	jobWithOverride := func(selected, actual string) *livekit.SimulationRun_Job {
		job := jobWithModel(actual)
		job.PersonaModel = selected
		return job
	}

	for _, tc := range []struct {
		name string
		run  *livekit.SimulationRun
		want string
	}{
		{name: "nil run", run: nil, want: ""},
		{
			name: "no requested model",
			run:  &livekit.SimulationRun{Jobs: []*livekit.SimulationRun_Job{jobWithModel("general")}},
			want: "",
		},
		{
			name: "english only usim run",
			run: &livekit.SimulationRun{
				PersonaModel: "usim-v1",
				Jobs:         []*livekit.SimulationRun_Job{jobWithModel("usim-v1"), jobWithModel("usim-v1")},
			},
			want: "",
		},
		{
			name: "metrics predate persona_model",
			run: &livekit.SimulationRun{
				PersonaModel: "usim-v1",
				Jobs:         []*livekit.SimulationRun_Job{jobWithModel(""), jobWithModel("usim-v1")},
			},
			want: "",
		},
		{
			name: "single scenario fell back",
			run: &livekit.SimulationRun{
				PersonaModel: "usim-v1",
				Jobs:         []*livekit.SimulationRun_Job{jobWithModel("general")},
			},
			want: "1 scenario used general instead of usim-v1.",
		},
		{
			name: "all scenarios fell back",
			run: &livekit.SimulationRun{
				PersonaModel: "usim-v1",
				Jobs:         []*livekit.SimulationRun_Job{jobWithModel("general"), jobWithModel("general")},
			},
			want: "All 2 scenarios used general instead of usim-v1.",
		},
		{
			name: "one of three fell back",
			run: &livekit.SimulationRun{
				PersonaModel: "usim-v1",
				Jobs: []*livekit.SimulationRun_Job{
					jobWithModel("usim-v1"),
					jobWithModel("general"),
					jobWithModel("usim-v1"),
				},
			},
			want: "1 of 3 scenarios used general instead of usim-v1.",
		},
		{
			name: "two of three fell back",
			run: &livekit.SimulationRun{
				PersonaModel: "usim-v1",
				Jobs: []*livekit.SimulationRun_Job{
					jobWithModel("general"),
					jobWithModel("usim-v1"),
					jobWithModel("general"),
				},
			},
			want: "2 of 3 scenarios used general instead of usim-v1.",
		},
		{
			name: "multi-sample run names samples",
			run: &livekit.SimulationRun{
				PersonaModel: "usim-v1",
				Sampling:     &livekit.SimulationRun_SamplingOptions{Samples: 3},
				Jobs: []*livekit.SimulationRun_Job{
					jobWithModel("general"),
					jobWithModel("general"),
					jobWithModel("usim-v1"),
				},
			},
			want: "2 of 3 samples used general instead of usim-v1.",
		},
		{
			name: "scenario override ran as selected on general default",
			run: &livekit.SimulationRun{
				PersonaModel: "general",
				Jobs: []*livekit.SimulationRun_Job{
					jobWithOverride("general", "general"),
					jobWithOverride("usim-v1", "usim-v1"),
				},
			},
			want: "",
		},
		{
			name: "scenario override ran as selected on usim default",
			run: &livekit.SimulationRun{
				PersonaModel: "usim-v1",
				Jobs: []*livekit.SimulationRun_Job{
					jobWithOverride("usim-v1", "usim-v1"),
					jobWithOverride("general", "general"),
				},
			},
			want: "",
		},
		{
			name: "scenario override fell back to run default",
			run: &livekit.SimulationRun{
				PersonaModel: "general",
				Jobs: []*livekit.SimulationRun_Job{
					jobWithOverride("general", "general"),
					jobWithOverride("usim-v1", "general"),
				},
			},
			want: "1 of 2 scenarios used general instead of usim-v1.",
		},
		{
			name: "scenario override fell back when run default unset",
			run: &livekit.SimulationRun{
				Jobs: []*livekit.SimulationRun_Job{
					jobWithOverride("usim-v1", "general"),
				},
			},
			want: "1 scenario used general instead of usim-v1.",
		},
		{
			name: "multiple selected models fell back",
			run: &livekit.SimulationRun{
				PersonaModel: "general",
				Jobs: []*livekit.SimulationRun_Job{
					jobWithOverride("usim-v1", "general"),
					jobWithOverride("usim-v2", "general"),
				},
			},
			want: "All 2 scenarios used general instead of the requested model.",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, personaModelFallbackWarning(tc.run))
		})
	}
}

func TestSimLogResults_PersonaModelFallbackWarning(t *testing.T) {
	var english bytes.Buffer
	newSimLog(&english, &english).Results(&livekit.SimulationRun{
		PersonaModel: "usim-v1",
		Jobs: []*livekit.SimulationRun_Job{
			{Id: "SRJ_1", Status: livekit.SimulationRun_Job_STATUS_COMPLETED, Metrics: &livekit.SimulationRun_JobMetrics{PersonaModel: "usim-v1"}},
		},
	}, nil)
	require.NotContains(t, english.String(), "instead of usim-v1")

	var mixed bytes.Buffer
	newSimLog(&mixed, &mixed).Results(&livekit.SimulationRun{
		PersonaModel: "usim-v1",
		Jobs: []*livekit.SimulationRun_Job{
			{Id: "SRJ_1", Status: livekit.SimulationRun_Job_STATUS_COMPLETED, Metrics: &livekit.SimulationRun_JobMetrics{PersonaModel: "usim-v1"}},
			{Id: "SRJ_2", Status: livekit.SimulationRun_Job_STATUS_COMPLETED, Metrics: &livekit.SimulationRun_JobMetrics{PersonaModel: "general"}},
		},
	}, nil)
	require.Contains(t, mixed.String(), "⚠ 1 of 2 scenarios used general instead of usim-v1.")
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
