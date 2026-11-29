package tui

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pswies/torremancer/internal/subtitles"
	"github.com/pswies/torremancer/internal/torrent"
)

// The details pane explains the highlighted download in words beside the
// download list. It shows only while the downloads pane has focus, a
// download is under the cursor and the terminal is at least
// detailsMinWidth columns wide.
const (
	detailsMinWidth  = 100
	detailsWideFrom  = 120
	detailsWidth     = 44
	detailsWideWidth = 52
	// detailsLabelWidth is the label column, the longest label and a gap.
	detailsLabelWidth = len("Subtitles") + 1
)

// detailFiles is the file list of the download the details pane shows,
// read when the list refreshes or the cursor moves, never while drawing.
type detailFiles struct {
	id    torrent.ID
	files []torrent.File
	known bool
}

// detailsPaneWidth is the width of the details pane, borders included, or
// 0 when it does not show.
func (m *Model) detailsPaneWidth() int {
	if m.focus != focusDownloads || m.width < detailsMinWidth {
		return 0
	}
	if _, ok := m.downloads.current(); !ok {
		return 0
	}
	if m.width >= detailsWideFrom {
		return detailsWideWidth
	}
	return detailsWidth
}

// refreshDetailFiles reads the file list of the highlighted download while
// the details pane shows.
func (m *Model) refreshDetailFiles() {
	cur, ok := m.downloads.current()
	if !ok || m.detailsPaneWidth() == 0 || m.opts.Engine == nil {
		return
	}
	files, err := m.opts.Engine.Files(cur.ID)
	m.downloads.detail = detailFiles{id: cur.ID, files: files, known: err == nil}
}

// detailsLines is the content of the details pane for the highlighted
// download, w cells wide, most important first.
func (m *Model) detailsLines(w int) []string {
	cur, ok := m.downloads.current()
	if !ok {
		return nil
	}
	var files []torrent.File
	known := false
	if d := m.downloads.detail; d.id == cur.ID && d.known {
		files, known = d.files, true
	}
	return m.describeDownload(cur, files, known, w)
}

// describeDownload writes the details of s in words, w cells wide. files
// is the download's file list when known is set.
func (m *Model) describeDownload(s torrent.Status, files []torrent.File, known bool, w int) []string {
	st := m.styles
	valueW := max(w-1-detailsLabelWidth, 8)
	var out []string
	name := wrap(displayName(s), max(w-1, 1))
	if len(name) > 2 {
		name = []string{name[0], truncate(strings.Join(name[1:], " "), max(w-1, 1))}
	}
	for _, l := range name {
		out = append(out, " "+st.title.Render(l))
	}
	add := func(label string, values ...string) {
		for i, v := range values {
			for j, l := range wrapValue(v, valueW) {
				lead := strings.Repeat(" ", detailsLabelWidth)
				if i == 0 && j == 0 {
					lead = st.titleDim.Render(pad(label, detailsLabelWidth))
				}
				out = append(out, " "+lead+l)
			}
		}
	}
	add("State", detailState(s))
	add("Size", detailSize(s, files, known))
	add("Speed", detailSpeed(s))
	if subs := m.detailSubtitles(s, files, known); len(subs) > 0 {
		add("Subtitles", subs...)
	}
	if s.State == torrent.StateDownloading {
		add("Time left", detailTimeLeft(s.ETA))
	}
	add("Peers", detailPeers(s)...)
	sent := sprintf("%s, ratio %.2f", humanBytes(s.Uploaded), s.Ratio)
	if g := s.Seeding.RatioGoal; g > 0 {
		sent += " of goal " + ratioGoal(g)
	}
	add("Sent", sent)
	for _, l := range wrap("ratio = sent ÷ size of the selected files", valueW) {
		out = append(out, " "+strings.Repeat(" ", detailsLabelWidth)+st.dim.Render(l))
	}
	if s.Complete || s.State == torrent.StateSeeding || s.State == torrent.StateDone {
		add("Seeding", detailSeeding(s))
	}
	if s.Path != "" {
		add("Folder", middleTruncate(homeShort(clean(s.Path), m.home), valueW))
	}
	if !s.AddedAt.IsZero() {
		add("Added", s.AddedAt.Local().Format("2006-01-02 15:04"))
	}
	return out
}

// reNumberUnit matches a number and the unit after it, such as "120 kB/s",
// "400 MB" or "30 min".
var reNumberUnit = regexp.MustCompile(`(\d) ((?:[kMGTP]?B/s)|(?:[kKMGTP]B)|B|h|min)\b`)

// wrapValue wraps a value to w cells without parting a number from its
// unit.
func wrapValue(v string, w int) []string {
	const nbsp = "\u00a0"
	lines := wrap(reNumberUnit.ReplaceAllString(v, "${1}"+nbsp+"${2}"), w)
	for i := range lines {
		lines[i] = strings.ReplaceAll(lines[i], nbsp, " ")
	}
	return lines
}

// detailState is the state in words.
func detailState(s torrent.Status) string {
	switch s.State {
	case torrent.StateDownloading:
		return "downloading, " + percent(s.Completed, s.Size)
	case torrent.StateMetadata:
		return "waiting for the file list from peers"
	case torrent.StateNoMetadata:
		return "no file list from peers yet, still trying"
	case torrent.StateQueued:
		if s.QueuePosition > 0 {
			return sprintf("queued, number %d in line", s.QueuePosition)
		}
		return "queued"
	case torrent.StatePaused:
		return "paused at " + percent(s.Completed, s.Size)
	case torrent.StateSeeding:
		return "seeding"
	case torrent.StateDone:
		return "finished"
	case torrent.StateError:
		if s.Err != "" {
			return "failed: " + clean(s.Err)
		}
		return "failed"
	case torrent.StateNetworkDown:
		if s.Err != "" {
			return "waiting for the network: " + clean(s.Err)
		}
		return "waiting for the network"
	}
	return clean(string(s.State))
}

// detailSize is the size of the selected files, how much of it is there
// and, once the file list is known, how many files are selected.
func detailSize(s torrent.Status, files []torrent.File, known bool) string {
	if s.Size <= 0 {
		return "not known yet"
	}
	out := humanBytes(s.Size)
	if !s.Complete && s.Completed < s.Size {
		out = humanBytes(s.Completed) + " of " + out
	}
	if known {
		selected := 0
		for i := range files {
			if files[i].Selected {
				selected++
			}
		}
		if selected < len(files) {
			out += sprintf(" (%d of %d files selected)", selected, len(files))
		}
	}
	return out
}

func detailSpeed(s torrent.Status) string {
	if s.DownloadRate < 1 && s.UploadRate < 1 {
		return "idle"
	}
	return "receiving " + rateWords(s.DownloadRate) + " · sending " + rateWords(s.UploadRate)
}

// rateWords formats bytes per second with SI units: "0 B/s", "30 kB/s",
// "1.2 MB/s".
func rateWords(bps float64) string {
	units := []string{"B/s", "kB/s", "MB/s", "GB/s", "TB/s"}
	v, u := max(bps, 0), 0
	for v >= 1000 && u < len(units)-1 {
		v /= 1000
		u++
	}
	if v < 10 && u > 0 {
		return strconv.FormatFloat(float64(int(v*10))/10, 'f', 1, 64) + " " + units[u]
	}
	return sprintf("%d %s", int(v), units[u])
}

func detailTimeLeft(eta time.Duration) string {
	if eta < 0 {
		return "not known (stalled)"
	}
	if eta < time.Minute {
		return "less than a minute"
	}
	return "about " + durationWords(eta)
}

// durationWords formats a span in hours and minutes: "12 min", "48 h",
// "3 h 5 min".
func durationWords(d time.Duration) string {
	mins := int64((d + 30*time.Second) / time.Minute)
	h, mm := mins/60, mins%60
	switch {
	case h == 0:
		return sprintf("%d min", mm)
	case mm == 0:
		return sprintf("%d h", h)
	}
	return sprintf("%d h %d min", h, mm)
}

func detailPeers(s torrent.Status) []string {
	out := []string{sprintf("%s and %s connected", plural(s.ConnectedSeeders, "seeder"), plural(s.ConnectedLeechers, "leecher"))}
	var swarm []string
	if s.SwarmSeeders >= 0 {
		swarm = append(swarm, plural(s.SwarmSeeders, "seeder"))
	}
	if s.SwarmLeechers >= 0 {
		swarm = append(swarm, plural(s.SwarmLeechers, "leecher"))
	}
	if len(swarm) > 0 {
		out = append(out, strings.Join(swarm, " and ")+" in the swarm")
	}
	return out
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return sprintf("%d %ss", n, word)
}

// ratioGoal formats a ratio goal with at least one decimal: "1.0", "1.5",
// "2.25".
func ratioGoal(g float64) string {
	s := strconv.FormatFloat(g, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s
}

// detailSeeding says when seeding stops, or why it stopped. A ratio goal
// of 0 turns seeding off; the time limit applies only with a ratio goal.
func detailSeeding(s torrent.Status) string {
	sd := s.Seeding
	switch {
	case sd.RatioGoal <= 0:
		return "off, the download is finished once complete"
	case s.State == torrent.StateDone && sd.EndsBy == torrent.SeedByTime:
		return "stopped: time limit reached"
	case s.State == torrent.StateDone:
		return "stopped: goal reached"
	case sd.TimeLimit > 0:
		return sprintf("stops at ratio %s or after %s, whichever comes first; %s of seeding time left",
			ratioGoal(sd.RatioGoal), durationWords(sd.TimeLimit), durationWords(sd.TimeLeft))
	}
	return "stops at ratio " + ratioGoal(sd.RatioGoal)
}

// subtitleWords are the subtitle statuses in words.
var subtitleWords = map[subtitles.Status]string{
	subtitles.StatusExact:       "found, exact match",
	subtitles.StatusApproximate: "found, matched by release name",
	subtitles.StatusEmbedded:    "already in the video file",
	subtitles.StatusNone:        "none found",
	subtitles.StatusPending:     "searching…",
}

// detailSubtitles is one line per subtitle language with its status mark
// and the status in words, or one line for a download without a video
// file.
func (m *Model) detailSubtitles(s torrent.Status, files []torrent.File, known bool) []string {
	if known && len(files) > 0 && !subtitles.HasVideo(files) {
		return []string{"not applicable, no video file"}
	}
	statuses := m.downloads.subs[s.ID]
	var out []string
	for _, l := range m.subtitleLanguages(s.ID) {
		name := clean(subtitles.LookupLanguage(l).Name)
		st, ok := statuses[l]
		switch {
		case ok && subtitleWords[st] != "":
			out = append(out, subtitleGlyphs[st]+" "+name+": "+subtitleWords[st])
		case s.Complete:
			out = append(out, "  "+name+": not searched")
		default:
			out = append(out, "  "+name+": will be searched when the download completes")
		}
	}
	return out
}

// homeShort writes a path under home with "~" in its place.
func homeShort(path, home string) string {
	if home == "" {
		return path
	}
	if path == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(path, strings.TrimSuffix(home, string(filepath.Separator))+string(filepath.Separator)); ok {
		return "~" + string(filepath.Separator) + rest
	}
	return path
}

// middleTruncate shortens s to w cells by cutting its middle, keeping its
// start and its end.
func middleTruncate(s string, w int) string {
	if width(s) <= w {
		return s
	}
	if w < 3 {
		return truncate(s, w)
	}
	r := []rune(s)
	keep := w - 1
	head := keep / 2
	tail := keep - head
	for head+tail > 0 && width(string(r[:head])+"…"+string(r[len(r)-tail:])) > w {
		if tail > head {
			tail--
		} else {
			head--
		}
	}
	return string(r[:head]) + "…" + string(r[len(r)-tail:])
}

// userHome is the home directory written as "~" in the details pane;
// empty when it cannot be read.
func userHome() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return h
}
