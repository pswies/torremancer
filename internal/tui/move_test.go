package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/pswies/torremancer/internal/torrent"
)

func queueOf(n int) []torrent.Status {
	var out []torrent.Status
	for i := range n {
		id := torrent.ID(strings.Repeat(string(rune('a'+i)), 40))
		st := torrent.StateQueued
		if i == 0 {
			st = torrent.StateDownloading
		}
		out = append(out, torrent.Status{ID: id, Name: "Item " + string(rune('A'+i)), State: st, ETA: -1})
	}
	return out
}

func (h *harness) order() string {
	var b strings.Builder
	for i := range h.m.downloads.items {
		b.WriteByte(h.m.downloads.items[i].ID[0])
	}
	return b.String()
}

func (h *harness) selected() byte {
	cur, _ := h.m.downloads.current()
	return cur.ID[0]
}

func TestMoveKeys(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.engine.items = queueOf(4)
	h.m.refresh()
	h.press("tab", "end")

	steps := []struct {
		key, order string
	}{
		{"K", "abdc"},
		{"shift+up", "adbc"},
		{"T", "dabc"},
		{"K", "dabc"},
		{"J", "adbc"},
		{"shift+down", "abdc"},
		{"B", "abcd"},
		{"J", "abcd"},
	}
	for _, st := range steps {
		h.run(h.press(st.key))
		if got := h.order(); got != st.order || h.selected() != 'd' {
			t.Fatalf("after %s: order %s, selected %c; want %s with d selected", st.key, got, h.selected(), st.order)
		}
	}
	want := []string{"up", "up", "top", "up", "down", "down", "bottom", "down"}
	for i := range want {
		want[i] = "move " + strings.Repeat("d", 40) + " " + want[i]
	}
	if !slices.Equal(h.engine.calls, want) {
		t.Errorf("calls = %q", h.engine.calls)
	}

	// g, G, Home and End still move the cursor only.
	h.press("g")
	if h.selected() != 'a' || h.order() != "abcd" {
		t.Errorf("g: selected %c, order %s", h.selected(), h.order())
	}
	h.press("G")
	if h.selected() != 'd' || len(h.engine.calls) != len(want) {
		t.Errorf("G: selected %c, calls %q", h.selected(), h.engine.calls)
	}
}

func TestMoveKeysOutsideTheDownloadsList(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.engine.items = queueOf(2)
	h.m.refresh()
	h.press("tab", "/")
	h.typeText("KJTB")
	if h.m.input.Value() != "KJTB" || len(h.engine.calls) != 0 {
		t.Errorf("search input %q, calls %q", h.m.input.Value(), h.engine.calls)
	}
}

func TestMovedRowStaysVisible(t *testing.T) {
	h := newHarness(t, 80, 24, nil)
	h.engine.items = queueOf(20)
	h.m.refresh()
	h.press("tab")
	h.run(h.press("B"))
	d := &h.m.downloads
	visible := h.m.downloadsHeight() / h.m.downloadRowHeight()
	if d.cursor != 19 || d.scroll > d.cursor || d.cursor >= d.scroll+visible {
		t.Fatalf("cursor %d, scroll %d, %d rows visible", d.cursor, d.scroll, visible)
	}
	if !strings.Contains(h.view(), "› Item A") {
		t.Fatalf("moved row not shown:\n%s", h.view())
	}
	h.run(h.press("T"))
	if d.cursor != 0 || d.scroll != 0 {
		t.Fatalf("after T: cursor %d, scroll %d", d.cursor, d.scroll)
	}
}

func TestMoveFailureShowsError(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.engine.items = queueOf(2)
	h.engine.moveErr = errors.New("engine closed")
	h.m.refresh()
	h.press("tab")
	h.run(h.press("J"))
	if !strings.Contains(h.view(), "Could not move Item A: engine closed") || h.order() != "ab" {
		t.Errorf("view:\n%s", h.view())
	}
}

func TestQueuedRowsShowTheirPlaceInLine(t *testing.T) {
	for _, w := range []int{120, 60} {
		h := newHarness(t, w, 40, nil)
		h.engine.items = queueOf(3)
		h.engine.items[1].State = torrent.StatePaused
		h.m.refresh()
		view := h.view()
		if !strings.Contains(view, "queued #1") || !strings.Contains(view, "paused") || strings.Contains(view, "queued #2") {
			t.Errorf("width %d:\n%s", w, view)
		}
	}
}

func TestHelpListsTheMoveKeys(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.press("tab", "?")
	view := h.view()
	for _, want := range []string{"K/J, Shift+↑/↓", "T/B", "queued #N"} {
		if !strings.Contains(view, want) {
			t.Errorf("help lacks %q:\n%s", want, view)
		}
	}
}

// descColumns returns the display column where each description of the
// Downloads help section starts in text, after the section's heading,
// failing when one is missing.
func descColumns(t *testing.T, text string) []int {
	t.Helper()
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if strings.Trim(l, "│ ") == "Downloads" {
			lines = lines[i+1:]
			break
		}
	}
	var cols []int
	for _, row := range downloadHelp {
		found := false
		for _, l := range lines {
			key := strings.Index(l, row[0]+" ")
			if key < 0 {
				continue
			}
			if i := strings.Index(l[key:], row[1]); i >= 0 {
				cols = append(cols, width(l[:key+i]))
				found = true
				break
			}
		}
		if !found {
			t.Errorf("no line holds %q with %q", row[0], row[1])
		}
	}
	return cols
}

func TestHelpDownloadKeysAlign(t *testing.T) {
	d := newHelpDialog(newHarness(t, 120, 40, nil).m)
	cols := descColumns(t, strings.Join(d.lines, "\n"))
	for i, c := range cols {
		if c != cols[0] {
			t.Errorf("description of %q starts at column %d, the first at %d", downloadHelp[i][0], c, cols[0])
		}
	}

	h := newHarness(t, 120, 40, nil)
	h.press("tab", "?")
	view := h.view()
	assertSize(t, view, 120, 40)
	if !strings.Contains(view, "▣ embedded in the video") {
		t.Errorf("the legend left the 120x40 view:\n%s", view)
	}
	cols = descColumns(t, view)
	for i, c := range cols {
		if c != cols[0] {
			t.Errorf("on screen, %q starts its description at column %d, the first at %d", downloadHelp[i][0], c, cols[0])
		}
	}

	h = newHarness(t, 80, 24, nil)
	h.press("tab", "?")
	assertSize(t, h.view(), 80, 24)
}
