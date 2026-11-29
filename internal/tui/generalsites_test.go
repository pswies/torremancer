package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

const generalSitesQuestion = "Turn the general sites on?"

func TestGeneralSitesQuestionFollowsTheLanguageDialog(t *testing.T) {
	for _, closeWith := range []string{"enter", "esc"} {
		t.Run(closeWith, func(t *testing.T) {
			h := newHarness(t, 100, 30, func(o *Options) { o.FirstRun = true; o.AskGeneralSites = true })
			if _, ok := h.m.dialog.(*firstRunDialog); !ok {
				t.Fatalf("dialog at start = %T, want the language dialog", h.m.dialog)
			}
			if strings.Contains(h.view(), generalSitesQuestion) {
				t.Error("the general sites question shows over the language dialog")
			}
			if closeWith == "enter" {
				h.run(h.press("enter"))
			} else {
				h.press("esc")
			}
			if _, ok := h.m.dialog.(*generalSitesDialog); !ok {
				t.Fatalf("dialog after the language dialog = %T, want the general sites question", h.m.dialog)
			}
			if !strings.Contains(h.view(), generalSitesQuestion) {
				t.Errorf("view lacks the question:\n%s", h.view())
			}
		})
	}
}

func TestGeneralSitesQuestionAloneWhenLanguagesAreSet(t *testing.T) {
	h := newHarness(t, 100, 30, func(o *Options) { o.AskGeneralSites = true })
	if _, ok := h.m.dialog.(*generalSitesDialog); !ok {
		t.Fatalf("dialog at start = %T, want the general sites question", h.m.dialog)
	}
	view := h.view()
	text := strings.Join(strings.Fields(strings.ReplaceAll(view, "│", " ")), " ")
	for _, want := range []string{
		"General torrent sites", "14 general torrent sites", "The Pirate Bay, YTS and Nyaa",
		"you are responsible for what you download", "only sites of openly licensed works",
		"[y] yes · [n] no (default)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("question lacks %q:\n%s", want, view)
		}
	}
	h.typeText("x")
	if _, ok := h.m.dialog.(*generalSitesDialog); !ok || h.m.input.Value() != "" {
		t.Errorf("another key closed the question or reached the search bar: %T %q", h.m.dialog, h.m.input.Value())
	}
}

func TestNoGeneralSitesQuestionOnceDecided(t *testing.T) {
	h := newHarness(t, 100, 30, nil)
	if h.m.dialog != nil {
		t.Errorf("dialog at start = %T", h.m.dialog)
	}
	h = newHarness(t, 100, 30, func(o *Options) { o.FirstRun = true })
	h.press("esc")
	if h.m.dialog != nil {
		t.Errorf("dialog after the language dialog = %T", h.m.dialog)
	}
}

func TestGeneralSitesAnswers(t *testing.T) {
	for _, tt := range []struct {
		key, value string
		ids        []string
	}{
		{"y", "on", []string{"linuxtracker", "apibay", "yts"}},
		{"Y", "on", []string{"linuxtracker", "apibay", "yts"}},
		{"n", "off", []string{"linuxtracker"}},
		{"enter", "off", []string{"linuxtracker"}},
		{"esc", "off", []string{"linuxtracker"}},
	} {
		t.Run(tt.key, func(t *testing.T) {
			h := newHarness(t, 100, 30, func(o *Options) { o.AskGeneralSites = true })
			h.run(h.press(tt.key))
			if !slices.Equal(h.savedGeneral, []string{tt.value}) {
				t.Errorf("saved %q, want %q", h.savedGeneral, tt.value)
			}
			if h.m.dialog != nil {
				t.Errorf("dialog %T still open", h.m.dialog)
			}
			want := "General sites: " + tt.value + ". Change with search.general_sites in the config file."
			if h.m.notice.text != want {
				t.Errorf("notice %q, want %q", h.m.notice.text, want)
			}
			// The next search counts the indexers the answer turned on.
			h.search("sintel")
			if !slices.Equal(h.m.search.order, tt.ids) {
				t.Errorf("search waits for %q, want %q", h.m.search.order, tt.ids)
			}
		})
	}
}

func TestGeneralSitesSaveFailure(t *testing.T) {
	h := newHarness(t, 100, 30, func(o *Options) {
		o.AskGeneralSites = true
		o.SaveGeneralSites = func(string) ([]string, error) { return nil, errors.New("read-only file system") }
	})
	before := slices.Clone(h.m.indexerIDs)
	h.run(h.press("y"))
	if h.m.dialog != nil || !h.m.notice.err || !strings.Contains(h.m.notice.text, "read-only") {
		t.Errorf("dialog %T notice %+v", h.m.dialog, h.m.notice)
	}
	if !slices.Equal(h.m.indexerIDs, before) {
		t.Errorf("indexers changed after a failed save: %q", h.m.indexerIDs)
	}
}
