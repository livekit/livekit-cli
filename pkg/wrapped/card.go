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
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// cardWidth is the width of the card's text, inside its border and padding.
const cardWidth = 62

// labelWidth is the width of the label column of the card's rows.
const labelWidth = 17

// Card draws a project's Wrapped as one framed card: the numbers of the show
// with nothing moving. It is what lk prints when it can't run the show, and
// what the show leaves behind in the terminal.
func Card(s Stats, t Theme, loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	ss, a := s.Sessions, s.Agents
	var lines []string
	add := func(l ...string) { lines = append(lines, l...) }
	row := func(label, value string) {
		add(t.dim(fmt.Sprintf("%-*s", labelWidth, label)) + t.text(ansi.Truncate(value, cardWidth-labelWidth, "…")))
	}

	add(t.Gradient("L I V E K I T   W R A P P E D", 0))
	add(t.dim(ansi.Truncate(subtitle(s, loc), cardWidth, "…")))
	add("")

	if ss.Total > 0 {
		add(tiles(t, cardWidth,
			tile{sessionCount(ss), "sessions"},
			tile{FormatDuration(ss.TotalSeconds), "live"},
			tile{FormatCompact(int64(ss.Participants)), "participants"},
			tile{FormatCompact(int64(ss.Rooms)), "rooms"},
		))
		add("")
		if len(ss.Daily) > 1 {
			add(t.Spark(dailyCounts(ss), cardWidth, 0))
			add("")
		}
		if ss.BusiestDay != nil {
			row("Busiest day", fmt.Sprintf("%s · %s", FormatDay(ss.BusiestDay.Date), plural(int64(ss.BusiestDay.Count), "session")))
		}
		if ss.BusiestHour >= 0 {
			row("Busiest hour", fmt.Sprintf("%ss at %s", ss.BusiestWeekday, FormatHour(ss.BusiestHour)))
		}
		if len(ss.Daily) > 1 {
			row("Longest streak", fmt.Sprintf("%s · active on %d of %d", plural(int64(ss.LongestStreak), "day"), ss.ActiveDays, len(ss.Daily)))
		}
		if ss.LongestSeconds > 0 {
			row("Longest session", joinNonEmpty(" · ", FormatDuration(ss.LongestSeconds), ss.LongestRoom))
		}
		if ss.PeakParticipants > 1 {
			row("Biggest session", joinNonEmpty(" · ", plural(int64(ss.PeakParticipants), "participant"), ss.PeakRoom))
		}
		if ss.Truncated {
			add(t.dim(fmt.Sprintf("Only the newest %s sessions of the range were read.", FormatCount(int64(ss.Total)))))
		}
	} else {
		add(t.dim("No sessions started in the range."))
	}

	if a.Sessions > 0 || a.Turns > 0 || len(a.TopAgents) > 0 || len(a.TopModels) > 0 {
		add("", t.accent("AGENTS", 0.3))
		if a.Sessions > 0 {
			row("Agent sessions", FormatCount(a.Sessions))
		}
		if a.Turns > 0 {
			row("Turns", fmt.Sprintf("%s · %s interrupted", FormatCount(a.Turns), FormatPercent(a.InterruptionRate())))
		}
		if e2e, ok := a.E2E(); ok {
			row("Response time", fmt.Sprintf("%s median · %s p95", FormatLatency(e2e.P50Ms), FormatLatency(e2e.P95Ms)))
		}
		if len(a.TopAgents) > 0 {
			top := a.TopAgents[0]
			row("Top agent", fmt.Sprintf("%s · %s", top.Name, plural(top.Sessions, "session")))
		}
		for _, kind := range []string{"LLM", "REALTIME", "STT", "TTS"} {
			if m, ok := a.TopModel(kind); ok {
				row("Top "+kindName(kind), modelName(m))
			}
		}
		if a.InputTokens+a.OutputTokens > 0 {
			row("Tokens", fmt.Sprintf("%s in · %s out · %s cached",
				FormatCompact(a.InputTokens), FormatCompact(a.OutputTokens), FormatPercent(a.CacheRate())))
		}
	}

	if s.Persona != nil {
		add("", t.accent(s.Persona.Title, 0.6), t.dim(ansi.Truncate(s.Persona.Reason, cardWidth, "…")))
	}

	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForegroundBlend(t.At(0), t.At(0.2), t.At(0.4), t.At(0.6), t.At(0.4), t.At(0.2), t.At(0)).
		Padding(1, 3).
		Width(cardWidth + 8).
		Render(strings.Join(lines, "\n"))
}

// subtitle is the project and the range of a Wrapped.
func subtitle(s Stats, loc *time.Location) string {
	name := s.Project
	if name == "" {
		name = s.ProjectID
	}
	return joinNonEmpty(" · ", name, FormatRange(s.Start, s.End, loc))
}

// sessionCount renders the number of sessions, marked as a lower bound when
// the read stopped at its cap.
func sessionCount(ss SessionStats) string {
	n := FormatCount(int64(ss.Total))
	if ss.Truncated {
		n += "+"
	}
	return n
}

func dailyCounts(ss SessionStats) []int {
	counts := make([]int, len(ss.Daily))
	for i, d := range ss.Daily {
		counts[i] = d.Count
	}
	return counts
}

// tile is one headline number and what it counts.
type tile struct{ value, label string }

// tiles draws tiles side by side in equal columns of width in all: each
// number over its label.
func tiles(t Theme, width int, items ...tile) string {
	col := width / len(items)
	var top, bottom strings.Builder
	for i, it := range items {
		pos := span * float64(i) / float64(len(items))
		value := ansi.Truncate(it.value, col-1, "…")
		label := ansi.Truncate(it.label, col-1, "…")
		top.WriteString(t.accent(value, pos) + strings.Repeat(" ", col-lipgloss.Width(value)))
		bottom.WriteString(t.dim(label) + strings.Repeat(" ", col-lipgloss.Width(label)))
	}
	return top.String() + "\n" + bottom.String()
}

// kindName names a kind of model in a sentence.
func kindName(kind string) string {
	if kind == "REALTIME" {
		return "realtime"
	}
	return kind
}

// modelName names a model with its provider.
func modelName(m ModelRank) string {
	return joinNonEmpty(" / ", m.Provider, m.Model)
}

// plural renders a count with its noun, such as 1 day or 1,204 days.
func plural(n int64, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return FormatCount(n) + " " + noun + "s"
}

func joinNonEmpty(sep string, parts ...string) string {
	var kept []string
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, sep)
}
