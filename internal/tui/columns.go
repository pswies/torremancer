package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
)

// column identifies an optional or flexible column of a list row.
type column int

const (
	colTitle column = iota // flexible: group title, raw release name, download name
	colQuality
	colCodec
	colHDR
	colSize
	colSeeders
	colLeechers
	colSources
	colFlags
	colCount
	colBest
	colBar
	colPercent
	colDownRate
	colUpRate
	colSent
	colSwarm
	colETA
	colState
	colSubs
)

// dropOrder is the single place that decides which columns disappear as
// the terminal narrows, first entry first. Columns not listed are always
// shown and are truncated last.
var dropOrder = []column{
	colSources,
	colLeechers,
	colHDR,
	colBest,
	colUpRate,
	colSent,
	colCodec,
	colSwarm,
	colFlags,
	colSize,
	colCount,
	colBar,
	colETA,
	colDownRate,
	colSubs,
}

// cell is one column of a row. A cell with flex set takes the width left
// over by the fixed cells, but at least w.
type cell struct {
	col   column
	text  string
	w     int
	flex  bool
	right bool
	style lipgloss.Style
}

// fitCells lays cells out on one line of exactly total cells, one space
// between columns, hiding columns in dropOrder until the rest fits.
func fitCells(cells []cell, total int) string {
	hidden := make(map[column]bool)
	need := func() int {
		n, shown := 0, 0
		for i := range cells {
			if hidden[cells[i].col] {
				continue
			}
			n += cells[i].w
			shown++
		}
		return n + max(shown-1, 0)
	}
	for _, col := range dropOrder {
		if need() <= total {
			break
		}
		for i := range cells {
			if cells[i].col == col {
				hidden[col] = true
			}
		}
	}
	extra := max(total-need(), 0)
	var b strings.Builder
	first := true
	for i := range cells {
		c := &cells[i]
		if hidden[c.col] {
			continue
		}
		if !first {
			b.WriteByte(' ')
		}
		first = false
		w := c.w
		if c.flex {
			w += extra
			extra = 0
		}
		var s string
		if c.right {
			s = padLeft(c.text, w)
		} else {
			s = pad(c.text, w)
		}
		b.WriteString(c.style.Render(s))
	}
	return padStyled(b.String(), total)
}

// padStyled truncates or fills a rendered line to exactly w cells.
func padStyled(s string, w int) string {
	if width(s) > w {
		s = truncate(s, w)
	}
	if n := width(s); n < w {
		s += strings.Repeat(" ", w-n)
	}
	return s
}
