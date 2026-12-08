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
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/livekit/livekit-cli/v3/pkg/public/oapi"
)

func TestComputeSessions(t *testing.T) {
	s := Compute(fixtureInput())
	ss := s.Sessions

	require.Equal(t, "voice-support", s.Project)
	require.Equal(t, "UTC", s.TimeZone)
	require.Len(t, ss.Daily, 30, "one bucket for each day; the range excludes its end, a midnight")
	require.Equal(t, "2026-11-07", ss.Daily[0].Date)
	require.Equal(t, "2026-12-06", ss.Daily[29].Date)

	total := 0
	for _, d := range ss.Daily {
		total += d.Count
	}
	require.Equal(t, ss.Total, total, "every session is in a day")
	heat := 0
	for _, day := range ss.Heat {
		for _, n := range day {
			heat += n
		}
	}
	require.Equal(t, ss.Total, heat, "every session is in an hour of a weekday")

	require.Equal(t, 30, ss.ActiveDays)
	require.Equal(t, 30, ss.LongestStreak)
	require.Equal(t, 12, ss.Rooms)
	require.Equal(t, 4, ss.PeakParticipants)
	require.False(t, ss.Truncated)
	require.Zero(t, ss.ActiveNow)

	// 2026-11-11 is the first weekday whose index in the range is 4 mod 5:
	// seven sessions, and the first day with that many wins.
	require.Equal(t, &DayCount{Date: "2026-11-11", Count: 7}, ss.BusiestDay)
	require.Positive(t, ss.TotalSeconds)
	require.Greater(t, ss.TotalSeconds, ss.LongestSeconds)
	require.NotEmpty(t, ss.LongestRoom)
	require.NotEmpty(t, ss.BusiestWeekday)
	require.GreaterOrEqual(t, ss.BusiestHour, 9)
}

func TestComputeSessionsEdges(t *testing.T) {
	at := func(s string) *time.Time {
		v, err := time.Parse(time.RFC3339, s)
		require.NoError(t, err)
		return &v
	}
	newYork, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)

	in := Input{
		ProjectID: "p_1",
		Start:     *at("2026-11-01T00:00:00Z"),
		End:       *at("2026-11-08T00:00:00Z"),
		Location:  newYork,
		Truncated: true,
		Sessions: []oapi.LivekitPublicapiAnalyticsV1Session{
			// 03:30 UTC on Monday the 2nd is 22:30 on Sunday the 1st in New York.
			{SessionId: ptr("RM_1"), RoomName: ptr("a\x1b[31m room\n"), StartedAt: at("2026-11-02T03:30:00Z"), EndedAt: at("2026-11-02T04:00:00Z"), NumParticipants: ptr(int32(3))},
			// Still active: it counts up to its last activity.
			{SessionId: ptr("RM_2"), RoomName: ptr("b"), StartedAt: at("2026-11-04T15:00:00Z"), LastActive: at("2026-11-04T17:00:00Z"), Status: ptr(oapi.SESSIONSTATUSACTIVE)},
			// An end before the start adds no time.
			{SessionId: ptr("RM_3"), RoomName: ptr("b"), StartedAt: at("2026-11-05T15:00:00Z"), EndedAt: at("2026-11-05T14:00:00Z")},
			// No start: counted, but in no day or hour.
			{SessionId: ptr("RM_4")},
		},
	}
	ss := Compute(in).Sessions

	require.Equal(t, 4, ss.Total)
	require.True(t, ss.Truncated)
	require.Equal(t, 1, ss.ActiveNow)
	require.Equal(t, 2, ss.Rooms)
	// The range starts at 20:00 on October 31 in New York, and ends at 19:00
	// on November 7.
	require.Equal(t, "2026-10-31", ss.Daily[0].Date)
	require.Equal(t, "2026-11-07", ss.Daily[len(ss.Daily)-1].Date)
	require.Equal(t, 1, ss.Heat[6][22], "Sunday at 10 PM, in New York")
	require.Equal(t, 1, ss.Heat[2][10], "Wednesday at 10 AM, in New York")
	require.Equal(t, 3, ss.ActiveDays)
	require.Equal(t, 2, ss.LongestStreak, "the 4th and the 5th")
	require.Equal(t, 30*60+2*3600.0, ss.TotalSeconds)
	require.Equal(t, 2*3600.0, ss.LongestSeconds)
	require.Equal(t, "RM_2", ss.LongestID)
	require.Equal(t, "a[31m room", ss.PeakRoom, "a room name is printed on one line, without its control characters")
}

func TestComputeAgents(t *testing.T) {
	a := Compute(fixtureInput()).Agents

	require.EqualValues(t, 86, a.Sessions)
	require.EqualValues(t, 48201, a.Turns)
	require.InDelta(t, 0.0646, a.InterruptionRate(), 0.0001)
	require.InDelta(t, 0.41, a.CacheRate(), 0.0001)

	keys := []string{}
	for _, l := range a.Latencies {
		keys = append(keys, l.Key)
	}
	require.Equal(t, []string{"e2eLatency", "llmTtft", "ttsTtfb", "toolDuration"}, keys, "only the latencies with measurements")
	e2e, ok := a.E2E()
	require.True(t, ok)
	require.Equal(t, 1240.0, e2e.P50Ms)

	// An agent's deployments are added together, and its latency is that of
	// the deployment with the most measurements.
	require.Equal(t, []AgentRank{
		{Name: "support", ID: "CA_1", Sessions: 52, Turns: 27000, E2EP50Ms: 1200},
		{Name: "billing", ID: "CA_2", Sessions: 30, Turns: 19000},
		{Name: "self-hosted", Sessions: 4, Turns: 2201},
	}, a.TopAgents)

	models := []string{}
	for _, m := range a.TopModels {
		models = append(models, m.Kind+" "+m.Model)
	}
	require.Equal(t, []string{"LLM gpt-4.1", "LLM gpt-4.1-mini", "STT nova-3", "TTS sonic-3"}, models)
	top, ok := a.TopModel("LLM")
	require.True(t, ok)
	require.Equal(t, "gpt-4.1", top.Model)
	_, ok = a.TopModel("REALTIME")
	require.False(t, ok)
}

func TestComputeEmpty(t *testing.T) {
	s := Compute(Input{ProjectID: "p_1", Start: fixtureStart, End: fixtureEnd, Location: time.UTC})
	require.True(t, s.Empty())
	require.Nil(t, s.Persona)
	require.Equal(t, -1, s.Sessions.BusiestHour)
	require.Nil(t, s.Sessions.BusiestDay)

	// --json prints lists as lists, never null.
	raw, err := json.Marshal(s)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "null")
	require.Contains(t, string(raw), `"topAgents":[]`)
}

func TestPersona(t *testing.T) {
	base := func() Stats { return Compute(fixtureInput()) }
	title := func(change func(*Stats)) string {
		s := base()
		change(&s)
		return persona(s).Title
	}

	require.Equal(t, "The Deep Talker", title(func(*Stats) {}), "the fixture: 560 turns a session")
	require.Equal(t, "The Quick Draw", title(func(s *Stats) { s.Agents.Latencies[0].P50Ms = 640 }))
	require.Equal(t, "The Night Owl", title(func(s *Stats) { s.Sessions.BusiestHour = 2 }))
	require.Equal(t, "The Early Bird", title(func(s *Stats) { s.Sessions.BusiestHour = 6 }))
	require.Equal(t, "The Lively Debater", title(func(s *Stats) { s.Agents.Interruptions = s.Agents.Turns / 2 }))
	require.Equal(t, "The Always On", title(func(s *Stats) { s.Agents.Turns, s.Agents.Interruptions = 100, 0 }))
	require.Equal(t, "The Steady Hand", title(func(s *Stats) {
		s.Agents = AgentStats{}
		s.Sessions.LongestStreak = 3
	}))
	require.Equal(t, "The Quiet Builder", title(func(s *Stats) {
		s.Sessions = SessionStats{BusiestHour: -1}
		s.Agents = AgentStats{Sessions: 1}
	}))
}

func TestFormat(t *testing.T) {
	require.Equal(t, "0", FormatCount(0))
	require.Equal(t, "999", FormatCount(999))
	require.Equal(t, "1,000", FormatCount(1000))
	require.Equal(t, "12,345,678", FormatCount(12345678))

	require.Equal(t, "9,999", FormatCompact(9999))
	require.Equal(t, "10K", FormatCompact(10000))
	require.Equal(t, "48.2K", FormatCompact(48201))
	require.Equal(t, "1M", FormatCompact(999_950))
	require.Equal(t, "12.4M", FormatCompact(12_400_000))
	require.Equal(t, "124M", FormatCompact(124_000_000))
	require.Equal(t, "1B", FormatCompact(999_950_000))

	require.Equal(t, "820ms", FormatLatency(820))
	require.Equal(t, "1.00s", FormatLatency(999.6))
	require.Equal(t, "1.24s", FormatLatency(1240))

	require.Equal(t, "41s", FormatDuration(41))
	require.Equal(t, "3m 5s", FormatDuration(185))
	require.Equal(t, "2h 14m", FormatDuration(2*3600+14*60+20))
	require.Equal(t, "1,204h", FormatDuration(1204*3600+59))

	require.Equal(t, "0%", FormatPercent(0))
	require.Equal(t, "6.5%", FormatPercent(0.0646))
	require.Equal(t, "41%", FormatPercent(0.41))
	require.Equal(t, "100%", FormatPercent(1))

	require.Equal(t, "12 AM", FormatHour(0))
	require.Equal(t, "11 AM", FormatHour(11))
	require.Equal(t, "12 PM", FormatHour(12))
	require.Equal(t, "11 PM", FormatHour(23))

	require.Equal(t, "Wed, Nov 11", FormatDay("2026-11-11"))
	require.Equal(t, "soon", FormatDay("soon"))

	require.Equal(t, "Nov 7 – Dec 6, 2026", FormatRange(fixtureStart, fixtureEnd, time.UTC))
	require.Equal(t, "Dec 20, 2026 – Jan 3, 2027", FormatRange(fixtureStart.AddDate(0, 1, 13), fixtureEnd.AddDate(0, 0, 28), time.UTC))
	require.Equal(t, "Nov 7, 2026", FormatRange(fixtureStart, fixtureStart.Add(6*time.Hour), time.UTC))
}

// plainLines strips the styling from what was drawn and splits it into lines.
func plainLines(s string) []string {
	return strings.Split(ansi.Strip(s), "\n")
}

func TestCard(t *testing.T) {
	s := Compute(fixtureInput())
	card := Card(s, NewTheme(true), time.UTC)
	lines := plainLines(card)

	for _, line := range lines {
		require.Equal(t, cardWidth+8, lipgloss.Width(line), "every line of the card is as wide as its frame: %q", line)
	}
	text := strings.Join(lines, "\n")
	for _, want := range []string{
		"L I V E K I T   W R A P P E D",
		"voice-support · Nov 7 – Dec 6, 2026",
		"Busiest day      Wed, Nov 11 · 7 sessions",
		"Longest streak   30 days · active on 30 of 30",
		"Agent sessions   86",
		"Turns            48,201 · 6.5% interrupted",
		"Response time    1.24s median · 2.31s p95",
		"Top agent        support · 52 sessions",
		"Top LLM          openai / gpt-4.1 ",
		"Top STT          deepgram / nova-3",
		"Top TTS          cartesia / sonic-3",
		"Tokens           12.4M in · 3.1M out · 41% cached",
		"The Deep Talker",
	} {
		require.Contains(t, text, want)
	}
	require.NotContains(t, text, "Top realtime")

	// A light theme draws the same card in other colors.
	require.Equal(t, lines, plainLines(Card(s, NewTheme(false), time.UTC)))
	require.NotEqual(t, card, Card(s, NewTheme(false), time.UTC))
}

func TestCardWithoutAgents(t *testing.T) {
	in := fixtureInput()
	in.Insights = oapi.LivekitPublicapiAnalyticsV1AgentInsightsGetResponse{}
	in.Truncated = true
	in.Project = ""
	text := ansi.Strip(Card(Compute(in), NewTheme(true), time.UTC))

	require.Contains(t, text, "p_1 · Nov 7", "the project's ID stands in for a name the cache lacks")
	require.Contains(t, text, "110+ ")
	require.Contains(t, text, "Only the newest 110 sessions of the range were read.")
	require.NotContains(t, text, "AGENTS")
}

func TestCardLongNames(t *testing.T) {
	in := fixtureInput()
	long := strings.Repeat("an-agent-with-a-long-name-", 8)
	in.Project = long
	(*in.Insights.Agents)[0].AgentName = &long
	(*in.Insights.Models)[2].Model = &long
	for i := range in.Sessions {
		in.Sessions[i].RoomName = &long
	}
	for _, line := range plainLines(Card(Compute(in), NewTheme(true), time.UTC)) {
		require.Equal(t, cardWidth+8, lipgloss.Width(line), "a long name is cut, not wrapped: %q", line)
	}
}

func TestSlidesFor(t *testing.T) {
	names := func(s Stats) []string {
		var out []string
		for _, sl := range slidesFor(s) {
			out = append(out, sl.name)
		}
		return out
	}
	require.Equal(t, []string{"intro", "sessions", "rhythm", "turns", "speed", "agents", "models", "persona", "outro"},
		names(Compute(fixtureInput())))

	noAgents := fixtureInput()
	noAgents.Insights = oapi.LivekitPublicapiAnalyticsV1AgentInsightsGetResponse{}
	require.Equal(t, []string{"intro", "sessions", "rhythm", "persona", "outro"}, names(Compute(noAgents)))

	noSessions := fixtureInput()
	noSessions.Sessions = nil
	require.Equal(t, []string{"intro", "turns", "speed", "agents", "models", "persona", "outro"}, names(Compute(noSessions)))
}

// loaded is a loader that returns in's numbers at once.
func loaded(in Input) Loader {
	return func(context.Context, func(string, float64), func(*Player)) (Loaded, error) {
		return Loaded{Stats: Compute(in)}, nil
	}
}

// showAt returns a show in a terminal of a size, past its splash and
// playing in's numbers.
func showAt(in Input, width, height int) *Show {
	m := NewShow(NewTheme(true), time.UTC, loaded(in))
	m.pending = &Loaded{Stats: Compute(in)}
	m.begin()
	m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	return m
}

// TestShowFillsTheScreen draws every slide, at several moments and sizes,
// and checks that each frame is exactly the terminal: a line too long would
// wrap, and a row too many would scroll the screen.
func TestShowFillsTheScreen(t *testing.T) {
	long := strings.Repeat("a-name-that-goes-on-", 12)
	longNames := fixtureInput()
	longNames.Project = long
	for i := range *longNames.Insights.Agents {
		(*longNames.Insights.Agents)[i].AgentName = ptr(long + string(rune('a'+i)))
	}
	for i := range *longNames.Insights.Models {
		(*longNames.Insights.Models)[i].Model = &long
	}
	big := fixtureInput()
	big.Insights.Summary.Turns = ptr("987654321012")
	big.Insights.Summary.InputTokens = ptr("987654321012345")
	big.Truncated = true

	for name, in := range map[string]Input{"fixture": fixtureInput(), "long names": longNames, "big numbers": big} {
		for _, size := range [][2]int{{MinWidth, MinHeight}, {80, 24}, {100, 30}, {203, 61}} {
			m := showAt(in, size[0], size[1])
			for mode := range backdropModes {
				m.backdrop = mode
				for i, sl := range m.slides {
					for _, seconds := range []float64{0, 0.7, 1.9, 3.3, 20} {
						m.index, m.seconds, m.running = i, seconds, seconds+float64(i)
						m.advanceBackdrop()
						lines := plainLines(m.render())
						require.Len(t, lines, size[1], "%s: slide %s at %vs in %v, backdrop %d", name, sl.name, seconds, size, mode)
						for row, line := range lines {
							require.LessOrEqual(t, lipgloss.Width(line), size[0], "%s: slide %s at %vs in %v, backdrop %d, row %d: %q", name, sl.name, seconds, size, mode, row, line)
						}
					}
				}
			}
		}
	}
}

func TestShowSlideText(t *testing.T) {
	m := showAt(fixtureInput(), 100, 30)
	text := func(name string) string {
		for i, sl := range m.slides {
			if sl.name == name {
				m.index, m.seconds = i, 30
				return ansi.Strip(m.render())
			}
		}
		t.Fatalf("no slide %q", name)
		return ""
	}

	require.Contains(t, text("intro"), "voice-support · Nov 7 – Dec 6, 2026")
	sessions := text("sessions")
	require.Contains(t, sessions, "In 30 days, your project ran")
	require.Contains(t, sessions, "308 participants  ·  12 rooms")
	require.Contains(t, text("rhythm"), "Busiest day: Wed, Nov 11, with 7 sessions")
	turns := text("turns")
	require.Contains(t, turns, "turns across 86 agent sessions")
	require.Contains(t, turns, "6.5%")
	speed := text("speed")
	require.Contains(t, speed, "median response time")
	require.Regexp(t, `LLM first token +[█▒─]+ +420ms +p95 980ms`, speed)
	agents := text("agents")
	require.Contains(t, agents, "★  support  ★")
	require.Regexp(t, `2  billing +\S+ +30`, agents)
	models := text("models")
	require.Regexp(t, `LLM +openai / gpt-4\.1 +66 sessions`, models)
	require.Contains(t, models, "12.4M in, 3.1M out")
	require.Contains(t, text("persona"), "Your agents take 560 turns in a session, on average.")
	require.Contains(t, text("outro"), "Press enter to leave with your card.")
}

func TestShowTooSmall(t *testing.T) {
	m := showAt(fixtureInput(), 60, 20)
	text := ansi.Strip(m.render())
	require.Contains(t, text, "The show needs 76 columns by 24 rows.")
	require.Contains(t, text, "This terminal is 60 by 20.")
	for _, line := range plainLines(m.render()) {
		require.LessOrEqual(t, lipgloss.Width(line), 60)
	}
	// Nothing to draw before the terminal says how big it is.
	require.Empty(t, NewShow(NewTheme(true), time.UTC, loaded(fixtureInput())).render())
}

func key(code rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: code} }

// isQuit reports whether a command is the one that ends the program.
func isQuit(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

func TestShowKeys(t *testing.T) {
	m := showAt(fixtureInput(), 100, 30)
	last := len(m.slides) - 1
	press := func(msg tea.KeyPressMsg) tea.Cmd {
		_, cmd := m.Update(msg)
		return cmd
	}

	press(key(tea.KeyLeft))
	require.Equal(t, 0, m.index, "there is no slide before the first")
	press(key(tea.KeyRight))
	require.Equal(t, 1, m.index)
	m.seconds = 3
	press(key(tea.KeyEnter))
	require.Equal(t, 2, m.index)
	require.Zero(t, m.seconds, "a slide starts from its beginning")
	press(key(tea.KeyLeft))
	require.Equal(t, 1, m.index)

	press(key(tea.KeySpace))
	require.True(t, m.paused)
	require.Contains(t, ansi.Strip(m.render()), "paused")
	press(key(tea.KeyRight))
	require.True(t, m.paused, "stepping keeps the pause")
	press(key(tea.KeySpace))
	require.False(t, m.paused)

	press(key(tea.KeyEnd))
	require.Equal(t, last, m.index)
	press(key(tea.KeyRight))
	require.Equal(t, last, m.index, "there is no slide after the last")
	press(tea.KeyPressMsg{Code: 'r', Text: "r"})
	require.Equal(t, 0, m.index)

	require.False(t, isQuit(press(key(tea.KeyEnter))), "enter moves on until the last slide")
	m.goTo(last)
	require.True(t, isQuit(press(key(tea.KeyEnter))))
	require.True(t, isQuit(press(tea.KeyPressMsg{Code: 'q', Text: "q"})))
	require.True(t, isQuit(press(key(tea.KeyEscape))))
	require.True(t, isQuit(press(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})))
	require.True(t, m.View().AltScreen)
}

// backdropAt draws the backdrop alone, as plain text, at a moment.
func backdropAt(m *Show, running float64, surge bool) []string {
	m.running = running
	return plainLines(m.drawBackdrop(m.width, m.height-chromeRows, surge))
}

func TestBackdropKey(t *testing.T) {
	m := showAt(fixtureInput(), 100, 30)
	require.Equal(t, backdropWaves, m.backdrop, "the show opens on the waveforms")
	press := func() { m.Update(tea.KeyPressMsg{Code: 'b', Text: "b"}) }
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	// play sends frames for a second, and returns the backdrop after it.
	play := func() string {
		for range 30 {
			now = now.Add(time.Second / 30)
			m.Update(tickMsg(now))
		}
		return strings.Join(backdropAt(m, m.running, false), "")
	}

	require.Regexp(t, `[\x{2801}-\x{28FF}]`, play())

	press()
	require.Equal(t, backdropSignals, m.backdrop)
	require.Empty(t, strings.TrimSpace(strings.Join(backdropAt(m, 0, false), "")), "no signals before their first frame")
	require.Regexp(t, `■`, play())
	require.Regexp(t, `[━┃─│]`, play())

	press()
	require.Equal(t, backdropStars, m.backdrop)
	stars := play()
	require.Contains(t, stars, "·")
	require.NotRegexp(t, `[━┃─│■]`, stars)

	press()
	require.Equal(t, backdropWaves, m.backdrop, "and comes back around")
	require.Contains(t, ansi.Strip(m.render()), "b backdrop")
}

func TestJoint(t *testing.T) {
	require.Equal(t, shapeAcross, joint(1, 0, 1, 0))
	require.Equal(t, shapeUpright, joint(0, -1, 0, -1))
	// Heading right, then down: the line comes in by the left and leaves
	// by the bottom.
	require.Equal(t, shapeLeftDown, joint(1, 0, 0, 1))
	require.Equal(t, shapeLeftUp, joint(1, 0, 0, -1))
	require.Equal(t, shapeRightDown, joint(-1, 0, 0, 1))
	require.Equal(t, shapeRightUp, joint(-1, 0, 0, -1))
	// Heading up, then left: in by the bottom, out by the left.
	require.Equal(t, shapeLeftDown, joint(0, -1, -1, 0))
	require.Equal(t, shapeRightDown, joint(0, -1, 1, 0))
	require.Equal(t, shapeLeftUp, joint(0, 1, -1, 0))
	require.Equal(t, shapeRightUp, joint(0, 1, 1, 0))
}

// TestSignals plays the data feeds for a while and checks how they move:
// along the cardinal directions, one cell at a time, turning now and then,
// and leaving a trail that fades away.
func TestSignals(t *testing.T) {
	const width, rows = 100, 26
	var s signals
	s.advance(width, rows, 0, false)
	require.Len(t, s.feeds, width*rows/signalArea, "sparse: a signal to every few hundred cells")

	turns, steps := 0, 0
	headings := map[[2]int]bool{}
	for frame := 1; frame <= 30*40; frame++ {
		before := append([]feed(nil), s.feeds...)
		s.advance(width, rows, float64(frame)/30, false)
		for i, f := range s.feeds {
			require.True(t, f.x >= 0 && f.x < width && f.y >= 0 && f.y < rows)
			require.Equal(t, 1, abs(f.dx)+abs(f.dy), "a signal heads up, down, left or right")
			headings[[2]int{f.dx, f.dy}] = true
			if f.tint == before[i].tint && (f.x != before[i].x || f.y != before[i].y) {
				steps++
				if f.dx != before[i].dx || f.dy != before[i].dy {
					turns++
				}
			}
		}
	}
	require.Len(t, headings, 4)
	require.Greater(t, turns, 20, "the signals turn")
	require.Less(t, turns*4, steps, "but mostly they run straight")

	// What is on the screen: a head for each signal, and line behind it.
	cells := make([][]string, rows)
	for y := range cells {
		cells[y] = make([]string, width)
	}
	s.draw(cells, NewTheme(true), 40)
	drawn := map[string]int{}
	for _, row := range cells {
		for _, c := range row {
			if c != "" {
				drawn[ansi.Strip(c)]++
			}
		}
	}
	require.LessOrEqual(t, drawn["■"], len(s.feeds))
	require.Positive(t, drawn["■"])
	require.Positive(t, drawn["━"]+drawn["┃"], "the newest trail is heavy")
	require.Positive(t, drawn["─"]+drawn["│"], "then light")
	require.Positive(t, drawn["╌"]+drawn["╎"], "then dashed")
	lines := 0
	for _, n := range drawn {
		lines += n
	}
	require.Less(t, lines, width*rows/6, "and it stays sparse")

	// Left alone, every trail fades away.
	for y := range cells {
		cells[y] = make([]string, width)
	}
	s.feeds = nil
	s.draw(cells, NewTheme(true), 40+traceSeconds+0.1)
	for _, row := range cells {
		for _, c := range row {
			require.Empty(t, c)
		}
	}

	// More signals behind a slide that surges, and the same show twice.
	var a, b signals
	for frame := range 90 {
		a.advance(width, rows, float64(frame)/30, true)
		b.advance(width, rows, float64(frame)/30, true)
	}
	require.Len(t, a.feeds, width*rows/signalSurgeArea)
	require.Equal(t, a.feeds, b.feeds)
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// TestWaves checks the waveforms: brighter and fuller at the bottom than at
// the top, and changing over time.
func TestWaves(t *testing.T) {
	m := showAt(fixtureInput(), 120, 40)
	m.backdrop = backdropWaves
	dots := func(line string) int {
		n := 0
		for _, r := range line {
			if r > 0x2800 && r <= 0x28FF {
				for bits := r - 0x2800; bits != 0; bits &= bits - 1 {
					n++
				}
			}
		}
		return n
	}
	lines := backdropAt(m, 10, false)
	require.Zero(t, dots(lines[0]), "the top of the screen is dark")
	require.Greater(t, dots(lines[len(lines)-1]), dots(lines[len(lines)/2]), "and the waves are fullest at their foot")
	require.Greater(t, dots(lines[len(lines)-1]), 120*4, "where most of the dots are on")
	require.Regexp(t, `[▪◆•✦]`, strings.Join(lines, ""), "the mound has its marks")
	require.NotEqual(t, lines, backdropAt(m, 14, false), "the waves move")
	require.Equal(t, lines, backdropAt(m, 10, false))
}

func TestShowMovesOnByItself(t *testing.T) {
	m := showAt(fixtureInput(), 100, 30)
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	// frames sends a frame every 100ms for a length of time.
	frames := func(length time.Duration) {
		for end := now.Add(length); now.Before(end); {
			now = now.Add(100 * time.Millisecond)
			m.Update(tickMsg(now))
		}
	}

	frames(4900 * time.Millisecond)
	require.Equal(t, 0, m.index, "the intro stays for five seconds")
	frames(300 * time.Millisecond)
	require.Equal(t, 1, m.index)

	m.Update(key(tea.KeySpace))
	frames(20 * time.Second)
	require.Equal(t, 1, m.index, "a paused show stays where it is")
	require.Greater(t, m.running, 20.0, "and what never stops keeps moving")
	m.Update(key(tea.KeySpace))

	// A frame that comes late doesn't skip ahead.
	m.goTo(0)
	now = now.Add(time.Hour)
	m.Update(tickMsg(now))
	require.Equal(t, 0, m.index)

	frames(10 * time.Minute)
	require.Equal(t, len(m.slides)-1, m.index, "the show ends on its last slide, and stays")
}

// frames sends a show a frame every 100ms for a length of time, from a
// clock that it moves on.
func frames(m *Show, now *time.Time, length time.Duration) tea.Cmd {
	var last tea.Cmd
	for end := now.Add(length); now.Before(end); {
		*now = now.Add(100 * time.Millisecond)
		_, last = m.Update(tickMsg(*now))
	}
	return last
}

func TestSplash(t *testing.T) {
	m := NewShow(NewTheme(true), time.UTC, loaded(fixtureInput()))
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	text := ansi.Strip(m.render())
	require.Contains(t, text, "LiveKit Wrapped")
	require.Contains(t, text, "Starting up…")
	require.Contains(t, text, "  0%")
	// The mark: the L and the chevron, each cell two rows tall and four wide.
	require.Contains(t, text, "│   ████            ▒▒▒▒   │")
	require.Contains(t, text, "│   ████    ▒▒▒▒           │")
	require.Contains(t, text, "│   ████████████    ▒▒▒▒   │")
	require.NotContains(t, text, "← → move", "the slides' keys aren't the splash's")
	lines := plainLines(m.render())
	require.Len(t, lines, 30)
	for _, line := range lines {
		require.LessOrEqual(t, lipgloss.Width(line), 100)
	}

	// The bar follows the loader's reports, and never goes back.
	m.Update(progressMsg{"Reading your sessions", 0.5})
	frames(m, &now, time.Second)
	require.InDelta(t, 0.5, m.bar, 0.01)
	require.Contains(t, ansi.Strip(m.render()), "Reading your sessions…")
	require.Contains(t, ansi.Strip(m.render()), " 50%")
	m.Update(progressMsg{"Reading your agents' insights", 0.3})
	frames(m, &now, 500*time.Millisecond)
	require.InDelta(t, 0.5, m.bar, 0.01)

	// The keys of the slides do nothing yet.
	m.Update(key(tea.KeyRight))
	m.Update(key(tea.KeySpace))
	require.True(t, m.loading)
	require.False(t, m.paused)
	_, ok := m.Loaded()
	require.False(t, ok)

	// Once the loader is done the bar fills, and the slides begin.
	m.Update(loadedMsg{loaded: Loaded{Stats: Compute(fixtureInput())}})
	require.True(t, m.loading, "not before the bar has filled")
	frames(m, &now, 600*time.Millisecond)
	require.False(t, m.loading)
	require.Equal(t, 0, m.index)
	require.Less(t, m.seconds, 0.5, "the first slide starts from its beginning")
	require.Contains(t, ansi.Strip(m.render()), "← → move")
	got, ok := m.Loaded()
	require.True(t, ok)
	require.Equal(t, 110, got.Stats.Sessions.Total)

	// On a tall terminal the mark is bigger.
	big := NewShow(NewTheme(true), time.UTC, loaded(fixtureInput()))
	big.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	require.Contains(t, ansi.Strip(big.render()), "██████                  ▒▒▒▒▒▒")
	// And at the smallest one the splash still fits.
	small := NewShow(NewTheme(true), time.UTC, loaded(fixtureInput()))
	small.Update(tea.WindowSizeMsg{Width: MinWidth, Height: MinHeight})
	require.Len(t, plainLines(small.render()), MinHeight)
	require.Contains(t, ansi.Strip(small.render()), "╰")
}

func TestSplashEndings(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	// A loader that fails ends the show with its error.
	failed := NewShow(NewTheme(true), time.UTC, nil)
	_, cmd := failed.Update(loadedMsg{err: errors.New("no such project")})
	require.True(t, isQuit(cmd))
	require.EqualError(t, failed.err, "no such project")

	// A range with nothing in it ends the show as the splash ends.
	empty := NewShow(NewTheme(true), time.UTC, nil)
	empty.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	empty.Update(loadedMsg{loaded: Loaded{Stats: Compute(Input{ProjectID: "p_1"})}})
	var quit tea.Cmd
	for quit == nil || !isQuit(quit) {
		quit = frames(empty, &now, 100*time.Millisecond)
		require.Less(t, empty.running, 5.0, "the show ends")
	}
	// A frame that was already on its way draws the splash, as before.
	frames(empty, &now, 300*time.Millisecond)
	require.Contains(t, ansi.Strip(empty.render()), "LiveKit Wrapped")
	got, ok := empty.Loaded()
	require.True(t, ok)
	require.True(t, got.Stats.Empty())

	// Leaving during the splash tells the loader to stop.
	left := NewShow(NewTheme(true), time.UTC, nil)
	cancelled := false
	left.cancel = func() { cancelled = true }
	_, cmd = left.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	require.True(t, isQuit(cmd))
	require.True(t, cancelled)
	require.True(t, left.Left())
	_, ok = left.Loaded()
	require.False(t, ok)

	// Leaving once the loader is done still hands back what it read, so
	// that its music can be stopped.
	done := NewShow(NewTheme(true), time.UTC, nil)
	done.Update(loadedMsg{loaded: Loaded{Stats: Compute(fixtureInput()), Notes: []string{"no music"}}})
	done.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	got, ok = done.Loaded()
	require.True(t, ok)
	require.Equal(t, []string{"no music"}, got.Notes)
}

// TestShowRuns plays the show as a program, without a terminal: the loader
// runs behind the splash and reports, the slides begin, and q leaves.
func TestShowRuns(t *testing.T) {
	reported := make(chan struct{})
	m := NewShow(NewTheme(true), time.UTC, func(ctx context.Context, report func(string, float64), _ func(*Player)) (Loaded, error) {
		report("Reading your sessions", 0.4)
		close(reported)
		return Loaded{Stats: Compute(fixtureInput())}, nil
	})
	in, keys := io.Pipe()
	var screen bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- m.Run(tea.WithInput(in), tea.WithOutput(&screen), tea.WithWindowSize(100, 30), tea.WithoutSignals())
	}()
	<-reported
	time.Sleep(time.Duration((splashSeconds + 1.2) * float64(time.Second)))
	_, err := keys.Write([]byte("q"))
	require.NoError(t, err)
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the show didn't end")
	}
	require.NotEmpty(t, screen.String())
	require.False(t, m.loading, "the slides began")
	require.False(t, m.Left())
	_, ok := m.Loaded()
	require.True(t, ok)

	// A loader's error is the show's.
	failing := NewShow(NewTheme(true), time.UTC, func(context.Context, func(string, float64), func(*Player)) (Loaded, error) {
		return Loaded{}, errors.New("no such project")
	})
	in, _ = io.Pipe()
	require.EqualError(t, failing.Run(tea.WithInput(in), tea.WithOutput(io.Discard), tea.WithWindowSize(100, 30), tea.WithoutSignals()), "no such project")
}
