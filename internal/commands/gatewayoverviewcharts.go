// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"fmt"
	"math"
)

// Chart geometry for the Overview, computed in Go so the page needs no
// JavaScript: values become SVG coordinates, hover is a native <title>, and
// every chart also has its numbers as a table.

type ovGridLine struct {
	Y, LabelY string
	Label     int
}

type ovColBar struct {
	HitX, SlotW, CX, ValY string
	Title, Val, Tick      string
	S1, S2                string
}

type ovDayRow struct {
	Day                string
	Accepted, Rejected int
}

type ovColumns struct {
	W, H, L, R, T, PH, AxisX, TickY string
	Grid                            []ovGridLine
	Bars                            []ovColBar
	Rows                            []ovDayRow
}

func f1(v float64) string { return fmt.Sprintf("%.1f", v) }

// ovNiceMax rounds the tallest column up to a scale with at most four steps.
func ovNiceMax(max int) (top, step int) {
	for _, s := range []int{1, 2, 5, 10, 20, 25, 50, 100, 200, 250, 500, 1000, 2000, 5000, 10000} {
		if top = (max + s - 1) / s * s; top/s <= 4 && top >= max {
			if top == 0 {
				top = s
			}
			return top, s
		}
	}
	s := (max + 3) / 4
	return s * 4, s
}

func buildColumns(days []string, acc, rej []int) *ovColumns {
	const W, H, L, B, T = 640.0, 200.0, 30.0, 24.0, 16.0
	pw, ph := W-L-8, H-B-T
	n := len(days)
	slot := pw / float64(n)
	bw := math.Min(20, slot*0.6)
	every := (n + 6) / 7 // about seven day labels whatever the range
	most, imax := 0, 0
	for i := range days {
		if acc[i]+rej[i] > most {
			most, imax = acc[i]+rej[i], i
		}
	}
	top, step := ovNiceMax(most)
	y := func(v int) float64 { return T + ph - float64(v)/float64(top)*ph }
	c := &ovColumns{W: f1(W), H: f1(H), L: f1(L), R: f1(W - 8), T: f1(T), PH: f1(ph), AxisX: f1(L - 6), TickY: f1(H - 6)}
	for v := 0; v <= top; v += step {
		c.Grid = append(c.Grid, ovGridLine{Y: f1(y(v)), LabelY: f1(y(v) + 4), Label: v})
	}
	for i := range days {
		cx := L + slot*float64(i) + slot/2
		x := cx - bw/2
		a, r := acc[i], rej[i]
		b := ovColBar{
			HitX: f1(L + slot*float64(i)), SlotW: f1(slot), CX: f1(cx),
			Title: fmt.Sprintf("%s: %d accepted, %d rejected", days[i], a, r),
		}
		if r > 0 {
			b.S1 = ovSeg(x, bw, y(a), y(0), false)
			b.S2 = ovSeg(x, bw, y(a+r), y(a)-2, true)
		} else {
			b.S1 = ovSeg(x, bw, y(a), y(0), true)
		}
		if a+r > 0 && (i == imax || i == n-1) {
			b.Val, b.ValY = fmt.Sprint(a+r), f1(y(a+r)-6)
		}
		if (n-1-i)%every == 0 {
			b.Tick = days[i]
		}
		c.Bars = append(c.Bars, b)
		c.Rows = append(c.Rows, ovDayRow{Day: days[i], Accepted: a, Rejected: r})
	}
	return c
}

// ovSeg is one stacked segment from y0 (top) to y1; the topmost one gets
// rounded corners. Empty segments draw nothing.
func ovSeg(x, w, y0, y1 float64, top bool) string {
	h := y1 - y0
	if h <= 0 {
		return ""
	}
	if top && h > 4 {
		return fmt.Sprintf("M%.1f,%.1f V%.1f Q%.1f,%.1f %.1f,%.1f H%.1f Q%.1f,%.1f %.1f,%.1f V%.1f Z",
			x, y1, y0+4, x, y0, x+4, y0, x+w-4, x+w, y0, x+w, y0+4, y1)
	}
	return fmt.Sprintf("M%.1f,%.1f H%.1f V%.1f H%.1f Z", x, y0, x+w, y1, x)
}

type ovHeatCell struct {
	X, Y         int
	Class, Title string
}

type ovHeatRow struct {
	Label  string
	LabelY int
	Counts []int
}

type ovHeatTick struct {
	X     int
	Label string
}

type ovHeatKey struct {
	Class, Label string
}

type ovHeat struct {
	W, H, CW, AxisX, TickY int
	Cells                  []ovHeatCell
	Rows                   []ovHeatRow
	Ticks                  []ovHeatTick
	Key                    []ovHeatKey
	Hours                  []string
}

var ovWeekdays = []string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"}

// ovHeatBins are five fixed bins, named in the key under the chart.
var ovHeatBins = []struct {
	lo, hi int
	label  string
}{{0, 0, "0"}, {1, 2, "1-2"}, {3, 5, "3-5"}, {6, 9, "6-9"}, {10, 1 << 30, "10+"}}

func buildHeat(counts [7][24]int) *ovHeat {
	const cw, gap, L, T = 22, 2, 36, 4
	h := &ovHeat{W: L + 24*(cw+gap), H: T + 7*(cw+gap) + 18, CW: cw, AxisX: L - 6}
	h.TickY = h.H - 4
	for d := 0; d < 7; d++ {
		y := T + d*(cw+gap)
		h.Rows = append(h.Rows, ovHeatRow{Label: ovWeekdays[d], LabelY: y + cw/2 + 4, Counts: counts[d][:]})
		for hr := 0; hr < 24; hr++ {
			n := counts[d][hr]
			bin := 0
			for i, b := range ovHeatBins {
				if n >= b.lo && n <= b.hi {
					bin = i
				}
			}
			word := "pushes"
			if n == 1 {
				word = "push"
			}
			h.Cells = append(h.Cells, ovHeatCell{
				X: L + hr*(cw+gap), Y: y, Class: fmt.Sprintf("gw-c%d", bin),
				Title: fmt.Sprintf("%s %02d:00-%02d:59: %d %s", ovWeekdays[d], hr, hr, n, word),
			})
		}
	}
	for hr := 0; hr < 24; hr++ {
		h.Hours = append(h.Hours, fmt.Sprintf("%02d", hr))
		if hr%3 == 0 {
			h.Ticks = append(h.Ticks, ovHeatTick{X: L + hr*(cw+gap) + cw/2, Label: fmt.Sprintf("%02d", hr)})
		}
	}
	for i, b := range ovHeatBins {
		h.Key = append(h.Key, ovHeatKey{Class: fmt.Sprintf("gw-c%d", i), Label: b.label})
	}
	return h
}
