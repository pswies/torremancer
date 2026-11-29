package subtitles

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/sanitize"
	"github.com/pswies/torremancer/internal/torrent"
)

// IDResolver finds the IMDb id of a title. It returns "tt…", or "" with a
// nil error when the title is unknown.
type IDResolver interface {
	Resolve(ctx context.Context, title string, year int, kind release.Kind) (string, error)
}

// StatusSink receives every change of a download's per-language status, in
// order, so it can be persisted.
type StatusSink interface {
	SetSubtitleStatus(id torrent.ID, lang string, status Status)
}

// ErrUnknownDownload means the service has no job for the download.
var ErrUnknownDownload = errors.New("download unknown to the subtitle service")

// DefaultWorkers is the number of downloads processed at once.
const DefaultWorkers = 2

// maxDownloadAttempts is how many top candidates are tried before a video
// and language are given up.
const maxDownloadAttempts = 3

// Options configures a Manager.
type Options struct {
	Config config.Subtitles
	// Providers are searched in this order; see NewProviders.
	Providers []Provider
	// Resolver finds IMDb ids for jobs that carry none; optional.
	Resolver IDResolver
	// ParseName parses video and subtitle release names; ParseName (the
	// package function) when nil.
	ParseName NameParser
	// Sink persists status changes; optional.
	Sink StatusSink
	// OnChange is called after every status change of a download and after
	// every successful Replace, even one that leaves the status as it was,
	// from a single goroutine, after Sink. It must not block for long.
	OnChange func(id torrent.ID)
	Logger   *slog.Logger
	// Workers bounds the number of downloads processed at once;
	// DefaultWorkers when zero.
	Workers int
}

// Manager implements Service.
type Manager struct {
	cfg       config.Subtitles
	providers []Provider
	byID      map[string]Provider
	order     map[string]int
	resolver  IDResolver
	parse     NameParser
	sink      StatusSink
	onChange  func(id torrent.ID)
	log       *slog.Logger

	ctx    context.Context
	cancel context.CancelFunc
	sem    chan struct{}
	wg     sync.WaitGroup

	mu        sync.Mutex
	closed    bool
	downloads map[torrent.ID]*download
	events    []statusEvent
	// wake signals the notifier; it is closed, under mu, by Close.
	wake       chan struct{}
	wakeClosed bool
	notifyEnd  chan struct{}
	closeOnce  sync.Once
}

var _ Service = (*Manager)(nil)

// download is the service's state for one torrent.
type download struct {
	job   Job
	gen   int // incremented by every Fetch; stale workers stop reporting
	langs map[string]Status
	// videos holds the status per video file (torrent path) and language
	// of the latest run.
	videos  map[string]map[string]Status
	cancel  context.CancelFunc
	imdb    string
	hasIMDb bool
	cache   map[string][]Candidate // language -> Candidates result
}

type statusEvent struct {
	id     torrent.ID
	lang   string
	status Status
}

// NewService returns a Manager whose background work stops when ctx is
// cancelled or Close is called.
func NewService(ctx context.Context, opts Options) *Manager {
	ctx, cancel := context.WithCancel(ctx)
	m := &Manager{
		cfg:       opts.Config,
		providers: opts.Providers,
		byID:      make(map[string]Provider),
		order:     make(map[string]int),
		resolver:  opts.Resolver,
		parse:     opts.ParseName,
		sink:      opts.Sink,
		onChange:  opts.OnChange,
		log:       opts.Logger,
		ctx:       ctx,
		cancel:    cancel,
		downloads: make(map[torrent.ID]*download),
		wake:      make(chan struct{}, 1),
		notifyEnd: make(chan struct{}),
	}
	if m.parse == nil {
		m.parse = ParseName
	}
	if m.log == nil {
		m.log = slog.New(slog.DiscardHandler)
	}
	workers := opts.Workers
	if workers <= 0 {
		workers = DefaultWorkers
	}
	m.sem = make(chan struct{}, workers)
	for i, p := range m.providers {
		m.byID[p.ID()] = p
		m.order[p.ID()] = i
	}
	go m.notifier()
	return m
}

// Close stops background work, waits for it to finish and delivers the
// remaining status notifications.
func (m *Manager) Close() error {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		m.mu.Unlock()
		m.cancel()
		m.wg.Wait()
		m.mu.Lock()
		m.wakeClosed = true
		close(m.wake)
		m.mu.Unlock()
		<-m.notifyEnd
	})
	return nil
}

// Restore registers a download with statuses persisted by an earlier run,
// without fetching anything, so Statuses, Candidates and Replace work for
// it. Statuses for languages no longer configured are dropped. A download
// without a selected video file is not registered.
func (m *Manager) Restore(job Job, statuses map[string]Status) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !HasVideo(job.Files) {
		m.dropLocked(job.ID)
		return
	}
	d := m.downloads[job.ID]
	if d == nil {
		d = &download{}
		m.downloads[job.ID] = d
	}
	d.job = job
	d.langs = make(map[string]Status, len(m.cfg.Languages))
	for _, lang := range m.cfg.Languages {
		if st, ok := statuses[lang]; ok {
			d.langs[lang] = st
		}
	}
}

// Fetch implements Service.
func (m *Manager) Fetch(job Job) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	if !HasVideo(job.Files) {
		m.dropLocked(job.ID)
		m.mu.Unlock()
		return
	}
	d := m.downloads[job.ID]
	full := len(job.Languages) == 0
	langs := m.fetchLanguages(d, job.Languages)
	if len(langs) == 0 {
		m.mu.Unlock()
		return
	}
	job.Languages = langs
	if d == nil {
		d = &download{}
		m.downloads[job.ID] = d
	}
	if d.cancel != nil {
		d.cancel()
	}
	d.job = job
	d.gen++
	d.cache = nil
	if full || d.langs == nil {
		d.videos = make(map[string]map[string]Status)
		d.langs = make(map[string]Status, len(langs))
	}
	for _, perVideo := range d.videos {
		for _, lang := range langs {
			delete(perVideo, lang)
		}
	}
	for _, lang := range langs {
		d.langs[lang] = StatusPending
		m.events = append(m.events, statusEvent{job.ID, lang, StatusPending})
	}
	ctx, cancel := context.WithCancel(m.ctx)
	d.cancel = cancel
	gen := d.gen
	m.wg.Add(1)
	m.mu.Unlock()
	m.signal()

	go func() {
		defer m.wg.Done()
		defer cancel()
		select {
		case m.sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		defer func() { <-m.sem }()
		if ctx.Err() == nil {
			m.run(ctx, job, gen)
		}
	}()
}

// fetchLanguages returns the languages a Fetch covers: the configured ones
// when requested is empty, else requested plus every language of d still
// pending, since a new run supersedes the one that was searching for it.
// It is called with mu held.
func (m *Manager) fetchLanguages(d *download, requested []string) []string {
	if len(requested) == 0 {
		return slices.Clone(m.cfg.Languages)
	}
	out := slices.Clone(requested)
	if d != nil {
		for _, lang := range slices.Sorted(maps.Keys(d.langs)) {
			if d.langs[lang] == StatusPending && !slices.Contains(out, lang) {
				out = append(out, lang)
			}
		}
	}
	return out
}

// Statuses implements Service.
func (m *Manager) Statuses(id torrent.ID) map[string]Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.downloads[id]
	if d == nil || d.langs == nil {
		return nil
	}
	out := make(map[string]Status, len(d.langs))
	for k, v := range d.langs {
		out[k] = v
	}
	return out
}

// Forget implements Service.
func (m *Manager) Forget(id torrent.ID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dropLocked(id)
}

// dropLocked stops the work for a download and forgets its statuses. It is
// called with mu held.
func (m *Manager) dropLocked(id torrent.ID) {
	if d := m.downloads[id]; d != nil && d.cancel != nil {
		d.cancel()
	}
	delete(m.downloads, id)
}

// run processes every video and language of a job.
func (m *Manager) run(ctx context.Context, job Job, gen int) {
	w, err := m.openJob(job)
	if err != nil {
		m.log.Warn("subtitles: cannot read download", "id", string(job.ID), "err", err)
		for _, lang := range job.Languages {
			m.setStatus(job.ID, gen, "", lang, StatusNone)
		}
		return
	}
	defer w.close()
	if len(w.videos) == 0 {
		m.mu.Lock()
		if d := m.downloads[job.ID]; d != nil && d.gen == gen {
			delete(m.downloads, job.ID)
		}
		m.mu.Unlock()
		return
	}
	for _, v := range w.videos {
		for _, lang := range job.Languages {
			m.setStatus(job.ID, gen, v.Path, lang, StatusPending)
		}
	}
	imdb := m.imdbID(ctx, job)
	for _, v := range w.videos {
		var req *Request
		for _, lang := range job.Languages {
			if ctx.Err() != nil {
				return
			}
			st := m.process(ctx, w, v, lang, func() Request {
				if req == nil {
					r := m.request(w, v, imdb)
					req = &r
				}
				return *req
			})
			// Cancelled work leaves the status pending rather than
			// recording an outcome it did not reach.
			if ctx.Err() != nil {
				return
			}
			m.setStatus(job.ID, gen, v.Path, lang, st)
		}
	}
}

// process finds the subtitle for one video and language and returns the
// resulting status. The sources are tried in order: a subtitle shipped in
// the torrent (exact), a text track embedded in the video (embedded), a
// subtitle file already next to the video (approximate, since its origin
// is unknown; it is never overwritten automatically), then the providers.
// The deciding source is logged once at info level.
func (m *Manager) process(ctx context.Context, w *workspace, v localFile, lang string, request func() Request) Status {
	decided := func(st Status, by string, args ...any) Status {
		args = append([]any{"video", v.Path, "lang", lang, "status", string(st), "decided_by", by}, args...)
		m.log.Info("subtitles: decided", args...)
		return st
	}
	if sub, ok := inTorrentSubtitle(v, lang, w.subs, len(w.videos) > 1, m.parse, m.cfg.HearingImpaired); ok {
		err := m.copyLocal(w, sub, v, lang)
		switch {
		case err == nil:
			return decided(StatusExact, "in-torrent file", "file", sub.Path)
		case errors.Is(err, ErrExists):
			return decided(StatusExact, "in-torrent file", "file", sub.Path, "note", "target exists and was kept")
		default:
			m.log.Warn("subtitles: copying subtitle from the torrent failed", "file", sub.Path, "err", err)
		}
	}
	if m.cfg.SkipIfEmbedded && hasEmbeddedSubtitle(w.root, v.Rel, lang, m.log) {
		return decided(StatusEmbedded, "embedded track")
	}
	if existing := existingSubtitle(w.root, v.Rel, lang); existing != "" {
		return decided(StatusApproximate, "existing file", "file", sanitize.Text(existing))
	}

	req := request()
	req.Language = lang
	var cands []Candidate
	for _, p := range m.providers {
		found, err := p.Search(ctx, req)
		if err != nil {
			m.logProviderError(p.ID(), "search", err)
			continue
		}
		for i := range found {
			found[i].ProviderID = p.ID()
			found[i].VideoPath = v.Path
			found[i].Language = lang
		}
		cands = append(cands, found...)
		if slices.ContainsFunc(found, func(c Candidate) bool { return c.HashMatch }) {
			break
		}
	}
	ranked := m.matcher(req, v).rank(cands)
	ineligible := 0
	for i := range ranked {
		if !Eligible(ranked[i]) {
			ineligible++
		}
	}
	attempts := 0
	for i := range ranked {
		c := &ranked[i]
		if !Eligible(*c) || attempts >= maxDownloadAttempts || ctx.Err() != nil {
			break
		}
		attempts++
		err := m.save(ctx, w, v, *c, false)
		switch {
		case err == nil:
			return decided(statusFor(*c), "provider", "provider", c.ProviderID, "release", c.ReleaseName,
				"hash_match", c.HashMatch, "score", c.Score)
		case errors.Is(err, ErrExists):
			return decided(StatusApproximate, "existing file", "note", "appeared while downloading; kept")
		}
		m.logProviderError(c.ProviderID, "download", err)
	}
	if ctx.Err() != nil {
		return StatusNone
	}
	return decided(StatusNone, "none", "candidates", len(ranked), "ineligible", ineligible, "download_attempts", attempts)
}

func statusFor(c Candidate) Status {
	if c.HashMatch {
		return StatusExact
	}
	return StatusApproximate
}

func (m *Manager) logProviderError(id, op string, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	if errors.Is(err, ErrRateLimited) || errors.Is(err, ErrQuotaExhausted) {
		m.log.Info("subtitles: provider paused", "provider", id, "op", op, "err", err)
		return
	}
	m.log.Warn("subtitles: provider failed", "provider", id, "op", op, "err", err)
}

// save downloads c, unpacks and converts it, and writes it next to the
// video.
func (m *Manager) save(ctx context.Context, w *workspace, v localFile, c Candidate, overwrite bool) error {
	p := m.byID[c.ProviderID]
	if p == nil {
		return fmt.Errorf("unknown provider %q", c.ProviderID)
	}
	data, name, err := p.Download(ctx, c)
	if err != nil {
		return err
	}
	parsed := m.parse(path.Base(v.Path))
	content, ext, err := extractSubtitle(data, name, extractTarget{
		VideoName: stem(v.Path),
		Season:    parsed.Season,
		Episode:   parsed.Episode,
		Format:    c.Format,
		Parse:     m.parse,
	})
	if err != nil {
		return fmt.Errorf("%s: %w", c.ProviderID, err)
	}
	content = m.utf8(content, c.Language)
	target := subtitleTarget(v.Rel, c.Language, ext)
	content = m.clean(content, ext, target)
	if err := writeSubtitle(w.root, target, content, overwrite); err != nil {
		return err
	}
	if overwrite {
		removeOtherFormats(w.root, v.Rel, c.Language, ext)
	}
	m.log.Info("subtitles: saved", "file", sanitize.Text(target), "provider", c.ProviderID, "release", c.ReleaseName, "hash_match", c.HashMatch)
	return nil
}

// removeOtherFormats deletes subtitles for the same video and language in
// formats other than keep, so a replaced subtitle is the only one players
// find.
func removeOtherFormats(root *os.Root, videoRel, lang, keep string) {
	for ext := range subtitleExtensions {
		if ext != keep {
			_ = root.Remove(subtitleTarget(videoRel, lang, ext))
		}
	}
}

// utf8 converts content to UTF-8, keeping the original bytes when the
// encoding cannot be determined.
func (m *Manager) utf8(content []byte, lang string) []byte {
	out, enc, err := toUTF8(content, lang)
	if err != nil {
		m.log.Warn("subtitles: unknown text encoding; saved unchanged", "lang", lang, "err", err)
		return content
	}
	if enc != "UTF-8" {
		m.log.Debug("subtitles: converted to UTF-8", "from", enc)
	}
	return out
}

// clean removes advertisement cues from SubRip subtitles.
func (m *Manager) clean(content []byte, ext, target string) []byte {
	if ext != "srt" {
		return content
	}
	out, removed := cleanSRT(content)
	if removed > 0 {
		m.log.Info("subtitles: removed advertisement cues", "file", sanitize.Text(target), "cues", removed)
	}
	return out
}

func (m *Manager) copyLocal(w *workspace, sub, v localFile, lang string) error {
	f, err := w.root.Open(sub.Rel)
	if err != nil {
		return err
	}
	data, err := readCapped(f)
	_ = f.Close()
	if err != nil {
		return err
	}
	data = m.utf8(data, lang)
	target := subtitleTarget(v.Rel, lang, extOf(sub.Rel))
	data = m.clean(data, extOf(sub.Rel), target)
	if err := writeSubtitle(w.root, target, data, false); err != nil {
		return err
	}
	m.log.Info("subtitles: copied from the torrent", "file", sanitize.Text(target), "from", sub.Path)
	return nil
}

// hasEmbeddedSubtitle reports whether a Matroska video carries a text
// subtitle track in lang.
func hasEmbeddedSubtitle(root *os.Root, rel, lang string, log *slog.Logger) bool {
	switch extOf(rel) {
	case "mkv", "webm":
	default:
		return false
	}
	f, err := root.Open(rel)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	tracks, err := matroskaSubtitleTracks(f)
	if err != nil {
		log.Debug("subtitles: reading Matroska tracks failed", "file", sanitize.Text(rel), "err", err)
		return false
	}
	l := LookupLanguage(lang)
	return hasEmbeddedText(tracks, &l)
}

func (m *Manager) matcher(req Request, v localFile) *matcher {
	return &matcher{
		req:             req,
		edition:         m.parse(path.Base(v.Path)).Edition,
		hearingImpaired: m.cfg.HearingImpaired,
		providerOrder:   m.order,
		parse:           m.parse,
	}
}

// request describes a video for the providers. Attributes parsed from the
// video's own name take precedence over the torrent's, since a season pack
// names one season but its files name episodes. The title is the
// torrent's, which comes from the search it was added from; a download
// added by magnet link or torrent URL has none, and the video's name gives
// it, so that providers can search by title when the file hash is not
// known to them.
func (m *Manager) request(w *workspace, v localFile, imdb string) Request {
	rel := w.job.Release
	p := m.parse(path.Base(v.Path))
	req := Request{
		Kind:         rel.Kind,
		Title:        firstNonEmpty(rel.Title, p.Title),
		Year:         firstNonZero(rel.Year, p.Year),
		Season:       firstNonZero(p.Season, rel.Season),
		Episode:      firstNonZero(p.Episode, rel.Episode),
		IMDbID:       imdb,
		FileName:     path.Base(v.Path),
		FileSize:     v.Size,
		ReleaseGroup: firstNonEmpty(p.ReleaseGroup, rel.ReleaseGroup),
		Source:       firstNonEmpty(p.Source, rel.Source),
		Resolution:   firstNonEmpty(p.Resolution, rel.Resolution),
	}
	if req.Episode > 0 && (req.Kind == release.KindSeasonPack || req.Kind == release.KindOther) {
		req.Kind = release.KindEpisode
	}
	if f, err := w.root.Open(v.Rel); err == nil {
		if fi, err := f.Stat(); err == nil {
			req.FileSize = fi.Size()
			if h, err := FileHash(f, fi.Size()); err == nil {
				req.FileHash = h
			}
		}
		_ = f.Close()
	}
	return req
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// imdbID returns the job's IMDb id, resolving it once per download when the
// job carries none.
func (m *Manager) imdbID(ctx context.Context, job Job) string {
	if job.Release.IMDbID != "" {
		return job.Release.IMDbID
	}
	m.mu.Lock()
	d := m.downloads[job.ID]
	if d != nil && d.hasIMDb {
		id := d.imdb
		m.mu.Unlock()
		return id
	}
	m.mu.Unlock()
	if m.resolver == nil || strings.TrimSpace(job.Release.Title) == "" {
		return ""
	}
	id, err := m.resolver.Resolve(ctx, job.Release.Title, job.Release.Year, job.Release.Kind)
	if err != nil {
		m.log.Debug("subtitles: IMDb lookup failed", "title", job.Release.Title, "err", err)
		return ""
	}
	m.mu.Lock()
	if d := m.downloads[job.ID]; d != nil {
		d.imdb, d.hasIMDb = id, true
	}
	m.mu.Unlock()
	return id
}

// Candidates implements Service. Results are cached per download and
// language until the next Fetch.
func (m *Manager) Candidates(ctx context.Context, id torrent.ID, lang string) ([]Candidate, error) {
	m.mu.Lock()
	d := m.downloads[id]
	if d == nil {
		m.mu.Unlock()
		return nil, ErrUnknownDownload
	}
	if cached, ok := d.cache[lang]; ok {
		m.mu.Unlock()
		return slices.Clone(cached), nil
	}
	job := d.job
	m.mu.Unlock()

	w, err := m.openJob(job)
	if err != nil {
		return nil, err
	}
	defer w.close()
	imdb := m.imdbID(ctx, job)
	var all []Candidate
	var errs []error
	searched := 0
	for _, v := range w.videos {
		req := m.request(w, v, imdb)
		req.Language = lang
		found, ferrs := m.searchAll(ctx, req)
		errs = append(errs, ferrs...)
		searched += len(m.providers)
		for i := range found {
			found[i].VideoPath = v.Path
			found[i].Language = lang
		}
		all = append(all, m.matcher(req, v).rank(found)...)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	slices.SortStableFunc(all, func(a, b Candidate) int {
		switch {
		case a.Score > b.Score:
			return -1
		case a.Score < b.Score:
			return 1
		}
		return 0
	})
	if len(all) == 0 && len(errs) > 0 && len(errs) == searched {
		return nil, errors.Join(errs...)
	}
	m.mu.Lock()
	if d := m.downloads[id]; d != nil {
		if d.cache == nil {
			d.cache = make(map[string][]Candidate)
		}
		d.cache[lang] = slices.Clone(all)
	}
	m.mu.Unlock()
	return all, nil
}

// searchAll queries every provider concurrently and returns the
// candidates in provider order, with the errors of failed providers.
func (m *Manager) searchAll(ctx context.Context, req Request) ([]Candidate, []error) {
	results := make([][]Candidate, len(m.providers))
	errs := make([]error, len(m.providers))
	var wg sync.WaitGroup
	for i, p := range m.providers {
		wg.Go(func() {
			found, err := p.Search(ctx, req)
			if err != nil {
				m.logProviderError(p.ID(), "search", err)
				errs[i] = err
				return
			}
			for j := range found {
				found[j].ProviderID = p.ID()
			}
			results[i] = found
		})
	}
	wg.Wait()
	var out []Candidate
	var failed []error
	for i := range m.providers {
		out = append(out, results[i]...)
		if errs[i] != nil {
			failed = append(failed, errs[i])
		}
	}
	return out, failed
}

// Replace implements Service.
func (m *Manager) Replace(ctx context.Context, id torrent.ID, c Candidate) error {
	m.mu.Lock()
	d := m.downloads[id]
	if d == nil {
		m.mu.Unlock()
		return ErrUnknownDownload
	}
	job, gen := d.job, d.gen
	m.mu.Unlock()

	w, err := m.openJob(job)
	if err != nil {
		return err
	}
	defer w.close()
	i := slices.IndexFunc(w.videos, func(v localFile) bool { return v.Path == c.VideoPath })
	if i < 0 {
		return fmt.Errorf("video %q is not part of the download", c.VideoPath)
	}
	if c.Language == "" {
		return errors.New("candidate has no language")
	}
	if err := m.save(ctx, w, w.videos[i], c, true); err != nil {
		return err
	}
	// The notification fires even when the status value stays the same, so
	// the UI can confirm the replacement.
	m.updateStatus(id, gen, c.VideoPath, c.Language, statusFor(c), true)
	return nil
}

// setStatus records the status of one video and language and updates the
// download's per-language status: the weakest across its videos. An empty
// video sets the language status directly. Updates from a superseded run
// are ignored.
func (m *Manager) setStatus(id torrent.ID, gen int, video, lang string, st Status) {
	m.updateStatus(id, gen, video, lang, st, false)
}

// updateStatus is setStatus that, with always set, notifies the sink and
// OnChange even when the language status did not change.
func (m *Manager) updateStatus(id torrent.ID, gen int, video, lang string, st Status, always bool) {
	m.mu.Lock()
	d := m.downloads[id]
	if d == nil || d.gen != gen {
		m.mu.Unlock()
		return
	}
	var agg Status
	if video == "" {
		agg = st
	} else {
		if d.videos == nil {
			d.videos = make(map[string]map[string]Status)
		}
		if d.videos[video] == nil {
			d.videos[video] = make(map[string]Status)
		}
		d.videos[video][lang] = st
		agg = aggregate(d.videos, lang)
	}
	if d.langs == nil {
		d.langs = make(map[string]Status)
	}
	changed := d.langs[lang] != agg || always
	d.langs[lang] = agg
	if changed {
		m.events = append(m.events, statusEvent{id, lang, agg})
	}
	m.mu.Unlock()
	if changed {
		m.signal()
	}
}

// statusRank orders statuses from weakest to strongest.
var statusRank = map[Status]int{
	StatusPending:     0,
	StatusNone:        1,
	StatusApproximate: 2,
	StatusExact:       3,
	StatusEmbedded:    3,
}

// aggregate returns the weakest status of lang across videos. A mix of
// exact and embedded is exact; only all-embedded is embedded.
func aggregate(videos map[string]map[string]Status, lang string) Status {
	var out Status
	first := true
	for _, langs := range videos {
		st, ok := langs[lang]
		if !ok {
			continue
		}
		switch {
		case first:
			out, first = st, false
		case statusRank[st] < statusRank[out]:
			out = st
		case statusRank[st] == statusRank[out] && st != out:
			out = StatusExact
		}
	}
	if first {
		return StatusPending
	}
	return out
}

func (m *Manager) signal() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.wakeClosed {
		return
	}
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// notifier delivers status events to the sink and the change callback in
// the order they happened.
func (m *Manager) notifier() {
	defer close(m.notifyEnd)
	for {
		_, open := <-m.wake
		m.mu.Lock()
		events := m.events
		m.events = nil
		m.mu.Unlock()
		for _, e := range events {
			if m.sink != nil {
				m.sink.SetSubtitleStatus(e.id, e.lang, e.status)
			}
			if m.onChange != nil {
				m.onChange(e.id)
			}
		}
		if !open {
			return
		}
	}
}

// workspace is a job opened for processing: the job directory as an
// os.Root, which confines every file access to it, and the job's videos
// and subtitle files.
type workspace struct {
	job    Job
	root   *os.Root
	videos []localFile
	subs   []localFile
}

func (m *Manager) openJob(job Job) (*workspace, error) {
	dir, files, err := jobLayout(job)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("opening download folder: %w", err)
	}
	return &workspace{
		job:    job,
		root:   root,
		videos: videoFiles(files),
		subs:   subtitleFiles(job.Files, files),
	}, nil
}

func (w *workspace) close() { _ = w.root.Close() }
