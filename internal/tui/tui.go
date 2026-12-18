// Package tui is the terminal user interface: a search bar, streaming
// grouped results, the download list and their dialogs.
package tui

import (
	"context"
	"log/slog"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/report"
	"github.com/pswies/torremancer/internal/subtitles"
	"github.com/pswies/torremancer/internal/torrent"
)

// Searcher runs searches across the indexers.
type Searcher interface {
	Search(ctx context.Context, q indexer.Query) <-chan indexer.Event
	Resolve(ctx context.Context, r indexer.Result) (indexer.Result, error)
}

// Engine is the download engine as the interface uses it.
type Engine interface {
	Add(ctx context.Context, req torrent.AddRequest) (torrent.ID, error)
	Pause(id torrent.ID) error
	Resume(id torrent.ID) error
	Remove(id torrent.ID, deleteData bool) error
	Files(id torrent.ID) ([]torrent.File, error)
	SetFileSelection(id torrent.ID, indices []int) error
	Move(id torrent.ID, req torrent.MoveRequest) (int, error)
	Snapshot() []torrent.Status
	NetworkStatus() torrent.NetworkStatus
	Totals() torrent.Totals
}

// Subtitles is the subtitle service as the interface uses it.
type Subtitles interface {
	Statuses(id torrent.ID) map[string]subtitles.Status
	Candidates(ctx context.Context, id torrent.ID, lang string) ([]subtitles.Candidate, error)
	Replace(ctx context.Context, id torrent.ID, c subtitles.Candidate) error
}

// Options configures the interface.
type Options struct {
	Searcher    Searcher
	Interpreter release.Interpreter
	Engine      Engine
	Subtitles   Subtitles
	// IndexerIDs are the indexers a search runs, used for the pending count.
	IndexerIDs []string
	// AskGeneralSites opens the general torrent sites question at start,
	// after the subtitle language dialog when that opens too.
	AskGeneralSites bool
	// GeneralSites is the number of general torrent sites the question
	// names.
	GeneralSites int
	// SaveGeneralSites writes search.general_sites, config.GeneralSitesOn
	// or config.GeneralSitesOff, to the config file and applies it. It
	// returns the indexers a search runs from then on. It runs outside the
	// update loop.
	SaveGeneralSites func(value string) ([]string, error)
	// Languages are the configured subtitle languages, in order.
	Languages []string
	// FirstRun opens the subtitle language dialog at start.
	FirstRun bool
	// ConfigPath is shown in the first-run dialog.
	ConfigPath string
	// SaveLanguages writes the chosen subtitle languages to the config file
	// and applies them. It runs outside the update loop.
	SaveLanguages func(langs []string) error
	// OpenPath opens a folder in the system file manager; nil uses open on
	// macOS and xdg-open elsewhere.
	OpenPath func(path string) error
	// Notices are shown in the status bar at start, as one notice.
	Notices []string
	// Warnings are shown in the status bar from the start, such as invalid
	// user indexer definitions or a corrupt state file.
	Warnings []string
	// NoColor renders without colours or text attributes.
	NoColor bool
	// Now is the clock for notices; time.Now when nil.
	Now func() time.Time
	// API reports the state of the local HTTP API for the status bar and
	// the help overlay; nil when the API is turned off.
	API func() APIStatus
	// Report describes the settings in effect for the settings screen; it
	// is called when the screen opens and on every tick while it is open.
	Report func() report.Report
	// Kind is the search kind at start; empty means config.SearchAll.
	// Ctrl+T changes it for the rest of the run.
	Kind config.SearchKind
	// Logger receives the warnings of adding downloads; nil discards them.
	Logger *slog.Logger
}

// APIStatus is the state of the local HTTP API.
type APIStatus struct {
	// Addr is the address the API listens on, or was to listen on.
	Addr string
	// Err says why the API is not running; empty while it runs.
	Err string
}

// EngineEventMsg carries an engine event into the interface.
type EngineEventMsg struct{ Event torrent.EngineEvent }

// SubtitlesChangedMsg reports that a download's subtitle status changed.
type SubtitlesChangedMsg struct{ ID torrent.ID }

// DownloadsChangedMsg reports that the download list changed outside the
// interface, such as through the HTTP API.
type DownloadsChangedMsg struct{}

type focus int

const (
	focusSearch focus = iota
	focusResults
	focusDownloads
)

const (
	tickInterval     = time.Second
	interpretDelay   = 100 * time.Millisecond
	noticeDuration   = 5 * time.Second
	minWidth         = 60
	minHeight        = 12
	defaultLanguages = "en"
)

// Model is the root Bubble Tea model.
type Model struct {
	opts   Options
	now    func() time.Time
	styles styles
	dark   bool

	width, height int
	focus         focus
	input         textinput.Model
	// kind is the search kind the next search runs with.
	kind config.SearchKind

	search *searchState
	// lastSearch is the latest search, kept after the results close for
	// the help overlay's indexer report.
	lastSearch *searchState
	results    resultsState

	downloads downloadsState
	network   torrent.NetworkStatus
	totals    torrent.Totals
	api       *APIStatus
	languages []string
	// indexerIDs are the indexers a search runs.
	indexerIDs []string
	// askGeneralSites is set while the general torrent sites question is
	// still to be asked.
	askGeneralSites bool
	// home is the home directory, written as "~" in the details pane.
	home string

	dialog dialog
	notice notice
	// lastErr is the latest failure, kept until another one replaces it.
	lastErr  string
	warnings []string

	nextSearch int
}

type notice struct {
	text  string
	err   bool
	until time.Time
}

// New returns the root model.
func New(opts Options) *Model {
	m := &Model{
		opts:            opts,
		now:             opts.Now,
		dark:            true,
		languages:       append([]string(nil), opts.Languages...),
		indexerIDs:      append([]string(nil), opts.IndexerIDs...),
		askGeneralSites: opts.AskGeneralSites,
		warnings:        opts.Warnings,
		kind:            opts.Kind,
		home:            userHome(),
	}
	if _, ok := config.ParseSearchKind(string(m.kind)); !ok {
		m.kind = config.SearchAll
	}
	if m.now == nil {
		m.now = time.Now
	}
	if m.opts.OpenPath == nil {
		m.opts.OpenPath = openPath
	}
	m.styles = newStyles(m.dark, opts.NoColor)
	m.input = textinput.New()
	m.input.Prompt = ""
	m.input.Placeholder = "type a title and press Enter"
	m.input.CharLimit = 200
	m.input.SetVirtualCursor(false)
	m.applyInputStyles()
	m.input.Focus()
	m.results.expanded = make(map[string]bool)
	m.downloads.subs = make(map[torrent.ID]map[string]subtitles.Status)
	if opts.FirstRun {
		m.dialog = newFirstRunDialog(m)
	} else {
		m.nextQuestion()
	}
	if len(opts.Notices) > 0 {
		m.setNotice(strings.Join(opts.Notices, "; "), false)
	}
	m.refresh()
	return m
}

// Init implements tea.Model.
func (m *Model) Init() tea.Cmd {
	cmds := []tea.Cmd{tick()}
	if !m.opts.NoColor {
		cmds = append(cmds, tea.RequestBackgroundColor)
	}
	return tea.Batch(cmds...)
}

type tickMsg time.Time

func tick() tea.Cmd {
	return tea.Tick(tickInterval, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.input.SetWidth(max(m.width-10-kindIndicatorWidth, 10))
		m.clampScroll()
		return m, nil
	case tea.BackgroundColorMsg:
		m.dark = msg.IsDark()
		m.styles = newStyles(m.dark, m.opts.NoColor)
		m.applyInputStyles()
		return m, nil
	case tickMsg:
		m.refresh()
		if d, ok := m.dialog.(*settingsDialog); ok && m.opts.Report != nil {
			d.load(m.opts.Report())
		}
		return m, tick()
	case EngineEventMsg:
		m.refresh()
		m.engineEvent(msg.Event)
		return m, nil
	case SubtitlesChangedMsg:
		m.refreshSubtitles()
		return m, nil
	case DownloadsChangedMsg:
		m.refresh()
		return m, nil
	case generalSitesSavedMsg:
		m.generalSitesSaved(msg)
		return m, nil
	case searchEventMsg:
		cmd := m.searchEvent(msg)
		return m, cmd
	case interpretMsg:
		m.interpretTick(msg)
		return m, nil
	case actionMsg:
		m.actionDone(msg)
		return m, nil
	case tea.PasteMsg:
		if m.dialog != nil {
			return m, m.dialog.update(m, msg)
		}
		if m.focus == focusSearch {
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			return m, cmd
		}
		return m, nil
	case tea.KeyPressMsg:
		cmd := m.key(msg)
		return m, cmd
	}
	return m, nil
}

// key routes a key press: dialogs first, then global keys, then the
// focused pane.
func (m *Model) key(msg tea.KeyPressMsg) tea.Cmd {
	k := msg.String()
	if k == "ctrl+c" {
		if d, ok := m.dialog.(*confirmDialog); ok && d.quit {
			m.dialog = nil
			return tea.Quit
		}
		m.dialog = nil
		return m.quit()
	}
	if m.dialog != nil {
		return m.dialog.update(m, msg)
	}
	if k == "ctrl+t" {
		return m.cycleKind()
	}
	if m.focus == focusSearch {
		return m.searchKey(msg)
	}
	switch k {
	case "q":
		return m.quit()
	case "?":
		m.dialog = newHelpDialog(m)
		return nil
	case "c":
		if m.opts.Report == nil {
			m.setNotice("The settings in effect are not available here", true)
			return nil
		}
		m.dialog = newSettingsDialog(m.opts.Report())
		return nil
	case "/":
		m.focusSearch()
		return nil
	case "tab", "shift+tab":
		m.switchPane()
		return nil
	case "esc":
		m.closeResults()
		return nil
	}
	if m.focus == focusResults {
		return m.resultsKey(k)
	}
	return m.downloadsKey(k)
}

func (m *Model) searchKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "enter":
		return m.startSearch(m.input.Value())
	case "esc":
		if m.search != nil {
			m.setFocus(focusResults)
		} else {
			m.setFocus(focusDownloads)
		}
		return nil
	case "tab", "down":
		if m.search != nil {
			m.setFocus(focusResults)
		} else {
			m.setFocus(focusDownloads)
		}
		return nil
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return cmd
}

func (m *Model) focusSearch() {
	m.setFocus(focusSearch)
	m.input.CursorEnd()
}

func (m *Model) setFocus(f focus) {
	m.focus = f
	if f == focusSearch {
		m.input.Focus()
	} else {
		m.input.Blur()
	}
	m.clampScroll()
	m.refreshDetailFiles()
}

func (m *Model) switchPane() {
	switch {
	case m.focus == focusResults:
		m.setFocus(focusDownloads)
	case m.search != nil:
		m.setFocus(focusResults)
	default:
		m.setFocus(focusDownloads)
	}
}

// quit asks for confirmation while any download is active; quitting pauses
// them until the next start.
func (m *Model) quit() tea.Cmd {
	if n := m.activeDownloads(); n > 0 {
		m.dialog = newQuitDialog(n)
		return nil
	}
	return tea.Quit
}

func (m *Model) setNotice(text string, isErr bool) {
	m.notice = notice{text: text, err: isErr, until: m.now().Add(noticeDuration)}
	if isErr {
		m.lastErr = text
	}
}

func (m *Model) engineEvent(ev torrent.EngineEvent) {
	name := m.downloadName(ev.ID)
	switch ev.Kind {
	case torrent.EventCompleted:
		m.setNotice("Finished: "+name, false)
	case torrent.EventSeedingDone:
		m.setNotice("Seeding finished: "+name, false)
	case torrent.EventError:
		msg := name
		if ev.Err != nil {
			msg += ": " + ev.Err.Error()
		}
		m.setNotice(msg, true)
	case torrent.EventNetworkDown:
		// The status bar shows the network state and its reason.
	case torrent.EventNetworkUp:
		m.setNotice("network up; downloads resume", false)
	case torrent.EventMetadataReady, torrent.EventMoved:
	}
}

func (m *Model) applyInputStyles() {
	st := textinput.DefaultStyles(m.dark)
	if m.opts.NoColor {
		st = textinput.Styles{}
	}
	st.Cursor.Blink = false
	m.input.SetStyles(st)
}

// openPath opens path in the system file manager without a shell.
func openPath(path string) error {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	cmd := exec.CommandContext(context.Background(), name, path) //nolint:gosec // fixed program; the path is a single argument
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
