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
	"math"
	"strings"

	"charm.land/lipgloss/v2"
)

// backdropMode is what moves behind the slides. The b key steps through them.
type backdropMode int

const (
	// backdropWaves is large, slow waveforms, dithered. The show opens on it.
	backdropWaves backdropMode = iota
	// backdropSignals is data feeds: signals that run along lines, turn now
	// and then, and leave a trail that fades.
	backdropSignals
	// backdropStars is stars that twinkle in place, and confetti that falls
	// behind the slides that surge.
	backdropStars
	// backdropModes is how many modes there are.
	backdropModes
)

// drawBackdrop draws what is behind a slide, width by height cells. surge is
// true behind the slides that open and close the show, where there is more
// of it and it moves faster.
func (m *Show) drawBackdrop(width, height int, surge bool) string {
	cells := make([][]string, height)
	for y := range cells {
		cells[y] = make([]string, width)
	}
	switch m.backdrop {
	case backdropStars:
		m.drawStars(cells, surge)
	case backdropSignals:
		m.signals.draw(cells, m.theme, m.running)
	default:
		m.drawWaves(cells, surge)
	}
	var b strings.Builder
	for y, row := range cells {
		if y > 0 {
			b.WriteByte('\n')
		}
		for _, c := range row {
			if c == "" {
				c = " "
			}
			b.WriteString(c)
		}
	}
	return b.String()
}

// backdropRows is how many rows of the terminal the backdrop fills, and
// whether it surges: behind the splash, all but the last two rows.
func (m *Show) backdropRows() (rows int, surge bool) {
	if m.loading {
		return m.height - 2, false
	}
	return m.height - chromeRows, m.slides[m.index].surge
}

// advanceBackdrop brings the data feeds, the backdrop that keeps a state, up
// to the show's clock. They move only while they show.
func (m *Show) advanceBackdrop() {
	if m.width < MinWidth || m.height < MinHeight || m.backdrop != backdropSignals {
		return
	}
	rows, surge := m.backdropRows()
	m.signals.advance(m.width, rows, m.running, surge)
}

// signals is the data feeds backdrop: a few signals that each run along a
// line, up, down, left or right, turn a corner now and then, and cross one
// another. A signal draws the line it has run along behind it, and the line
// fades: heavy and in the signal's color at first, then light, then dashed,
// then gone.
type signals struct {
	width, height int
	// traces is the line through each cell, row by row.
	traces []trace
	feeds  []feed
	// random is the state of the generator that the signals turn by. It
	// starts from the same seed every time, so a show plays the same twice.
	random uint32
	// surge is whether the feeds were made for a slide that surges.
	surge bool
}

// trace is the piece of line that a signal left in a cell.
type trace struct {
	// shape is the piece: one of the shape constants, or 0 for none.
	shape uint8
	// laid is when, on the show's clock, the signal left it.
	laid float64
	// tint is the signal's place on the gradient.
	tint float64
}

// feed is one signal.
type feed struct {
	x, y   int
	dx, dy int
	tint   float64
	// pace is how many cells a second it runs across, and due when it
	// moves next.
	pace, due float64
}

// The pieces of line, named by the sides of the cell that they join.
const (
	shapeNone uint8 = iota
	shapeAcross
	shapeUpright
	shapeLeftDown
	shapeLeftUp
	shapeRightDown
	shapeRightUp
)

// traceGlyphs are the glyphs of each piece as it fades: heavy, light, dashed.
var traceGlyphs = [3][7]string{
	{"", "━", "┃", "┓", "┛", "┏", "┗"},
	{"", "─", "│", "╮", "╯", "╭", "╰"},
	{"", "╌", "╎", "·", "·", "·", "·"},
}

const (
	// signalArea is how many cells of backdrop there are to each signal,
	// and signalSurgeArea how many behind a slide that surges.
	signalArea, signalSurgeArea = 420, 200
	// signalTurn is the chance, out of 100, that a signal turns at a cell.
	signalTurn = 9
	// traceSeconds is how long a trace lasts.
	traceSeconds = 3.2
)

// next returns the next random number: an xorshift generator.
func (s *signals) next() uint32 {
	s.random ^= s.random << 13
	s.random ^= s.random >> 17
	s.random ^= s.random << 5
	return s.random
}

// advance brings the signals up to the time now on the show's clock, for a
// backdrop of width by rows cells.
func (s *signals) advance(width, rows int, now float64, surge bool) {
	if width < 1 || rows < 1 {
		return
	}
	area := signalArea
	if surge {
		area = signalSurgeArea
	}
	want := max(width*rows/area, 3)
	if s.width != width || s.height != rows {
		s.width, s.height = width, rows
		s.traces = make([]trace, width*rows)
		s.feeds = nil
		s.random = 0x9E3779B9
	}
	// More signals join behind a slide that surges, and leave after it.
	for len(s.feeds) < want {
		s.feeds = append(s.feeds, s.enter(now))
	}
	s.feeds = s.feeds[:want]

	for i := range s.feeds {
		f := &s.feeds[i]
		// A signal that fell far behind, as while another backdrop showed,
		// picks up from now and doesn't race to catch up.
		if now-f.due > 0.5 {
			f.due = now
		}
		for now >= f.due {
			s.move(f)
		}
	}
}

// enter returns a new signal, at a random place on an edge of the backdrop
// and heading in from it.
func (s *signals) enter(now float64) feed {
	f := feed{tint: float64(s.next()%1000) / 1000, pace: 14 + float64(s.next()%14), due: now}
	switch s.next() % 4 {
	case 0:
		f.x, f.y, f.dx = 0, int(s.next()%uint32(s.height)), 1
	case 1:
		f.x, f.y, f.dx = s.width-1, int(s.next()%uint32(s.height)), -1
	case 2:
		f.x, f.y, f.dy = int(s.next()%uint32(s.width)), 0, 1
	default:
		f.x, f.y, f.dy = int(s.next()%uint32(s.width)), s.height-1, -1
	}
	return f
}

// move takes a signal one cell on: it may turn, it leaves the piece of line
// that joins where it came from to where it goes, and it steps. A signal
// that runs off the backdrop is replaced by a new one.
func (s *signals) move(f *feed) {
	dx, dy := f.dx, f.dy
	if s.next()%100 < signalTurn {
		// A quarter turn, to either side.
		dx, dy = -f.dy, f.dx
		if s.next()%2 == 0 {
			dx, dy = -dx, -dy
		}
	}
	s.traces[f.y*s.width+f.x] = trace{shape: joint(f.dx, f.dy, dx, dy), laid: f.due, tint: f.tint}
	f.dx, f.dy = dx, dy
	f.x, f.y = f.x+dx, f.y+dy
	// A cell is about twice as tall as it is wide, so a step up or down
	// takes twice as long as one across.
	step := 1 / f.pace
	if dy != 0 {
		step *= 2
	}
	due := f.due + step
	if f.x < 0 || f.x >= s.width || f.y < 0 || f.y >= s.height {
		*f = s.enter(due)
		return
	}
	f.due = due
}

// joint is the piece of line in a cell that a signal came into heading one
// way and left heading another.
func joint(inX, inY, outX, outY int) uint8 {
	switch {
	case inX != 0 && outX != 0:
		return shapeAcross
	case inY != 0 && outY != 0:
		return shapeUpright
	}
	// A corner joins the side the signal came in by, opposite to its
	// heading then, to the side it leaves by.
	left := inX > 0 || outX < 0
	down := inY < 0 || outY > 0
	switch {
	case left && down:
		return shapeLeftDown
	case left:
		return shapeLeftUp
	case down:
		return shapeRightDown
	default:
		return shapeRightUp
	}
}

// draw draws the traces, each as old as it is at running on the show's
// clock, and the signals at their heads. Signals of another size than
// cells, as before their first frame, draw nothing.
func (s *signals) draw(cells [][]string, t Theme, running float64) {
	if len(cells) == 0 || s.width != len(cells[0]) || s.height != len(cells) {
		return
	}
	for y, row := range cells {
		for x := range row {
			tr := s.traces[y*s.width+x]
			if tr.shape == shapeNone {
				continue
			}
			switch age := (running - tr.laid) / traceSeconds; {
			case age < 0 || age >= 1:
			case age < 0.12:
				row[x] = lipgloss.NewStyle().Foreground(t.At(tr.tint)).Bold(true).Render(traceGlyphs[0][tr.shape])
			case age < 0.4:
				row[x] = lipgloss.NewStyle().Foreground(t.At(tr.tint)).Render(traceGlyphs[1][tr.shape])
			case age < 0.7:
				row[x] = t.dim(traceGlyphs[1][tr.shape])
			default:
				row[x] = t.faint(traceGlyphs[2][tr.shape])
			}
		}
	}
	for _, f := range s.feeds {
		cells[f.y][f.x] = lipgloss.NewStyle().Foreground(t.Text).Bold(true).Render("■")
	}
}

// bayer is a 4 by 4 ordered dither: the order in which the dots of a patch
// turn on as it gets brighter.
var bayer = [4][4]float64{
	{0, 8, 2, 10},
	{12, 4, 14, 6},
	{3, 11, 1, 9},
	{15, 7, 13, 5},
}

// brailleDots are the bits of the dots of a braille cell, two across and
// four down.
var brailleDots = [4][2]rune{{0x01, 0x08}, {0x02, 0x10}, {0x04, 0x20}, {0x40, 0x80}}

// waveMarks are the larger marks that fill the mound.
var waveMarks = []string{"▪", "◆", "•", "▪", "✦", "▪"}

// drawWaves draws large waveforms that change slowly, as a spectrograph
// does: a rolling ridge along the bottom, brightest at its foot, and a mound
// that drifts across it. Both are dithered, each dot of a braille cell
// turning on in the order of bayer, so that they thin out into the dark at
// their edges. The mound is filled with a grid of larger marks.
func (m *Show) drawWaves(cells [][]string, surge bool) {
	t := m.theme
	height, width := len(cells), len(cells[0])
	// The dots: two across each cell and four down.
	dotsWide, dotsHigh := width*2, float64(height*4)
	at := m.running
	swell := 1.0
	if surge {
		swell = 1.25
	}

	// How high, in dots from the bottom, the ridge and the mound stand at
	// each column of dots.
	ridge := make([]float64, dotsWide)
	mound := make([]float64, dotsWide)
	center := 0.5 + 0.32*math.Sin(at*0.07)
	for x := range ridge {
		u := float64(x) / float64(dotsWide)
		ridge[x] = swell * dotsHigh * (0.36 +
			0.17*math.Sin(2*math.Pi*(u*1.1+at*0.023)) +
			0.10*math.Sin(2*math.Pi*(u*2.3-at*0.037)+1.3) +
			0.04*math.Sin(2*math.Pi*(u*5.1+at*0.09)))
		away := (u - center) / 0.2
		mound[x] = swell * dotsHigh * (0.62 + 0.08*math.Sin(at*0.31)) * math.Exp(-away*away)
	}
	// level is how bright the dot at a column, and a number of dots from
	// the bottom, is: from 0 to 1. The ridge brightens toward its foot. The
	// mound is evenly lit, and dimmer, with a soft edge.
	level := func(x int, fromBottom float64) (bright float64, inMound float64) {
		bright = min(max((ridge[x]-fromBottom)/(dotsHigh*0.4), 0), 1)
		inMound = min(max((mound[x]-fromBottom)/(dotsHigh*0.12), 0), 1)
		return max(bright*bright*0.9, inMound*0.42), inMound
	}

	for y, row := range cells {
		for x := range row {
			var dots rune
			sum, moundSum := 0.0, 0.0
			for dy := range 4 {
				for dx := range 2 {
					dotX, dotY := x*2+dx, y*4+dy
					bright, inMound := level(dotX, dotsHigh-float64(dotY)-0.5)
					sum += bright
					moundSum += inMound
					if bright > (bayer[dotY%4][dotX%4]+0.5)/16 {
						dots |= brailleDots[dy][dx]
					}
				}
			}
			tint := t.waveRamp[min(int(sum/8*float64(len(t.waveRamp))), len(t.waveRamp)-1)]
			// The marks are on a grid, well inside the mound, and each
			// changes shape every few seconds.
			if moundSum/8 > 0.95 && x%4 == 1 && y%2 == 0 {
				mark := waveMarks[hash(x*131+y, 40+int(at*0.4+float64(hash(x, y)%100)/100))%uint32(len(waveMarks))]
				row[x] = lipgloss.NewStyle().Foreground(t.waveRamp[len(t.waveRamp)-1]).Render(mark)
				continue
			}
			if dots != 0 {
				row[x] = lipgloss.NewStyle().Foreground(tint).Render(string(0x2800 + dots))
			}
		}
	}
}

// drawStars draws stars that twinkle in place, or with surge confetti that
// falls.
func (m *Show) drawStars(cells [][]string, surge bool) {
	t := m.theme
	height, width := len(cells), len(cells[0])
	for i := range width * height / 28 {
		x := int(hash(i, 1) % uint32(width))
		y := int(hash(i, 2) % uint32(height))
		phase := float64(hash(i, 3)%1000) / 1000
		if surge {
			speed := 2 + 5*float64(hash(i, 4)%1000)/1000
			y = int(math.Mod(float64(y)+m.running*speed, float64(height)))
			glyph := []string{"▪", "•", "▴", "◆", "·"}[hash(i, 5)%5]
			cells[y][x] = lipgloss.NewStyle().Foreground(t.At(phase + m.running*0.05)).Render(glyph)
			continue
		}
		// Each star brightens and fades on its own beat.
		glow := math.Sin(m.running*(0.6+1.8*phase) + phase*2*math.Pi)
		switch {
		case glow > 0.85:
			cells[y][x] = lipgloss.NewStyle().Foreground(t.At(phase)).Render("✦")
		case glow > 0.3:
			cells[y][x] = t.dim("·")
		case glow > -0.4:
			cells[y][x] = t.faint("·")
		}
	}
}

// hash scatters the backdrop: the same number for the same input and salt on
// every frame, so that a star stays where it is.
func hash(i, salt int) uint32 {
	h := uint32(i)*2654435761 ^ uint32(salt)*40503
	h ^= h >> 15
	h *= 2246822519
	h ^= h >> 13
	return h
}
