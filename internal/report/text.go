package report

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/pswies/torremancer/internal/config"
)

// Row is one line of a section: a name and its value in words, and for a
// setting, the value's origin.
type Row struct {
	Key   string
	Value string
	// Origin is set for settings only: the origin in words, naming the
	// environment variable for a value from the environment.
	Origin string
}

// Section is a titled group of rows. Level 0 is a part of the report,
// level 1 a group inside the part before it.
type Section struct {
	Title string
	Level int
	Rows  []Row
}

// NotRunningNote is the line that stands for the runtime part when no app
// is running.
const NotRunningNote = "The state of a running app (API, network, subtitles, searches and downloads) is not shown here: " +
	"press c in torremancer, or use GET /api/v1/config or the MCP tool get_config."

// Sections lays the report out for people. Settings are grouped by their
// config.toml table, each shown with its key inside the table.
func Sections(r *Report) []Section {
	a := r.Application
	app := Section{Title: "Application", Rows: []Row{
		{Key: "version", Value: a.Version},
		{Key: "commit", Value: a.Commit},
		{Key: "built", Value: a.Built},
		{Key: "Go", Value: a.Go},
		{Key: "system", Value: a.OS + "/" + a.Arch},
	}}
	if a.UptimeSeconds != nil {
		app.Rows = append(app.Rows, Row{Key: "running for", Value: Duration(*a.UptimeSeconds)})
	}

	f := r.Files
	cfgFile := f.ConfigFile
	if !f.ConfigFileExists {
		cfgFile += " (does not exist yet; the defaults apply)"
	}
	free := "unknown"
	if f.DownloadDirFreeBytes != nil {
		free = Bytes(*f.DownloadDirFreeBytes)
	}
	files := Section{Title: "Files", Rows: []Row{
		{Key: "config file", Value: cfgFile},
		{Key: "data folder", Value: f.DataDir},
		{Key: "log file", Value: f.LogFile},
		{Key: "state file", Value: f.StateFile},
		{Key: "own indexers", Value: f.IndexersDir},
		{Key: "own title sources", Value: f.TitlesDir},
		{Key: "download folder", Value: f.DownloadDir},
		{Key: "free space there", Value: free},
	}}

	out := []Section{app, files, {Title: "Settings"}}
	table := ""
	for i := range r.Settings {
		s := &r.Settings[i]
		t, key := "", s.Key
		if dot := strings.LastIndex(s.Key, "."); dot >= 0 {
			t, key = s.Key[:dot], s.Key[dot+1:]
		}
		if t != table {
			table = t
			out = append(out, Section{Title: "[" + t + "]", Level: 1})
		}
		last := &out[len(out)-1]
		last.Rows = append(last.Rows, Row{Key: key, Value: config.FormatValue(s), Origin: originText(s)})
	}
	if r.Runtime != nil {
		out = append(out, runtimeSections(r.Runtime)...)
	}
	return out
}

func runtimeSections(rt *Runtime) []Section {
	api := Section{Title: "API", Level: 1}
	if rt.API.On {
		api.Rows = append(api.Rows, Row{Key: "state", Value: "on"})
	} else {
		api.Rows = append(api.Rows, Row{Key: "state", Value: "off: " + rt.API.OffReason})
	}
	pw := "not required"
	if rt.API.PasswordRequired {
		pw = "required"
	}
	api.Rows = append(api.Rows, Row{Key: "address", Value: rt.API.Address}, Row{Key: "password", Value: pw})
	if rt.API.MCPAddress != "" {
		api.Rows = append(api.Rows, Row{Key: "MCP", Value: rt.API.MCPAddress})
	}

	n := rt.Network
	var binding string
	switch {
	case n.Interface == "" && n.Up:
		binding = "none: torrent traffic uses the normal route"
	case !n.Up:
		binding = "down, downloads wait: " + n.Reason
		if n.Interface != "" {
			binding = "bound to " + n.Interface + ", which is " + binding
		}
	case n.Degraded:
		binding = "bound to " + n.Interface + ", degraded: " + n.Reason
	default:
		binding = "bound to " + n.Interface
	}
	port := "none while the network is down"
	if n.ListenPort > 0 {
		port = strconv.Itoa(n.ListenPort)
	}
	network := Section{Title: "Network", Level: 1, Rows: []Row{
		{Key: "binding", Value: binding},
		{Key: "listen port", Value: port},
	}}

	subs := Section{Title: "Subtitles", Level: 1}
	state := "on"
	if !rt.Subtitles.On {
		state = "off: no languages are set"
	}
	subs.Rows = append(subs.Rows, Row{Key: "state", Value: state},
		Row{Key: "languages", Value: config.FormatValue(&config.Setting{Value: rt.Subtitles.Languages})})
	for _, p := range rt.Subtitles.Providers {
		subs.Rows = append(subs.Rows, Row{Key: p.Name, Value: p.Availability})
	}

	s := rt.Search
	search := Section{Title: "Search", Level: 1, Rows: []Row{
		{Key: "search engines", Value: fmt.Sprintf("%d of %d enabled", s.EnginesEnabled, s.EnginesTotal)},
		{Key: "title sources", Value: fmt.Sprintf("%d of %d enabled", s.TitleSourcesEnabled, s.TitleSourcesTotal)},
	}}
	for _, p := range s.LoadProblems {
		search.Rows = append(search.Rows, Row{Key: "skipped file", Value: p})
	}

	d := rt.Downloads
	downloads := Section{Title: "Downloads", Level: 1, Rows: []Row{{Key: "total", Value: strconv.Itoa(d.Total)}}}
	for _, st := range states(d) {
		downloads.Rows = append(downloads.Rows, Row{Key: st, Value: strconv.Itoa(d.ByState[st])})
	}
	downloads.Rows = append(downloads.Rows, Row{Key: "max_active", Value: strconv.Itoa(d.MaxActive) + " at once"})

	return []Section{{Title: "Running app"}, api, network, subs, search, downloads}
}

// Text writes the report as aligned plain text, every setting with its
// origin. Without a running app it ends with NotRunningNote.
func Text(r *Report) string {
	var b strings.Builder
	sections := Sections(r)
	col := 0
	for _, sec := range sections {
		for _, row := range sec.Rows {
			col = max(col, 2*sec.Level+2+len([]rune(row.Key)))
		}
	}
	for _, sec := range sections {
		indent := strings.Repeat("  ", sec.Level)
		b.WriteString(indent + sec.Title + "\n")
		for _, row := range sec.Rows {
			lead := indent + "  " + row.Key
			line := lead + strings.Repeat(" ", max(col-len([]rune(lead)), 0)) + "  " + row.Value
			if row.Origin != "" {
				line += "  (" + row.Origin + ")"
			}
			b.WriteString(line + "\n")
		}
	}
	if r.Runtime == nil {
		b.WriteString("\n" + NotRunningNote + "\n")
	}
	return b.String()
}

// originText is the origin of s, with the variable's name for a value from
// the environment, such as "environment: TORREMANCER_API_PASSWORD".
func originText(s *config.Setting) string {
	if s.Origin == config.OriginEnvironment && s.Variable != "" {
		return string(s.Origin) + ": " + s.Variable
	}
	return string(s.Origin)
}

// Duration writes seconds as "45 s", "12 min", "2 h 5 min" or "3 days 4 h".
func Duration(secs int64) string {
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

// Bytes writes a size in decimal units: 1 GB is 10^9 bytes.
func Bytes(n uint64) string {
	const unit = 1000
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	v := float64(n)
	for _, u := range []string{"KB", "MB", "GB", "TB"} {
		v /= unit
		if v < unit || u == "TB" {
			return fmt.Sprintf("%.1f %s", v, u)
		}
	}
	return ""
}
