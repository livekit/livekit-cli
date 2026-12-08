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
	"image/color"
	"math"
	"strings"

	"charm.land/lipgloss/v2"
)

// The drawing in this file is Lip Gloss only: a gradient, a block font and a
// few charts, each a string of styled cells that the slides lay out.

// Theme is the colors of a Wrapped.
type Theme struct {
	// ramp is the gradient, sampled finely enough to look continuous. It
	// ends on the color it starts on, so a phase can move through it without
	// a seam.
	ramp []color.Color
	// heatRamp is the scale of a heatmap cell, from an empty hour to the
	// busiest: from the track color up through the first of the gradient.
	heatRamp []color.Color
	// waveRamp is the scale of the dots of a waveform, from its dim edge to
	// its bright foot, all in the first color of the gradient.
	waveRamp []color.Color
	// Text, Dim and Faint are the colors of body text, of labels and of the
	// tracks and empty cells of charts.
	Text, Dim, Faint color.Color
}

const rampSteps = 240

// NewTheme returns the colors for a dark or a light terminal background. The
// gradient is LiveKit's cyan, blue and violet, through to a pink and an amber.
func NewTheme(dark bool) Theme {
	stops := []string{"#1FD5F9", "#4D7CFF", "#B38CFF", "#FF6AD5", "#FFB752"}
	t := Theme{Text: lipgloss.Color("#F4F4F8"), Dim: lipgloss.Color("#9A9AB0"), Faint: lipgloss.Color("#3A3A4A")}
	if !dark {
		stops = []string{"#0089A8", "#002CF2", "#7A15A2", "#C2187A", "#B35A00"}
		t = Theme{Text: lipgloss.Color("#16161D"), Dim: lipgloss.Color("#5C5C70"), Faint: lipgloss.Color("#C9C9D6")}
	}
	colors := make([]color.Color, 0, len(stops)+1)
	for _, s := range stops {
		colors = append(colors, lipgloss.Color(s))
	}
	colors = append(colors, colors[0])
	t.ramp = lipgloss.Blend1D(rampSteps, colors...)
	t.heatRamp = lipgloss.Blend1D(24, t.Faint, colors[0], colors[1], colors[2])
	t.waveRamp = lipgloss.Blend1D(16, lipgloss.Darken(colors[0], 0.6), lipgloss.Darken(colors[0], 0.25), colors[0])
	return t
}

// At returns the color at a position along the gradient. The position wraps,
// so 1.25 is 0.25.
func (t Theme) At(pos float64) color.Color {
	pos -= math.Floor(pos)
	return t.ramp[min(int(pos*float64(len(t.ramp))), len(t.ramp)-1)]
}

// span is how much of the gradient one piece of art covers. Less than the
// whole of it keeps neighboring cells close in color.
const span = 0.55

func (t Theme) text(s string) string { return lipgloss.NewStyle().Foreground(t.Text).Render(s) }
func (t Theme) bold(s string) string {
	return lipgloss.NewStyle().Foreground(t.Text).Bold(true).Render(s)
}
func (t Theme) dim(s string) string   { return lipgloss.NewStyle().Foreground(t.Dim).Render(s) }
func (t Theme) faint(s string) string { return lipgloss.NewStyle().Foreground(t.Faint).Render(s) }

// accent renders s in one color of the gradient.
func (t Theme) accent(s string, pos float64) string {
	return lipgloss.NewStyle().Foreground(t.At(pos)).Bold(true).Render(s)
}

// Gradient renders one line of text along the gradient, starting at phase.
func (t Theme) Gradient(s string, phase float64) string {
	runes := []rune(s)
	var b strings.Builder
	for i, r := range runes {
		if r == ' ' {
			b.WriteRune(r)
			continue
		}
		pos := phase + span*float64(i)/float64(max(len(runes)-1, 1))
		b.WriteString(lipgloss.NewStyle().Foreground(t.At(pos)).Bold(true).Render(string(r)))
	}
	return b.String()
}

// glyphs is a block font, five rows tall. # is a filled cell.
var glyphs = map[rune][5]string{
	'0': {" ## ", "#  #", "#  #", "#  #", " ## "},
	'1': {" # ", "## ", " # ", " # ", "###"},
	'2': {"### ", "   #", " ## ", "#   ", "####"},
	'3': {"### ", "   #", " ## ", "   #", "### "},
	'4': {"#  #", "#  #", "####", "   #", "   #"},
	'5': {"####", "#   ", "### ", "   #", "### "},
	'6': {" ## ", "#   ", "### ", "#  #", " ## "},
	'7': {"####", "   #", "  # ", " #  ", " #  "},
	'8': {" ## ", "#  #", " ## ", "#  #", " ## "},
	'9': {" ## ", "#  #", " ###", "   #", " ## "},
	',': {"  ", "  ", "  ", " #", "# "},
	'.': {" ", " ", " ", " ", "#"},
	'%': {"#  #", "   #", "  # ", " #  ", "#  #"},
	'+': {"   ", " # ", "###", " # ", "   "},
	' ': {"  ", "  ", "  ", "  ", "  "},
	'A': {" ## ", "#  #", "####", "#  #", "#  #"},
	'B': {"### ", "#  #", "### ", "#  #", "### "},
	'C': {" ###", "#   ", "#   ", "#   ", " ###"},
	'D': {"### ", "#  #", "#  #", "#  #", "### "},
	'E': {"####", "#   ", "### ", "#   ", "####"},
	'F': {"####", "#   ", "### ", "#   ", "#   "},
	'G': {" ###", "#   ", "# ##", "#  #", " ###"},
	'H': {"#  #", "#  #", "####", "#  #", "#  #"},
	'I': {"###", " # ", " # ", " # ", "###"},
	'J': {"  ##", "   #", "   #", "#  #", " ## "},
	'K': {"#  #", "# # ", "##  ", "# # ", "#  #"},
	'L': {"#   ", "#   ", "#   ", "#   ", "####"},
	'M': {"#   #", "## ##", "# # #", "#   #", "#   #"},
	'N': {"#  #", "## #", "# ##", "#  #", "#  #"},
	'O': {" ## ", "#  #", "#  #", "#  #", " ## "},
	'P': {"### ", "#  #", "### ", "#   ", "#   "},
	'Q': {" ## ", "#  #", "#  #", "# # ", " # #"},
	'R': {"### ", "#  #", "### ", "# # ", "#  #"},
	'S': {" ###", "#   ", " ## ", "   #", "### "},
	'T': {"#####", "  #  ", "  #  ", "  #  ", "  #  "},
	'U': {"#  #", "#  #", "#  #", "#  #", " ## "},
	'V': {"#   #", "#   #", "#   #", " # # ", "  #  "},
	'W': {"#   #", "#   #", "# # #", "## ##", "#   #"},
	'X': {"#  #", "#  #", " ## ", "#  #", "#  #"},
	'Y': {"#   #", " # # ", "  #  ", "  #  ", "  #  "},
	'Z': {"####", "   #", " ## ", "#   ", "####"},
}

// bigRows sets s in the block font: five rows of # and spaces. A character
// the font lacks is left out.
func bigRows(s string) [5]string {
	var rows [5]strings.Builder
	first := true
	for _, r := range strings.ToUpper(s) {
		g, ok := glyphs[r]
		if !ok {
			continue
		}
		for i := range rows {
			if !first {
				rows[i].WriteByte(' ')
			}
			rows[i].WriteString(g[i])
		}
		first = false
	}
	var out [5]string
	for i := range rows {
		out[i] = rows[i].String()
	}
	return out
}

// bigWidth is how many columns Big draws s in at a scale.
func bigWidth(s string, scale int) int {
	return len(bigRows(s)[0]) * scale
}

// Big draws s in the block font, each cell scale columns wide, colored along
// the gradient from phase. The gradient runs across, and leans with the rows.
func (t Theme) Big(s string, scale int, phase float64) string {
	rows := bigRows(s)
	width := len(rows[0])
	lines := make([]string, len(rows))
	for y, row := range rows {
		var b strings.Builder
		for x, c := range row {
			if c != '#' {
				b.WriteString(strings.Repeat(" ", scale))
				continue
			}
			pos := phase + span*(float64(x)+float64(y)*0.6)/float64(max(width, 1))
			b.WriteString(lipgloss.NewStyle().Foreground(t.At(pos)).Render(strings.Repeat("█", scale)))
		}
		lines[y] = b.String()
	}
	return strings.Join(lines, "\n")
}

// BigFit draws s as Big does, at the largest scale up to two that fits
// width, or as one line of gradient text when not even one does.
func (t Theme) BigFit(s string, width int, phase float64) string {
	for scale := 2; scale >= 1; scale-- {
		if bigWidth(s, scale) <= width {
			return t.Big(s, scale, phase)
		}
	}
	return t.Gradient(s, phase)
}

// eighths are the blocks that fill a cell from the bottom, from empty to full.
var eighths = []rune(" ▁▂▃▄▅▆▇█")

// leftEighths are the blocks that fill a cell from the left.
var leftEighths = []rune(" ▏▎▍▌▋▊▉█")

// Columns draws values as a column chart, width columns wide at most and
// height rows tall. grow, from 0 to 1, scales every column, to animate them
// rising. More values than columns are added together into buckets.
func (t Theme) Columns(values []int, width, height int, grow, phase float64) string {
	if len(values) == 0 || width < 1 || height < 1 {
		return ""
	}
	values = bucket(values, width)
	// Each value gets a bar and, where there is room, a gap after it.
	per := min(width/len(values), 3)
	bar := max(per-1, 1)
	peak := 0
	for _, v := range values {
		peak = max(peak, v)
	}
	lines := make([]string, height)
	for row := range height {
		var b strings.Builder
		for i, v := range values {
			level := 0.0
			if peak > 0 {
				level = float64(v) / float64(peak) * grow * float64(height)
			}
			// A day with sessions always shows, however small beside the peak.
			if v > 0 && grow > 0 {
				level = max(level, 0.125)
			}
			fill := level - float64(height-1-row)
			cell := eighths[int(math.Round(min(max(fill, 0), 1)*8))]
			pos := phase + span*float64(i)/float64(max(len(values)-1, 1))
			switch {
			case cell != ' ':
				b.WriteString(lipgloss.NewStyle().Foreground(t.At(pos)).Render(strings.Repeat(string(cell), bar)))
			case row == height-1:
				b.WriteString(t.faint(strings.Repeat("▁", bar)))
			default:
				b.WriteString(strings.Repeat(" ", bar))
			}
			if per > bar && i < len(values)-1 {
				b.WriteByte(' ')
			}
		}
		lines[row] = b.String()
	}
	return strings.Join(lines, "\n")
}

// bucket adds neighboring values together until at most n are left.
func bucket(values []int, n int) []int {
	if len(values) <= n {
		return values
	}
	size := (len(values) + n - 1) / n
	out := make([]int, 0, n)
	for i := 0; i < len(values); i += size {
		sum := 0
		for _, v := range values[i:min(i+size, len(values))] {
			sum += v
		}
		out = append(out, sum)
	}
	return out
}

// Spark draws values as one row of blocks, at most width columns wide.
func (t Theme) Spark(values []int, width int, phase float64) string {
	return t.Columns(values, width, 1, 1, phase)
}

// Heatmap draws the sessions of each hour of each day of the week: seven
// rows of 24 cells, two columns each, with the day before each row and the
// hours under them. reveal, from 0 to 1, uncovers the hours left to right.
func (t Theme) Heatmap(heat [7][24]int, reveal float64) string {
	peak := 0
	for _, day := range heat {
		for _, n := range day {
			peak = max(peak, n)
		}
	}
	shown := int(math.Ceil(reveal * 24))
	lines := make([]string, 0, 8)
	for d, day := range heat {
		var b strings.Builder
		b.WriteString(t.dim(weekdays[d][:3]) + " ")
		for h, n := range day {
			switch {
			case h >= shown:
				b.WriteString("  ")
			case n == 0 || peak == 0:
				b.WriteString(t.faint("░░"))
			default:
				// The square root keeps a quiet hour visible beside a busy one.
				level := math.Sqrt(float64(n) / float64(peak))
				b.WriteString(lipgloss.NewStyle().Foreground(t.heat(level)).Render("██"))
			}
		}
		lines = append(lines, b.String())
	}
	// Each label starts under the first cell of its hour.
	axis := []rune(strings.Repeat(" ", 4+2*24))
	for _, h := range []int{0, 6, 12, 18} {
		copy(axis[4+2*h:], []rune(FormatHour(h)))
	}
	lines = append(lines, t.dim(string(axis)))
	return strings.Join(lines, "\n")
}

// heat is the color of a heatmap cell at a level from 0 to 1.
func (t Theme) heat(level float64) color.Color {
	return t.heatRamp[min(int(level*float64(len(t.heatRamp))), len(t.heatRamp)-1)]
}

// RangeBar draws a latency on a track of width columns: solid up to its
// median, and shaded from there to its 95th percentile. Both are shares of
// the track, from 0 to 1.
func (t Theme) RangeBar(median, p95 float64, width int, phase float64) string {
	solid := int(math.Round(min(max(median, 0), 1) * float64(width)))
	shaded := int(math.Round(min(max(p95, 0), 1) * float64(width)))
	if median > 0 {
		solid = max(solid, 1)
	}
	var b strings.Builder
	for i := range width {
		pos := phase + span*float64(i)/float64(max(width-1, 1))
		switch {
		case i < solid:
			b.WriteString(lipgloss.NewStyle().Foreground(t.At(pos)).Render("█"))
		case i < shaded:
			b.WriteString(lipgloss.NewStyle().Foreground(t.At(pos)).Render("▒"))
		default:
			b.WriteString(t.faint("─"))
		}
	}
	return b.String()
}

// Bar draws a horizontal bar that fills share, from 0 to 1, of width columns,
// over a track. Its color runs along the gradient from phase.
func (t Theme) Bar(share float64, width int, phase float64) string {
	share = min(max(share, 0), 1)
	filled := share * float64(width)
	var b strings.Builder
	for i := range width {
		fill := min(max(filled-float64(i), 0), 1)
		cell := leftEighths[int(math.Round(fill*8))]
		if cell == ' ' {
			b.WriteString(t.faint("─"))
			continue
		}
		pos := phase + span*float64(i)/float64(max(width-1, 1))
		b.WriteString(lipgloss.NewStyle().Foreground(t.At(pos)).Render(string(cell)))
	}
	return b.String()
}

// Meter draws a spectrum as one row of bars, a column for each level, from
// 0 to 1. A band with nothing in it is a faint line.
func (t Theme) Meter(levels []float64, phase float64) string {
	var b strings.Builder
	for i, level := range levels {
		step := int(math.Round(min(max(level, 0), 1) * 8))
		if step == 0 {
			b.WriteString(t.faint("▁"))
			continue
		}
		pos := phase + float64(i)/float64(max(len(levels), 1))
		b.WriteString(lipgloss.NewStyle().Foreground(t.At(pos)).Render(string(eighths[step])))
	}
	return b.String()
}

// logo is the LiveKit mark, a cell to a character: # is the solid L, and +
// the shaded chevron beside it.
var logo = [5]string{
	"#   +",
	"#  + ",
	"# +  ",
	"#  + ",
	"### +",
}

// Logo draws the LiveKit mark in a rounded frame, each of its cells scale
// rows tall and twice that wide, colored along the gradient from phase.
func (t Theme) Logo(scale int, phase float64) string {
	lines := make([]string, 0, len(logo)*scale)
	for y, row := range logo {
		var b strings.Builder
		for x, c := range row {
			pos := phase + span*(float64(x)+float64(y)*0.6)/float64(len(row))
			switch c {
			case '#':
				b.WriteString(lipgloss.NewStyle().Foreground(t.At(pos)).Render(strings.Repeat("█", 2*scale)))
			case '+':
				b.WriteString(lipgloss.NewStyle().Foreground(t.At(pos)).Render(strings.Repeat("▒", 2*scale)))
			default:
				b.WriteString(strings.Repeat(" ", 2*scale))
			}
		}
		for range scale {
			lines = append(lines, b.String())
		}
	}
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(t.Dim).
		Padding(scale-1, 2*scale-1).
		Render(strings.Join(lines, "\n"))
}

// easeOut maps progress from 0 to 1 onto a curve that starts fast and settles.
func easeOut(p float64) float64 {
	p = min(max(p, 0), 1)
	q := 1 - p
	return 1 - q*q*q
}

// progress is how far along an animation is at time seconds, from 0 to 1,
// when it starts at start and lasts length.
func progress(seconds, start, length float64) float64 {
	return min(max((seconds-start)/length, 0), 1)
}

// typed returns as much of s as is typed by time seconds, when the typing
// starts at start and runs at rate characters a second.
func typed(s string, seconds, start, rate float64) string {
	runes := []rune(s)
	n := int((seconds - start) * rate)
	return string(runes[:min(max(n, 0), len(runes))])
}
