package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/pswies/torremancer/internal/api"
	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/core"
	"github.com/pswies/torremancer/internal/httpx"
	"github.com/pswies/torremancer/internal/imdb"
	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/mcp"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/report"
	"github.com/pswies/torremancer/internal/sanitize"
	"github.com/pswies/torremancer/internal/store"
	"github.com/pswies/torremancer/internal/subtitles"
	"github.com/pswies/torremancer/internal/titles"
	"github.com/pswies/torremancer/internal/torrent"
	"github.com/pswies/torremancer/internal/tui"
	"github.com/pswies/torremancer/internal/version"
)

// runtime is everything the terminal interface and the serve command run
// on: the data-folder lock, the state file, the engine, the subtitle
// service and the core Service over them.
type runtime struct {
	env      *Env
	lock     *instanceLock
	store    *store.Store
	engine   *torrent.Manager
	subs     *subtitleSwitch
	core     *core.Service
	titles   *titles.Resolver
	notify   *forwarder
	warnings []string
	// searcher runs the searches; its set of indexers changes with
	// search.general_sites.
	searcher *indexer.MultiSearcher
	// defs are every loaded indexer definition.
	defs []*indexer.Definition
	// indexerIDs are the indexers a search runs; cfgMu guards it.
	indexerIDs []string
	pumpDone   chan struct{}
	newService func(config.Subtitles) subtitleService
	// started is when the runtime started, for the uptime in the report.
	started time.Time
	// search counts the indexers and title sources and lists the
	// definition files that were skipped; cfgMu guards it.
	search report.Search
	// apiState reports the API for the settings report; nil until the
	// command knows whether the API runs. apiMu guards it, as API requests
	// read it.
	apiMu    sync.Mutex
	apiState func() report.API

	// cfgMu guards env.Config, which saveLanguages and saveGeneralSites
	// replace while API requests read it.
	cfgMu  sync.RWMutex
	saveMu sync.Mutex
}

// adjustEngine, when set, changes the engine options before the engine
// starts; tests use it to keep the engine off the network.
var adjustEngine func(*torrent.Options)

// startRuntime takes the data-folder lock and starts the services.
// onChange, when set, is called for each change the core Service makes.
// Messages for the terminal interface are queued on rt.notify.
func startRuntime(ctx context.Context, env *Env, onChange func(core.Change)) (*runtime, error) {
	cfg := env.Config
	log := env.Logger
	rt := &runtime{env: env, notify: newForwarder(), pumpDone: make(chan struct{}), started: time.Now()}

	lock, err := lockDataDir(env.Paths.DataDir)
	if err != nil {
		return nil, err
	}
	rt.lock = lock
	ok := false
	defer func() {
		if !ok {
			_ = lock.release()
		}
	}()

	st, err := store.Open(env.Paths.StateFile)
	if err != nil {
		if !errors.Is(err, store.ErrCorrupt) {
			return nil, fmt.Errorf("open download state: %w", err)
		}
		log.Warn("state file unreadable", "err", err)
		rt.warnings = append(rt.warnings, fmt.Sprintf("state file was unreadable and was moved to %s%s; the download list starts empty",
			env.Paths.StateFile, store.CorruptSuffix))
	}
	rt.store = st

	defs, problems := indexer.Load(env.Paths.IndexersDir)
	for _, p := range problems {
		log.Warn("invalid indexer definition", "err", p)
		rt.warnings = append(rt.warnings, "invalid indexer definition skipped: "+sanitize.Text(p.Error()))
		rt.search.LoadProblems = append(rt.search.LoadProblems, "indexer definition: "+sanitize.Text(p.Error()))
	}
	titleDefs, titleProblems := titles.Load(env.Paths.TitlesDir)
	for _, p := range titleProblems {
		log.Warn("invalid title source definition", "err", p)
		rt.warnings = append(rt.warnings, "invalid title source definition skipped: "+sanitize.Text(p.Error()))
		rt.search.LoadProblems = append(rt.search.LoadProblems, "title source definition: "+sanitize.Text(p.Error()))
	}
	rt.search.TitleSourcesTotal = len(titleDefs)
	for _, d := range titleDefs {
		if d.Enabled {
			rt.search.TitleSourcesEnabled++
		}
	}
	titleResolver := newTitleResolver(env, titleDefs)
	rt.titles = titleResolver
	resolver := imdb.New(env.HTTP)
	searcher := indexer.NewSearcher(indexer.SearcherOptions{
		Definitions:  defs,
		HTTP:         env.HTTP,
		Search:       cfg.Search,
		ParseQuery:   release.QueryTitle,
		LookupIMDb:   lookupIMDb(resolver),
		LookupTitles: titleResolver.Lookup,
		ReplaceTitle: release.ReplaceTitle,
		Logger:       log,
	})
	rt.searcher, rt.defs = searcher, defs
	infos := rt.setActive(searcher.Indexers())

	engineOpts := torrent.Options{
		Config:      cfg.Torrent,
		DownloadDir: cfg.DownloadDir,
		Paths:       env.Paths,
		HTTP:        env.HTTP,
		CallerHTTP:  callerHTTP(cfg.API, env.HTTP),
		Logger:      log,
		Store:       st,
	}
	if adjustEngine != nil {
		adjustEngine(&engineOpts)
	}
	eng, err := torrent.New(engineOpts)
	if err != nil {
		return nil, engineStartError(err, cfg, env.Paths.ConfigFile)
	}
	rt.engine = eng

	rt.newService = func(c config.Subtitles) subtitleService {
		return subtitles.NewService(ctx, subtitles.Options{
			Config:    c,
			Providers: subtitles.NewProviders(c, env.HTTP, log),
			Resolver:  resolver,
			ParseName: parseName,
			Sink:      storeSink{store: st, log: log},
			OnChange:  func(id torrent.ID) { rt.notify.post(tui.SubtitlesChangedMsg{ID: id}) },
			Logger:    log,
		})
	}
	rt.subs = &subtitleSwitch{cur: rt.newService(cfg.Subtitles)}
	restoreSubtitles(st.List(), eng, rt.subs, cfg.Subtitles.Languages)

	rt.core = core.New(core.Options{
		Searcher:    searcher,
		Interpreter: release.New(cfg.Quality),
		Engine:      eng,
		Subtitles:   rt.subs,
		Indexers:    infos,
		Languages:   rt.languages,
		Kind:        cfg.Search.Kind,
		OnChange: func(c core.Change) {
			rt.notify.post(tui.DownloadsChangedMsg{})
			if onChange != nil {
				onChange(c)
			}
		},
		Logger: log,
	})
	ok = true
	return rt, nil
}

// languages returns the configured subtitle languages.
func (rt *runtime) languages() []string {
	rt.cfgMu.RLock()
	defer rt.cfgMu.RUnlock()
	return slices.Clone(rt.env.Config.Subtitles.Languages)
}

// saveLanguages writes the subtitle languages to the config file and
// applies them: the title lookup asks in them and a new subtitle service
// fetches them.
func (rt *runtime) saveLanguages(langs []string) error {
	rt.saveMu.Lock()
	defer rt.saveMu.Unlock()
	rt.cfgMu.RLock()
	next := *rt.env.Config
	rt.cfgMu.RUnlock()
	next.Subtitles.Languages = slices.Clone(langs)
	if err := config.Save(rt.env.Paths.ConfigFile, &next); err != nil {
		return err
	}
	rt.cfgMu.Lock()
	*rt.env.Config = next
	rt.cfgMu.Unlock()
	rt.titles.SetLanguages(langs)
	old := rt.subs.swap(rt.newService(next.Subtitles))
	_ = old.Close()
	restoreSubtitles(rt.store.List(), rt.engine, rt.subs, langs)
	return nil
}

// setActive records active as the indexers a search runs and returns
// every definition with whether it is among them.
func (rt *runtime) setActive(active []*indexer.Definition) []core.IndexerInfo {
	on := map[string]bool{}
	ids := make([]string, 0, len(active))
	for _, d := range active {
		ids = append(ids, d.ID)
		on[d.ID] = true
	}
	infos := make([]core.IndexerInfo, 0, len(rt.defs))
	for _, d := range rt.defs {
		infos = append(infos, core.IndexerInfo{
			ID: d.ID, Name: d.Name, Categories: slices.Clone(d.Categories), Content: d.Content, Enabled: on[d.ID],
		})
	}
	rt.cfgMu.Lock()
	rt.indexerIDs = ids
	rt.search.EnginesEnabled, rt.search.EnginesTotal = len(ids), len(rt.defs)
	rt.cfgMu.Unlock()
	return infos
}

// generalSites counts the general torrent sites, which are searched only while
// search.general_sites is on.
func (rt *runtime) generalSites() int {
	n := 0
	for _, d := range rt.defs {
		if d.Enabled && d.NeedsGeneralSites() {
			n++
		}
	}
	return n
}

// activeIndexerIDs returns the indexers a search runs.
func (rt *runtime) activeIndexerIDs() []string {
	rt.cfgMu.RLock()
	defer rt.cfgMu.RUnlock()
	return slices.Clone(rt.indexerIDs)
}

// saveGeneralSites writes search.general_sites, "on" or "off", to the
// config file and applies it at once: searches that start afterwards run
// the general torrent sites only when it is on. It returns the indexers
// those searches run. While no config file exists yet, as on a first run
// whose subtitle languages were skipped, the file is written with no
// languages, so the language question comes back at the next start; the
// languages in effect stay as they are.
func (rt *runtime) saveGeneralSites(value string) ([]string, error) {
	rt.saveMu.Lock()
	defer rt.saveMu.Unlock()
	rt.cfgMu.RLock()
	next := *rt.env.Config
	rt.cfgMu.RUnlock()
	next.Search.GeneralSites = value
	langs := next.Subtitles.Languages
	if _, err := os.Stat(rt.env.Paths.ConfigFile); errors.Is(err, fs.ErrNotExist) {
		next.Subtitles.Languages = nil
	}
	if err := config.Save(rt.env.Paths.ConfigFile, &next); err != nil {
		return nil, err
	}
	next.Subtitles.Languages = langs
	rt.cfgMu.Lock()
	*rt.env.Config = next
	rt.cfgMu.Unlock()
	rt.core.SwitchIndexers(func() []core.IndexerInfo {
		return rt.setActive(rt.searcher.SetGeneralSites(next.Search.GeneralSitesEnabled()))
	})
	return rt.activeIndexerIDs(), nil
}

// startPump forwards engine events to send after the core Service has
// reacted to them. It ends when the engine closes.
func (rt *runtime) startPump(send func(torrent.EngineEvent)) {
	go func() {
		defer close(rt.pumpDone)
		pumpEvents(rt.engine.Events(), rt.core.EngineEvent, send)
	}()
}

// startAPI starts the HTTP API on listen, with the MCP endpoint. ready is
// called with the address before the first request is served.
func (rt *runtime) startAPI(listen string, ready func(addr string)) (*api.Server, error) {
	rt.cfgMu.RLock()
	password, dir := rt.env.Config.API.Password, rt.env.Config.DownloadDir
	allowed := slices.Clone(rt.env.Config.API.AllowedHosts)
	rt.cfgMu.RUnlock()
	log := rt.env.Logger
	mcpLog := log.With("component", "mcp")
	return api.Start(api.Options{
		Core:         rt.core,
		Listen:       listen,
		Password:     password,
		DownloadDir:  dir,
		Version:      version.Version,
		AllowedHosts: allowed,
		Report:       rt.report,
		MCP: func(s *api.Server) http.Handler {
			return mcp.Handler(mcp.NewServer(s, version.Version, mcpLog), mcpLog)
		},
		Ready:  ready,
		Logger: log,
	})
}

// report describes the settings in effect and the running services.
func (rt *runtime) report() report.Report {
	rt.cfgMu.RLock()
	cfg := *rt.env.Config
	search := rt.search
	rt.cfgMu.RUnlock()
	live := &report.Live{
		Started:   rt.started,
		Now:       time.Now(),
		Network:   rt.core.NetworkStatus(),
		Downloads: rt.core.Snapshot(),
		Search:    search,
	}
	rt.apiMu.Lock()
	state := rt.apiState
	rt.apiMu.Unlock()
	if state != nil {
		live.API = state()
	}
	return report.Build(&cfg, rt.env.Paths, live)
}

func (rt *runtime) setAPIState(f func() report.API) {
	rt.apiMu.Lock()
	defer rt.apiMu.Unlock()
	rt.apiState = f
}

// apiReport is the report's view of an API that runs at addr.
func apiReport(addr string, password config.Secret) report.API {
	return report.API{
		On: true, Address: "http://" + addr + "/api/v1", PasswordRequired: password.IsSet(),
		MCPAddress: "http://" + addr + api.MCPPath,
	}
}

// close stops the services, saves the state and releases the lock. The
// pump must have been started.
func (rt *runtime) close() error {
	err := shutdown(rt.subs, rt.engine, rt.pumpDone, rt.store, rt.env.Logger)
	if rerr := rt.lock.release(); rerr != nil && err == nil {
		err = rerr
	}
	return err
}

// pumpEvents hands each engine event to handle and then to send. It
// returns when events is closed.
func pumpEvents(events <-chan torrent.EngineEvent, handle, send func(torrent.EngineEvent)) {
	for ev := range events {
		handle(ev)
		send(ev)
	}
}

// callerHTTP returns the client that fetches the .torrent file at a
// torrent_url given by an API or MCP caller: shared itself when
// api.allow_private_torrent_urls is on, otherwise a client that connects
// only to public internet addresses.
func callerHTTP(c config.API, shared *httpx.Client) *httpx.Client {
	if c.AllowPrivateTorrentURLs {
		return shared
	}
	return httpx.New(httpx.Options{AddressCheck: httpx.PublicOnly})
}
