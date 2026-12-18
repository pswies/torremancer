package tui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/pswies/torremancer/internal/core"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/torrent"
)

// resultsState is the grouped result list and its cursor.
type resultsState struct {
	groups   []release.Group
	expanded map[string]bool // by Group.Key
	rows     []rowPos
	cursor   int
	scroll   int
}

// rowPos points at a group header (r == -1) or one of its releases.
type rowPos struct{ g, r int }

// rowRef identifies a row across regroupings.
type rowRef struct {
	group   string
	release string // empty for a group header
}

// releaseKey is a release's identity: its info-hash, or the first link of
// its first source when no hash is known yet.
func releaseKey(r release.Release) string {
	if r.InfoHash != "" {
		return r.InfoHash
	}
	if len(r.Sources) > 0 {
		s := r.Sources[0]
		for _, v := range []string{s.TorrentURL, s.DetailsURL, s.Magnet} {
			if v != "" {
				return "u:" + v
			}
		}
	}
	return "t:" + r.Title
}

func (rs *resultsState) rebuildRows() {
	rs.rows = rs.rows[:0]
	for gi, g := range rs.groups {
		rs.rows = append(rs.rows, rowPos{gi, -1})
		if g.Kind == release.KindOther || rs.expanded[g.Key] {
			for ri := range g.Releases {
				rs.rows = append(rs.rows, rowPos{gi, ri})
			}
		}
	}
}

func (rs *resultsState) ref(i int) (rowRef, bool) {
	if i < 0 || i >= len(rs.rows) {
		return rowRef{}, false
	}
	p := rs.rows[i]
	g := rs.groups[p.g]
	ref := rowRef{group: g.Key}
	if p.r >= 0 {
		ref.release = releaseKey(g.Releases[p.r])
	}
	return ref, true
}

func (rs *resultsState) find(ref rowRef) int {
	header := -1
	for i, p := range rs.rows {
		g := rs.groups[p.g]
		if g.Key != ref.group {
			continue
		}
		if p.r < 0 {
			header = i
			if ref.release == "" {
				return i
			}
			continue
		}
		if releaseKey(g.Releases[p.r]) == ref.release {
			return i
		}
	}
	return header
}

// setGroups replaces the groups and keeps the cursor on the same group and
// release, at the same position in the pane.
func (rs *resultsState) setGroups(groups []release.Group, height int) {
	ref, had := rs.ref(rs.cursor)
	offset := rs.cursor - rs.scroll
	rs.groups = groups
	rs.rebuildRows()
	if !had {
		rs.cursor, rs.scroll = 0, 0
		rs.clamp(height)
		return
	}
	if i := rs.find(ref); i >= 0 {
		rs.cursor = i
		rs.scroll = i - offset
	}
	rs.clamp(height)
}

// relayout rebuilds the rows after an expand or collapse and puts the
// cursor on ref.
func (rs *resultsState) relayout(ref rowRef, height int) {
	rs.rebuildRows()
	if i := rs.find(ref); i >= 0 {
		rs.cursor = i
	}
	rs.clamp(height)
}

// clamp keeps the cursor inside the list and visible in a pane of height
// rows.
func (rs *resultsState) clamp(height int) {
	n := len(rs.rows)
	rs.cursor = min(max(rs.cursor, 0), max(n-1, 0))
	if height <= 0 {
		rs.scroll = 0
		return
	}
	if rs.cursor < rs.scroll {
		rs.scroll = rs.cursor
	}
	if rs.cursor >= rs.scroll+height {
		rs.scroll = rs.cursor - height + 1
	}
	rs.scroll = min(max(rs.scroll, 0), max(n-height, 0))
}

func (rs *resultsState) move(delta, height int) {
	rs.cursor += delta
	rs.clamp(height)
}

func (rs *resultsState) current() (release.Group, int, bool) {
	if rs.cursor < 0 || rs.cursor >= len(rs.rows) {
		return release.Group{}, 0, false
	}
	p := rs.rows[rs.cursor]
	return rs.groups[p.g], p.r, true
}

func (m *Model) resultsKey(k string) tea.Cmd {
	rs := &m.results
	h := m.resultsHeight()
	switch k {
	case "up", "k":
		rs.move(-1, h)
	case "down", "j":
		rs.move(1, h)
	case "pgup":
		rs.move(-max(h-1, 1), h)
	case "pgdown":
		rs.move(max(h-1, 1), h)
	case "home", "g":
		rs.move(-len(rs.rows), h)
	case "end", "G":
		rs.move(len(rs.rows), h)
	case "right", "l", "space":
		m.expand(true)
	case "left", "h":
		m.expand(false)
	case "enter":
		return m.enterResult()
	case "i":
		g, r, ok := rs.current()
		if ok {
			m.dialog = newReleaseDetails(g, r)
		}
	}
	return nil
}

func (m *Model) expand(open bool) {
	rs := &m.results
	g, r, ok := rs.current()
	if !ok || g.Kind == release.KindOther {
		return
	}
	if open && r >= 0 {
		return
	}
	rs.expanded[g.Key] = open
	rs.relayout(rowRef{group: g.Key}, m.resultsHeight())
}

func (m *Model) enterResult() tea.Cmd {
	g, r, ok := m.results.current()
	if !ok {
		return nil
	}
	if r < 0 {
		if g.Kind == release.KindOther {
			return nil
		}
		if g.Best < 0 || g.Best >= len(g.Releases) {
			m.expand(true)
			m.setNotice("No release qualifies as the best pick; choose one", false)
			return nil
		}
		r = g.Best
	}
	return m.startDownload(g, g.Releases[r])
}

// startDownload adds a release, or focuses its download when it is already
// in the list.
func (m *Model) startDownload(g release.Group, r release.Release) tea.Cmd {
	if r.InfoHash != "" {
		if i := m.downloads.index(torrent.ID(r.InfoHash)); i >= 0 {
			m.focusDownload(i)
			m.setNotice("Already in downloads: "+clean(m.downloads.items[i].Name), false)
			return nil
		}
	}
	searcher, engine, log, query := m.opts.Searcher, m.opts.Engine, m.opts.Logger, m.search.query
	name := clean(r.Title)
	m.setNotice("Adding "+name+"…", false)
	return func() tea.Msg {
		id, err := core.AddRelease(context.Background(), searcher, engine, log, query, g, r)
		return actionMsg{kind: actAdd, id: id, name: name, err: err}
	}
}

// renderResults renders the visible rows of the results pane, each exactly
// w cells wide.
func (m *Model) renderResults(w, h int) []string {
	rs := &m.results
	st := m.styles
	if len(rs.rows) == 0 {
		msg := "Searching…"
		if m.search.done {
			msg = "No results."
		}
		return []string{pad(" "+msg, w)}
	}
	var out []string
	for i := rs.scroll; i < len(rs.rows) && len(out) < h; i++ {
		p := rs.rows[i]
		g := rs.groups[p.g]
		isCursor := i == rs.cursor
		var line string
		if p.r < 0 {
			line = m.groupRow(g, w-2)
		} else {
			line = m.releaseRow(g, p.r, w-2)
		}
		marker := "  "
		if isCursor {
			marker = "› "
			if m.focus == focusResults {
				line = st.cursor.Render(stripANSI(line))
			}
		}
		out = append(out, marker+line)
	}
	return out
}

func (m *Model) groupRow(g release.Group, w int) string {
	st := m.styles
	glyph := "▸ "
	if g.Kind == release.KindOther || m.results.expanded[g.Key] {
		glyph = "▾ "
	}
	title := clean(g.Title)
	if g.Kind == release.KindOther {
		title = release.OtherTitle
	}
	if l := groupLabel(g); l != "" {
		title += " " + l
	}
	n := len(g.Releases)
	countText := sprintf("%d releases", n)
	if n == 1 {
		countText = "1 release"
	}
	best := ""
	if g.Kind != release.KindOther {
		switch {
		case g.Best >= 0 && g.Best < n && g.Kind.IsMusic():
			r := g.Releases[g.Best]
			best = strings.Join(nonEmpty("★", clean(r.Format), knownSize(r.Size), "S:"+count(r.Seeders)), " ")
		case g.Best >= 0 && g.Best < n:
			r := g.Releases[g.Best]
			best = strings.Join(nonEmpty("★", clean(r.Resolution), sourceName(r.Source), clean(r.Codec),
				knownSize(r.Size), "S:"+count(r.Seeders)), " ")
		default:
			best = "no best pick"
		}
	}
	cells := []cell{
		{col: colTitle, text: glyph + title, w: 20, flex: true, style: st.title},
		{col: colCount, text: countText, w: 12, right: true, style: st.dim},
		{col: colBest, text: best, w: 34, style: st.dim},
	}
	return fitCells(cells, w)
}

func (m *Model) releaseRow(g release.Group, ri, w int) string {
	st := m.styles
	r := g.Releases[ri]
	var flags []string
	if ri == g.Best {
		flags = append(flags, "★")
	}
	if r.HasFlag(release.FlagCam) {
		flags = append(flags, "cam")
	}
	if r.HasFlag(release.FlagSuspicious) {
		flags = append(flags, "⚠")
	}
	if r.HasFlag(release.FlagTrusted) {
		flags = append(flags, "✓")
	}
	flagStyle := st.dim
	if r.HasFlag(release.FlagCam) || r.HasFlag(release.FlagSuspicious) {
		flagStyle = st.warn
	} else if ri == g.Best {
		flagStyle = st.accent
	}
	seedStyle := st.ok
	if r.Seeders == 0 {
		seedStyle = st.bad
	}
	var cells []cell
	switch {
	case g.Kind == release.KindOther:
		cells = []cell{{col: colTitle, text: "  " + clean(r.Title), w: 18, flex: true}}
	case g.Kind.IsMusic():
		format := r.Format
		if format == "" {
			format = "—"
		}
		cells = []cell{{col: colQuality, text: "  " + clean(format), w: 15}}
	default:
		cells = []cell{
			{col: colQuality, text: "  " + strings.Join(nonEmpty(r.Resolution, sourceName(r.Source)), " "), w: 15},
			{col: colCodec, text: clean(r.Codec), w: 5},
			{col: colHDR, text: clean(r.HDR), w: 8},
		}
	}
	cells = append(cells,
		cell{col: colSize, text: knownSize(r.Size), w: 5, right: true},
		cell{col: colSeeders, text: "S:" + count(r.Seeders), w: 7, style: seedStyle},
		cell{col: colLeechers, text: "L:" + count(r.Leechers), w: 6, style: st.dim},
		cell{col: colSources, text: sourceIDs(r), w: 14, flex: g.Kind != release.KindOther, style: st.dim},
		cell{col: colFlags, text: strings.Join(flags, " "), w: 9, style: flagStyle},
	)
	return fitCells(cells, w)
}

func sourceIDs(r release.Release) string {
	seen := make(map[string]bool)
	var ids []string
	for i := range r.Sources {
		id := clean(r.Sources[i].IndexerID)
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return strings.Join(ids, ",")
}

func nonEmpty(parts ...string) []string {
	var out []string
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
