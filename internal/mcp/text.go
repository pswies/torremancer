package mcp

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/pswies/torremancer/internal/api"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/report"
	"github.com/pswies/torremancer/internal/sanitize"
)

// The summaries are short plain text for small language models: a few
// lines, lists capped with the number left out, sizes and times in human
// units, and every id in full. All text from remote sites passes through
// sanitize.Text and long names are cut.

// Caps on the lines of a summary.
const (
	maxReleaseLines  = 3
	maxDownloadLines = 10
	maxFileLines     = 10
	maxNameRunes     = 100
	maxSiteNames     = 10
)

// clip sanitises s and cuts it to maxNameRunes.
func clip(s string) string {
	s = sanitize.Text(s)
	if r := []rune(s); len(r) > maxNameRunes {
		return string(r[:maxNameRunes-1]) + "…"
	}
	return s
}

func sanitizeAll(list []string) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = clip(s)
	}
	return out
}

// sizeText writes a size in decimal units: 1 GB is 10^9 bytes.
func sizeText(n int64) string {
	const unit = 1000
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	v := float64(n)
	for _, u := range []string{"KB", "MB", "GB", "TB"} {
		v /= unit
		if v < unit || u == "TB" {
			if v < 10 {
				return fmt.Sprintf("%.1f %s", v, u)
			}
			return fmt.Sprintf("%.0f %s", v, u)
		}
	}
	return ""
}

func speedText(bytesPerSecond float64) string { return sizeText(int64(bytesPerSecond)) + "/s" }

// durationText writes seconds as "45 s", "12 min", "2 h 5 min" or "3 days 4 h".
func durationText(secs int64) string {
	switch {
	case secs < 60:
		return fmt.Sprintf("%d s", secs)
	case secs < 3600:
		return fmt.Sprintf("%d min", secs/60)
	case secs < 86400:
		return fmt.Sprintf("%d h %d min", secs/3600, secs%3600/60)
	default:
		return fmt.Sprintf("%d days %d h", secs/86400, secs%86400/3600)
	}
}

// count writes n with the singular or plural noun.
func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// percent rounds down, so 100% means complete.
func percent(p float64) string {
	if p >= 1 {
		return "100%"
	}
	return fmt.Sprintf("%d%%", min(int(math.Floor(max(p, 0)*100)), 99))
}

// ratioText is the sent amount and the ratio, with the goal at which
// seeding stops when the download is complete and seeding is on.
func ratioText(d *api.Download) string {
	s := fmt.Sprintf("sent %s, ratio %.2f", sizeText(d.Uploaded), d.Ratio)
	if d.Seeding != nil && d.Seeding.RatioGoal > 0 {
		s += fmt.Sprintf(" (seeding stops at %.2f)", d.Seeding.RatioGoal)
	}
	return s
}

// seedingText says how far a seeding download is toward the limit that
// ends seeding first.
func seedingText(d *api.Download) string {
	sd := d.Seeding
	if sd == nil || d.State != "seeding" {
		return ""
	}
	s := fmt.Sprintf("Seeding: %s so far", durationText(sd.Seconds))
	if sd.SecondsLimit > 0 {
		s += fmt.Sprintf(" of at most %s", durationText(sd.SecondsLimit))
	}
	s += fmt.Sprintf(", %s of the way to the end of seeding", percent(sd.Progress))
	switch sd.EndsBy {
	case "ratio":
		left := max(int64(math.Ceil(sd.RatioGoal*float64(d.Size)))-d.Uploaded, 0)
		s += fmt.Sprintf("; the ratio limit comes first, with %s still to send", sizeText(left))
	case "time":
		s += fmt.Sprintf("; the time limit comes first, with %s left", durationText(max(sd.SecondsLimit-sd.Seconds, 0)))
	}
	return s + "."
}

func seedersText(n int) string {
	switch n {
	case -1:
		return "seeders unknown"
	case 1:
		return "1 seeder"
	}
	return fmt.Sprintf("%d seeders", n)
}

// titleText names a group: "Sintel (2010), film", "Pioneer One S01E05, TV
// episode", "Pioneer One season 1, TV season", "Nine Inch Nails - The Slip
// (2008), album", "Nine Inch Nails: discography, collection".
func titleText(g *api.GroupSummary) string {
	t := clip(g.Title)
	if t == "" {
		t = "unknown title"
	}
	switch g.Kind {
	case "movie":
		if g.Year > 0 {
			return fmt.Sprintf("%s (%d), film", t, g.Year)
		}
		return t + ", film"
	case "episode":
		return fmt.Sprintf("%s S%02dE%02d, TV episode", t, g.Season, g.Episode)
	case "season_pack":
		return fmt.Sprintf("%s season %d, TV season", t, g.Season)
	case "album":
		if g.Year > 0 {
			return fmt.Sprintf("%s (%d), album", t, g.Year)
		}
		return t + ", album"
	case "collection":
		return t + ", collection"
	case "other":
		return "results that are neither a film, a TV show nor music"
	}
	return t
}

// releaseText is one line about a release: name, resolution or audio
// format, size, seeders, warnings and id.
func releaseText(r *api.Release) string { return clip(r.Name) + " · " + releaseDetails(r) }

// releaseDetails is releaseText without the name.
func releaseDetails(r *api.Release) string {
	var parts []string
	if r.Resolution != "" {
		parts = append(parts, sanitize.Text(r.Resolution))
	}
	if r.Format != "" {
		parts = append(parts, sanitize.Text(r.Format))
	}
	parts = append(parts, sizeText(r.Size), seedersText(r.Seeders))
	var warn []string
	for _, f := range r.Flags {
		if f != "trusted" && f != "proper" && f != "repack" {
			warn = append(warn, sanitize.Text(f))
		}
	}
	if r.Seeders >= 0 && r.Seeders < release.MinGrabSeeders {
		warn = append(warn, "few seeders, may download slowly or never finish")
	}
	if len(warn) > 0 {
		parts = append(parts, "warning: "+strings.Join(warn, ", "))
	}
	if r.ID != nil {
		parts = append(parts, "id "+*r.ID)
	} else {
		parts = append(parts, "no id, only grab can download it")
	}
	return strings.Join(parts, " · ")
}

func sitesText(list []api.Outcome) string {
	var ok, empty, failed, skipped int
	var failures []string
	for _, o := range list {
		switch {
		case o.Outcome == "ok" && o.Results > 0:
			ok++
		case o.Outcome == "ok":
			empty++
		case o.Outcome == "skipped":
			skipped++
		default:
			failed++
			if len(failures) < maxSiteNames {
				failures = append(failures, fmt.Sprintf("%s (%s)", clip(o.ID), clip(o.Reason)))
			}
		}
	}
	s := fmt.Sprintf("Sites: %d gave results, %d found nothing, %d failed, %d skipped.", ok, empty, failed, skipped)
	if len(failures) > 0 {
		s += " Failed: " + strings.Join(failures, ", ") + "."
	}
	return s
}

func searchText(sr *api.SearchResult, more bool) string {
	var b strings.Builder
	q := fmt.Sprintf("%q", clip(sr.Query))
	switch sr.Kind {
	case "video":
		q += " among films and TV"
	case "music":
		q += " among music"
	}
	if len(sr.Groups) == 0 {
		fmt.Fprintf(&b, "Search for %s: nothing found.\n", q)
	} else {
		fmt.Fprintf(&b, "Search for %s: %s, best match first.\n", q, count(len(sr.Groups), "title", "titles"))
	}
	if len(sr.OtherTitles) > 0 {
		fmt.Fprintf(&b, "Also searched as: %s.\n", strings.Join(sanitizeAll(sr.OtherTitles), ", "))
	}
	for i := range sr.Groups {
		g := &sr.Groups[i]
		fmt.Fprintf(&b, "%d. %s, %s\n", i+1, titleText(&g.GroupSummary), count(g.ReleaseCount, "release", "releases"))
		shown := 0
		for j := range g.Releases {
			if shown == maxReleaseLines {
				break
			}
			r := &g.Releases[j]
			mark := "  - "
			if r.Best {
				mark = "  - recommended: "
			}
			b.WriteString(mark + releaseText(r) + "\n")
			shown++
		}
		if rest := g.ReleaseCount - shown; rest > 0 {
			fmt.Fprintf(&b, "  - and %s\n", count(rest, "more release", "more releases"))
		}
	}
	if more {
		b.WriteString("More titles were found; ask with a larger limit or a more exact query.\n")
	}
	b.WriteString(sitesText(sr.Indexers) + "\n")
	if len(sr.Groups) > 0 {
		b.WriteString("To download one of these titles, call grab with a query naming it: grab picks a release with enough seeders. " +
			"To take a particular release instead, call download with its id.")
	}
	return strings.TrimRight(b.String(), "\n")
}

func chosenText(c *api.Chosen) string {
	return fmt.Sprintf("%s\nTitle: %s\nRelease: %s", clip(c.Name), titleText(&c.Group), releaseDetails(&c.Release))
}

func grabText(query string, g *api.GrabResult) string {
	var b strings.Builder
	reason := sanitize.Text(g.Reason)
	switch g.Decision {
	case "downloaded":
		b.WriteString("Download started: ")
	case "would_download":
		b.WriteString("Dry run, nothing was downloaded. grab would download: ")
	case "already_present":
		b.WriteString("Already in the download list, nothing was added: ")
	case "ambiguous":
		b.WriteString("Nothing was downloaded: the match is not clear.\n")
	default:
		fmt.Fprintf(&b, "Nothing was downloaded: no release of %q can be recommended.\n", clip(query))
	}
	if g.Download != nil {
		if g.Chosen != nil {
			b.WriteString(chosenText(g.Chosen) + "\n")
		} else {
			b.WriteString(clip(g.Download.Name) + "\n")
		}
	}
	if reason != "" {
		fmt.Fprintf(&b, "Why: %s.\n", strings.TrimSuffix(reason, "."))
	}
	if len(g.OtherTitles) > 0 {
		fmt.Fprintf(&b, "Also searched as: %s.\n", strings.Join(sanitizeAll(g.OtherTitles), ", "))
	}
	switch g.Decision {
	case "downloaded":
		b.WriteString("Follow it with list_downloads.")
	case "would_download":
		if g.Download != nil && g.Download.ID != nil {
			b.WriteString("To download it, call grab again with dry_run false, or call download with id " + *g.Download.ID + ".")
		} else {
			b.WriteString("To download it, call grab again with dry_run false.")
		}
	case "already_present":
	default:
		if len(g.Candidates) > 0 {
			b.WriteString("Candidates:\n")
			for i := range g.Candidates {
				c := &g.Candidates[i]
				line := fmt.Sprintf("%d. %s", i+1, titleText(&c.GroupSummary))
				if c.Release != nil {
					line += ": " + releaseText(c.Release)
				} else {
					line += ": no release qualifies"
				}
				b.WriteString(line + "\n")
			}
			b.WriteString("To download one, call download with its id, or call grab with a more exact query, such as with the year, season or episode.")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// stateText says what a download is doing, with its progress.
func stateText(d *api.Download) string {
	size := sizeText(d.Size)
	switch d.State {
	case "downloading":
		s := fmt.Sprintf("downloading, %s of %s, at %s", percent(d.Progress), size, speedText(d.DownloadRate))
		if d.SecondsLeft != nil {
			s += ", about " + durationText(*d.SecondsLeft) + " left"
		} else {
			s += ", time left not known yet"
		}
		return s
	case "seeding":
		return fmt.Sprintf("finished (%s), now sharing it with other peers", size)
	case "done":
		return fmt.Sprintf("finished (%s)", size)
	case "paused":
		return fmt.Sprintf("paused at %s of %s", percent(d.Progress), size)
	case "queued":
		s := "waiting for its turn"
		if d.QueuePosition > 0 {
			s = fmt.Sprintf("queued #%d, waiting for its turn", d.QueuePosition)
		}
		return fmt.Sprintf("%s, %s of %s done", s, percent(d.Progress), size)
	case "metadata":
		return "starting: getting the file list from peers"
	case "no metadata":
		return "waiting: no peer has sent the file list yet"
	case "error":
		return "failed: " + clip(d.Error)
	case "network down":
		return "waiting for the network: " + clip(d.Error)
	}
	return sanitize.Text(d.State)
}

func subtitlesText(subs map[string]string) string {
	if len(subs) == 0 {
		return ""
	}
	var parts []string
	for _, lang := range slices.Sorted(maps.Keys(subs)) {
		parts = append(parts, sanitize.Text(lang)+" "+sanitize.Text(subs[lang]))
	}
	return strings.Join(parts, ", ")
}

// downloadText is the short form of a download: name, state and id.
func downloadText(d *api.Download) string {
	s := clip(d.Name)
	if s == "" {
		s = "(name not known yet)"
	}
	s += " — " + stateText(d) + "; " + ratioText(d)
	if subs := subtitlesText(d.Subtitles); subs != "" {
		s += "; subtitles: " + subs
	}
	return s + ". id " + d.ID
}

// movedText reports a move: the new place and, for a queued download, its
// place in line.
func movedText(name string, m *api.Moved) string {
	if name == "" {
		name = "the download"
	}
	s := fmt.Sprintf("Moved %s to place %d in the download list.", name, m.Position)
	switch {
	case m.QueuePosition == 1:
		s += " It is queued #1: it starts next, as soon as a download slot is free."
	case m.QueuePosition > 1:
		s += fmt.Sprintf(" It is queued #%d: it starts after the %s ahead of it.",
			m.QueuePosition, count(m.QueuePosition-1, "waiting download", "waiting downloads"))
	}
	return s + "\nid: " + m.ID
}

func listText(list []api.Download) string {
	if len(list) == 0 {
		return "The download list is empty."
	}
	var b strings.Builder
	n := len(list)
	b.WriteString(count(n, "download", "downloads") + ":\n")
	for i := range list[:min(n, maxDownloadLines)] {
		fmt.Fprintf(&b, "%d. %s\n", i+1, downloadText(&list[i]))
	}
	if n > maxDownloadLines {
		fmt.Fprintf(&b, "and %s.\n", count(n-maxDownloadLines, "more download", "more downloads"))
	}
	if slices.ContainsFunc(list, func(d api.Download) bool { return d.QueuePosition > 0 }) {
		b.WriteString("Waiting downloads start in list order; move_download changes the order.\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func detailText(d *api.Download) string {
	var b strings.Builder
	name := clip(d.Name)
	if name == "" {
		name = "(name not known yet)"
	}
	fmt.Fprintf(&b, "%s\nid: %s\nState: %s.\n", name, d.ID, stateText(d))
	if d.State == "downloading" || d.State == "seeding" {
		fmt.Fprintf(&b, "Speed: %s down, %s up. Peers: %d seeders and %d leechers connected.\n",
			speedText(d.DownloadRate), speedText(d.UploadRate), d.ConnectedSeeders, d.ConnectedLeechers)
	}
	fmt.Fprintf(&b, "Sharing: %s; received %s.\n", ratioText(d), sizeText(d.Downloaded))
	if s := seedingText(d); s != "" {
		b.WriteString(s + "\n")
	}
	if d.Release.Title != "" {
		fmt.Fprintf(&b, "Title: %s.\n", titleText(&d.Release))
	}
	if d.Path != "" {
		fmt.Fprintf(&b, "Saved in: %s\n", sanitize.Text(d.Path))
	}
	if subs := subtitlesText(d.Subtitles); subs != "" {
		fmt.Fprintf(&b, "Subtitles: %s.\n", subs)
	}
	if len(d.Files) > 0 {
		fmt.Fprintf(&b, "Files (%d):\n", len(d.Files))
		for _, f := range d.Files[:min(len(d.Files), maxFileLines)] {
			state := percent(f.Progress)
			if !f.Selected {
				state = "not downloaded"
			}
			fmt.Fprintf(&b, "- %s · %s · %s\n", clip(f.Path), sizeText(f.Size), state)
		}
		if rest := len(d.Files) - maxFileLines; rest > 0 {
			fmt.Fprintf(&b, "- and %s\n", count(rest, "more file", "more files"))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func statusText(st *api.Status) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Torremancer %s, running for %s.\n", sanitize.Text(st.Version), durationText(st.UptimeSeconds))
	if st.Downloads.Total == 0 {
		b.WriteString("Downloads: none.\n")
	} else {
		var parts []string
		for _, state := range slices.Sorted(maps.Keys(st.Downloads.ByState)) {
			parts = append(parts, fmt.Sprintf("%d %s", st.Downloads.ByState[state], sanitize.Text(state)))
		}
		fmt.Fprintf(&b, "Downloads: %d (%s).\n", st.Downloads.Total, strings.Join(parts, ", "))
	}
	fmt.Fprintf(&b, "Speed: %s down, %s up.\n", speedText(st.DownloadRate), speedText(st.UploadRate))
	fmt.Fprintf(&b, "All-time totals, removed downloads included: sent %s, received %s, ratio %.2f.\n",
		sizeText(st.Totals.Uploaded), sizeText(st.Totals.Downloaded), st.Totals.Ratio)
	if st.DiskFree != nil {
		fmt.Fprintf(&b, "Free space: %s in %s.\n", sizeText(int64(min(*st.DiskFree, 1<<62))), sanitize.Text(st.DownloadDir))
	}
	n := st.Network
	switch {
	case n.Interface == "":
		b.WriteString("Network: torrent traffic uses the normal route.\n")
	case n.Up && !n.Degraded:
		fmt.Fprintf(&b, "Network: torrent traffic is bound to %s, which is up.\n", sanitize.Text(n.Interface))
	case n.Up:
		fmt.Fprintf(&b, "Network: torrent traffic is bound to %s, partly: %s.\n", sanitize.Text(n.Interface), clip(n.Reason))
	default:
		fmt.Fprintf(&b, "Network: %s is down, so downloads wait: %s.\n", sanitize.Text(n.Interface), clip(n.Reason))
	}
	if len(st.Subtitles.Languages) > 0 {
		fmt.Fprintf(&b, "Subtitle languages: %s.", strings.Join(sanitizeAll(st.Subtitles.Languages), ", "))
	} else {
		b.WriteString("Subtitle languages: none set, so no subtitles are fetched.")
	}
	return b.String()
}

// configText answers the common questions about the setup first; the
// structured data holds every setting.
func configText(r *report.Report) string {
	var b strings.Builder
	a := r.Application
	fmt.Fprintf(&b, "Torremancer %s", sanitize.Text(a.Version))
	if a.UptimeSeconds != nil {
		fmt.Fprintf(&b, ", running for %s", durationText(*a.UptimeSeconds))
	}
	b.WriteString(".\n")
	fmt.Fprintf(&b, "Download folder: %s", sanitize.Text(r.Files.DownloadDir))
	if free := r.Files.DownloadDirFreeBytes; free != nil {
		fmt.Fprintf(&b, ", %s free", sizeText(int64(min(*free, 1<<62))))
	}
	b.WriteString(".\n")
	if rt := r.Runtime; rt != nil {
		switch {
		case rt.API.On:
			pw := "no password needed"
			if rt.API.PasswordRequired {
				pw = "password required"
			}
			fmt.Fprintf(&b, "API: on at %s, %s. MCP: %s.\n", sanitize.Text(rt.API.Address), pw, sanitize.Text(rt.API.MCPAddress))
		default:
			fmt.Fprintf(&b, "API: off (%s).\n", clip(rt.API.OffReason))
		}
		if rt.Subtitles.On {
			fmt.Fprintf(&b, "Subtitles: on, in %s.\n", strings.Join(sanitizeAll(rt.Subtitles.Languages), ", "))
		} else {
			b.WriteString("Subtitles: off, no languages are set.\n")
		}
		n := rt.Network
		switch {
		case n.Interface == "":
			b.WriteString("Network: torrent traffic uses the normal route")
		case !n.Up:
			fmt.Fprintf(&b, "Network: bound to %s, which is down: %s", clip(n.Interface), clip(n.Reason))
		case n.Degraded:
			fmt.Fprintf(&b, "Network: bound to %s, partly: %s", clip(n.Interface), clip(n.Reason))
		default:
			fmt.Fprintf(&b, "Network: torrent traffic is bound to %s", clip(n.Interface))
		}
		if n.ListenPort > 0 {
			fmt.Fprintf(&b, "; peer port %d", n.ListenPort)
		}
		b.WriteString(".\n")
		fmt.Fprintf(&b, "Downloads: %s run at once (torrent.max_active).\n", count(rt.Downloads.MaxActive, "download", "downloads"))
	}
	b.WriteString("The full settings, each with where its value comes from, are in the structured data.")
	return b.String()
}

func indexersText(list *api.IndexerList) string {
	var used, unused []string
	var outcomes []api.Outcome
	for i := range list.Indexers {
		ix := &list.Indexers[i]
		if ix.Enabled {
			used = append(used, clip(ix.ID))
		} else {
			unused = append(unused, clip(ix.ID))
		}
		if ix.LastSearch != nil {
			outcomes = append(outcomes, *ix.LastSearch)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s known; %d used in searches.\n", count(len(list.Indexers), "torrent site is", "torrent sites are"), len(used))
	if len(used) > 0 {
		fmt.Fprintf(&b, "Used: %s.\n", strings.Join(used, ", "))
	}
	if len(unused) > 0 {
		fmt.Fprintf(&b, "Not used: %s.\n", strings.Join(unused, ", "))
	}
	if list.LastQuery == nil {
		b.WriteString("No search has run yet.")
	} else {
		fmt.Fprintf(&b, "Last search, for %q: %s", clip(*list.LastQuery), sitesText(outcomes))
	}
	return b.String()
}

// idLines lists downloads as "- name: id", capped.
func idLines(list []api.Download) string {
	var b strings.Builder
	for i := range list[:min(len(list), maxDownloadLines)] {
		fmt.Fprintf(&b, "- %s: %s\n", clip(list[i].Name), list[i].ID)
	}
	if n := len(list) - maxDownloadLines; n > 0 {
		fmt.Fprintf(&b, "- and %d more\n", n)
	}
	return strings.TrimRight(b.String(), "\n")
}
