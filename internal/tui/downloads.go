package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/subtitles"
	"github.com/pswies/torremancer/internal/torrent"
)

// downloadsState is the download list as of the latest snapshot.
type downloadsState struct {
	items  []torrent.Status
	subs   map[torrent.ID]map[string]subtitles.Status
	cursor int
	scroll int // first visible item
	// detail is the file list of the download the details pane shows.
	detail detailFiles
}

func (d *downloadsState) index(id torrent.ID) int {
	return slices.IndexFunc(d.items, func(s torrent.Status) bool { return s.ID == id })
}

func (d *downloadsState) current() (torrent.Status, bool) {
	if d.cursor < 0 || d.cursor >= len(d.items) {
		return torrent.Status{}, false
	}
	return d.items[d.cursor], true
}

// refresh reconciles the download list with the engine's snapshot, keeping
// the cursor on the same download.
func (m *Model) refresh() {
	if m.opts.API != nil {
		st := m.opts.API()
		m.api = &st
	}
	if m.opts.Engine == nil {
		return
	}
	d := &m.downloads
	var curID torrent.ID
	if cur, ok := d.current(); ok {
		curID = cur.ID
	}
	d.items = m.opts.Engine.Snapshot()
	m.network = m.opts.Engine.NetworkStatus()
	m.totals = m.opts.Engine.Totals()
	if curID != "" {
		if i := d.index(curID); i >= 0 {
			d.cursor = i
		}
	}
	m.refreshSubtitles()
	m.clampScroll()
	m.refreshDetailFiles()
}

func (m *Model) refreshSubtitles() {
	if m.opts.Subtitles == nil {
		return
	}
	subs := make(map[torrent.ID]map[string]subtitles.Status, len(m.downloads.items))
	for i := range m.downloads.items {
		id := m.downloads.items[i].ID
		if st := m.opts.Subtitles.Statuses(id); st != nil {
			subs[id] = st
		}
	}
	m.downloads.subs = subs
}

func (m *Model) downloadName(id torrent.ID) string {
	if i := m.downloads.index(id); i >= 0 {
		return clean(m.downloads.items[i].Name)
	}
	return string(id)
}

// activeDownloads counts downloads that are transferring or waiting to.
func (m *Model) activeDownloads() int {
	n := 0
	for i := range m.downloads.items {
		switch m.downloads.items[i].State {
		case torrent.StateQueued, torrent.StateMetadata, torrent.StateNoMetadata,
			torrent.StateDownloading, torrent.StateSeeding:
			n++
		case torrent.StateDone, torrent.StatePaused, torrent.StateError, torrent.StateNetworkDown:
		}
	}
	return n
}

func (m *Model) focusDownload(i int) {
	m.downloads.cursor = i
	m.setFocus(focusDownloads)
	m.clampScroll()
}

func (m *Model) downloadsKey(k string) tea.Cmd {
	d := &m.downloads
	per := m.downloadRowHeight()
	h := max(m.downloadsHeight()/per, 1)
	switch k {
	case "up", "k":
		d.cursor--
	case "down", "j":
		d.cursor++
	case "pgup":
		d.cursor -= h
	case "pgdown":
		d.cursor += h
	case "home", "g":
		d.cursor = 0
	case "end", "G":
		d.cursor = len(d.items) - 1
	}
	m.clampScroll()
	cur, ok := d.current()
	if !ok {
		return nil
	}
	if cur.ID != d.detail.id {
		m.refreshDetailFiles()
	}
	eng := m.opts.Engine
	name := clean(cur.Name)
	id := cur.ID
	switch k {
	case "p":
		if cur.State == torrent.StatePaused || cur.State == torrent.StateError {
			return runAction(actResume, id, name, func() error { return eng.Resume(id) })
		}
		return runAction(actPause, id, name, func() error { return eng.Pause(id) })
	case "f":
		return func() tea.Msg {
			files, err := eng.Files(id)
			return actionMsg{kind: actFiles, id: id, name: name, files: files, err: err}
		}
	case "s":
		return m.openSubtitlePicker(cur)
	case "d":
		m.dialog = &confirmDialog{
			heading: "Remove download",
			text:    "Remove " + name + " from the list? Its files stay on disk.",
			yes:     true,
			onYes:   m.removeCmd(id, name, false),
		}
	case "D":
		m.dialog = &confirmDialog{
			heading: "Remove download and data",
			text:    "Remove " + name + " and DELETE its downloaded files?",
			yes:     false,
			onYes:   m.removeCmd(id, name, true),
		}
	case "o":
		path, open := cur.Path, m.opts.OpenPath
		return runAction(actOpen, id, name, func() error {
			if path == "" {
				return errors.New("location not known yet")
			}
			if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
				path = filepath.Dir(path)
			}
			return open(path)
		})
	case "i":
		m.dialog = newDownloadDetails(cur, m.downloads.subs[id], m.languages)
	case "K", "shift+up":
		return m.moveCmd(id, name, torrent.MoveUp)
	case "J", "shift+down":
		return m.moveCmd(id, name, torrent.MoveDown)
	case "T":
		return m.moveCmd(id, name, torrent.MoveTop)
	case "B":
		return m.moveCmd(id, name, torrent.MoveBottom)
	}
	return nil
}

// moveCmd changes the download's place in the list; the refresh that
// follows keeps the cursor on it.
func (m *Model) moveCmd(id torrent.ID, name string, to torrent.MoveTo) tea.Cmd {
	eng := m.opts.Engine
	return runAction(actMove, id, name, func() error {
		_, err := eng.Move(id, torrent.MoveRequest{To: to})
		return err
	})
}

func (m *Model) removeCmd(id torrent.ID, name string, deleteData bool) tea.Cmd {
	eng := m.opts.Engine
	kind := actRemove
	if deleteData {
		kind = actRemoveData
	}
	return runAction(kind, id, name, func() error { return eng.Remove(id, deleteData) })
}

func (m *Model) openSubtitlePicker(cur torrent.Status) tea.Cmd {
	if m.opts.Subtitles == nil {
		return nil
	}
	if m.downloads.subs[cur.ID] == nil {
		m.setNotice("Subtitles are searched once the download completes", false)
		return nil
	}
	langs := m.subtitleLanguages(cur.ID)
	if len(langs) == 1 {
		return m.candidatesCmd(cur.ID, clean(cur.Name), langs[0])
	}
	m.dialog = &languageDialog{id: cur.ID, name: clean(cur.Name), langs: langs}
	return nil
}

// subtitleLanguages lists the configured languages first, then any other
// language with a status.
func (m *Model) subtitleLanguages(id torrent.ID) []string {
	langs := append([]string(nil), m.languages...)
	var extra []string
	for l := range m.downloads.subs[id] {
		if !slices.Contains(langs, l) {
			extra = append(extra, l)
		}
	}
	sort.Strings(extra)
	return append(langs, extra...)
}

func (m *Model) candidatesCmd(id torrent.ID, name, lang string) tea.Cmd {
	subs := m.opts.Subtitles
	m.dialog = &candidatesDialog{id: id, name: name, lang: lang, loading: true}
	return func() tea.Msg {
		c, err := subs.Candidates(context.Background(), id, lang)
		return actionMsg{kind: actCandidates, id: id, name: name, lang: lang, candidates: c, err: err}
	}
}

func (m *Model) clampScroll() {
	d := &m.downloads
	d.cursor = min(max(d.cursor, 0), max(len(d.items)-1, 0))
	visible := max(m.downloadsHeight()/m.downloadRowHeight(), 1)
	if d.cursor < d.scroll {
		d.scroll = d.cursor
	}
	if d.cursor >= d.scroll+visible {
		d.scroll = d.cursor - visible + 1
	}
	d.scroll = min(max(d.scroll, 0), max(len(d.items)-visible, 0))
	m.results.clamp(m.resultsHeight())
}

// downloadRowHeight is the number of lines per download: two when the
// terminal is wide enough for the mock-up layout.
func (m *Model) downloadRowHeight() int {
	if m.width >= 80 {
		return 2
	}
	return 1
}

// displayName is the download's title as parsed when known, else its name.
func displayName(s torrent.Status) string {
	r := s.Release
	if r.Title == "" {
		return clean(s.Name)
	}
	parts := []string{clean(r.Title)}
	switch r.Kind {
	case release.KindEpisode:
		parts = append(parts, sprintf("S%02dE%02d", r.Season, r.Episode))
	case release.KindSeasonPack:
		parts = append(parts, sprintf("Season %d", r.Season))
	case release.KindMovie, release.KindAlbum, release.KindCollection, release.KindOther:
		if r.Year > 0 {
			parts = append(parts, sprintf("(%d)", r.Year))
		}
	}
	if r.Resolution != "" {
		parts = append(parts, clean(r.Resolution))
	}
	return strings.Join(parts, " ")
}

// subtitleGlyphs are the per-language status marks on a download row.
var subtitleGlyphs = map[subtitles.Status]string{
	subtitles.StatusPending:     "…",
	subtitles.StatusExact:       "✓",
	subtitles.StatusApproximate: "≈",
	subtitles.StatusNone:        "✗",
	subtitles.StatusEmbedded:    "▣",
}

func (m *Model) subsText(id torrent.ID) string {
	st := m.downloads.subs[id]
	if len(st) == 0 {
		return ""
	}
	var parts []string
	for _, l := range m.subtitleLanguages(id) {
		s, ok := st[l]
		if !ok {
			continue
		}
		g := subtitleGlyphs[s]
		if g == "" {
			g = "?"
		}
		parts = append(parts, clean(l)+" "+g)
	}
	return "subs " + strings.Join(parts, " ")
}

func stateStyle(st styles, s torrent.State) lipgloss.Style {
	switch s {
	case torrent.StateError, torrent.StateNetworkDown:
		return st.bad
	case torrent.StateSeeding, torrent.StateDone:
		return st.ok
	case torrent.StatePaused, torrent.StateQueued:
		return st.dim
	case torrent.StateDownloading, torrent.StateMetadata, torrent.StateNoMetadata:
	}
	return lipgloss.Style{}
}

// stateText is the state column: the state, the place in line of a queued
// download, or the reason of a failed one.
func stateText(s torrent.Status) string {
	switch {
	case s.State == torrent.StateQueued && s.QueuePosition > 0:
		return sprintf("queued #%d", s.QueuePosition)
	case s.State == torrent.StateError && s.Err != "":
		return string(s.State) + ": " + clean(s.Err)
	}
	return string(s.State)
}

func etaText(s torrent.Status) string {
	switch s.State {
	case torrent.StateDownloading:
		return "ETA " + formatETA(s.ETA)
	case torrent.StateMetadata, torrent.StateNoMetadata:
		return "ETA ∞"
	case torrent.StateQueued, torrent.StateSeeding, torrent.StateDone, torrent.StatePaused,
		torrent.StateError, torrent.StateNetworkDown:
	}
	return ""
}

// sentText is the amount sent and the ratio, with the ratio at which
// seeding stops when seeding is on.
func sentText(s torrent.Status) string {
	t := sprintf("↑ %s · ratio %.2f", humanBytes(s.Uploaded), s.Ratio)
	if g := s.Seeding.RatioGoal; g > 0 {
		t += sprintf(" / %.2f", g)
	}
	return t
}

// barText is the bar and the percentage next to it: seeding progress while
// seeding, download progress otherwise.
func barText(st styles, s torrent.Status) (string, string, lipgloss.Style) {
	if s.State == torrent.StateSeeding {
		return seedBar(s.Seeding.Progress, 10), share(s.Seeding.Progress), st.ok
	}
	return progressBar(s.Progress, 10), percent(s.Completed, s.Size), st.accent
}

func peersText(s torrent.Status) string {
	return sprintf("S:%d(%s) L:%d(%s)", s.ConnectedSeeders, count(s.SwarmSeeders), s.ConnectedLeechers, count(s.SwarmLeechers))
}

// renderDownloads renders the visible part of the download list, each line
// exactly w cells wide.
func (m *Model) renderDownloads(w, h int) []string {
	d := &m.downloads
	if len(d.items) == 0 {
		return []string{pad(" No downloads yet. Press / to search.", w)}
	}
	st := m.styles
	per := m.downloadRowHeight()
	var out []string
	for i := d.scroll; i < len(d.items) && len(out)+per <= max(h, per); i++ {
		s := d.items[i]
		lines := m.downloadLines(s, w-2)
		for j, line := range lines {
			marker := "  "
			if i == d.cursor {
				if j == 0 {
					marker = "› "
				}
				if m.focus == focusDownloads {
					line = st.cursor.Render(stripANSI(line))
				}
			}
			out = append(out, marker+line)
		}
	}
	return out
}

func (m *Model) downloadLines(s torrent.Status, w int) []string {
	st := m.styles
	state := stateText(s)
	bar, pct, barStyle := barText(st, s)
	stateStyled := stateStyle(st, s.State)
	if m.downloadRowHeight() == 1 {
		return []string{fitCells([]cell{
			{col: colTitle, text: displayName(s), w: 12, flex: true},
			{col: colBar, text: bar, w: 10, style: barStyle},
			{col: colPercent, text: pct, w: 4, right: true},
			{col: colDownRate, text: "↓" + humanRate(s.DownloadRate), w: 6},
			{col: colState, text: state, w: 11, style: stateStyled},
			{col: colSubs, text: m.subsText(s.ID), w: 10},
		}, w)}
	}
	line1 := fitCells([]cell{
		{col: colTitle, text: displayName(s), w: 16, flex: true},
		{col: colBar, text: bar, w: 10, style: barStyle},
		{col: colPercent, text: pct, w: 4, right: true},
		{col: colSize, text: knownSize(s.Size), w: 5, right: true},
		{col: colDownRate, text: "↓" + humanRate(s.DownloadRate), w: 6},
		{col: colUpRate, text: "↑" + humanRate(s.UploadRate), w: 6},
	}, w)
	line2 := fitCells([]cell{
		{col: colTitle, text: "", w: 1},
		{col: colSwarm, text: peersText(s), w: 20, style: st.dim},
		{col: colSent, text: sentText(s), w: 30, style: st.dim},
		{col: colETA, text: etaText(s), w: 12},
		{col: colState, text: state, w: 14, flex: true, style: stateStyled},
		{col: colSubs, text: m.subsText(s.ID), w: 22, right: true},
	}, w)
	return []string{line1, line2}
}
