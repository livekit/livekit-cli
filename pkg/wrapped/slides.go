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
	"math"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// slide is one screen of the show.
type slide struct {
	// name is for tests.
	name string
	// seconds is how long the slide stays before the show moves on.
	seconds float64
	// surge fills the backdrop behind the slide with fast traffic, where the
	// others have a quiet trickle.
	surge bool
	// draw returns the slide's lines at a moment, each to be centered.
	draw func(f frame) []string
}

// frame is what a slide draws from: the numbers, the colors, how wide its
// lines can be, and how many seconds the slide has been showing.
type frame struct {
	s       Stats
	t       Theme
	loc     *time.Location
	width   int
	seconds float64
}

// shimmer is where the gradient starts at a moment, so that big art drifts
// through its colors.
func (f frame) shimmer() float64 { return f.seconds * 0.12 }

// after returns line once the slide has been showing for at seconds, and an
// empty line before, so that what follows doesn't move when it appears.
func (f frame) after(at float64, line string) string {
	if f.seconds < at {
		return ""
	}
	return line
}

// counted is target as it counts up over the first 1.4 seconds of a slide.
func (f frame) counted(target int64) int64 {
	return int64(math.Round(float64(target) * easeOut(progress(f.seconds, 0.2, 1.4))))
}

// slidesFor returns the slides that s has the numbers for.
func slidesFor(s Stats) []slide {
	slides := []slide{{name: "intro", seconds: 5, surge: true, draw: introSlide}}
	ss, a := s.Sessions, s.Agents
	if ss.Total > 0 {
		slides = append(slides,
			slide{name: "sessions", seconds: 8, draw: sessionsSlide},
			slide{name: "rhythm", seconds: 8, draw: rhythmSlide})
	}
	if a.Turns > 0 {
		slides = append(slides, slide{name: "turns", seconds: 7, draw: turnsSlide})
	}
	if len(a.Latencies) > 0 {
		slides = append(slides, slide{name: "speed", seconds: 8, draw: speedSlide})
	}
	if len(a.TopAgents) > 0 {
		slides = append(slides, slide{name: "agents", seconds: 8, draw: agentsSlide})
	}
	if len(a.TopModels) > 0 || a.InputTokens+a.OutputTokens > 0 {
		slides = append(slides, slide{name: "models", seconds: 8, draw: modelsSlide})
	}
	if s.Persona != nil {
		slides = append(slides, slide{name: "persona", seconds: 7, surge: true, draw: personaSlide})
	}
	return append(slides, slide{name: "outro", seconds: 0, surge: true, draw: outroSlide})
}

func introSlide(f frame) []string {
	t := f.t
	lines := []string{
		t.BigFit("LIVEKIT", f.width, f.shimmer()),
		"",
		t.BigFit("WRAPPED", f.width, f.shimmer()+0.25),
		"",
		t.bold(typed(ansi.Truncate(subtitle(f.s, f.loc), f.width, "…"), f.seconds, 0.6, 40)),
		"",
		f.after(1.8, t.dim("Your sessions and agents, by the numbers.")),
	}
	return lines
}

func sessionsSlide(f frame) []string {
	t, ss := f.t, f.s.Sessions
	number := FormatCount(f.counted(int64(ss.Total)))
	if ss.Truncated {
		number += "+"
	}
	days := len(ss.Daily)
	lines := []string{
		t.dim(fmt.Sprintf("In %s, your project ran", rangeLength(f.s.Start, f.s.End))),
		"",
		t.BigFit(number, f.width, f.shimmer()),
		"",
		t.bold(pluralNoun(int64(ss.Total), "session")),
		"",
	}
	if days > 1 {
		chartWidth := min(f.width, max(days*3, 30))
		chart := t.Columns(dailyCounts(ss), chartWidth, 5, easeOut(progress(f.seconds, 0.8, 1.6)), f.shimmer())
		axis := FormatDay(ss.Daily[0].Date)
		last := FormatDay(ss.Daily[days-1].Date)
		if pad := lipgloss.Width(chart) - lipgloss.Width(axis) - lipgloss.Width(last); pad > 0 {
			axis += strings.Repeat(" ", pad) + last
		}
		lines = append(lines, chart, t.dim(axis), "")
	}
	facts := joinNonEmpty("  ·  ",
		FormatDuration(ss.TotalSeconds)+" live",
		plural(int64(ss.Participants), "participant"),
		plural(int64(ss.Rooms), "room"))
	return append(lines, f.after(2.4, t.text(facts)))
}

func rhythmSlide(f frame) []string {
	t, ss := f.t, f.s.Sessions
	lines := []string{
		t.dim("Your project has a rhythm"),
		"",
		t.Heatmap(ss.Heat, easeOut(progress(f.seconds, 0.3, 2.0))),
		"",
	}
	if ss.BusiestHour >= 0 {
		lines = append(lines, f.after(2.2, t.text("It peaks on ")+
			t.accent(fmt.Sprintf("%ss at %s", ss.BusiestWeekday, FormatHour(ss.BusiestHour)), f.shimmer())))
	}
	if ss.BusiestDay != nil {
		lines = append(lines, f.after(3.0, t.text(fmt.Sprintf("Busiest day: %s, with %s",
			FormatDay(ss.BusiestDay.Date), plural(int64(ss.BusiestDay.Count), "session")))))
	}
	if len(ss.Daily) > 1 {
		lines = append(lines, f.after(3.8, t.text(fmt.Sprintf("Longest streak: %s in a row", plural(int64(ss.LongestStreak), "day")))))
	}
	return lines
}

func turnsSlide(f frame) []string {
	t, a, ss := f.t, f.s.Agents, f.s.Sessions
	lines := []string{
		t.dim("Your agents took"),
		"",
		t.BigFit(bigCount(a.Turns, f.counted(a.Turns), f.width), f.width, f.shimmer()),
		"",
		t.bold(pluralNoun(a.Turns, "turn")) + t.dim(sessionsClause(a.Sessions)),
		"",
	}
	rate := a.InterruptionRate()
	lines = append(lines, f.after(1.8,
		t.dim("Interrupted  ")+t.Bar(rate*easeOut(progress(f.seconds, 1.8, 1.2)), 30, f.shimmer())+
			t.text("  "+FormatPercent(rate))))
	if a.Sessions > 0 {
		lines = append(lines, "", f.after(2.8, t.text(fmt.Sprintf("That's %s a session, on average.", plural(a.Turns/a.Sessions, "turn")))))
	}
	if ss.LongestSeconds > 0 {
		lines = append(lines, f.after(3.6, t.text("Your longest session ran "+FormatDuration(ss.LongestSeconds)+".")))
	}
	return lines
}

// sessionsClause says how many agent sessions the turns came from.
func sessionsClause(sessions int64) string {
	if sessions <= 0 {
		return ""
	}
	return " across " + plural(sessions, "agent session")
}

func speedSlide(f frame) []string {
	t, a := f.t, f.s.Agents
	head, isE2E := a.E2E()
	caption := "From the end of a question to the start of an answer"
	label := "median response time"
	if !isE2E {
		head = a.Latencies[0]
		caption = "How fast your agents move"
		label = "median " + strings.ToLower(head.Name)
	}
	// The headline counts up to the median, in the unit it will end in.
	shown := head.P50Ms * easeOut(progress(f.seconds, 0.2, 1.4))
	big := fmt.Sprintf("%.0fMS", shown)
	if head.P50Ms >= 999.5 {
		big = fmt.Sprintf("%.2fS", shown/1000)
	}
	lines := []string{t.dim(caption), "", t.BigFit(big, f.width, f.shimmer()), "", t.bold(label), ""}

	// Every bar is on one scale, so the slowest stage is the longest bar.
	scale := 0.0
	for _, l := range a.Latencies {
		scale = max(scale, l.P95Ms, l.P50Ms)
	}
	const nameWidth, barWidth = 21, 26
	for i, l := range a.Latencies {
		grow := easeOut(progress(f.seconds, 1.6+0.25*float64(i), 1.0))
		median, p95 := 0.0, 0.0
		if scale > 0 {
			median, p95 = l.P50Ms/scale*grow, l.P95Ms/scale*grow
		}
		lines = append(lines, f.after(1.6+0.25*float64(i),
			t.dim(fmt.Sprintf("%-*s", nameWidth, l.Name))+
				t.RangeBar(median, p95, barWidth, f.shimmer())+
				t.text(fmt.Sprintf("  %7s", FormatLatency(l.P50Ms)))+
				t.dim(fmt.Sprintf("  p95 %s", FormatLatency(l.P95Ms)))))
	}
	return lines
}

func agentsSlide(f frame) []string {
	t, a := f.t, f.s.Agents
	top := a.TopAgents[0]
	caption := "Your hardest-working agent"
	if len(a.TopAgents) == 1 {
		caption = "Your agent"
	}
	lines := []string{
		t.dim(caption),
		"",
		t.Gradient("★  "+ansi.Truncate(top.Name, f.width-8, "…")+"  ★", f.shimmer()),
		"",
		f.after(1.0, t.text(joinNonEmpty("  ·  ", plural(top.Sessions, "session"), plural(top.Turns, "turn"), medianClause(top)))),
		"",
	}
	const nameWidth, barWidth = 22, 28
	peak := max(top.Sessions, 1)
	for i, agent := range a.TopAgents[:min(len(a.TopAgents), 5)] {
		at := 1.6 + 0.3*float64(i)
		share := float64(agent.Sessions) / float64(peak) * easeOut(progress(f.seconds, at, 1.0))
		lines = append(lines, f.after(at,
			t.accent(fmt.Sprintf("%d  ", i+1), span*float64(i)/5)+
				t.text(fmt.Sprintf("%-*s", nameWidth, ansi.Truncate(agent.Name, nameWidth-1, "…")))+
				t.Bar(share, barWidth, f.shimmer())+
				t.text(fmt.Sprintf("  %6s", FormatCompact(agent.Sessions)))))
	}
	if more := len(a.TopAgents) - 5; more > 0 {
		lines = append(lines, f.after(3.4, t.dim(fmt.Sprintf("and %s more", plural(int64(more), "agent")))))
	}
	return lines
}

// medianClause says an agent's median response time, when it has one.
func medianClause(a AgentRank) string {
	if a.E2EP50Ms <= 0 {
		return ""
	}
	return FormatLatency(a.E2EP50Ms) + " median response"
}

func modelsSlide(f frame) []string {
	t, a := f.t, f.s.Agents
	lines := []string{t.dim("The models behind the voices"), ""}
	shown := 0
	for _, kind := range []string{"LLM", "REALTIME", "STT", "TTS"} {
		m, ok := a.TopModel(kind)
		if !ok {
			continue
		}
		at := 0.5 + 0.4*float64(shown)
		lines = append(lines, f.after(at,
			t.accent(fmt.Sprintf("%-10s", kind), span*float64(shown)/4)+
				t.text(fmt.Sprintf("%-36s", ansi.Truncate(modelName(m), 35, "…")))+
				t.dim(fmt.Sprintf("%14s", plural(m.Sessions, "session")))))
		shown++
	}
	if total := a.InputTokens + a.OutputTokens; total > 0 {
		lines = append(lines, "",
			t.BigFit(FormatCompact(f.counted(total)), f.width, f.shimmer()),
			"",
			t.bold("tokens")+t.dim(fmt.Sprintf("  ·  %s in, %s out", FormatCompact(a.InputTokens), FormatCompact(a.OutputTokens))),
			"")
		rate := a.CacheRate()
		lines = append(lines, f.after(2.2,
			t.dim("From cache  ")+t.Bar(rate*easeOut(progress(f.seconds, 2.2, 1.2)), 30, f.shimmer())+
				t.text("  "+FormatPercent(rate))))
	}
	if a.TTSCharacters > 0 {
		lines = append(lines, f.after(3.2, t.text(fmt.Sprintf("And your agents spoke %s characters aloud.", FormatCompact(a.TTSCharacters)))))
	}
	return lines
}

func personaSlide(f frame) []string {
	t, p := f.t, *f.s.Persona
	lines := []string{t.dim("All of which makes your project"), ""}
	// One word of the title to a line, so each can be as big as it fits.
	words := strings.Fields(p.Title)
	for i, word := range words {
		if i == 0 && strings.EqualFold(word, "the") && len(words) > 1 {
			lines = append(lines, f.after(0.6, t.bold("T H E")), "")
			continue
		}
		art := t.BigFit(word, f.width, f.shimmer()+0.2*float64(i))
		if f.seconds < 0.6+0.5*float64(i) {
			// As many empty rows as the word will take.
			art = strings.Repeat("\n", lipgloss.Height(art)-1)
		}
		lines = append(lines, art, "")
	}
	return append(lines, f.after(0.6+0.5*float64(len(words))+0.4, t.text(p.Reason)))
}

func outroSlide(f frame) []string {
	t, ss, a := f.t, f.s.Sessions, f.s.Agents
	lines := []string{t.BigFit("THATS A", f.width, f.shimmer()), "", t.BigFit("WRAP", f.width, f.shimmer()+0.25), ""}
	var items []tile
	if ss.Total > 0 {
		items = append(items, tile{sessionCount(ss), "sessions"}, tile{FormatDuration(ss.TotalSeconds), "live"})
	}
	if a.Turns > 0 {
		items = append(items, tile{FormatCompact(a.Turns), "turns"})
	}
	if e2e, ok := a.E2E(); ok {
		items = append(items, tile{FormatLatency(e2e.P50Ms), "median response"})
	}
	if len(items) > 0 {
		// Each tile is centered in its column, as the slide's lines are.
		const col = 18
		var top, bottom strings.Builder
		for i, it := range items {
			top.WriteString(lipgloss.PlaceHorizontal(col, lipgloss.Center, t.accent(it.value, span*float64(i)/float64(len(items)))))
			bottom.WriteString(lipgloss.PlaceHorizontal(col, lipgloss.Center, t.dim(it.label)))
		}
		lines = append(lines, f.after(0.8, top.String()), f.after(0.8, bottom.String()), "")
	}
	if p := f.s.Persona; p != nil {
		lines = append(lines, f.after(1.6, t.Gradient(p.Title, f.shimmer())), "")
	}
	return append(lines, f.after(2.4, t.dim("Press enter to leave with your card.")))
}

// rangeLength says how long a range is, in days, or in hours when it is
// shorter than two days.
func rangeLength(start, end time.Time) string {
	hours := end.Sub(start).Hours()
	if hours < 48 {
		return plural(int64(math.Max(math.Round(hours), 1)), "hour")
	}
	return plural(int64(math.Round(hours/24)), "day")
}

// bigCount renders shown, a count on its way up to target, for the block
// font: in full when target fits width at the font's larger size, and
// shortened otherwise. Choosing by target keeps the form from changing as the
// count rises.
func bigCount(target, shown int64, width int) string {
	if bigWidth(FormatCount(target), 2) <= width {
		return FormatCount(shown)
	}
	return FormatCompact(shown)
}

// pluralNoun is the noun for a count, without the count.
func pluralNoun(n int64, noun string) string {
	if n == 1 {
		return noun
	}
	return noun + "s"
}
