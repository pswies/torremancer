package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"

	"github.com/pswies/torremancer/internal/api"
	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/core"
	"github.com/pswies/torremancer/internal/imdb"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/report"
	"github.com/pswies/torremancer/internal/store"
	"github.com/pswies/torremancer/internal/subtitles"
	"github.com/pswies/torremancer/internal/titles"
	"github.com/pswies/torremancer/internal/torrent"
	"github.com/pswies/torremancer/internal/tui"
)

// runTUI runs the default command, the terminal UI, and the HTTP API when
// api.enabled is set.
func runTUI(ctx context.Context, env *Env) error {
	cfg := env.Config
	log := env.Logger
	rt, err := startRuntime(ctx, env, nil)
	if err != nil {
		return err
	}

	var srv *api.Server
	var apiStatus func() tui.APIStatus
	if cfg.API.Enabled {
		var state tui.APIStatus
		srv, state = startTUIAPI(rt, cfg.API.Listen)
		apiStatus = func() tui.APIStatus {
			if srv != nil {
				if err := srv.Err(); err != nil {
					return tui.APIStatus{Addr: state.Addr, Err: "stopped: " + err.Error()}
				}
			}
			return state
		}
	}
	rt.setAPIState(tuiAPIState(cfg.API.Listen, cfg.API.Password, apiStatus))

	model := tui.New(tui.Options{
		Searcher:         rt.core,
		Interpreter:      release.New(cfg.Quality),
		Engine:           rt.core,
		Subtitles:        rt.core,
		IndexerIDs:       rt.activeIndexerIDs(),
		Languages:        cfg.Subtitles.Languages,
		FirstRun:         env.FirstRun || len(cfg.Subtitles.Languages) == 0,
		AskGeneralSites:  !cfg.Search.GeneralSitesDecided(),
		GeneralSites:     rt.generalSites(),
		SaveGeneralSites: rt.saveGeneralSites,
		ConfigPath:       env.Paths.ConfigFile,
		SaveLanguages:    rt.saveLanguages,
		Notices:          env.Moved,
		Warnings:         rt.warnings,
		NoColor:          os.Getenv("NO_COLOR") != "",
		API:              apiStatus,
		Report:           rt.report,
		Kind:             cfg.Search.Kind,
		Logger:           log,
	})
	prog := tea.NewProgram(model, tea.WithContext(ctx))

	rt.startPump(func(ev torrent.EngineEvent) { prog.Send(tui.EngineEventMsg{Event: ev}) })
	fwdCtx, stopForward := context.WithCancel(ctx)
	go rt.notify.run(fwdCtx, prog.Send)

	_, runErr := prog.Run()
	stopForward()
	if errors.Is(runErr, tea.ErrInterrupted) || errors.Is(runErr, tea.ErrProgramKilled) {
		runErr = nil
	}
	var apiErr error
	if srv != nil {
		if err := srv.Shutdown(); err != nil {
			apiErr = fmt.Errorf("api: %w", err)
		}
	}
	shutErr := rt.close()
	if apiErr != nil {
		log.Error("shutdown", "err", apiErr)
	}
	return errors.Join(runErr, apiErr, shutErr)
}

// tuiAPIState reports the API that runs next to the terminal interface:
// status is nil when api.enabled is false.
func tuiAPIState(listen string, password config.Secret, status func() tui.APIStatus) func() report.API {
	if status == nil {
		off := report.API{
			Address: "http://" + listen + "/api/v1", PasswordRequired: password.IsSet(),
			OffReason: "turned off, as api.enabled is false",
		}
		return func() report.API { return off }
	}
	return func() report.API {
		st := status()
		if st.Err == "" {
			return apiReport(st.Addr, password)
		}
		return report.API{Address: "http://" + st.Addr + "/api/v1", PasswordRequired: password.IsSet(), OffReason: st.Err}
	}
}

// startTUIAPI starts the API next to the terminal interface. A failure is
// logged and reported in the status bar; the interface runs regardless.
func startTUIAPI(rt *runtime, listen string) (*api.Server, tui.APIStatus) {
	password := rt.env.Config.API.Password
	srv, err := rt.startAPI(listen, func(addr string) {
		rt.setAPIState(tuiAPIState(listen, password, func() tui.APIStatus { return tui.APIStatus{Addr: addr} }))
	})
	if err != nil {
		rt.env.Logger.Warn("api not started", "err", err)
		return nil, tui.APIStatus{Addr: listen, Err: err.Error()}
	}
	return srv, tui.APIStatus{Addr: srv.Addr()}
}

func engineStartError(err error, cfg *config.Config, configFile string) error {
	msg := fmt.Sprintf("cannot start the download engine: %v", err)
	if strings.Contains(err.Error(), "address already in use") {
		port := "the listen port"
		if cfg.Torrent.ListenPort != 0 {
			port = fmt.Sprintf("port %d", cfg.Torrent.ListenPort)
		}
		msg += fmt.Sprintf("\n%s is taken, perhaps by another torremancer or torrent client; "+
			"close it or set torrent.listen_port in %s", port, configFile)
	}
	return errors.New(msg)
}

// newTitleResolver returns the resolver of other titles over defs.
func newTitleResolver(env *Env, defs []*titles.Definition) *titles.Resolver {
	return titles.New(titles.Options{
		Definitions: defs,
		HTTP:        env.HTTP,
		Languages:   env.Config.Subtitles.Languages,
		CacheFile:   env.Paths.TitlesCacheFile,
		Logger:      env.Logger,
	})
}

// lookupIMDb adapts the resolver to the Searcher's lookup hook. A query
// that names a season or an episode is a TV series; anything else may be
// either kind.
func lookupIMDb(r *imdb.Resolver) func(ctx context.Context, title string, year int, isTV bool) (string, error) {
	return func(ctx context.Context, title string, year int, isTV bool) (string, error) {
		kind := release.KindOther
		if isTV {
			kind = release.KindEpisode
		}
		return r.Resolve(ctx, title, year, kind)
	}
}

// parseName is the subtitle service's name parser: the interpreter's
// release parser, with the edition read by the subtitle package's own
// parser.
func parseName(name string) subtitles.ParsedName {
	p := release.ParseName(name)
	return subtitles.ParsedName{
		Title:        p.Title,
		ReleaseGroup: p.Group,
		Source:       p.Source,
		Resolution:   p.Resolution,
		Edition:      subtitles.ParseName(name).Edition,
		Year:         p.Year,
		Season:       p.Season,
		Episode:      p.Episode,
	}
}

var subtitleToStore = map[subtitles.Status]string{
	subtitles.StatusPending:     store.SubtitlePending,
	subtitles.StatusExact:       store.SubtitleExact,
	subtitles.StatusApproximate: store.SubtitleMatched,
	subtitles.StatusNone:        store.SubtitleNone,
	subtitles.StatusEmbedded:    store.SubtitleEmbedded,
}

// fromStore converts persisted subtitle statuses back; unknown values are
// dropped.
func fromStore(m map[string]string) map[string]subtitles.Status {
	out := make(map[string]subtitles.Status, len(m))
	for lang, v := range m {
		for st, sv := range subtitleToStore {
			if sv == v {
				out[lang] = st
			}
		}
	}
	return out
}

// storeSink persists subtitle statuses in the state file.
type storeSink struct {
	store *store.Store
	log   *slog.Logger
}

func (s storeSink) SetSubtitleStatus(id torrent.ID, lang string, status subtitles.Status) {
	v, ok := subtitleToStore[status]
	if !ok {
		return
	}
	if err := s.store.SetSubtitleStatus(string(id), lang, v); err != nil {
		s.log.Debug("subtitle status not saved", "id", string(id), "err", err)
	}
}

// subtitleService is the part of the subtitle Manager the application uses.
type subtitleService interface {
	Restore(job subtitles.Job, statuses map[string]subtitles.Status)
	Fetch(job subtitles.Job)
	Statuses(id torrent.ID) map[string]subtitles.Status
	Candidates(ctx context.Context, id torrent.ID, lang string) ([]subtitles.Candidate, error)
	Replace(ctx context.Context, id torrent.ID, c subtitles.Candidate) error
	Forget(id torrent.ID)
	Close() error
}

// subtitleSwitch forwards to the current subtitle service, which is
// replaced when the configured languages change.
type subtitleSwitch struct {
	mu  sync.RWMutex
	cur subtitleService
}

func (s *subtitleSwitch) get() subtitleService {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cur
}

func (s *subtitleSwitch) swap(next subtitleService) subtitleService {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.cur
	s.cur = next
	return old
}

func (s *subtitleSwitch) Restore(job subtitles.Job, st map[string]subtitles.Status) {
	s.get().Restore(job, st)
}
func (s *subtitleSwitch) Fetch(job subtitles.Job) { s.get().Fetch(job) }
func (s *subtitleSwitch) Statuses(id torrent.ID) map[string]subtitles.Status {
	return s.get().Statuses(id)
}

func (s *subtitleSwitch) Candidates(ctx context.Context, id torrent.ID, lang string) ([]subtitles.Candidate, error) {
	return s.get().Candidates(ctx, id, lang)
}

func (s *subtitleSwitch) Replace(ctx context.Context, id torrent.ID, c subtitles.Candidate) error {
	return s.get().Replace(ctx, id, c)
}
func (s *subtitleSwitch) Forget(id torrent.ID) { s.get().Forget(id) }
func (s *subtitleSwitch) Close() error         { return s.get().Close() }

// restoreSubtitles registers every stored download with the subtitle
// service and fetches for completed downloads with a language that has no
// final status.
func restoreSubtitles(records []store.Download, eng core.EngineView, subs subtitleService, langs []string) {
	for i := range records {
		d := &records[i]
		id := torrent.ID(d.InfoHash)
		job, ok := core.BuildJob(eng, id)
		if !ok {
			continue
		}
		statuses := fromStore(d.Subtitles)
		subs.Restore(job, statuses)
		if d.Completed && needsFetch(statuses, langs) {
			subs.Fetch(job)
		}
	}
}

func needsFetch(statuses map[string]subtitles.Status, langs []string) bool {
	if len(statuses) == 0 {
		return true
	}
	for _, l := range langs {
		if st, ok := statuses[l]; !ok || st == subtitles.StatusPending {
			return true
		}
	}
	return false
}

type (
	closer interface{ Close() error }
	saver  interface{ Save() error }
)

// shutdown stops the services after the interface has exited: subtitles
// first so no new work reaches the engine, then the engine, which closes
// its event channel and ends the pump, then a final state save.
func shutdown(subs, eng closer, pumpDone <-chan struct{}, st saver, log *slog.Logger) error {
	var errs []error
	if err := subs.Close(); err != nil {
		errs = append(errs, fmt.Errorf("subtitles: %w", err))
	}
	if err := eng.Close(); err != nil {
		errs = append(errs, fmt.Errorf("download engine: %w", err))
	}
	<-pumpDone
	if err := st.Save(); err != nil {
		errs = append(errs, fmt.Errorf("save state: %w", err))
	}
	err := errors.Join(errs...)
	if err != nil {
		log.Error("shutdown", "err", err)
	} else {
		log.Info("stopped")
	}
	return err
}

// forwarder hands messages from background goroutines to the program
// without ever blocking the sender; when the queue is full the message is
// dropped, since the interface also refreshes on its own tick.
type forwarder struct{ ch chan tea.Msg }

func newForwarder() *forwarder { return &forwarder{ch: make(chan tea.Msg, 64)} }

func (f *forwarder) post(msg tea.Msg) {
	select {
	case f.ch <- msg:
	default:
	}
}

func (f *forwarder) run(ctx context.Context, send func(tea.Msg)) {
	for {
		select {
		case <-ctx.Done():
			return
		case msg := <-f.ch:
			send(msg)
		}
	}
}
