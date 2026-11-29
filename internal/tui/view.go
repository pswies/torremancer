package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/pswies/torremancer/internal/core"
)

const searchPrompt = " Search: "

func stripANSI(s string) string { return ansi.Strip(s) }

// paneLayout is the height of each pane box, borders included.
type paneLayout struct {
	results, downloads int
}

// bodyHeight is the screen height left for the panes.
func (m *Model) bodyHeight() int {
	h := m.height - 3 // search bar, key help, status bar
	if m.search != nil {
		h-- // indexer status line
	}
	return h
}

func (m *Model) layout() paneLayout {
	body := m.bodyHeight()
	if m.search == nil {
		return paneLayout{downloads: body}
	}
	per := m.downloadRowHeight()
	need := 3
	if n := len(m.downloads.items); n > 0 {
		need = n*per + 2
	}
	limit := max(body/3, per+2)
	if pw := m.detailsPaneWidth(); pw > 0 {
		limit = max(body/2, per+2)
		need = max(need, len(m.detailsLines(pw-2))+2)
	}
	dl := min(need, limit)
	return paneLayout{results: body - dl, downloads: dl}
}

func (m *Model) resultsHeight() int   { return m.layout().results - 2 }
func (m *Model) downloadsHeight() int { return m.layout().downloads - 2 }

// View implements tea.Model.
func (m *Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	v.WindowTitle = "Torremancer"
	if m.focus == focusSearch && m.dialog == nil && !m.tooSmall() && m.width > 0 {
		if c := m.input.Cursor(); c != nil {
			c.X += width(searchPrompt)
			v.Cursor = c
		}
	}
	return v
}

func (m *Model) tooSmall() bool { return m.width < minWidth || m.height < minHeight }

func (m *Model) render() string {
	if m.width == 0 || m.height == 0 {
		return ""
	}
	if m.tooSmall() {
		msg := fmt.Sprintf("Please enlarge the window: torremancer needs at least %d×%d, this one is %d×%d.",
			minWidth, minHeight, m.width, m.height)
		lines := wrap(msg, max(m.width-2, 1))
		out := make([]string, m.height)
		top := max((m.height-len(lines))/2, 0)
		for i, l := range lines {
			if top+i < m.height {
				out[top+i] = padStyled(" "+l, m.width)
			}
		}
		for i := range out {
			if out[i] == "" {
				out[i] = strings.Repeat(" ", m.width)
			}
		}
		return strings.Join(out, "\n")
	}
	w := m.width
	lines := []string{m.searchBar(w)}
	if m.search != nil {
		lines = append(lines, m.indexerLine(w))
	}
	bodyTop := len(lines)
	l := m.layout()
	if m.search != nil {
		lines = append(lines, m.box("Results", m.renderResults(w-2, l.results-2), w, l.results, m.focus == focusResults)...)
	}
	lines = append(lines, m.downloadsRegion(w, l.downloads)...)
	if m.dialog != nil {
		m.overlayDialog(lines[bodyTop:], w)
	}
	lines = append(lines, m.helpLine(w), m.statusBar(w))
	return strings.Join(lines, "\n")
}

func (m *Model) searchBar(w int) string {
	st := m.styles
	prompt := st.title.Render(searchPrompt)
	if m.focus != focusSearch {
		prompt = st.titleDim.Render(searchPrompt)
	}
	ind := st.dim.Render(padLeft("["+kindLabel(m.kind)+"]", kindIndicatorWidth-1) + " ")
	return padStyled(prompt+m.input.View(), max(w-kindIndicatorWidth, 0)) + ind
}

// kindIndicatorWidth is the width of the search kind shown right-aligned at
// the end of the search bar: the longest label in brackets and a space.
const kindIndicatorWidth = len("[films & tv] ")

// indexerLine shows the other titles searched under, then as many
// per-indexer outcomes as fit: failures first, then skipped indexers, then
// successes by result count, most first. Successes without results are
// only counted. The rest is summed up; the help overlay lists every
// outcome in full.
func (m *Model) indexerLine(w int) string {
	s := m.search
	st := m.styles
	type entry struct {
		text    string
		style   lipgloss.Style
		outcome indexerOutcome
	}
	var entries []entry
	empty := 0
	for _, want := range []indexerOutcome{indexerFailed, indexerSkipped, indexerOK} {
		ids := slices.Clone(s.order)
		if want == indexerOK {
			slices.SortStableFunc(ids, func(a, b string) int {
				if d := s.indexers[b].count - s.indexers[a].count; d != 0 {
					return d
				}
				return strings.Compare(a, b)
			})
		}
		for _, id := range ids {
			is := s.indexers[id]
			if is.outcome != want {
				continue
			}
			name := clean(id)
			switch want {
			case indexerFailed:
				entries = append(entries, entry{"✗ " + name + " " + truncate(clean(is.reason), 24), st.bad, want})
			case indexerSkipped:
				entries = append(entries, entry{name + " " + truncate(clean(is.reason), 24), st.dim, want})
			case indexerOK:
				if is.count == 0 {
					empty++
					continue
				}
				entries = append(entries, entry{fmt.Sprintf("%s ✓%d", name, is.count), st.ok, want})
			case indexerPending:
			}
		}
	}
	pending := ""
	if n := s.pendingCount(); n > 0 {
		pending = fmt.Sprintf("%d pending", n)
	}
	summary := func(rest []entry) []string {
		var ok, failed, skipped int
		for i := range rest {
			switch rest[i].outcome {
			case indexerOK:
				ok++
			case indexerFailed:
				failed++
			case indexerSkipped:
				skipped++
			case indexerPending:
			}
		}
		var out []string
		if failed > 0 {
			out = append(out, st.bad.Render(fmt.Sprintf("+%d ✗", failed)))
		}
		if skipped > 0 {
			out = append(out, fmt.Sprintf("+%d skipped", skipped))
		}
		if ok > 0 {
			out = append(out, st.ok.Render(fmt.Sprintf("+%d ✓", ok)))
		}
		if empty > 0 {
			out = append(out, fmt.Sprintf("%d empty", empty))
		}
		return out
	}
	also := ""
	if alts := s.alternativeTitles(); len(alts) > 0 {
		also = st.title.Render(truncate("also as: "+clean(strings.Join(alts, ", ")), max(w/2, 12)))
	}
	build := func(n int) string {
		parts := make([]string, 0, n+5)
		parts = appendNonEmpty(parts, also)
		for i := range entries[:n] {
			parts = append(parts, entries[i].style.Render(entries[i].text))
		}
		parts = append(parts, summary(entries[n:])...)
		return strings.Join(appendNonEmpty(parts, pending), " · ")
	}
	n := 0
	for n < len(entries) && width(build(n+1))+1 <= w {
		n++
	}
	return padStyled(" "+build(n), w)
}

// indexerReport lists every indexer's outcome in the last search.
func (m *Model) indexerReport() []string {
	s := m.lastSearch
	if s == nil {
		return nil
	}
	lines := m.titleReport()
	lines = append(lines, "Indexers in the last search ("+clean(s.query)+")")
	for _, id := range s.order {
		is := s.indexers[id]
		var what string
		switch is.outcome {
		case indexerOK:
			what = fmt.Sprintf("✓ %d results", is.count)
			if is.count == 1 {
				what = "✓ 1 result"
			}
		case indexerFailed:
			what = "✗ " + clean(is.reason)
		case indexerSkipped:
			what = clean(is.reason)
		case indexerPending:
			what = "pending"
		}
		lines = append(lines, fmt.Sprintf("  %-18s %s", clean(id), what))
	}
	return append(lines, "")
}

// titleReport lists the other titles of the last search, with the sources
// that gave each, and every title source's outcome.
func (m *Model) titleReport() []string {
	s := m.lastSearch
	if s == nil || s.titles == nil {
		return nil
	}
	l := s.titles
	lines := []string{"Other titles of the last search"}
	if len(l.Alternatives) == 0 {
		lines = append(lines, "  none found")
	}
	for _, a := range l.Alternatives {
		how := "first match"
		if a.Verified {
			how = "matched"
		}
		lines = append(lines, fmt.Sprintf("  %s · %s by %s", clean(a.Title), how, clean(strings.Join(a.Sources, ", "))))
	}
	if l.Cached {
		lines = append(lines, "  (saved answer of an earlier lookup)")
	}
	for _, rep := range l.Sources {
		name := rep.ID
		if rep.Language != "" {
			name += " (" + rep.Language + ")"
		}
		what := fmt.Sprintf("✓ %d rows, %d titles kept", rep.Rows, rep.Accepted)
		if rep.Err != nil {
			what = "✗ " + core.ErrorText(rep.Err)
		}
		lines = append(lines, fmt.Sprintf("  %-18s %s", clean(name), what))
	}
	return append(lines, "")
}

func appendNonEmpty(parts []string, s string) []string {
	if s == "" {
		return parts
	}
	return append(parts, s)
}

// downloadsRegion draws the downloads pane h lines high and w wide, with
// the details pane on its right while that shows.
func (m *Model) downloadsRegion(w, h int) []string {
	focused := m.focus == focusDownloads
	pw := m.detailsPaneWidth()
	if pw == 0 {
		return m.box("Downloads", m.renderDownloads(w-2, h-2), w, h, focused)
	}
	lw := w - pw
	list := m.box("Downloads", m.renderDownloads(lw-2, h-2), lw, h, focused)
	details := m.box("Details", m.detailsLines(pw-2), pw, h, focused)
	for i := range list {
		list[i] += details[i]
	}
	return list
}

// frame is how a box's border is drawn: its style and its corners, top
// left, top right, bottom left and bottom right.
type frame struct {
	style   lipgloss.Style
	corners [4]string
}

// paneFrame draws the panes: grey with square corners.
func (m *Model) paneFrame() frame {
	return frame{style: m.styles.border, corners: [4]string{"┌", "┐", "└", "┘"}}
}

// dialogFrame draws dialogs: in their own colour with rounded corners, so
// a dialog stands apart from the panes with colour and without it.
func (m *Model) dialogFrame() frame {
	return frame{style: m.styles.dialogBorder, corners: [4]string{"╭", "╮", "╰", "╯"}}
}

// box draws a pane's titled frame of w×h cells around lines.
func (m *Model) box(title string, lines []string, w, h int, focused bool) []string {
	return m.framedBox(m.paneFrame(), title, lines, w, h, focused)
}

// framedBox draws a titled frame of w×h cells around lines.
func (m *Model) framedBox(f frame, title string, lines []string, w, h int, focused bool) []string {
	if h < 2 {
		return nil
	}
	st := m.styles
	t := " " + title + " "
	if focused {
		t = st.title.Render(t)
	} else {
		t = st.titleDim.Render(t)
	}
	top := f.style.Render(f.corners[0]) + t + f.style.Render(strings.Repeat("─", max(w-2-width(t), 0))+f.corners[1])
	out := []string{padStyled(top, w)}
	side := f.style.Render("│")
	for i := 0; i < h-2; i++ {
		content := ""
		if i < len(lines) {
			content = lines[i]
		}
		out = append(out, side+padStyled(content, w-2)+side)
	}
	out = append(out, f.style.Render(f.corners[2]+strings.Repeat("─", max(w-2, 0))+f.corners[3]))
	return out
}

// overlayDialog draws the open dialog centred over body.
func (m *Model) overlayDialog(body []string, w int) {
	d := m.dialog
	dw := min(w-4, 96)
	inner := dw - 4
	maxContent := max(len(body)-4, 1)
	content := d.body(m, inner, maxContent)
	if len(content) > maxContent {
		content = content[:maxContent]
	}
	f := m.dialogFrame()
	box := m.framedBox(f, truncate(d.title(), max(dw-6, 1)), nil, dw, len(content)+4, true)
	side := f.style.Render("│")
	for i, l := range content {
		box[i+1] = side + " " + padStyled(l, inner) + " " + side
	}
	foot := m.styles.dim.Render(truncate(d.footer(), inner))
	box[len(content)+2] = side + " " + padStyled(foot, inner) + " " + side
	box[len(content)+1] = side + strings.Repeat(" ", dw-2) + side
	top := max((len(body)-len(box))/2, 0)
	left := (w - dw) / 2
	for i, l := range box {
		y := top + i
		if y >= len(body) {
			break
		}
		under := body[y]
		body[y] = ansi.Truncate(under, left, "") + l + ansi.TruncateLeft(under, left+dw, "")
	}
}

func (m *Model) helpLine(w int) string {
	var keys [][2]string
	switch {
	case m.dialog != nil:
		keys = [][2]string{{"esc", "close"}}
	case m.focus == focusSearch:
		keys = [][2]string{{"enter", "search"}, {"tab", "lists"}, {"esc", "leave"}, {"ctrl+c", "quit"}, {"ctrl+t", "kind"}}
	case m.focus == focusResults:
		keys = [][2]string{
			{"enter", "download"},
			{"→", "expand"},
			{"←", "collapse"},
			{"i", "details"},
			{"tab", "downloads"},
			{"/", "search"},
			{"esc", "close"},
			{"?", "help"},
			{"q", "quit"},
		}
	default:
		keys = [][2]string{
			{"p", "pause"},
			{"f", "files"},
			{"s", "subs"},
			{"d", "remove"},
			{"D", "delete"},
			{"o", "open"},
			{"i", "details"},
			{"/", "search"},
			{"?", "help"},
			{"q", "quit"},
		}
	}
	var b strings.Builder
	used := 0
	for _, k := range keys {
		item := k[0] + " " + k[1]
		if used+width(item)+2 > w {
			break
		}
		b.WriteString(" " + m.styles.key.Render(k[0]) + " " + m.styles.dim.Render(k[1]) + " ")
		used += width(item) + 2
	}
	return padStyled(b.String(), w)
}

// statusBar shows the current notice or the last error on the left, and
// the network binding, the API state, startup warnings and the all-time
// totals on the right. Each fact appears once, and text is shortened only
// when the line is really full; the totals are left out rather than
// shortened.
func (m *Model) statusBar(w int) string {
	st := m.styles
	ns := m.network
	var netText string
	netStyle := st.ok
	switch {
	case ns.Interface == "":
	case !ns.Up:
		netText, netStyle = "network down: "+clean(ns.Reason), st.bad
	case ns.Degraded:
		netText, netStyle = "bound to "+clean(ns.Interface)+" (degraded: "+clean(ns.Reason)+")", st.warn
	default:
		netText = "bound to " + clean(ns.Interface)
	}
	var warnText, more string
	if len(m.warnings) > 0 {
		warnText = "⚠ " + clean(m.warnings[0])
		if len(m.warnings) > 1 {
			more = fmt.Sprintf(" (+%d more, ? for all)", len(m.warnings)-1)
		}
	}

	left, leftStyle := "", st.notice
	switch {
	case m.notice.text != "" && m.now().Before(m.notice.until):
		left = clean(m.notice.text)
		if m.notice.err {
			leftStyle = st.errText
		}
	case m.lastErr != "":
		left, leftStyle = "last error: "+clean(m.lastErr), st.dim
	}
	if netText != "" && left != "" && (strings.Contains(left, netText) || strings.Contains(netText, strings.TrimPrefix(left, "last error: "))) {
		left = ""
	}
	apiText, apiStyle := m.apiText()
	if apiText != "" {
		if netText == "" {
			netText, netStyle = apiText, apiStyle
		} else {
			netText = netStyle.Render(netText) + "  " + apiStyle.Render(apiText)
			netStyle = lipgloss.Style{}
		}
	}

	avail := w - 3 // leading space, gap, trailing space
	rightW := func() int {
		n := width(netText)
		if warnText != "" {
			if n > 0 {
				n += 2
			}
			n += width(warnText) + width(more)
		}
		return n
	}
	if width(left)+rightW() > avail {
		// Each side keeps at least half when both need more.
		leftRoom := max(avail-rightW(), min(width(left), avail/2))
		left = truncate(left, leftRoom)
		rightRoom := avail - width(left)
		if width(netText) > rightRoom {
			netText = truncate(netText, rightRoom)
			warnText, more = "", ""
		}
		if warnText != "" {
			room := rightRoom - width(netText) - width(more)
			if netText != "" {
				room -= 2
			}
			if room < 4 {
				warnText, more = "", ""
			} else {
				warnText = truncate(warnText, room)
			}
		}
	}
	var right []string
	if netText != "" {
		right = append(right, netStyle.Render(netText))
	}
	if warnText != "" {
		right = append(right, st.warn.Render(warnText+more))
	}
	if t := m.totalsText(); t != "" && width(left)+width(strings.Join(append(right, t), "  ")) <= avail {
		right = append(right, st.dim.Render(t))
	}
	rightText := strings.Join(right, "  ")
	if left != "" {
		left = leftStyle.Render(left)
	}
	gap := max(w-1-width(left)-width(rightText), 1)
	return padStyled(" "+left+strings.Repeat(" ", gap)+rightText, w)
}

// totalsText is the bytes sent and received across all downloads ever
// listed, and their ratio; empty before anything was transferred.
func (m *Model) totalsText() string {
	t := m.totals
	if t.Uploaded == 0 && t.Downloaded == 0 {
		return ""
	}
	return fmt.Sprintf("↑ %s ↓ %s ratio %.2f", humanBytes(t.Uploaded), humanBytes(t.Downloaded), t.Ratio())
}

// apiText is the status bar's report of the local HTTP API; empty when the
// API is turned off.
func (m *Model) apiText() (string, lipgloss.Style) {
	if m.api == nil {
		return "", lipgloss.Style{}
	}
	if m.api.Err != "" {
		return "API off: " + clean(m.api.Err), m.styles.bad
	}
	return "API " + clean(m.api.Addr), m.styles.ok
}
