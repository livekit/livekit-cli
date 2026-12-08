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

// Package wrapped is LiveKit Wrapped: the numbers of a project's sessions and
// agents over a range, and their show in a terminal.
package wrapped

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/livekit/livekit-cli/v3/pkg/public/oapi"
	"github.com/livekit/livekit-cli/v3/pkg/public/render"
	"github.com/livekit/livekit-cli/v3/pkg/util"
)

// Input is what Compute reads: a project's sessions and agent insights over
// one range.
type Input struct {
	// Project and ProjectID name the project. Project may be empty.
	Project, ProjectID string
	// Start and End are the range that both reads covered.
	Start, End time.Time
	// Sessions are the sessions that started in the range, in any order.
	Sessions []oapi.LivekitPublicapiAnalyticsV1Session
	// Truncated is true when the range holds more sessions than Sessions has:
	// the read stopped at its cap, and kept the newest.
	Truncated bool
	// Insights are the agent insights of the range.
	Insights oapi.LivekitPublicapiAnalyticsV1AgentInsightsGetResponse
	// Location is the time zone that days and hours are counted in.
	Location *time.Location
}

// Stats is a project's LiveKit Wrapped. --json prints it.
type Stats struct {
	Project   string    `json:"project,omitempty"`
	ProjectID string    `json:"projectId"`
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
	// TimeZone names the zone of the days and hours in Sessions.
	TimeZone string       `json:"timeZone"`
	Sessions SessionStats `json:"sessions"`
	Agents   AgentStats   `json:"agents"`
	// Persona is absent when the range has no sessions and no agent data.
	Persona *Persona `json:"persona,omitempty"`
}

// SessionStats are the numbers from a project's sessions.
type SessionStats struct {
	// Total is the number of sessions read. With Truncated, the range holds
	// more, and every other number here is of the newest Total sessions.
	Total     int  `json:"total"`
	Truncated bool `json:"truncated"`
	// ActiveNow is how many of them were still active when they were read.
	ActiveNow int `json:"activeNow"`
	Rooms     int `json:"rooms"`
	// Participants adds up the participants of each session, so somebody who
	// joined two sessions counts twice.
	Participants     int    `json:"participants"`
	PeakParticipants int    `json:"peakParticipants"`
	PeakRoom         string `json:"peakRoom,omitempty"`
	// TotalSeconds adds up how long each session lasted. A session that is
	// still active counts up to its last activity.
	TotalSeconds   float64 `json:"totalSeconds"`
	LongestSeconds float64 `json:"longestSeconds"`
	LongestRoom    string  `json:"longestRoom,omitempty"`
	LongestID      string  `json:"longestSessionId,omitempty"`
	// Daily has one count for each day of the range, oldest first.
	Daily []DayCount `json:"daily"`
	// ActiveDays is how many days had a session, and LongestStreak the most
	// of them in a row.
	ActiveDays    int `json:"activeDays"`
	LongestStreak int `json:"longestStreak"`
	// BusiestDay is nil when there are no sessions.
	BusiestDay *DayCount `json:"busiestDay,omitempty"`
	// Heat counts the sessions that started in each hour of each day of the
	// week: Heat[0] is Monday, and Heat[0][15] is Monday from 3 PM to 4 PM.
	Heat [7][24]int `json:"heat"`
	// BusiestWeekday and BusiestHour are the fullest cell of Heat. They are
	// empty and -1 when there are no sessions.
	BusiestWeekday string `json:"busiestWeekday,omitempty"`
	BusiestHour    int    `json:"busiestHour"`
}

// DayCount is the number of sessions that started on one day.
type DayCount struct {
	// Date is the day, as YYYY-MM-DD.
	Date  string `json:"date"`
	Count int    `json:"count"`
}

// AgentStats are the numbers from a project's agent insights.
type AgentStats struct {
	Sessions          int64 `json:"sessions"`
	Turns             int64 `json:"turns"`
	Interruptions     int64 `json:"interruptions"`
	InputTokens       int64 `json:"inputTokens"`
	OutputTokens      int64 `json:"outputTokens"`
	CachedInputTokens int64 `json:"cachedInputTokens"`
	TTSCharacters     int64 `json:"ttsCharacters"`
	// Latencies are the latencies that have measurements.
	Latencies []Latency `json:"latencies"`
	// TopAgents are the agents, busiest first. An agent's deployments are
	// added together.
	TopAgents []AgentRank `json:"topAgents"`
	// TopModels are the models the agents used, in the order LLM, realtime,
	// STT, TTS, and the most used first within each kind.
	TopModels []ModelRank `json:"topModels"`
}

// Latency is one latency of the agents, in milliseconds.
type Latency struct {
	// Key is the API's name for the latency, such as e2eLatency.
	Key   string  `json:"key"`
	Name  string  `json:"name"`
	P50Ms float64 `json:"p50Ms"`
	P95Ms float64 `json:"p95Ms"`
	P99Ms float64 `json:"p99Ms"`
	Count int64   `json:"count"`
}

// AgentRank is one agent in TopAgents.
type AgentRank struct {
	Name     string `json:"name"`
	ID       string `json:"id,omitempty"`
	Sessions int64  `json:"sessions"`
	Turns    int64  `json:"turns"`
	// E2EP50Ms is the median end-to-end latency of the agent's deployment
	// with the most measurements, or 0 when it has none.
	E2EP50Ms float64 `json:"e2eP50Ms,omitempty"`
}

// ModelRank is one model in TopModels.
type ModelRank struct {
	// Kind is LLM, REALTIME, STT or TTS.
	Kind     string `json:"kind"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model"`
	Sessions int64  `json:"sessions"`
	Requests int64  `json:"requests"`
}

// Persona is the title that Wrapped gives a project, and the number that
// earned it.
type Persona struct {
	Title  string `json:"title"`
	Reason string `json:"reason"`
}

// Empty reports whether the range has nothing to show.
func (s Stats) Empty() bool {
	a := s.Agents
	return s.Sessions.Total == 0 && a.Sessions == 0 && a.Turns == 0 && len(a.TopAgents) == 0 && len(a.TopModels) == 0
}

// E2E returns the end-to-end latency, if the agents measured it.
func (a AgentStats) E2E() (Latency, bool) {
	for _, l := range a.Latencies {
		if l.Key == "e2eLatency" {
			return l, true
		}
	}
	return Latency{}, false
}

// InterruptionRate is the share of turns that were interrupted, from 0 to 1.
func (a AgentStats) InterruptionRate() float64 {
	if a.Turns <= 0 {
		return 0
	}
	return min(1, float64(a.Interruptions)/float64(a.Turns))
}

// CacheRate is the share of input tokens that were read from a cache, from 0
// to 1.
func (a AgentStats) CacheRate() float64 {
	if a.InputTokens <= 0 {
		return 0
	}
	return min(1, float64(a.CachedInputTokens)/float64(a.InputTokens))
}

// weekdays names the rows of SessionStats.Heat.
var weekdays = [7]string{"Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"}

// maxDays caps SessionStats.Daily, for a range far longer than the API reads.
const maxDays = 366

// Compute works out a project's Wrapped.
func Compute(in Input) Stats {
	loc := in.Location
	if loc == nil {
		loc = time.Local
	}
	s := Stats{
		Project:   clean(in.Project),
		ProjectID: in.ProjectID,
		Start:     in.Start,
		End:       in.End,
		TimeZone:  loc.String(),
		Sessions:  sessionStats(in, loc),
		Agents:    agentStats(in.Insights),
	}
	if !s.Empty() {
		p := persona(s)
		s.Persona = &p
	}
	return s
}

func sessionStats(in Input, loc *time.Location) SessionStats {
	st := SessionStats{Total: len(in.Sessions), Truncated: in.Truncated, BusiestHour: -1, Daily: []DayCount{}}

	// One bucket for each day of the range. The range excludes its end, so a
	// range that ends at midnight doesn't reach into that day.
	const dateLayout = "2006-01-02"
	index := map[string]int{}
	if !in.Start.IsZero() && in.End.After(in.Start) {
		first := in.Start.In(loc)
		last := in.End.Add(-time.Nanosecond).In(loc)
		day := time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, loc)
		for ; !day.After(last) && len(st.Daily) < maxDays; day = day.AddDate(0, 0, 1) {
			index[day.Format(dateLayout)] = len(st.Daily)
			st.Daily = append(st.Daily, DayCount{Date: day.Format(dateLayout)})
		}
	}

	rooms := map[string]struct{}{}
	for _, sess := range in.Sessions {
		if util.Deref(sess.Status) == oapi.SESSIONSTATUSACTIVE {
			st.ActiveNow++
		}
		room := clean(util.Deref(sess.RoomName))
		if room != "" {
			rooms[room] = struct{}{}
		}
		if n := int(util.Deref(sess.NumParticipants)); n > 0 {
			st.Participants += n
			if n > st.PeakParticipants {
				st.PeakParticipants, st.PeakRoom = n, room
			}
		}
		if sess.StartedAt == nil || sess.StartedAt.IsZero() {
			continue
		}
		started := sess.StartedAt.In(loc)
		if i, ok := index[started.Format(dateLayout)]; ok {
			st.Daily[i].Count++
		}
		// time.Weekday starts the week on Sunday; Heat starts it on Monday.
		st.Heat[(int(started.Weekday())+6)%7][started.Hour()]++

		end := sess.EndedAt
		if end == nil || end.IsZero() {
			end = sess.LastActive
		}
		if end != nil && end.After(*sess.StartedAt) {
			d := end.Sub(*sess.StartedAt).Seconds()
			st.TotalSeconds += d
			if d > st.LongestSeconds {
				st.LongestSeconds, st.LongestRoom, st.LongestID = d, room, util.Deref(sess.SessionId)
			}
		}
	}
	st.Rooms = len(rooms)

	streak := 0
	for i, d := range st.Daily {
		if d.Count == 0 {
			streak = 0
			continue
		}
		st.ActiveDays++
		streak++
		st.LongestStreak = max(st.LongestStreak, streak)
		if st.BusiestDay == nil || d.Count > st.BusiestDay.Count {
			st.BusiestDay = &st.Daily[i]
		}
	}
	if st.BusiestDay != nil {
		// A copy, so the pointer doesn't alias Daily.
		busiest := *st.BusiestDay
		st.BusiestDay = &busiest
	}

	most := 0
	for d := range st.Heat {
		for h, n := range st.Heat[d] {
			if n > most {
				most, st.BusiestWeekday, st.BusiestHour = n, weekdays[d], h
			}
		}
	}
	return st
}

func agentStats(resp oapi.LivekitPublicapiAnalyticsV1AgentInsightsGetResponse) AgentStats {
	sum := util.Deref(resp.Summary)
	a := AgentStats{
		Sessions:          count(sum.Sessions),
		Turns:             count(sum.Turns),
		Interruptions:     count(sum.Interruptions),
		InputTokens:       count(sum.InputTokens),
		OutputTokens:      count(sum.OutputTokens),
		CachedInputTokens: count(sum.CachedInputTokens),
		TTSCharacters:     count(sum.TtsCharacters),
		Latencies:         []Latency{},
		TopAgents:         []AgentRank{},
		TopModels:         []ModelRank{},
	}
	for _, l := range []struct {
		key, name string
		stats     *oapi.LivekitPublicapiAnalyticsV1LatencyStats
	}{
		{"e2eLatency", "End-to-end", sum.E2eLatency},
		{"llmTtft", "LLM first token", sum.LlmTtft},
		{"ttsTtfb", "TTS first byte", sum.TtsTtfb},
		{"realtimeTtft", "Realtime first token", sum.RealtimeTtft},
		{"transcriptionDelay", "Transcription delay", sum.TranscriptionDelay},
		{"endOfUtteranceDelay", "End of utterance", sum.EndOfUtteranceDelay},
		{"toolDuration", "Tool calls", sum.ToolDuration},
	} {
		st := util.Deref(l.stats)
		if n := count(st.Count); n > 0 {
			a.Latencies = append(a.Latencies, Latency{
				Key: l.key, Name: l.name, Count: n,
				P50Ms: util.Deref(st.P50Ms), P95Ms: util.Deref(st.P95Ms), P99Ms: util.Deref(st.P99Ms),
			})
		}
	}

	// The API sends one item for each agent and deployment.
	type agentKey struct{ id, name string }
	byAgent := map[agentKey]*AgentRank{}
	measured := map[agentKey]int64{}
	for _, item := range util.Deref(resp.Agents) {
		key := agentKey{util.Deref(item.AgentId), clean(util.Deref(item.AgentName))}
		rank := byAgent[key]
		if rank == nil {
			name := key.name
			if name == "" {
				name = cmp.Or(key.id, "(unnamed agent)")
			}
			rank = &AgentRank{Name: name, ID: key.id}
			byAgent[key] = rank
		}
		rank.Sessions += count(item.Sessions)
		rank.Turns += count(item.Turns)
		e2e := util.Deref(item.E2eLatency)
		if n := count(e2e.Count); n > measured[key] {
			measured[key] = n
			rank.E2EP50Ms = util.Deref(e2e.P50Ms)
		}
	}
	for _, rank := range byAgent {
		a.TopAgents = append(a.TopAgents, *rank)
	}
	slices.SortFunc(a.TopAgents, func(x, y AgentRank) int {
		return cmp.Or(cmp.Compare(y.Sessions, x.Sessions), cmp.Compare(y.Turns, x.Turns),
			cmp.Compare(x.Name, y.Name), cmp.Compare(x.ID, y.ID))
	})

	for _, m := range util.Deref(resp.Models) {
		kind := strings.TrimPrefix(string(util.Deref(m.Component)), "MODEL_COMPONENT_")
		model := clean(util.Deref(m.Model))
		if kindOrder(kind) < 0 || model == "" {
			continue
		}
		a.TopModels = append(a.TopModels, ModelRank{
			Kind: kind, Provider: clean(util.Deref(m.Provider)), Model: model,
			Sessions: count(m.Sessions), Requests: count(m.Requests),
		})
	}
	slices.SortStableFunc(a.TopModels, func(x, y ModelRank) int {
		return cmp.Or(cmp.Compare(kindOrder(x.Kind), kindOrder(y.Kind)), cmp.Compare(y.Sessions, x.Sessions),
			cmp.Compare(y.Requests, x.Requests), cmp.Compare(x.Model, y.Model))
	})
	return a
}

// kindOrder orders the kinds of model, and is -1 for one Wrapped doesn't know.
func kindOrder(kind string) int {
	return slices.Index([]string{"LLM", "REALTIME", "STT", "TTS"}, kind)
}

// TopModel returns the most used model of a kind.
func (a AgentStats) TopModel(kind string) (ModelRank, bool) {
	for _, m := range a.TopModels {
		if m.Kind == kind {
			return m, true
		}
	}
	return ModelRank{}, false
}

// persona picks the title of a project from its numbers. The first rule that
// holds wins, so the order is from the rarest trait to the most common.
func persona(s Stats) Persona {
	a, ss := s.Agents, s.Sessions
	e2e, hasE2E := a.E2E()
	switch {
	case hasE2E && e2e.P50Ms < 800:
		return Persona{"The Quick Draw", fmt.Sprintf("Your agents answer in %s, at the median.", FormatLatency(e2e.P50Ms))}
	case ss.Total > 0 && ss.BusiestHour >= 0 && ss.BusiestHour < 5:
		return Persona{"The Night Owl", fmt.Sprintf("Your busiest hour starts at %s.", FormatHour(ss.BusiestHour))}
	case ss.Total > 0 && ss.BusiestHour >= 5 && ss.BusiestHour < 9:
		return Persona{"The Early Bird", fmt.Sprintf("Your busiest hour starts at %s.", FormatHour(ss.BusiestHour))}
	case a.Turns >= 20 && a.InterruptionRate() >= 0.25:
		return Persona{"The Lively Debater", fmt.Sprintf("People cut in on %s of your agents' turns.", FormatPercent(a.InterruptionRate()))}
	case a.Sessions > 0 && a.Turns/a.Sessions >= 20:
		return Persona{"The Deep Talker", fmt.Sprintf("Your agents take %d turns in a session, on average.", a.Turns/a.Sessions)}
	case len(ss.Daily) >= 7 && ss.LongestStreak == len(ss.Daily):
		return Persona{"The Always On", fmt.Sprintf("A session on every one of %d days.", len(ss.Daily))}
	case ss.PeakParticipants >= 10:
		return Persona{"The Crowd Pleaser", fmt.Sprintf("%d people in one session.", ss.PeakParticipants)}
	case a.InputTokens > 0 && a.CacheRate() >= 0.5:
		return Persona{"The Thrifty Thinker", fmt.Sprintf("%s of your input tokens came from a cache.", FormatPercent(a.CacheRate()))}
	case ss.Total > 0:
		return Persona{"The Steady Hand", fmt.Sprintf("%s sessions, one after another.", FormatCount(int64(ss.Total)))}
	default:
		return Persona{"The Quiet Builder", "Agents at work, and the sessions are still to come."}
	}
}

// count parses a 64-bit count, which the API sends as a decimal string. An
// absent, unreadable or negative one is 0.
func count(v *string) int64 {
	n, _ := strconv.ParseInt(util.Deref(v), 10, 64)
	return max(n, 0)
}

// clean makes a name that a customer chose safe to print on one line.
func clean(s string) string {
	return render.StripControls(strings.Join(strings.Fields(s), " "))
}

// FormatCount renders a count with a comma between each three digits.
func FormatCount(n int64) string {
	digits := strconv.FormatInt(n, 10)
	var b strings.Builder
	for i, d := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(d)
	}
	return b.String()
}

// FormatCompact renders a count in at most five characters, such as 9,312,
// 48.2K or 1.3M.
func FormatCompact(n int64) string {
	switch {
	case n < 10_000:
		return FormatCount(n)
	case n < 999_950:
		return trimZero(float64(n)/1e3) + "K"
	case n < 999_950_000:
		return trimZero(float64(n)/1e6) + "M"
	default:
		return trimZero(float64(n)/1e9) + "B"
	}
}

// trimZero renders v with one decimal, and without it when v has three
// digits or the decimal is zero.
func trimZero(v float64) string {
	if v >= 99.95 {
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
	return strings.TrimSuffix(strconv.FormatFloat(v, 'f', 1, 64), ".0")
}

// FormatLatency renders a latency: in milliseconds below a second, and in
// seconds from there.
func FormatLatency(ms float64) string {
	if ms < 999.5 {
		return fmt.Sprintf("%.0fms", ms)
	}
	return fmt.Sprintf("%.2fs", ms/1000)
}

// FormatDuration renders a length of time in its two largest units, such as
// 2h 14m, 3m 5s or 41s.
func FormatDuration(seconds float64) string {
	total := int64(seconds + 0.5)
	h, m, sec := total/3600, total%3600/60, total%60
	switch {
	case h >= 100:
		return FormatCount(h) + "h"
	case h > 0:
		return fmt.Sprintf("%dh %dm", h, m)
	case m > 0:
		return fmt.Sprintf("%dm %ds", m, sec)
	default:
		return fmt.Sprintf("%ds", sec)
	}
}

// FormatPercent renders a share from 0 to 1 as a percentage.
func FormatPercent(share float64) string {
	p := share * 100
	if p > 0 && p < 9.95 {
		return strings.TrimSuffix(strconv.FormatFloat(p, 'f', 1, 64), ".0") + "%"
	}
	return strconv.FormatFloat(p, 'f', 0, 64) + "%"
}

// FormatHour renders an hour of the day, from 0 to 23, as 12 AM to 11 PM.
func FormatHour(hour int) string {
	suffix := "AM"
	if hour >= 12 {
		suffix = "PM"
	}
	h := hour % 12
	if h == 0 {
		h = 12
	}
	return fmt.Sprintf("%d %s", h, suffix)
}

// FormatDay renders a DayCount's date, such as Tue, Nov 24. A date it can't
// read prints as it is.
func FormatDay(date string) string {
	t, err := time.Parse("2006-01-02", date)
	if err != nil {
		return date
	}
	return t.Format("Mon, Jan 2")
}

// FormatRange renders the range of a Wrapped in loc, such as
// Nov 7 – Dec 7, 2026. The range excludes its end, so one that ends at
// midnight names the day before.
func FormatRange(start, end time.Time, loc *time.Location) string {
	if start.IsZero() || end.IsZero() {
		return ""
	}
	a, b := start.In(loc), end.Add(-time.Nanosecond).In(loc)
	if b.Before(a) {
		b = a
	}
	switch {
	case a.Year() != b.Year():
		return a.Format("Jan 2, 2006") + " – " + b.Format("Jan 2, 2006")
	case a.YearDay() == b.YearDay():
		return a.Format("Jan 2, 2006")
	default:
		return a.Format("Jan 2") + " – " + b.Format("Jan 2, 2006")
	}
}
