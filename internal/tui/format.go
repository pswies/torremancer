package tui

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/pswies/torremancer/internal/sanitize"
)

var sprintf = fmt.Sprintf

// clean makes remote text safe to render. Most text is sanitised where it
// enters the program; this is the second line of defence at the render
// boundary.
func clean(s string) string { return sanitize.Text(s) }

// width is the display width of s in terminal cells.
func width(s string) int { return ansi.StringWidth(s) }

// truncate shortens s to at most w cells, marking a cut with "…".
func truncate(s string, w int) string {
	if w <= 0 {
		return ""
	}
	return ansi.Truncate(s, w, "…")
}

// pad truncates s to w cells and fills it with spaces to exactly w cells.
func pad(s string, w int) string {
	s = truncate(s, w)
	if n := width(s); n < w {
		s += strings.Repeat(" ", w-n)
	}
	return s
}

// padLeft truncates s to w cells and right-aligns it.
func padLeft(s string, w int) string {
	s = truncate(s, w)
	if n := width(s); n < w {
		s = strings.Repeat(" ", w-n) + s
	}
	return s
}

// humanSize formats a byte count with SI units: "0B", "512B", "2.1G",
// "18G"; a negative count is unknown.
func humanSize(n int64) string {
	if n < 0 {
		return "?"
	}
	const units = "KMGTP"
	if n < 1000 {
		return fmt.Sprintf("%dB", n)
	}
	v := float64(n)
	u := -1
	for v >= 1000 && u < len(units)-1 {
		v /= 1000
		u++
	}
	if v < 10 {
		// One decimal, without rounding up past 9.9 into a three-digit look.
		return fmt.Sprintf("%.1f%c", math.Floor(v*10)/10, units[u])
	}
	return fmt.Sprintf("%.0f%c", math.Floor(v), units[u])
}

// humanBytes formats a byte count with three significant digits and SI
// units, rounded to the nearest: "512 B", "1.23 GB", "12.4 GB", "412 MB".
// The MCP summaries round the same way, so both name the same amount.
func humanBytes(n int64) string {
	if n < 1000 {
		return fmt.Sprintf("%d B", max(n, 0))
	}
	const units = "KMGTP"
	v := float64(n)
	u := -1
	for (v >= 1000 || math.Round(v) >= 1000) && u < len(units)-1 {
		v /= 1000
		u++
	}
	switch {
	case math.Round(v*100)/100 < 10:
		return fmt.Sprintf("%.2f %cB", v, units[u])
	case math.Round(v*10)/10 < 100:
		return fmt.Sprintf("%.1f %cB", v, units[u])
	}
	return fmt.Sprintf("%.0f %cB", v, units[u])
}

// knownSize formats a size where 0 means unknown, as for indexer results
// and downloads whose metadata has not arrived.
func knownSize(n int64) string {
	if n <= 0 {
		return "?"
	}
	return humanSize(n)
}

// percent is the share of size that is complete, rounded down so 100% is
// shown only when everything is there.
func percent(completed, size int64) string {
	if size <= 0 {
		return "0%"
	}
	if completed >= size {
		return "100%"
	}
	return fmt.Sprintf("%d%%", min(completed*100/size, 99))
}

// share formats a 0..1 fraction as a percentage rounded down, so 100% is
// shown only once p reaches 1.
func share(p float64) string {
	if p >= 1 {
		return "100%"
	}
	return fmt.Sprintf("%d%%", min(int(math.Floor(math.Max(p, 0)*100)), 99))
}

// humanRate formats bytes per second: "0", "310K", "4.2M".
func humanRate(bps float64) string {
	if bps < 1 {
		return "0"
	}
	return humanSize(int64(bps))
}

// formatETA formats a remaining time as "m:ss" or "h:mm:ss".
func formatETA(d time.Duration) string {
	if d < 0 {
		return "∞"
	}
	s := int64(d.Round(time.Second) / time.Second)
	h, mnt, sec := s/3600, s/60%60, s%60
	switch {
	case h >= 100:
		return ">99h"
	case h > 0:
		return fmt.Sprintf("%d:%02d:%02d", h, mnt, sec)
	}
	return fmt.Sprintf("%d:%02d", mnt, sec)
}

// shortDuration formats a span as "45s", "12m" or "3h05m".
func shortDuration(d time.Duration) string {
	s := int64(max(d, 0) / time.Second)
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm", s/60)
	}
	return fmt.Sprintf("%dh%02dm", s/3600, s/60%60)
}

// count formats an indexer or swarm figure; negative means unknown.
func count(n int) string {
	if n < 0 {
		return "?"
	}
	return fmt.Sprint(n)
}

// progressBar draws a bar of w cells for p in 0..1.
func progressBar(p float64, w int) string { return bar(p, w, "█") }

// seedLabel starts the seeding bar, which is drawn with seedGlyph so it
// differs from the download bar without colour too.
const (
	seedLabel = "seed "
	seedGlyph = "▓"
)

// seedBar draws the seeding bar of w cells, label included, for p in 0..1.
func seedBar(p float64, w int) string {
	return truncate(seedLabel+bar(p, w-width(seedLabel), seedGlyph), w)
}

func bar(p float64, w int, glyph string) string {
	if w <= 0 {
		return ""
	}
	p = math.Max(0, math.Min(1, p))
	full := int(math.Floor(p * float64(w)))
	return strings.Repeat(glyph, full) + strings.Repeat("░", w-full)
}

// sourceNames maps normalised source names to their usual spelling.
var sourceNames = map[string]string{
	"remux":    "Remux",
	"bluray":   "BluRay",
	"web-dl":   "WEB-DL",
	"webrip":   "WEBRip",
	"hdtv":     "HDTV",
	"dvdrip":   "DVDRip",
	"screener": "SCR",
	"telecine": "TC",
	"telesync": "TS",
	"cam":      "CAM",
}

func sourceName(s string) string {
	if n, ok := sourceNames[s]; ok {
		return n
	}
	return clean(s)
}
