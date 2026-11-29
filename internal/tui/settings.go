package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/report"
)

// maxSettingsKey caps the key column of the settings screen; longer keys
// are cut, and shown in full on the selected line.
const maxSettingsKey = 22

// minSettingsValue is the fewest value cells shown before a line's origin.
const minSettingsValue = 4

// settingsDialog is the read-only settings screen: the report's sections,
// one row per line, with a cursor. The row under the cursor is shown in
// full, wrapped; the others are cut to the width.
type settingsDialog struct {
	sections []report.Section
	// rows counts the selectable rows of all sections.
	rows   int
	cursor int
	scroll int
	page   int
}

func newSettingsDialog(r report.Report) *settingsDialog {
	d := &settingsDialog{}
	d.load(r)
	return d
}

// load replaces the report, keeping the cursor on the same row number.
func (d *settingsDialog) load(r report.Report) {
	d.sections = report.Sections(&r)
	d.rows = 0
	for _, s := range d.sections {
		d.rows += len(s.Rows)
	}
	d.cursor = min(d.cursor, max(d.rows-1, 0))
}

func (d *settingsDialog) title() string { return "Settings in effect" }

func (d *settingsDialog) footer() string {
	return "↑/↓ select · the selected line is shown in full · esc or c close"
}

func (d *settingsDialog) update(m *Model, msg tea.Msg) tea.Cmd {
	k := keyOf(msg)
	switch k {
	case "esc", "c", "q":
		m.dialog = nil
		return nil
	}
	listNav(k, &d.cursor, d.rows, d.page)
	return nil
}

// settingsLine is one screen line and the row it belongs to; row is -1 for
// headings and blank lines.
type settingsLine struct {
	text string
	row  int
}

func (d *settingsDialog) lines(m *Model, w int) []settingsLine {
	// Every value starts in one column: the deepest key's indent plus the
	// key column.
	keyW, deepest := 0, 0
	for _, s := range d.sections {
		for _, r := range s.Rows {
			keyW = max(keyW, width(clean(r.Key)))
			deepest = max(deepest, s.Level)
		}
	}
	keyW = min(keyW, maxSettingsKey)
	valueCol := 2*deepest + 2 + keyW + 2
	var out []settingsLine
	row := 0
	for i, s := range d.sections {
		if s.Level == 0 && i > 0 {
			out = append(out, settingsLine{row: -1})
		}
		indent := strings.Repeat("  ", s.Level)
		out = append(out, settingsLine{text: "  " + indent + m.styles.title.Render(clean(s.Title)), row: -1})
		for _, r := range s.Rows {
			key, value, origin := clean(r.Key), clean(r.Value), ""
			if r.Origin != "" && r.Origin != string(config.OriginDefault) {
				origin = "  (" + r.Origin + ")"
			}
			lead := indent + "  "
			kw := valueCol - 2 - width(lead)
			if row != d.cursor {
				head := lead + pad(truncate(key, kw), kw) + "  "
				line := head + value + origin
				// A cut value keeps its origin in view, unless the line has
				// no room for a few cells of value next to it.
				if room := w - 2 - width(head) - width(origin); origin != "" && width(line) > w-2 && room >= minSettingsValue {
					line = head + truncate(value, room) + origin
				}
				out = append(out, settingsLine{text: cursorRow(m.styles, truncate(line, w-2), false, lipgloss.Style{}), row: row})
				row++
				continue
			}
			value += origin
			var full []string
			if width(key) > kw {
				full = append(full, wrap(lead+key, w-2)...)
				for _, l := range wrap(value, max(w-2-valueCol, 8)) {
					full = append(full, strings.Repeat(" ", valueCol)+l)
				}
			} else {
				for j, l := range wrap(value, max(w-2-valueCol, 8)) {
					head := strings.Repeat(" ", valueCol)
					if j == 0 {
						head = lead + pad(key, kw) + "  "
					}
					full = append(full, head+l)
				}
			}
			for _, l := range full {
				out = append(out, settingsLine{text: cursorRow(m.styles, truncate(l, w-2), true, lipgloss.Style{}), row: row})
			}
			row++
		}
	}
	return out
}

func (d *settingsDialog) body(m *Model, w, h int) []string {
	all := d.lines(m, w)
	d.page = max(h-1, 1)
	first, last := -1, -1
	for i, l := range all {
		if l.row == d.cursor {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if d.cursor == 0 {
		first = 0
	}
	if first >= 0 {
		if first < d.scroll {
			d.scroll = first
		}
		if last >= d.scroll+h {
			d.scroll = min(last-h+1, first)
		}
	}
	d.scroll = min(max(d.scroll, 0), max(len(all)-h, 0))
	end := min(d.scroll+h, len(all))
	out := make([]string, 0, end-d.scroll)
	for _, l := range all[d.scroll:end] {
		out = append(out, l.text)
	}
	return out
}
