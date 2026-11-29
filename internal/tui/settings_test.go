package tui

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/report"
)

const longProblem = "title source definition: /home/user/.config/torremancer/titles/my-catalogue.yaml: " +
	"line 7: unknown field \"languagez\", want one of id, name, enabled, order, request, response"

// sampleReport is a report with fixed values, some settings from the file,
// the environment and the command line, and a long value.
func sampleReport() report.Report {
	cfg := config.Default()
	cfg.DownloadDir = "/home/user/Downloads/torremancer"
	settings := config.Describe(cfg)
	set := true
	for i := range settings {
		s := &settings[i]
		switch s.Key {
		case "download_dir", "torrent.max_active":
			s.Origin = config.OriginFile
		case "api.password":
			s.Origin, s.Set = config.OriginEnvironment, &set
		case "api.listen":
			s.Value, s.Origin = "127.0.0.1:42983", config.OriginCommandLine
		}
	}
	free := uint64(44_222_881_792)
	up := int64(512)
	return report.Report{
		Application: report.Application{
			Version: "v0.4.0", Commit: "abc1234", Built: "2026-03-01T12:00:00Z",
			Go: "go1.26.0", OS: "linux", Arch: "amd64", UptimeSeconds: &up,
		},
		Files: report.Files{
			ConfigFile: "/home/user/.config/torremancer/config.toml", ConfigFileExists: true,
			DataDir: "/home/user/.local/share/torremancer", LogFile: "/home/user/.local/share/torremancer/torremancer.log",
			StateFile: "/home/user/.local/share/torremancer/state.json", IndexersDir: "/home/user/.config/torremancer/indexers",
			TitlesDir: "/home/user/.config/torremancer/titles", DownloadDir: cfg.DownloadDir, DownloadDirFreeBytes: &free,
		},
		Settings: settings,
		Runtime: &report.Runtime{
			API: report.API{
				On: true, Address: "http://127.0.0.1:42983/api/v1", PasswordRequired: true,
				MCPAddress: "http://127.0.0.1:42983/mcp",
			},
			Network: report.Network{Up: true, ListenPort: 42069},
			Subtitles: report.Subtitles{On: true, Languages: []string{"en", "pl"}, Providers: []report.Provider{
				{ID: "opensubtitles", Name: "OpenSubtitles.com", Availability: "skipped: no API key"},
				{ID: "gestdown", Name: "Gestdown", Available: true, Availability: "available"},
			}},
			Search: report.Search{
				EnginesEnabled: 12, EnginesTotal: 15, TitleSourcesEnabled: 3, TitleSourcesTotal: 4,
				LoadProblems: []string{longProblem},
			},
			Downloads: report.Downloads{Total: 2, ByState: map[string]int{"downloading": 1, "seeding": 1}, MaxActive: 5},
		},
	}
}

func settingsHarness(t *testing.T, w, h int) *harness {
	t.Helper()
	return newHarness(t, w, h, func(o *Options) {
		o.Report = sampleReport
	})
}

func TestSettingsGolden(t *testing.T) {
	for _, sz := range [][2]int{{120, 40}, {80, 24}} {
		name := fmt.Sprintf("settings_%dx%d", sz[0], sz[1])
		t.Run(name, func(t *testing.T) {
			h := settingsHarness(t, sz[0], sz[1])
			h.engine.items = sampleDownloads()
			h.m.refresh()
			h.press("tab", "c")
			got := h.view()
			assertSize(t, got, sz[0], sz[1])
			golden(t, name, got)
		})
	}
}

func TestSettingsOpenAndClose(t *testing.T) {
	h := settingsHarness(t, 80, 24)
	h.typeText("c")
	if h.m.dialog != nil || h.m.input.Value() != "c" {
		t.Fatalf("c in the search bar opened %T, input %q", h.m.dialog, h.m.input.Value())
	}
	h.press("esc", "c")
	if _, ok := h.m.dialog.(*settingsDialog); !ok {
		t.Fatalf("c in the download list opened %T", h.m.dialog)
	}
	if !strings.Contains(h.view(), "Settings in effect") {
		t.Errorf("view:\n%s", h.view())
	}
	h.press("c")
	if h.m.dialog != nil {
		t.Error("c did not close the screen")
	}
	h.press("c", "esc")
	if h.m.dialog != nil {
		t.Error("esc did not close the screen")
	}

	streamCaminandes(h)
	h.m.setFocus(focusResults)
	h.press("c")
	if _, ok := h.m.dialog.(*settingsDialog); !ok || h.m.focus != focusResults {
		t.Fatalf("c in the results opened %T, focus %v", h.m.dialog, h.m.focus)
	}
	h.press("esc", "?", "c")
	if _, ok := h.m.dialog.(*textDialog); !ok {
		t.Errorf("c inside the help overlay switched to %T", h.m.dialog)
	}
}

func TestSettingsWithoutReport(t *testing.T) {
	h := newHarness(t, 80, 24, nil)
	h.press("tab", "c")
	if h.m.dialog != nil || !strings.Contains(h.view(), "not available") {
		t.Errorf("dialog %T, view:\n%s", h.m.dialog, h.view())
	}
}

func TestSettingsScrollToTheEnd(t *testing.T) {
	h := settingsHarness(t, 80, 24)
	h.press("tab", "c")
	top := h.view()
	for _, want := range []string{"Application", "version", "v0.4.0"} {
		if !strings.Contains(top, want) {
			t.Errorf("top of the screen lacks %q:\n%s", want, top)
		}
	}
	h.press("end")
	end := h.view()
	for _, want := range []string{"max_active", "5 at once", "Downloads"} {
		if !strings.Contains(end, want) {
			t.Errorf("end of the screen lacks %q:\n%s", want, end)
		}
	}
	h.press("home")
	if h.view() != top {
		t.Errorf("home did not return to the top:\n%s", h.view())
	}
	d := h.m.dialog.(*settingsDialog)
	for range d.rows + 5 {
		h.press("down")
	}
	if d.cursor != d.rows-1 {
		t.Errorf("cursor %d after moving past the end, want %d", d.cursor, d.rows-1)
	}
}

func TestSettingsLongValueIsCutAndShownInFullWhenSelected(t *testing.T) {
	h := settingsHarness(t, 80, 24)
	h.press("tab", "c")
	d := h.m.dialog.(*settingsDialog)
	target := -1
	n := 0
	for _, s := range d.sections {
		for _, r := range s.Rows {
			if r.Value == longProblem {
				target = n
			}
			n++
		}
	}
	if target < 0 {
		t.Fatal("long row not found")
	}
	h.press("end")
	cut := h.view()
	if !strings.Contains(cut, "skipped file") || !strings.Contains(cut, "…") || strings.Contains(cut, "response") {
		t.Errorf("unselected long row is not cut:\n%s", cut)
	}
	for d.cursor > target {
		h.press("up")
	}
	full := h.view()
	if !strings.Contains(full, "response") || !strings.Contains(full, "catalogue.yaml") {
		t.Errorf("selected long row is not shown in full:\n%s", full)
	}
	assertSize(t, full, 80, 24)
}

func TestSettingsShowOriginsButNotDefault(t *testing.T) {
	h := settingsHarness(t, 120, 40)
	h.press("tab", "c")
	d := h.m.dialog.(*settingsDialog)
	var all []string
	for _, l := range d.lines(h.m, 90) {
		all = append(all, l.text)
	}
	text := strings.Join(all, "\n")
	for _, want := range []string{
		`download_dir +/home/user/Downloads/torremancer  \(config file\)`,
		`password +set  \(environment\)`,
		`listen +127\.0\.0\.1:42983  \(command line\)`,
		`max_active +3  \(config file\)`,
		`\[subtitles\.opensubtitles\]`,
	} {
		if !regexp.MustCompile(want).MatchString(text) {
			t.Errorf("screen lacks %s:\n%s", want, text)
		}
	}
	if strings.Contains(text, "(default)") {
		t.Errorf("default origin is shown:\n%s", text)
	}
}

func TestSettingsRefreshOnTick(t *testing.T) {
	calls := 0
	h := newHarness(t, 80, 24, func(o *Options) {
		o.Report = func() report.Report { calls++; return sampleReport() }
	})
	h.press("tab", "c")
	h.update(tickMsg(testNow))
	if calls != 2 {
		t.Errorf("report built %d times, want 2", calls)
	}
	h.press("esc")
	h.update(tickMsg(testNow))
	if calls != 2 {
		t.Errorf("report built %d times after closing, want 2", calls)
	}
}

func TestSettingsCutValueKeepsItsOrigin(t *testing.T) {
	long := "/home/user/" + strings.Repeat("a-rather-long-folder/", 6) + "torremancer/tv"
	for _, cols := range []int{80, 60} {
		t.Run(fmt.Sprint(cols), func(t *testing.T) {
			h := newHarness(t, cols, 24, func(o *Options) {
				o.Report = func() report.Report {
					r := sampleReport()
					for i := range r.Settings {
						if r.Settings[i].Key == "download_dir" {
							r.Settings[i].Value = long
						}
					}
					return r
				}
			})
			h.press("tab", "c")
			d := h.m.dialog.(*settingsDialog)
			inner := min(cols-4, 96) - 4
			var line string
			for _, l := range d.lines(h.m, inner) {
				if strings.Contains(l.text, "download_dir") {
					line = l.text
				}
			}
			if !regexp.MustCompile(`download_dir +/home/\S*… {2}\(config file\)$`).MatchString(line) {
				t.Errorf("cut line %q does not end with its origin", line)
			}
			if w := width(line); w > inner {
				t.Errorf("line is %d cells, wider than %d", w, inner)
			}
			for d.cursor < 30 {
				h.press("down")
				found := false
				for _, l := range d.lines(h.m, inner) {
					if l.row == d.cursor && strings.Contains(l.text, "download_dir") {
						found = true
					}
				}
				if found {
					break
				}
			}
			var full []string
			for _, l := range d.lines(h.m, inner) {
				if l.row == d.cursor {
					full = append(full, strings.TrimSpace(strings.TrimPrefix(l.text, "›")))
				}
			}
			joined := strings.Join(full, "")
			if !strings.Contains(joined, "folder/torremancer") || !strings.HasSuffix(joined, "(config file)") || strings.Contains(joined, "…") {
				t.Errorf("selected line is not shown in full with its origin: %q", full)
			}
		})
	}
}

func TestSettingsNarrowLineKeepsTheOldCut(t *testing.T) {
	h := settingsHarness(t, 80, 24)
	h.press("tab", "c")
	d := h.m.dialog.(*settingsDialog)
	// 30 cells leave the value fewer than minSettingsValue cells beside the
	// origin, so the line is cut at its end as a whole.
	for _, l := range d.lines(h.m, 30) {
		if strings.Contains(l.text, "download_dir") {
			if width(l.text) > 30 || strings.Contains(l.text, "(config file)") {
				t.Errorf("narrow line %q", l.text)
			}
		}
	}
}
