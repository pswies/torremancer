package tui

import (
	"context"
	"slices"
	"sort"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/subtitles"
	"github.com/pswies/torremancer/internal/torrent"
)

// dialog is a modal box drawn over the panes. It receives every key while
// open and closes itself by clearing Model.dialog.
type dialog interface {
	title() string
	update(m *Model, msg tea.Msg) tea.Cmd
	// body renders the content lines for an inner width w and at most h
	// lines.
	body(m *Model, w, h int) []string
	// footer is the key hint shown under the content.
	footer() string
}

func wrap(s string, w int) []string {
	return strings.Split(ansi.Wrap(s, max(w, 1), " ,/"), "\n")
}

func keyOf(msg tea.Msg) string {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		return k.String()
	}
	return ""
}

// listNav moves a cursor over n rows for the usual navigation keys and
// reports whether k was one of them.
func listNav(k string, cursor *int, n, page int) bool {
	switch k {
	case "up", "k":
		*cursor--
	case "down", "j":
		*cursor++
	case "pgup":
		*cursor -= max(page, 1)
	case "pgdown":
		*cursor += max(page, 1)
	case "home", "g":
		*cursor = 0
	case "end", "G":
		*cursor = n - 1
	default:
		return false
	}
	*cursor = min(max(*cursor, 0), max(n-1, 0))
	return true
}

// window returns the first row to show so that cursor is visible in h rows.
func window(cursor, scroll, n, h int) int {
	if cursor < scroll {
		scroll = cursor
	}
	if cursor >= scroll+h {
		scroll = cursor - h + 1
	}
	return min(max(scroll, 0), max(n-h, 0))
}

// cursorRow prefixes a list row with the cursor marker and highlights the
// row under the cursor; other rows get style.
func cursorRow(st styles, line string, isCursor bool, style lipgloss.Style) string {
	if isCursor {
		return "› " + st.cursor.Render(stripANSI(line))
	}
	return "  " + style.Render(stripANSI(line))
}

// confirmDialog asks a yes/no question.
type confirmDialog struct {
	heading string
	text    string
	yes     bool // the highlighted choice
	onYes   tea.Cmd
	// quit marks the quit confirmation, which Ctrl+C also accepts.
	quit bool
}

func (d *confirmDialog) title() string { return d.heading }

func (d *confirmDialog) update(m *Model, msg tea.Msg) tea.Cmd {
	switch keyOf(msg) {
	case "y", "Y":
		m.dialog = nil
		return d.onYes
	case "n", "N", "esc", "q":
		m.dialog = nil
	case "enter":
		m.dialog = nil
		if d.yes {
			return d.onYes
		}
	case "left", "right", "tab", "shift+tab", "h", "l":
		d.yes = !d.yes
	}
	return nil
}

func (d *confirmDialog) body(m *Model, w, _ int) []string {
	lines := wrap(d.text, w)
	yes, no := "  Yes  ", "  No  "
	if d.yes {
		yes = "[ Yes ]"
	} else {
		no = "[ No ]"
	}
	return append(lines, "", "   "+m.styles.selected.Render(yes)+"   "+no)
}

func (d *confirmDialog) footer() string { return "y yes · n no · ←/→ choose · enter confirm" }

func newQuitDialog(active int) *confirmDialog {
	what := "1 download is active."
	if active != 1 {
		what = sprintf("%d downloads are active.", active)
	}
	return &confirmDialog{
		heading: "Quit",
		text:    what + " Quit anyway? Downloads pause and resume on the next start.",
		yes:     true,
		onYes:   tea.Quit,
		quit:    true,
	}
}

// filePicker chooses the files of a torrent to download.
type filePicker struct {
	id     torrent.ID
	name   string
	files  []torrent.File
	sel    []bool
	cursor int
	scroll int
	page   int
}

func newFilePicker(id torrent.ID, name string, files []torrent.File) *filePicker {
	p := &filePicker{id: id, name: name, files: files, sel: make([]bool, len(files))}
	for i, f := range files {
		p.sel[i] = f.Selected
	}
	return p
}

func (p *filePicker) title() string { return "Files · " + p.name }

func (p *filePicker) update(m *Model, msg tea.Msg) tea.Cmd {
	k := keyOf(msg)
	if listNav(k, &p.cursor, len(p.files), p.page) {
		return nil
	}
	switch k {
	case "space", "x":
		if p.cursor < len(p.sel) {
			p.sel[p.cursor] = !p.sel[p.cursor]
		}
	case "a":
		for i := range p.sel {
			p.sel[i] = true
		}
	case "n":
		for i := range p.sel {
			p.sel[i] = false
		}
	case "esc", "q":
		m.dialog = nil
	case "enter":
		var idx []int
		for i, s := range p.sel {
			if s {
				idx = append(idx, p.files[i].Index)
			}
		}
		if len(idx) == 0 {
			m.setNotice("Select at least one file", true)
			return nil
		}
		m.dialog = nil
		eng, id := m.opts.Engine, p.id
		return runAction(actSetFiles, id, p.name, func() error { return eng.SetFileSelection(id, idx) })
	}
	return nil
}

func (p *filePicker) body(m *Model, w, h int) []string {
	var total int64
	n := 0
	for i, f := range p.files {
		if p.sel[i] {
			total += f.Length
			n++
		}
	}
	head := sprintf("%d of %d files selected, %s", n, len(p.files), humanSize(total))
	rows := max(h-2, 1)
	p.page = rows
	p.scroll = window(p.cursor, p.scroll, len(p.files), rows)
	out := []string{head, ""}
	for i := p.scroll; i < len(p.files) && i < p.scroll+rows; i++ {
		f := p.files[i]
		box := "[ ]"
		if p.sel[i] {
			box = "[x]"
		}
		pct := percent(f.Completed, f.Length)
		line := fitCells([]cell{
			{col: colTitle, text: box + " " + clean(f.Path), w: 10, flex: true},
			{col: colSize, text: humanSize(f.Length), w: 5, right: true},
			{col: colPercent, text: pct, w: 4, right: true},
		}, w-2)
		out = append(out, cursorRow(m.styles, line, i == p.cursor, lipgloss.Style{}))
	}
	return out
}

func (p *filePicker) footer() string {
	return "space toggle · a all · n none · enter apply · esc cancel"
}

// languageDialog picks the subtitle language whose candidates to list.
type languageDialog struct {
	id     torrent.ID
	name   string
	langs  []string
	cursor int
}

func (d *languageDialog) title() string { return "Subtitles · " + d.name }

func (d *languageDialog) update(m *Model, msg tea.Msg) tea.Cmd {
	k := keyOf(msg)
	if listNav(k, &d.cursor, len(d.langs), len(d.langs)) {
		return nil
	}
	switch k {
	case "esc", "q":
		m.dialog = nil
	case "enter":
		return m.candidatesCmd(d.id, d.name, d.langs[d.cursor])
	}
	return nil
}

func (d *languageDialog) body(m *Model, w, _ int) []string {
	out := []string{"Choose a language:", ""}
	st := m.downloads.subs[d.id]
	for i, l := range d.langs {
		mark := subtitleGlyphs[st[l]]
		line := pad(sprintf("%-6s %s %s", clean(l), mark, statusWord(st[l])), w-2)
		out = append(out, cursorRow(m.styles, line, i == d.cursor, lipgloss.Style{}))
	}
	return out
}

func (d *languageDialog) footer() string { return "enter choose · esc cancel" }

func statusWord(s subtitles.Status) string {
	switch s {
	case subtitles.StatusExact:
		return "exact match"
	case subtitles.StatusApproximate:
		return "matched by name"
	case subtitles.StatusNone:
		return "none found"
	case subtitles.StatusEmbedded:
		return "embedded in the video"
	case subtitles.StatusPending:
		return "searching"
	}
	return "not searched"
}

// candidatesDialog lists the subtitle candidates for one language; choosing
// one replaces the saved file.
type candidatesDialog struct {
	id         torrent.ID
	name       string
	lang       string
	loading    bool
	candidates []subtitles.Candidate
	cursor     int
	scroll     int
	page       int
}

func (d *candidatesDialog) title() string { return "Subtitles (" + clean(d.lang) + ") · " + d.name }

func (d *candidatesDialog) update(m *Model, msg tea.Msg) tea.Cmd {
	k := keyOf(msg)
	if listNav(k, &d.cursor, len(d.candidates), d.page) {
		return nil
	}
	switch k {
	case "esc", "q":
		m.dialog = nil
	case "enter":
		if d.loading || len(d.candidates) == 0 {
			return nil
		}
		c := d.candidates[d.cursor]
		m.dialog = nil
		m.setNotice("Downloading subtitle…", false)
		subs, id, name := m.opts.Subtitles, d.id, d.name
		return func() tea.Msg {
			err := subs.Replace(context.Background(), id, c)
			return actionMsg{kind: actReplace, id: id, name: name, lang: c.Language, err: err}
		}
	}
	return nil
}

func (d *candidatesDialog) body(m *Model, w, h int) []string {
	if d.loading {
		return []string{"Searching subtitle providers…"}
	}
	if len(d.candidates) == 0 {
		return []string{"No subtitles found."}
	}
	rows := max(h, 1)
	d.page = rows
	d.scroll = window(d.cursor, d.scroll, len(d.candidates), rows)
	var out []string
	for i := d.scroll; i < len(d.candidates) && len(out) < rows; i++ {
		c := d.candidates[i]
		var tags []string
		if c.HashMatch {
			tags = append(tags, "hash")
		}
		if c.HearingImpaired {
			tags = append(tags, "HI")
		}
		if c.MachineTranslated {
			tags = append(tags, "MT")
		}
		eligible := subtitles.Eligible(c)
		if !eligible {
			tags = append(tags, "mismatch")
		}
		style := m.styles.selected
		if !eligible {
			style = m.styles.dim
		}
		line := fitCells([]cell{
			{col: colCount, text: sprintf("%.0f", c.Score), w: 5, right: true},
			{col: colSources, text: clean(c.ProviderID), w: 20},
			{col: colTitle, text: clean(c.ReleaseName), w: 10, flex: true},
			{col: colFlags, text: strings.Join(tags, " "), w: 12},
		}, w-2)
		out = append(out, cursorRow(m.styles, line, i == d.cursor, style))
	}
	return out
}

func (d *candidatesDialog) footer() string {
	return "enter use this subtitle · esc cancel · grey = year/episode mismatch"
}

// textDialog shows scrollable text: details and help.
type textDialog struct {
	heading string
	lines   []string
	scroll  int
	page    int
}

func (d *textDialog) title() string { return d.heading }

func (d *textDialog) update(m *Model, msg tea.Msg) tea.Cmd {
	k := keyOf(msg)
	switch k {
	case "esc", "q", "enter", "i", "?":
		m.dialog = nil
		return nil
	}
	cursor := d.scroll
	if listNav(k, &cursor, len(d.lines), d.page) {
		d.scroll = min(cursor, max(len(d.lines)-d.page, 0))
	}
	return nil
}

func (d *textDialog) body(_ *Model, w, h int) []string {
	var all []string
	for _, l := range d.lines {
		all = append(all, wrap(l, w)...)
	}
	d.page = h
	d.scroll = min(d.scroll, max(len(all)-h, 0))
	end := min(d.scroll+h, len(all))
	return all[d.scroll:end]
}

func (d *textDialog) footer() string { return "↑/↓ scroll · esc close" }

// musicFields are the parsed fields of a music release for its details: the
// artist and album its name gives, falling back to the group's artist, the
// group's year, else the name's, and the audio format.
func musicFields(g release.Group, r release.Release, field func(name, v string) string) []string {
	p := release.ParseName(r.Title)
	artist := p.Artist
	if artist == "" {
		artist = g.Artist
	}
	year := g.Year
	if year == 0 {
		year = p.Year
	}
	yearText := ""
	if year > 0 {
		yearText = sprintf("%d", year)
	}
	return []string{
		field("Artist", artist),
		field("Album", p.Album),
		field("Year", yearText),
		field("Format", r.Format),
	}
}

func newReleaseDetails(g release.Group, ri int) *textDialog {
	if ri < 0 {
		lines := []string{
			"Title: " + clean(g.Title),
			"Kind: " + g.Kind.String(),
		}
		if g.Kind.IsMusic() && g.Artist != "" {
			lines = append(lines, "Artist: "+clean(g.Artist))
		}
		if l := groupLabel(g); l != "" {
			lines = append(lines, "Identity: "+l)
		}
		lines = append(lines, sprintf("Releases: %d", len(g.Releases)))
		if g.Best >= 0 && g.Best < len(g.Releases) {
			lines = append(lines, "Best pick: "+clean(g.Releases[g.Best].Title))
		} else {
			lines = append(lines, "Best pick: none qualifies")
		}
		lines = append(lines, "")
		for i := range g.Releases {
			mark := "  "
			if i == g.Best {
				mark = "★ "
			}
			lines = append(lines, mark+clean(g.Releases[i].Title))
		}
		return &textDialog{heading: "Details · " + clean(g.Title), lines: lines}
	}
	r := g.Releases[ri]
	flags := make([]string, len(r.Flags))
	for i, f := range r.Flags {
		flags[i] = string(f)
	}
	field := func(name, v string) string {
		if v == "" {
			v = "—"
		}
		return name + ": " + clean(v)
	}
	lines := []string{field("Name", r.Title), field("Info-hash", r.InfoHash)}
	if g.Kind.IsMusic() {
		lines = append(lines, musicFields(g, r, field)...)
	} else {
		lines = append(lines,
			field("Resolution", r.Resolution),
			field("Source", sourceName(r.Source)),
			field("Codec", r.Codec),
			field("HDR", r.HDR),
			field("Audio", r.Audio),
		)
	}
	lines = append(lines,
		field("Group", r.ReleaseGroup),
		"Size: "+knownSize(r.Size),
		"Seeders: "+count(r.Seeders)+"  Leechers: "+count(r.Leechers),
		sprintf("Score: %.1f", r.Score),
		field("Flags", strings.Join(flags, ", ")),
		"",
		sprintf("Sources (%d):", len(r.Sources)),
	)
	for i := range r.Sources {
		s := &r.Sources[i]
		var links []string
		if s.Magnet != "" {
			links = append(links, "magnet")
		}
		if s.TorrentURL != "" {
			links = append(links, "torrent")
		}
		if s.DetailsURL != "" {
			links = append(links, "details page")
		}
		line := sprintf("• %s  S:%s L:%s  %s  %s", clean(s.IndexerID), count(s.Seeders), count(s.Leechers),
			knownSize(s.Size), clean(string(s.Category)))
		if s.Trusted {
			line += "  trusted"
		}
		if s.IMDbID != "" {
			line += "  " + clean(s.IMDbID)
		}
		if !s.Published.IsZero() {
			line += "  " + s.Published.UTC().Format("2006-01-02")
		}
		lines = append(lines, line, "    "+clean(s.Title), "    "+strings.Join(links, ", "))
		if s.DetailsURL != "" {
			lines = append(lines, "    "+clean(s.DetailsURL))
		}
	}
	return &textDialog{heading: "Details · " + clean(r.Title), lines: lines}
}

func newDownloadDetails(s torrent.Status, subs map[string]subtitles.Status, langs []string) *textDialog {
	r := s.Release
	lines := []string{
		"Name: " + clean(s.Name),
		"Info-hash: " + clean(string(s.ID)),
		"State: " + string(s.State),
	}
	if s.Err != "" {
		lines = append(lines, "Reason: "+clean(s.Err))
	}
	lines = append(lines,
		"Location: "+clean(s.Path),
		sprintf("Progress: %s of %s (%s done)", percent(s.Completed, s.Size), knownSize(s.Size), humanSize(s.Completed)),
		sprintf("Rates: ↓%s/s ↑%s/s", humanRate(s.DownloadRate), humanRate(s.UploadRate)),
		sprintf("Peers: %s  (connected seeders and leechers, swarm totals in brackets; %d connected in all)", peersText(s), s.ConnectedPeers),
	)
	lines = append(lines, seedingLines(s)...)
	if !s.AddedAt.IsZero() {
		lines = append(lines, "Added: "+s.AddedAt.Local().Format("2006-01-02 15:04"))
	}
	if r.Title != "" {
		lines = append(lines, "", "Release: "+displayName(s), "Kind: "+r.Kind.String())
		if r.Source != "" {
			lines = append(lines, "Source: "+sourceName(r.Source))
		}
		if r.ReleaseGroup != "" {
			lines = append(lines, "Group: "+clean(r.ReleaseGroup))
		}
		if r.IMDbID != "" {
			lines = append(lines, "IMDb: "+clean(r.IMDbID))
		}
	}
	if len(subs) > 0 {
		lines = append(lines, "", "Subtitles:")
		keys := make([]string, 0, len(subs))
		for l := range subs {
			keys = append(keys, l)
		}
		sort.SliceStable(keys, func(i, j int) bool {
			ii, jj := slices.Index(langs, keys[i]), slices.Index(langs, keys[j])
			if ii < 0 {
				ii = len(langs)
			}
			if jj < 0 {
				jj = len(langs)
			}
			if ii != jj {
				return ii < jj
			}
			return keys[i] < keys[j]
		})
		for _, l := range keys {
			lines = append(lines, sprintf("  %s %s %s", clean(l), subtitleGlyphs[subs[l]], statusWord(subs[l])))
		}
	}
	return &textDialog{heading: "Details · " + displayName(s), lines: lines}
}

// seedingLines are the details of sharing: what was sent and received, the
// ratio and the limits that end seeding.
func seedingLines(s torrent.Status) []string {
	sd := s.Seeding
	lines := []string{sprintf("Sent: %s, received %s, ratio %.2f (sent ÷ size of the selected files)",
		humanBytes(s.Uploaded), humanBytes(s.Downloaded), s.Ratio)}
	if sd.RatioGoal == 0 {
		return append(lines, "Seeding: off (torrent.seed_ratio is 0); a download is done once complete")
	}
	limit := "no time limit"
	if sd.TimeLimit > 0 {
		limit = "time limit " + shortDuration(sd.TimeLimit)
	}
	lines = append(lines, sprintf("Seeding goal: ratio %.2f, %s; seeded for %s", sd.RatioGoal, limit, shortDuration(s.SeedingTime)))
	switch {
	case s.State == torrent.StateDone && sd.EndsBy == torrent.SeedByTime:
		lines = append(lines, "Seeding ended: the time limit was reached")
	case s.State == torrent.StateDone:
		lines = append(lines, "Seeding ended: the ratio goal was reached")
	case !s.Complete:
		lines = append(lines, "Seeding starts once the download is complete")
	case sd.EndsBy == torrent.SeedByTime:
		lines = append(lines, sprintf("Ends first by: the time limit, %s left (%s of the way)", shortDuration(sd.TimeLeft), share(sd.Progress)))
	default:
		lines = append(lines, sprintf("Ends first by: the ratio, %s still to send (%s of the way)", humanBytes(sd.BytesLeft), share(sd.Progress)))
	}
	return lines
}

func newHelpDialog(m *Model) *textDialog {
	var lines []string
	if len(m.warnings) > 0 {
		lines = append(lines, "Warnings")
		for _, w := range m.warnings {
			lines = append(lines, "  ⚠ "+clean(w))
		}
		lines = append(lines, "")
	}
	if m.api != nil {
		lines = append(lines, "Local HTTP API")
		if m.api.Err != "" {
			lines = append(lines, "  not running: "+clean(m.api.Err))
		} else {
			lines = append(lines, "  running on http://"+clean(m.api.Addr)+"/api/v1",
				"  MCP for language models on http://"+clean(m.api.Addr)+"/mcp")
		}
		lines = append(lines, "")
	}
	lines = append(lines, m.indexerReport()...)
	lines = append(lines,
		"Anywhere",
		"  /            search · Ctrl+T search kind: all → films & tv → music, repeats the search",
		"  Tab          switch between results and downloads",
		"  Esc          close the results or a dialog",
		"  ?            this help · c settings in effect, read-only (Esc or c closes)",
		"  q, Ctrl+C    quit (asks while downloads are active)",
		"  ↑/↓ j/k      move · PgUp/PgDn page · Home/End first/last",
		"",
		"Results",
		"  Enter        download a title's best release (★), or the release under the cursor",
		"  →, Space     expand a title · ← collapse · i details: sources, parsed fields, flags",
		"  Release marks: ★ best pick · cam cam/telesync copy ·",
		"               ⚠ suspicious · ✓ trusted uploader · ? unknown count",
		"  Music: album · collection (discography or compilation) · releases show the format",
		"",
		"Downloads")
	lines = append(lines, keyRows(downloadHelp)...)
	return &textDialog{heading: "Help", lines: append(lines,
		"",
		"Subtitle marks",
		"  ✓ exact (file hash or from the torrent) · ≈ matched by name",
		"  ✗ none found · … searching · ▣ embedded in the video",
	)}
}

// downloadHelp is the Downloads section of the help overlay: a key and
// what it does.
var downloadHelp = [][2]string{
	{"p", "pause / resume"},
	{"f", "choose files (Space toggle, a all, n none, Enter apply)"},
	{"s", "subtitles: list candidates and replace the saved one"},
	{"d", "remove from the list (files stay)"},
	{"D", "remove and delete the files, with saved subtitles"},
	{"o", "open the folder"},
	{"i", "details · shown in a pane beside the list from 100 columns wide"},
	{"K/J, Shift+↑/↓", "move up / down the list · T/B to the top / bottom"},
	{"queued #N", "place in line: waiting downloads start in list order"},
	{"S:c(s) L:c(s)", "connected seeders and leechers, swarm totals in brackets"},
	{"↑ ratio r / g", "sent; ratio is sent ÷ size of the selected files; seeding stops at g"},
	{"seed " + seedGlyph + "░", "seeding bar: progress to the nearer of the ratio goal and the time limit"},
	{"ETA ∞", "stalled or unknown"},
}

// keyRows lays out key and description pairs with the descriptions in one
// column, one cell after the widest key.
func keyRows(rows [][2]string) []string {
	col := 0
	for _, r := range rows {
		col = max(col, width(r[0]))
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, "  "+pad(r[0], col)+" "+r[1])
	}
	return out
}

// firstRunDialog asks for the subtitle languages and writes the config
// file.
type firstRunDialog struct {
	input  textinput.Model
	path   string
	err    string
	saving bool
}

func newFirstRunDialog(m *Model) *firstRunDialog {
	in := textinput.New()
	in.Prompt = "> "
	in.CharLimit = 100
	in.SetValue(strings.Join(nonEmptyOr(m.opts.Languages, defaultLanguages), ", "))
	st := textinput.DefaultStyles(m.dark)
	if m.opts.NoColor {
		st = textinput.Styles{}
	}
	st.Cursor.Blink = false
	in.SetStyles(st)
	in.Focus()
	in.CursorEnd()
	return &firstRunDialog{input: in, path: m.opts.ConfigPath}
}

func nonEmptyOr(v []string, def string) []string {
	if len(v) == 0 {
		return []string{def}
	}
	return v
}

func (d *firstRunDialog) title() string { return "Welcome to Torremancer" }

func (d *firstRunDialog) update(m *Model, msg tea.Msg) tea.Cmd {
	if d.saving {
		return nil
	}
	switch keyOf(msg) {
	case "esc":
		m.dialog = nil
		if len(m.languages) == 0 {
			m.setNotice("No subtitle languages are set, so subtitles are skipped; the config file was not written", false)
		} else {
			m.setNotice("Using subtitle languages "+strings.Join(m.languages, ", ")+"; the config file was not written", false)
		}
		m.nextQuestion()
		return nil
	case "enter":
		langs := parseLanguages(d.input.Value())
		if err := config.ValidateLanguages(langs); err != nil {
			d.err = strings.ReplaceAll(err.Error(), "\n", "; ")
			return nil
		}
		d.err = ""
		d.saving = true
		save := m.opts.SaveLanguages
		return func() tea.Msg {
			var err error
			if save != nil {
				err = save(langs)
			}
			return actionMsg{kind: actSaveConfig, langs: langs, err: err}
		}
	}
	var cmd tea.Cmd
	d.input, cmd = d.input.Update(msg)
	return cmd
}

// parseLanguages splits comma- or space-separated codes, lowercased.
func parseLanguages(s string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
		out = append(out, strings.ToLower(f))
	}
	return out
}

func (d *firstRunDialog) body(m *Model, w, _ int) []string {
	var out []string
	out = append(out, wrap("Subtitles are fetched automatically when a download completes. Which languages do you want? "+
		"Enter two-letter ISO 639-1 codes separated by commas, for example: en, pl, pt-br", w)...)
	out = append(out, "")
	d.input.SetWidth(max(w-3, 5))
	out = append(out, d.input.View(), "")
	if d.err != "" {
		for _, l := range wrap(d.err, w) {
			out = append(out, m.styles.errText.Render(l))
		}
		out = append(out, "")
	}
	if d.saving {
		out = append(out, "Saving…", "")
	}
	out = append(out, wrap("The settings are saved in "+d.path+". An OpenSubtitles.com API key can be added there "+
		"under [subtitles.opensubtitles] api_key for better subtitle matches.", w)...)
	return out
}

func (d *firstRunDialog) footer() string { return "enter save · esc skip for now" }

// nextQuestion opens the general torrent sites question when it is still
// to be asked and no other dialog is open.
func (m *Model) nextQuestion() {
	if m.askGeneralSites && m.dialog == nil {
		m.askGeneralSites = false
		m.dialog = &generalSitesDialog{count: m.opts.GeneralSites}
	}
}

// generalSitesDialog asks whether to search the general torrent sites,
// which also list copyrighted material. The answer is saved to the config
// file; anything but yes is no.
type generalSitesDialog struct {
	count  int
	saving bool
}

// generalSitesSavedMsg reports the outcome of saving search.general_sites.
type generalSitesSavedMsg struct {
	value string
	ids   []string
	err   error
}

func (d *generalSitesDialog) title() string { return "General torrent sites" }

func (d *generalSitesDialog) update(m *Model, msg tea.Msg) tea.Cmd {
	if d.saving {
		return nil
	}
	var value string
	switch keyOf(msg) {
	case "y", "Y":
		value = config.GeneralSitesOn
	case "n", "N", "enter", "esc":
		value = config.GeneralSitesOff
	default:
		return nil
	}
	d.saving = true
	save := m.opts.SaveGeneralSites
	return func() tea.Msg {
		if save == nil {
			return generalSitesSavedMsg{value: value}
		}
		ids, err := save(value)
		return generalSitesSavedMsg{value: value, ids: ids, err: err}
	}
}

func (d *generalSitesDialog) body(_ *Model, w, _ int) []string {
	sites := sprintf("%d general torrent sites", d.count)
	if d.count == 1 {
		sites = "1 general torrent site"
	}
	out := wrap("Torremancer can also search "+sites+", such as The Pirate Bay, YTS and Nyaa. "+
		"They list copyrighted films, shows and music next to free ones. "+
		"Downloading or sharing copyrighted material without permission is illegal in many countries, "+
		"and you are responsible for what you download. "+
		"With them off, torremancer searches only sites of openly licensed works.", w)
	out = append(out, "")
	if d.saving {
		return append(out, "Saving…")
	}
	return append(out, wrap("Turn the general sites on?  [y] yes · [n] no (default)", w)...)
}

func (d *generalSitesDialog) footer() string { return "y yes · n, enter or esc no" }

// generalSitesSaved closes the general torrent sites question and applies
// the answer.
func (m *Model) generalSitesSaved(msg generalSitesSavedMsg) {
	if _, ok := m.dialog.(*generalSitesDialog); ok {
		m.dialog = nil
	}
	if msg.err != nil {
		m.setNotice("Could not save search.general_sites: "+clean(msg.err.Error()), true)
		return
	}
	if msg.ids != nil {
		m.indexerIDs = msg.ids
	}
	m.setNotice("General sites: "+msg.value+". Change with search.general_sites in the config file.", false)
}
