package tui

import (
	"errors"

	tea "charm.land/bubbletea/v2"

	"github.com/pswies/torremancer/internal/subtitles"
	"github.com/pswies/torremancer/internal/torrent"
)

type actionKind int

const (
	actAdd actionKind = iota + 1
	actPause
	actResume
	actRemove
	actRemoveData
	actFiles
	actSetFiles
	actCandidates
	actReplace
	actOpen
	actSaveConfig
	actMove
)

// actionMsg reports the outcome of a blocking call run as a command.
type actionMsg struct {
	kind       actionKind
	id         torrent.ID
	name       string
	err        error
	files      []torrent.File
	lang       string
	candidates []subtitles.Candidate
	langs      []string
}

func runAction(kind actionKind, id torrent.ID, name string, fn func() error) tea.Cmd {
	return func() tea.Msg {
		return actionMsg{kind: kind, id: id, name: name, err: fn()}
	}
}

func (m *Model) actionDone(msg actionMsg) {
	name := msg.name
	fail := func(what string) {
		m.setNotice(what+": "+clean(msg.err.Error()), true)
	}
	switch msg.kind {
	case actAdd:
		if msg.err != nil {
			fail("Could not add " + name)
			return
		}
		existed := m.downloads.index(msg.id) >= 0
		m.refresh()
		if i := m.downloads.index(msg.id); i >= 0 {
			m.downloads.cursor = i
			m.clampScroll()
		}
		if existed {
			if i := m.downloads.index(msg.id); i >= 0 {
				m.focusDownload(i)
			}
			m.setNotice("Already in downloads: "+name, false)
			return
		}
		m.setNotice("Added "+name, false)
	case actPause:
		if msg.err != nil {
			fail("Could not pause " + name)
			return
		}
		m.refresh()
		m.setNotice("Paused "+name, false)
	case actResume:
		if msg.err != nil {
			fail("Could not resume " + name)
			return
		}
		m.refresh()
		m.setNotice("Resumed "+name, false)
	case actRemove, actRemoveData:
		if msg.err != nil {
			fail("Could not remove " + name)
			return
		}
		m.refresh()
		if msg.kind == actRemoveData {
			m.setNotice("Removed "+name+" and its files", false)
		} else {
			m.setNotice("Removed "+name, false)
		}
	case actFiles:
		if msg.err != nil {
			if errors.Is(msg.err, torrent.ErrNoMetadata) {
				m.setNotice("The file list is not known yet; waiting for metadata", false)
				return
			}
			fail("Could not list files of " + name)
			return
		}
		m.dialog = newFilePicker(msg.id, name, msg.files)
	case actSetFiles:
		if msg.err != nil {
			fail("Could not change files of " + name)
			return
		}
		m.refresh()
		m.setNotice("File selection updated for "+name, false)
	case actCandidates:
		d, ok := m.dialog.(*candidatesDialog)
		if !ok || d.id != msg.id || d.lang != msg.lang {
			return
		}
		d.loading = false
		if msg.err != nil {
			m.dialog = nil
			fail("Could not search subtitles for " + name)
			return
		}
		d.candidates = msg.candidates
	case actReplace:
		if msg.err != nil {
			fail("Could not save subtitle for " + name)
			return
		}
		m.refreshSubtitles()
		m.setNotice("Subtitle replaced ("+clean(msg.lang)+")", false)
	case actMove:
		if msg.err != nil {
			fail("Could not move " + name)
			return
		}
		m.refresh()
	case actOpen:
		if msg.err != nil {
			fail("Could not open the folder of " + name)
		}
	case actSaveConfig:
		d, ok := m.dialog.(*firstRunDialog)
		if msg.err != nil {
			if ok {
				d.saving = false
				d.err = clean(msg.err.Error())
				return
			}
			fail("Could not save the configuration")
			return
		}
		if ok {
			m.dialog = nil
		}
		m.languages = msg.langs
		m.setNotice("Saved subtitle languages to the config file", false)
		if ok {
			m.nextQuestion()
		}
	}
}
