package tui

import (
	"strings"
	"testing"

	"github.com/pswies/torremancer/internal/torrent"
)

func TestStatusBarShowsTheAPI(t *testing.T) {
	st := APIStatus{Addr: "127.0.0.1:42070"}
	h := newHarness(t, 100, 24, func(o *Options) { o.API = func() APIStatus { return st } })
	if bar := h.m.statusBar(100); !strings.Contains(bar, "API 127.0.0.1:42070") {
		t.Errorf("bar = %q", bar)
	}
	h.engine.network = torrent.NetworkStatus{Interface: "wg0", Up: true}
	h.m.refresh()
	if bar := h.m.statusBar(100); !strings.Contains(bar, "bound to wg0  API 127.0.0.1:42070") {
		t.Errorf("bar = %q", bar)
	}

	st = APIStatus{Addr: "127.0.0.1:42070", Err: "port 42070 is already in use"}
	h.m.refresh()
	if bar := h.m.statusBar(100); !strings.Contains(bar, "API off: port 42070 is already in use") {
		t.Errorf("bar = %q", bar)
	}
	h.press("tab", "?")
	help := strings.Join(h.m.dialog.(*textDialog).lines, "\n")
	if !strings.Contains(help, "Local HTTP API\n  not running: port 42070 is already in use") {
		t.Errorf("help:\n%s", help)
	}

	st.Err = ""
	h.m.dialog = nil
	h.m.refresh()
	h.press("?")
	help = strings.Join(h.m.dialog.(*textDialog).lines, "\n")
	if !strings.Contains(help, "running on http://127.0.0.1:42070/api/v1") {
		t.Errorf("help:\n%s", help)
	}
}

func TestStatusBarWithoutTheAPI(t *testing.T) {
	h := newHarness(t, 100, 24, nil)
	if bar := h.m.statusBar(100); strings.Contains(bar, "API") {
		t.Errorf("bar = %q", bar)
	}
	h.press("tab", "?")
	if help := strings.Join(h.m.dialog.(*textDialog).lines, "\n"); strings.Contains(help, "HTTP API") {
		t.Errorf("help mentions the API:\n%s", help)
	}
}

func TestDownloadsChangedElsewhereShowAtOnce(t *testing.T) {
	h := newHarness(t, 100, 24, nil)
	h.engine.items = sampleDownloads()[:1]
	h.update(DownloadsChangedMsg{})
	if !strings.Contains(h.view(), clean(h.engine.items[0].Name)) && !strings.Contains(h.view(), displayName(h.engine.items[0])) {
		t.Fatalf("added download not shown:\n%s", h.view())
	}
	h.engine.items = nil
	h.update(DownloadsChangedMsg{})
	if !strings.Contains(h.view(), "No downloads yet") {
		t.Errorf("removed download still shown:\n%s", h.view())
	}
}

func TestSkippingTheLanguageDialogWithoutLanguages(t *testing.T) {
	h := newHarness(t, 100, 30, func(o *Options) {
		o.FirstRun = true
		o.Languages = nil
	})
	d, ok := h.m.dialog.(*firstRunDialog)
	if !ok || d.input.Value() != "en" {
		t.Fatalf("dialog = %#v", h.m.dialog)
	}
	h.press("esc")
	if !strings.Contains(h.m.notice.text, "No subtitle languages are set, so subtitles are skipped") {
		t.Errorf("notice = %q", h.m.notice.text)
	}
}

func TestHelpShowsTheMCPAddress(t *testing.T) {
	h := newHarness(t, 100, 24, func(o *Options) { o.API = func() APIStatus { return APIStatus{Addr: "127.0.0.1:42070"} } })
	h.press("tab", "?")
	help := strings.Join(h.m.dialog.(*textDialog).lines, "\n")
	if !strings.Contains(help, "running on http://127.0.0.1:42070/api/v1\n  MCP for language models on http://127.0.0.1:42070/mcp") {
		t.Errorf("help:\n%s", help)
	}
	h.m.opts.API = func() APIStatus { return APIStatus{Addr: "127.0.0.1:42070", Err: "port 42070 is already in use"} }
	h.m.dialog = nil
	h.m.refresh()
	h.press("?")
	if help := strings.Join(h.m.dialog.(*textDialog).lines, "\n"); strings.Contains(help, "/mcp") {
		t.Errorf("help shows the MCP address while the API is off:\n%s", help)
	}
}
