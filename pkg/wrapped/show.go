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
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// The show is a Bubble Tea program on the alternate screen. It opens on a
// splash while a loader reads the numbers, then plays one slide at a time,
// each animating in, moving on by itself as a story does.

const (
	// MinWidth and MinHeight are the smallest terminal the show draws in.
	MinWidth, MinHeight = 76, 24
	// maxContentWidth is the widest a slide's lines get, however wide the
	// terminal is.
	maxContentWidth = 78
	// chromeRows are the rows around a slide: the progress bar and a gap
	// above it, and the spectrum and the keys below.
	chromeRows = 4
	frameRate  = 30
	// splashSeconds is the least time the splash shows, so that a fast read
	// doesn't make it flash by.
	splashSeconds = 1.6
	// minCreditWidth is the least room the last row gives the music's
	// credit: with less, the row leaves it out.
	minCreditWidth = 12
)

// Loaded is what a Loader hands the show.
type Loaded struct {
	Stats Stats
	// Notes are what went wrong without stopping the show, such as music
	// that couldn't be played. The show doesn't print them: its caller does,
	// once the terminal is its own again.
	Notes []string
}

// Loader reads what a show plays. It runs while the splash shows, and calls
// report to say what it is doing and how far along it is, from 0 to 1. A
// loader that has music calls play with its player as soon as it has one,
// and the show starts it there and then, over the splash: so a loader
// fetches its music first. The loader's caller stops the player. A loader
// calls neither after it has returned, and returns promptly when ctx is
// cancelled: the viewer left.
type Loader func(ctx context.Context, report func(stage string, share float64), play func(*Player)) (Loaded, error)

// tickMsg is one frame of the show's clock.
type tickMsg time.Time

func tick() tea.Cmd {
	return tea.Tick(time.Second/frameRate, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// progressMsg is a report from the loader, and loadedMsg its result.
type progressMsg struct {
	stage string
	share float64
}

type loadedMsg struct {
	loaded Loaded
	err    error
}

// playerMsg is the music, from the loader.
type playerMsg struct{ player *Player }

// Show is the Bubble Tea model of the show.
type Show struct {
	theme Theme
	loc   *time.Location

	// load reads what the show plays, and cancel tells it to stop. reports
	// carries its reports to the program.
	load    Loader
	cancel  context.CancelFunc
	reports chan tea.Msg
	// loading is true while the splash shows. stage is what the loader last
	// said it was doing; target is how far along it said it was, and bar
	// how far along the progress bar is, which follows target smoothly.
	loading     bool
	stage       string
	target, bar float64
	// pending is the loader's result, held until the splash has had its
	// time and the bar has filled. loaded is that result once the slides
	// play, and err the loader's error.
	pending *Loaded
	loaded  *Loaded
	err     error
	// left is true when the viewer left before the slides began.
	left bool

	stats  Stats
	slides []slide
	player *Player
	// index is the slide that is showing.
	index         int
	width, height int
	// last is the time of the last frame, and zero before the first.
	last time.Time
	// seconds is how long the slide has been showing, not counting pauses,
	// and running how long the show has, for what never stops moving.
	seconds, running float64
	paused           bool
	// backdrop is what moves behind the slides, and signals the state of
	// the data feeds.
	backdrop backdropMode
	signals  signals
	// levels is the spectrum of the music as the bottom row shows it: each
	// band jumps up with the music and falls back slowly.
	levels []float64
}

// NewShow returns a show that opens on the splash and runs load.
func NewShow(t Theme, loc *time.Location, load Loader) *Show {
	if loc == nil {
		loc = time.Local
	}
	return &Show{theme: t, loc: loc, load: load, loading: true, reports: make(chan tea.Msg, 16)}
}

// Run plays the show in the terminal until the viewer leaves it, and
// returns the loader's error, if it had one. opts are for tests, which have
// no terminal.
func (m *Show) Run(opts ...tea.ProgramOption) error {
	_, err := tea.NewProgram(m, opts...).Run()
	if m.cancel != nil {
		m.cancel()
	}
	if err != nil {
		return err
	}
	return m.err
}

// Loaded returns what the loader read, and false when the show ended before
// it had: the loader failed, or the viewer left during the splash.
func (m *Show) Loaded() (Loaded, bool) {
	switch {
	case m.loaded != nil:
		return *m.loaded, true
	case m.pending != nil:
		return *m.pending, true
	default:
		return Loaded{}, false
	}
}

func (m *Show) Init() tea.Cmd {
	if !m.loading {
		return tick()
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	run := func() tea.Msg {
		loaded, err := m.load(ctx, func(stage string, share float64) {
			// A report that finds the program behind is dropped: the next
			// one says where the loader is.
			select {
			case m.reports <- progressMsg{stage, share}:
			default:
			}
		}, func(p *Player) {
			// The music is not dropped, unless the viewer has left.
			select {
			case m.reports <- playerMsg{p}:
			case <-ctx.Done():
			}
		})
		// No report follows the loader's return, so nothing is left waiting
		// for one.
		close(m.reports)
		return loadedMsg{loaded, err}
	}
	return tea.Batch(tick(), run, m.nextReport())
}

// nextReport waits for the loader's next report.
func (m *Show) nextReport() tea.Cmd {
	return func() tea.Msg {
		if report, ok := <-m.reports; ok {
			return report
		}
		return nil
	}
}

func (m *Show) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case progressMsg:
		if m.loading && m.pending == nil {
			m.stage = msg.stage
			// The bar never goes back.
			m.target = max(m.target, min(max(msg.share, 0), 1))
		}
		return m, m.nextReport()
	case playerMsg:
		if m.player == nil && msg.player != nil {
			m.player = msg.player
			m.player.Start()
		}
		return m, m.nextReport()
	case loadedMsg:
		if msg.err != nil {
			m.err = msg.err
			return m, tea.Quit
		}
		m.pending = &msg.loaded
		m.target = 1
	case tickMsg:
		now := time.Time(msg)
		dt := 0.0
		if !m.last.IsZero() {
			// A frame that comes late, as after the terminal was suspended,
			// doesn't skip the show ahead.
			dt = min(max(now.Sub(m.last).Seconds(), 0), 0.25)
			m.running += dt
			if !m.paused && !m.loading {
				m.seconds += dt
			}
		}
		m.last = now
		m.advanceBackdrop()
		m.listen(dt)
		if m.loading {
			m.bar += (m.target - m.bar) * min(dt*7, 1)
			if m.pending != nil && m.running >= splashSeconds && m.bar > 0.995 {
				if m.begin() {
					return m, tea.Quit
				}
			}
			return m, tick()
		}
		if s := m.slides[m.index]; s.seconds > 0 && m.seconds >= s.seconds {
			m.goTo(m.index + 1)
		}
		return m, tick()
	case tea.KeyPressMsg:
		key := msg.String()
		switch key {
		case "q", "esc", "ctrl+c":
			m.left = m.loading
			if m.cancel != nil {
				m.cancel()
			}
			return m, tea.Quit
		case "b":
			m.backdrop = (m.backdrop + 1) % backdropModes
		case "m":
			if m.player != nil {
				m.player.ToggleMute()
			}
		}
		if m.loading {
			return m, nil
		}
		switch key {
		case "enter":
			if m.index == len(m.slides)-1 {
				return m, tea.Quit
			}
			m.goTo(m.index + 1)
		case "right", "l", "n", "down", "j", "tab":
			m.goTo(m.index + 1)
		case "left", "h", "p", "up", "k", "shift+tab":
			m.goTo(m.index - 1)
		case "space":
			m.paused = !m.paused
		case "r", "home", "g":
			m.goTo(0)
		case "end", "G":
			m.goTo(len(m.slides) - 1)
		}
	}
	return m, nil
}

// begin ends the splash: the slides play from the first. It returns true
// when there is nothing to play, and the show is over.
func (m *Show) begin() (over bool) {
	m.loaded, m.pending = m.pending, nil
	m.stats = m.loaded.Stats
	if m.stats.Empty() {
		// The splash stays up for the frames that are left: there are no
		// slides to draw.
		return true
	}
	m.loading = false
	m.slides = slidesFor(m.stats)
	m.index, m.seconds = 0, 0
	return false
}

// Left reports whether the viewer left during the splash, before there were
// numbers to show.
func (m *Show) Left() bool { return m.left }

// listen brings the spectrum up to what the music is playing now. A band
// jumps up to a louder level at once, and falls back over about half a
// second, so that the eye can follow it.
func (m *Show) listen(dt float64) {
	bands := max(m.width-2, 0)
	if len(m.levels) != bands {
		m.levels = make([]float64, bands)
	}
	if m.player == nil || !m.player.Playing() {
		return
	}
	heard := m.player.Track().Spectrum(m.player.Frame(), bands)
	for i, level := range heard {
		if m.player.Muted() {
			level = 0
		}
		m.levels[i] = max(level, m.levels[i]-dt*2)
	}
}

// goTo shows the slide at index from its start, if there is one. Moving by
// hand keeps a pause, so a paused show can be stepped through.
func (m *Show) goTo(index int) {
	if index < 0 || index >= len(m.slides) {
		return
	}
	m.index, m.seconds = index, 0
}

func (m *Show) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	return v
}

func (m *Show) render() string {
	if m.width == 0 || m.height == 0 {
		return ""
	}
	t := m.theme
	if m.width < MinWidth || m.height < MinHeight {
		note := t.Gradient("LiveKit Wrapped", m.running*0.12) + "\n\n" +
			t.text(fmt.Sprintf("The show needs %d columns by %d rows.", MinWidth, MinHeight)) + "\n" +
			t.dim(fmt.Sprintf("This terminal is %d by %d. Make it bigger, or press q for the card.", m.width, m.height))
		return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center,
			lipgloss.NewStyle().Width(max(m.width-2, 1)).Align(lipgloss.Center).Render(note))
	}
	if m.loading {
		keys := " b backdrop"
		if m.player != nil {
			keys += " · " + m.muteKey()
		}
		return strings.Join([]string{
			m.over(m.height-2, false, m.splash()),
			" " + t.Meter(m.levels, m.running*0.05),
			m.lastRow(keys+" · q quit", ""),
		}, "\n")
	}

	s := m.slides[m.index]
	content := strings.Join(s.draw(frame{
		s: m.stats, t: t, loc: m.loc,
		width:   min(m.width-6, maxContentWidth),
		seconds: m.seconds,
	}), "\n")
	return strings.Join([]string{
		m.progressBar(),
		"",
		m.over(m.height-chromeRows, s.surge, content),
		" " + t.Meter(m.levels, m.running*0.05),
		m.keys(),
	}, "\n")
}

// over draws content, its lines centered, in the middle of the backdrop,
// rows tall.
func (m *Show) over(rows int, surge bool, content string) string {
	// A margin of empty cells keeps the backdrop off the content's edges.
	block := lipgloss.NewStyle().Padding(1, 3).Align(lipgloss.Center).Render(content)
	blockWidth, blockHeight := lipgloss.Width(block), lipgloss.Height(block)
	body := lipgloss.NewCompositor(
		lipgloss.NewLayer(m.drawBackdrop(m.width, rows, surge)),
		lipgloss.NewLayer(block).X(max((m.width-blockWidth)/2, 0)).Y(max((rows-blockHeight)/2, 0)).Z(1),
	).Render()
	// Content taller than the rows would push what is under it off screen.
	if lines := strings.Split(body, "\n"); len(lines) > rows {
		body = strings.Join(lines[:rows], "\n")
	}
	return body
}

// splash is what shows while the loader works: the LiveKit mark, the name
// of the show, and how far along the loader is.
func (m *Show) splash() string {
	t := m.theme
	scale := 2
	if m.height >= 36 && m.width >= 90 {
		scale = 3
	}
	const barWidth = 36
	stage := m.stage
	if stage == "" {
		stage = "Starting up"
	}
	return strings.Join([]string{
		t.Logo(scale, m.running*0.12),
		"",
		t.Gradient("LiveKit Wrapped", m.running*0.12),
		"",
		t.Bar(m.bar, barWidth, m.running*0.12) + t.dim(fmt.Sprintf(" %3.0f%%", m.bar*100)),
		t.dim(ansi.Truncate(stage+"…", barWidth+5, "…")),
	}, "\n")
}

// progressBar draws one segment for each slide: full for those that have
// shown, filling for the one that is showing, and empty for the rest.
func (m *Show) progressBar() string {
	t := m.theme
	n := len(m.slides)
	inner := m.width - 2
	segment := (inner - (n - 1)) / n
	var b strings.Builder
	b.WriteByte(' ')
	for i, s := range m.slides {
		share := 0.0
		switch {
		case i < m.index:
			share = 1
		case i == m.index && s.seconds > 0:
			share = m.seconds / s.seconds
		case i == m.index:
			share = 1
		}
		filled := int(math.Round(min(share, 1) * float64(segment)))
		for c := range segment {
			if c < filled {
				pos := float64(i*(segment+1)+c) / float64(max(inner, 1))
				b.WriteString(lipgloss.NewStyle().Foreground(t.At(pos)).Render("━"))
			} else {
				b.WriteString(t.faint("━"))
			}
		}
		if i < n-1 {
			b.WriteByte(' ')
		}
	}
	return b.String()
}

// muteKey names the m key by what it does now.
func (m *Show) muteKey() string {
	if m.player.Muted() {
		return "m unmute"
	}
	return "m mute"
}

// keys is the last row: what the keys do, and where the show is.
func (m *Show) keys() string {
	left := " ← → move · space pause · r replay · b backdrop"
	if m.paused {
		left = " paused · space to go on · ← → move · b backdrop"
	}
	if m.player != nil {
		left += " · " + m.muteKey()
	}
	left += " · q quit"
	return m.lastRow(left, fmt.Sprintf("%d / %d", m.index+1, len(m.slides)))
}

// lastRow lays out the last row: left at its start, and at its end the
// music's credit, then right, when there is one. The credit takes the room
// that is left between them, cut short to fit, and is left out when that is
// less than minCreditWidth.
func (m *Show) lastRow(left, right string) string {
	t := m.theme
	const gap = 2
	end := right
	if credit := m.credit(); credit != "" {
		// A cell is kept free at the end of the row.
		room := m.width - lipgloss.Width(left) - gap - 1
		if right != "" {
			room -= lipgloss.Width(right) + gap
		}
		if room >= minCreditWidth {
			end = ansi.Truncate(credit, room, "…")
			if right != "" {
				end += strings.Repeat(" ", gap) + right
			}
		}
	}
	if end == "" {
		return t.dim(left)
	}
	end += " "
	space := max(m.width-lipgloss.Width(left)-lipgloss.Width(end), 1)
	return t.dim(left) + strings.Repeat(" ", space) + t.dim(end)
}

// credit says what music is playing, or nothing without music or a credit
// for it.
func (m *Show) credit() string {
	if m.player == nil || m.player.Track().Credit == "" {
		return ""
	}
	return "♪ " + m.player.Track().Credit
}
