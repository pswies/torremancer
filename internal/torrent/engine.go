package torrent

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/httpx"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/sanitize"
	"github.com/pswies/torremancer/internal/store"
)

// Timing of the engine's background work.
const (
	sampleInterval  = time.Second
	watchInterval   = 2 * time.Second
	saveInterval    = 30 * time.Second
	metadataTimeout = 60 * time.Second
	// trackerResolveTimeout bounds the lookup of UDP tracker hosts when
	// traffic is bound to an interface.
	trackerResolveTimeout = 20 * time.Second
)

// eventBuffer is the capacity of the Events channel.
const eventBuffer = 64

// Errors returned by Manager methods.
var (
	ErrNotFound   = errors.New("no such download")
	ErrNoMetadata = errors.New("metadata not known yet")
	ErrClosed     = errors.New("engine closed")
	ErrNotLoaded  = errors.New("download is not running")
	// ErrTorrentFile marks a .torrent file that Add could not fetch or
	// read. The error that carries it also wraps the cause.
	ErrTorrentFile = errors.New("torrent file unusable")
)

//go:embed default_trackers.txt
var defaultTrackersText string

// defaultTrackers is the public tracker list given to magnets that carry no
// tracker.
func defaultTrackers() [][]string {
	var tier []string
	for line := range strings.Lines(defaultTrackersText) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			tier = append(tier, line)
		}
	}
	// One tracker per tier makes the library announce to all of them.
	out := make([][]string, len(tier))
	for i, u := range tier {
		out[i] = []string{u}
	}
	return out
}

// Options configures a Manager.
type Options struct {
	Config      config.Torrent
	DownloadDir string
	Paths       config.Paths
	// HTTP fetches .torrent files found by searches; these are indexer
	// requests and use the normal route even when traffic is bound to an
	// interface.
	HTTP *httpx.Client
	// CallerHTTP fetches .torrent files of requests with CallerURL set,
	// also on the normal route. When nil, a client that connects only to
	// public addresses (httpx.PublicOnly) is used.
	CallerHTTP *httpx.Client
	Logger     *slog.Logger
	Store      *store.Store

	// Clock defaults to the system clock.
	Clock Clock
	// Interfaces defaults to SystemInterface.
	Interfaces InterfaceLookup
	// NoPeerDiscovery turns off the DHT, trackers, the default tracker list
	// and scrapes, leaving peers added with AddPeer and peer exchange.
	NoPeerDiscovery bool
	// TestNetwork listens on random ports, and on loopback only when no
	// interface is bound.
	TestNetwork bool
}

// NetworkStatus describes the interface binding for the status bar.
type NetworkStatus struct {
	// Interface is the configured interface; empty when binding is off.
	Interface string
	// Up is true while the client runs. It is always true when binding is
	// off.
	Up bool
	// Reason says why the network is down, or why binding is degraded.
	Reason string
	// Degraded is set when the system refused to bind sockets to the device
	// and they are bound to the interface's addresses only.
	Degraded bool
	// ListenPort is the peer port in use; 0 while the client is not
	// running.
	ListenPort int
}

// Manager is the Engine implementation around anacrolix/torrent.
//
// All download state is owned by one loop goroutine; public methods run
// their work on it and wait for the result. Library calls happen only on
// that goroutine or on helper goroutines, never under snapMu, so Snapshot
// and NetworkStatus never wait for the library.
type Manager struct {
	cfg             config.Torrent
	downloadDir     string
	paths           config.Paths
	http            *httpx.Client
	callerHTTP      *httpx.Client
	log             *slog.Logger
	store           *store.Store
	clock           Clock
	lookup          InterfaceLookup
	noPeerDiscovery bool
	testNetwork     bool

	cmds     chan func()
	pokeCh   chan struct{}
	quit     chan struct{}
	loopDone chan struct{}
	closeErr error
	closing  sync.Once
	// wg tracks helper goroutines: torrent watchers, scrapes and tracker
	// resolution.
	wg sync.WaitGroup

	events chan EngineEvent
	// pendingEvents wait for the next publish; loop-owned.
	pendingEvents []EngineEvent

	pokeMu  sync.Mutex
	pending map[ID]bool

	// Loop-owned state.
	downloads map[ID]*download
	order     []ID
	sess      *session
	netTarget bindTarget
	netReason string
	// loggedReason is the last network-down reason written to the log.
	loggedReason string
	lastTick     time.Time
	lastSave     time.Time
	lastScrape   time.Time
	scraping     bool
	// sessCtx is cancelled when the session stops, ending its helpers.
	sessCtx    context.Context
	sessCancel context.CancelFunc

	// totals count bytes across all downloads ever listed; loop-owned and
	// copied to the store before each save.
	totals Totals

	snapMu     sync.Mutex
	snap       []Status
	netSnap    NetworkStatus
	totalsSnap Totals
}

var _ Engine = (*Manager)(nil)

// download is the loop-owned state of one download.
type download struct {
	id      ID
	ih      metainfo.Hash
	name    string // raw, as received
	addedAt time.Time
	magnet  string
	url     string
	release ReleaseInfo

	wantSeason, wantEpisode int

	state     State
	errMsg    string
	completed bool

	selection    []int
	selectionSet bool
	// everSelected holds every file index selected at some point.
	everSelected []int

	uploaded, downloaded int64
	seedingTime          time.Duration

	swarmSeeders, swarmLeechers int

	size, completedBytes int64

	// info is nil until metadata is known.
	info *metainfo.Info
	// trackers are the source's own trackers, before defaults.
	trackers [][]string
	// announced is set once EventMetadataReady was sent or was not needed.
	announced bool
	fileDone  []int64

	t           *torrent.Torrent
	gen         uint64
	storageOpen bool
	loadedAt    time.Time
	lastUp      int64
	lastDown    int64
	dlRate      rateMeter
	ulRate      rateMeter
	dlBps       float64
	ulBps       float64
	connSeeders int
	connPeers   int
}

// New restores the downloads saved in the store and starts the engine. With
// an interface binding configured and the interface unusable, the engine
// starts in the network-down state without opening any socket.
func New(opts Options) (*Manager, error) {
	if opts.Store == nil {
		return nil, errors.New("torrent: Options.Store is required")
	}
	if opts.HTTP == nil {
		return nil, errors.New("torrent: Options.HTTP is required")
	}
	if opts.DownloadDir == "" {
		return nil, errors.New("torrent: Options.DownloadDir is required")
	}
	dir, err := filepath.Abs(opts.DownloadDir)
	if err != nil {
		return nil, err
	}
	if opts.CallerHTTP == nil {
		opts.CallerHTTP = httpx.New(httpx.Options{AddressCheck: httpx.PublicOnly})
	}
	m := &Manager{
		cfg:             opts.Config,
		downloadDir:     filepath.Clean(dir),
		paths:           opts.Paths,
		http:            opts.HTTP,
		callerHTTP:      opts.CallerHTTP,
		log:             opts.Logger,
		store:           opts.Store,
		clock:           opts.Clock,
		lookup:          opts.Interfaces,
		noPeerDiscovery: opts.NoPeerDiscovery,
		testNetwork:     opts.TestNetwork,
		cmds:            make(chan func()),
		pokeCh:          make(chan struct{}, 1),
		quit:            make(chan struct{}),
		loopDone:        make(chan struct{}),
		events:          make(chan EngineEvent, eventBuffer),
		pending:         make(map[ID]bool),
		downloads:       make(map[ID]*download),
	}
	if m.log == nil {
		m.log = slog.New(slog.DiscardHandler)
	}
	if m.clock == nil {
		m.clock = realClock{}
	}
	if m.lookup == nil {
		m.lookup = SystemInterface
	}
	if m.cfg.MaxActive < 1 {
		m.cfg.MaxActive = 1
	}
	if err := os.MkdirAll(m.paths.TorrentsDir, 0o700); err != nil {
		return nil, fmt.Errorf("creating torrents directory: %w", err)
	}
	m.restore()
	t := m.store.Totals()
	m.totals = Totals{Uploaded: t.Uploaded, Downloaded: t.Downloaded}

	now := m.clock.Now()
	m.lastTick, m.lastSave, m.lastScrape = now, now, now
	if m.cfg.BindInterface == "" {
		if err := m.startSession(bindTarget{}); err != nil {
			return nil, err
		}
	} else {
		info, err := m.lookup(m.cfg.BindInterface)
		target, reason := resolveTarget(m.cfg.BindInterface, info, err)
		if reason == "" {
			if err := m.startSession(target); err != nil {
				reason = err.Error()
			}
		}
		if reason != "" {
			m.setNetReason(reason)
			m.emit(EngineEvent{Kind: EventNetworkDown, Err: errors.New(reason)})
		}
	}
	m.schedule()
	m.publish()
	go m.loop()
	return m, nil
}

func (m *Manager) torrentFile(ih metainfo.Hash) string {
	return filepath.Join(m.paths.TorrentsDir, ih.HexString()+".torrent")
}

// restore loads the stored downloads. Downloads that were running resume
// through the queue; paused, done and failed ones keep their state.
func (m *Manager) restore() {
	records := m.store.List()
	for i := range records {
		r := &records[i]
		var ih metainfo.Hash
		if err := ih.FromHexString(r.InfoHash); err != nil {
			m.log.Warn("skipping stored download with a bad info-hash", "info_hash", sanitize.Text(r.InfoHash))
			continue
		}
		d := &download{
			id:             ID(r.InfoHash),
			ih:             ih,
			name:           r.Name,
			addedAt:        r.AddedAt,
			magnet:         r.Magnet,
			url:            r.TorrentURL,
			release:        releaseFromStore(r.Release),
			wantSeason:     r.WantSeason,
			wantEpisode:    r.WantEpisode,
			state:          State(r.State),
			errMsg:         r.Error,
			completed:      r.Completed,
			selection:      r.Selection,
			selectionSet:   r.SelectionSet,
			everSelected:   r.EverSelected,
			uploaded:       r.Uploaded,
			downloaded:     r.Downloaded,
			seedingTime:    r.SeedingTime,
			swarmSeeders:   r.SwarmSeeders,
			swarmLeechers:  r.SwarmLeechers,
			size:           r.Size,
			completedBytes: r.CompletedBytes,
			announced:      true,
		}
		d.noteSelected()
		switch d.state {
		case StateQueued, StateSeeding, StatePaused, StateDone, StateError:
		default:
			d.state = StateQueued
		}
		if mi, err := metainfo.LoadFromFile(m.torrentFile(ih)); err == nil {
			if info, err := mi.UnmarshalInfo(); err == nil {
				d.info = &info
				d.trackers = mi.UpvertedAnnounceList()
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			m.log.Warn("reading saved metainfo", "info_hash", r.InfoHash, "err", err)
		}
		if d.info == nil && d.magnet != "" {
			if mag, err := metainfo.ParseMagnetV2Uri(d.magnet); err == nil && len(mag.Trackers) > 0 {
				d.trackers = [][]string{mag.Trackers}
			}
		}
		if d.info != nil {
			d.name = d.info.BestName()
			if err := checkInfoPaths(d.info); err != nil {
				d.state, d.errMsg = StateError, err.Error()
			}
		}
		m.downloads[d.id] = d
		m.order = append(m.order, d.id)
	}
}

func releaseFromStore(r store.Release) ReleaseInfo {
	return ReleaseInfo{
		Kind: release.Kind(r.Kind), Title: r.Title, Year: r.Year, Season: r.Season, Episode: r.Episode,
		ReleaseGroup: r.ReleaseGroup, Source: r.Source, Resolution: r.Resolution, IMDbID: r.IMDbID,
	}
}

func releaseToStore(r ReleaseInfo) store.Release {
	return store.Release{
		Kind: int(r.Kind), Title: r.Title, Year: r.Year, Season: r.Season, Episode: r.Episode,
		ReleaseGroup: r.ReleaseGroup, Source: r.Source, Resolution: r.Resolution, IMDbID: r.IMDbID,
	}
}

// loop runs every state change. It exits on Close.
func (m *Manager) loop() {
	defer close(m.loopDone)
	tick := m.clock.NewTicker(sampleInterval)
	defer tick.Stop()
	var watchC <-chan time.Time
	if m.cfg.BindInterface != "" {
		watch := m.clock.NewTicker(watchInterval)
		defer watch.Stop()
		watchC = watch.C()
	}
	for {
		select {
		case f := <-m.cmds:
			f()
		case <-m.pokeCh:
			m.handlePokes()
		case <-tick.C():
			m.tick()
		case <-watchC:
			m.checkNetwork()
		case <-m.quit:
			m.shutdown()
			return
		}
		m.publish()
	}
}

// call runs f on the loop and returns its error.
func (m *Manager) call(f func() error) error {
	done := make(chan error, 1)
	select {
	case m.cmds <- func() {
		err := f()
		m.publish()
		done <- err
	}:
	case <-m.quit:
		return ErrClosed
	}
	return <-done
}

// send queues f on the loop without waiting for it to run. It gives up when
// the engine closes.
func (m *Manager) send(f func()) {
	select {
	case m.cmds <- f:
	case <-m.quit:
	}
}

// emit queues an event for delivery by the next publish, so a reader that
// receives it already sees its effect in Snapshot.
func (m *Manager) emit(ev EngineEvent) {
	m.pendingEvents = append(m.pendingEvents, ev)
}

// deliver sends the queued events without blocking. When the channel buffer
// is full the oldest event is dropped to make room.
func (m *Manager) deliver() {
	for _, ev := range m.pendingEvents {
		for sent := false; !sent; {
			select {
			case m.events <- ev:
				sent = true
			default:
				select {
				case <-m.events:
				default:
				}
			}
		}
	}
	m.pendingEvents = m.pendingEvents[:0]
}

// Events delivers state changes. The channel holds the latest eventBuffer
// events; when the reader falls behind, the oldest are dropped. It is
// closed by Close.
func (m *Manager) Events() <-chan EngineEvent { return m.events }

// Close stops the engine: running downloads are stopped and resume on the
// next start, state is saved and the client shut down. It waits for every
// engine goroutine to finish.
func (m *Manager) Close() error {
	m.closing.Do(func() {
		close(m.quit)
		<-m.loopDone
	})
	return m.closeErr
}

func (m *Manager) shutdown() {
	m.sample(m.clock.Now())
	for _, d := range m.downloads {
		m.refresh(d)
		m.persist(d)
	}
	m.stopSession()
	m.wg.Wait()
	m.store.SetTotals(store.Totals{Uploaded: m.totals.Uploaded, Downloaded: m.totals.Downloaded})
	if err := m.store.Save(); err != nil {
		m.closeErr = err
	}
	m.publish()
	close(m.events)
}

// startSession builds a client, bound to target when it names an
// interface.
func (m *Manager) startSession(target bindTarget) error {
	var b *binder
	if target.name != "" {
		b = newBinder(target, m.log)
	}
	s, err := m.newSession(b)
	if err != nil {
		return err
	}
	m.sess = s
	m.netTarget = target
	m.netReason = ""
	m.sessCtx, m.sessCancel = context.WithCancel(context.Background())
	return nil
}

// stopSession unloads every download and closes the client.
func (m *Manager) stopSession() {
	if m.sess == nil {
		return
	}
	m.sessCancel()
	for _, id := range m.order {
		m.unload(m.downloads[id])
	}
	if err := m.sess.close(); err != nil {
		m.log.Debug("closing BitTorrent client", "err", err)
	}
	m.sess = nil
}

// checkNetwork compares the bound interface with the one the client runs
// on, stopping the client when it is gone or changed and starting it when
// it is usable.
func (m *Manager) checkNetwork() {
	info, err := m.lookup(m.cfg.BindInterface)
	target, reason := resolveTarget(m.cfg.BindInterface, info, err)
	if m.sess != nil && (reason != "" || !target.equal(m.netTarget)) {
		m.sample(m.clock.Now())
		m.stopSession()
		down := reason
		if down == "" {
			down = fmt.Sprintf("interface %s changed address", m.cfg.BindInterface)
		}
		m.setNetReason(down)
		m.emit(EngineEvent{Kind: EventNetworkDown, Err: errors.New(down)})
		m.persistAll()
	}
	if m.sess != nil {
		return
	}
	if reason != "" {
		m.setNetReason(reason)
		return
	}
	if err := m.startSession(target); err != nil {
		m.setNetReason(err.Error())
		return
	}
	m.loggedReason = ""
	m.log.Info("network up", "interface", target.name)
	m.emit(EngineEvent{Kind: EventNetworkUp})
	m.schedule()
}

// setNetReason records why the network is down, logging each distinct
// reason once while it lasts.
func (m *Manager) setNetReason(reason string) {
	m.netReason = reason
	if reason != m.loggedReason {
		m.loggedReason = reason
		m.log.Warn("network down", "reason", reason)
	}
}

// NetworkStatus reports the interface binding state.
func (m *Manager) NetworkStatus() NetworkStatus {
	m.snapMu.Lock()
	defer m.snapMu.Unlock()
	return m.netSnap
}

// Snapshot returns the status of every download in list order.
func (m *Manager) Snapshot() []Status {
	m.snapMu.Lock()
	defer m.snapMu.Unlock()
	return slices.Clone(m.snap)
}

// Totals returns the bytes sent and received across all downloads ever
// listed.
func (m *Manager) Totals() Totals {
	m.snapMu.Lock()
	defer m.snapMu.Unlock()
	return m.totalsSnap
}

// publish copies the loop's state into the snapshot read by Snapshot.
func (m *Manager) publish() {
	out := make([]Status, 0, len(m.order))
	for _, id := range m.order {
		out = append(out, m.status(m.downloads[id]))
	}
	SetPositions(out)
	ns := NetworkStatus{Interface: m.cfg.BindInterface, Up: m.sess != nil, Reason: m.netReason}
	if m.sess != nil {
		ns.ListenPort = m.sess.port
	}
	if m.sess != nil && m.sess.binder != nil && m.sess.binder.degraded.Load() {
		ns.Degraded = true
		ns.Reason = "bound to the interface's addresses only; binding to the device was not permitted"
	}
	m.snapMu.Lock()
	m.snap = out
	m.netSnap = ns
	m.totalsSnap = m.totals
	m.snapMu.Unlock()
	m.deliver()
}

func (m *Manager) status(d *download) Status {
	st := Status{
		ID:            d.id,
		Name:          sanitize.Text(d.name),
		State:         d.state,
		Err:           sanitize.Text(d.errMsg),
		Release:       d.release,
		AddedAt:       d.addedAt,
		Size:          d.size,
		Completed:     d.completedBytes,
		DownloadRate:  d.dlBps,
		UploadRate:    d.ulBps,
		ETA:           -1,
		SwarmSeeders:  d.swarmSeeders,
		SwarmLeechers: d.swarmLeechers,
		Uploaded:      d.uploaded,
		Downloaded:    d.downloaded,
		Ratio:         ratio(d.uploaded, d.size),
		SeedingTime:   d.seedingTime,
		Complete:      d.completed,
		Seeding:       m.seeding(d),
	}
	if d.state == StateDone {
		st.Seeding.Progress = 1
	}
	if d.info != nil {
		st.Path = filepath.Join(m.downloadDir, d.info.BestName())
	}
	if d.size > 0 {
		st.Progress = float64(d.completedBytes) / float64(d.size)
	}
	st.ConnectedSeeders, st.ConnectedPeers = d.connSeeders, d.connPeers
	st.ConnectedLeechers = max(d.connPeers-d.connSeeders, 0)
	switch d.state {
	case StateDownloading, StateMetadata, StateNoMetadata:
	case StateSeeding:
		st.DownloadRate = 0
	default:
		st.DownloadRate, st.UploadRate = 0, 0
	}
	switch d.state {
	case StateDownloading:
		st.ETA = eta(d.size-d.completedBytes, d.dlBps)
	case StateSeeding, StateDone:
		st.ETA = 0
	}
	if m.sess == nil && isRunState(d.state) {
		st.State = StateNetworkDown
		st.Err = sanitize.Text(m.netReason)
	}
	return st
}

// isRunState reports states in which a download wants to be in the client.
func isRunState(s State) bool {
	switch s {
	case StateQueued, StateMetadata, StateNoMetadata, StateDownloading, StateSeeding:
		return true
	}
	return false
}

// isActive reports states that occupy one of the max_active slots.
func isActive(s State) bool {
	return s == StateMetadata || s == StateNoMetadata || s == StateDownloading
}

// persist writes the engine-owned fields of d to the store.
func (m *Manager) persist(d *download) {
	m.store.Update(string(d.id), func(r *store.Download) {
		r.Name = d.name
		r.State = string(d.state)
		r.Error = d.errMsg
		r.Completed = d.completed
		r.Selection = slices.Clone(d.selection)
		r.SelectionSet = d.selectionSet
		r.EverSelected = slices.Clone(d.everSelected)
		r.Uploaded = d.uploaded
		r.Downloaded = d.downloaded
		r.SeedingTime = d.seedingTime
		r.SwarmSeeders = d.swarmSeeders
		r.SwarmLeechers = d.swarmLeechers
		r.Size = d.size
		r.CompletedBytes = d.completedBytes
	})
}

func (m *Manager) persistAll() {
	for _, id := range m.order {
		m.persist(m.downloads[id])
	}
	m.save()
}

func (m *Manager) save() {
	m.store.SetTotals(store.Totals{Uploaded: m.totals.Uploaded, Downloaded: m.totals.Downloaded})
	if err := m.store.Save(); err != nil {
		m.log.Error("saving state", "err", err)
	}
	m.lastSave = m.clock.Now()
}

// Add queues a download. A .torrent URL is fetched before anything is
// recorded; adding a torrent that is already listed returns its ID.
func (m *Manager) Add(ctx context.Context, req AddRequest) (ID, error) {
	var (
		ih       metainfo.Hash
		mi       *metainfo.MetaInfo
		info     *metainfo.Info
		trackers [][]string
		name     = req.Name
	)
	switch {
	case req.Magnet != "":
		mag, err := metainfo.ParseMagnetV2Uri(req.Magnet)
		if err != nil {
			return "", fmt.Errorf("parsing magnet link: %w", err)
		}
		if !mag.InfoHash.Ok {
			return "", errors.New("magnet link has no BitTorrent v1 info-hash")
		}
		ih = mag.InfoHash.Value
		if len(mag.Trackers) > 0 {
			trackers = [][]string{mag.Trackers}
		}
		if name == "" {
			name = mag.DisplayName
		}
	case req.TorrentURL != "":
		if req.InfoHash != "" {
			var known metainfo.Hash
			if known.FromHexString(strings.ToLower(req.InfoHash)) == nil {
				if id, ok := m.existing(known); ok {
					return id, nil
				}
			}
		}
		client := m.http
		if req.CallerURL {
			client = m.callerHTTP
		}
		resp, err := client.Get(ctx, req.TorrentURL, httpx.WithMaxBody(httpx.TorrentMaxBody))
		if err != nil {
			return "", &torrentFileError{msg: "fetching torrent file", err: err}
		}
		mi, err = metainfo.Load(bytes.NewReader(resp.Body))
		if err != nil {
			return "", &torrentFileError{msg: unreadableTorrentFile, err: err}
		}
		parsed, err := mi.UnmarshalInfo()
		if err != nil {
			return "", &torrentFileError{msg: unreadableTorrentFile, err: err}
		}
		if !parsed.HasV1() {
			return "", &torrentFileError{msg: "the site sent a torrent file without BitTorrent v1 info"}
		}
		info = &parsed
		ih = mi.HashInfoBytes()
		trackers = mi.UpvertedAnnounceList()
		name = parsed.BestName()
	default:
		return "", errors.New("no magnet link or torrent URL")
	}

	var id ID
	err := m.call(func() error {
		id = m.add(req, ih, name, trackers, mi, info)
		return nil
	})
	return id, err
}

const unreadableTorrentFile = "the site sent an incomplete or unreadable torrent file"

// torrentFileError is a failure to fetch or read a .torrent file. It
// matches ErrTorrentFile and its cause, when it has one.
type torrentFileError struct {
	msg string
	err error
}

func (e *torrentFileError) Error() string {
	if e.err == nil {
		return e.msg
	}
	return e.msg + ": " + e.err.Error()
}

func (e *torrentFileError) Unwrap() []error {
	if e.err == nil {
		return []error{ErrTorrentFile}
	}
	return []error{ErrTorrentFile, e.err}
}

func (m *Manager) existing(ih metainfo.Hash) (ID, bool) {
	var id ID
	var ok bool
	_ = m.call(func() error {
		_, ok = m.downloads[ID(ih.HexString())]
		id = ID(ih.HexString())
		return nil
	})
	return id, ok
}

func (m *Manager) add(req AddRequest, ih metainfo.Hash, name string, trackers [][]string, mi *metainfo.MetaInfo, info *metainfo.Info) ID {
	id := ID(ih.HexString())
	if _, ok := m.downloads[id]; ok {
		return id
	}
	if name == "" {
		name = ih.HexString()
	}
	d := &download{
		id:            id,
		ih:            ih,
		name:          name,
		addedAt:       m.clock.Now(),
		magnet:        req.Magnet,
		release:       req.Release,
		wantSeason:    req.WantSeason,
		wantEpisode:   req.WantEpisode,
		state:         StateQueued,
		swarmSeeders:  req.SwarmSeeders,
		swarmLeechers: req.SwarmLeechers,
		trackers:      trackers,
	}
	if req.Magnet == "" {
		d.url = req.TorrentURL
	}
	if info != nil {
		d.announced = true
		if err := checkInfoPaths(info); err != nil {
			d.state, d.errMsg = StateError, err.Error()
		} else if err := m.writeMetainfo(ih, mi); err != nil {
			d.state, d.errMsg = StateError, err.Error()
		} else {
			d.info = info
			m.chooseDefaultSelection(d)
		}
	}
	m.downloads[id] = d
	m.order = append(m.order, id)
	m.store.Add(store.Download{
		InfoHash:    string(id),
		Name:        d.name,
		AddedAt:     d.addedAt,
		Magnet:      d.magnet,
		TorrentURL:  d.url,
		WantSeason:  d.wantSeason,
		WantEpisode: d.wantEpisode,
		State:       string(d.state),
		Release:     releaseToStore(d.release),
	})
	m.persist(d)
	m.log.Info("download added", "id", string(id), "name", sanitize.Text(d.name))
	switch {
	case d.state == StateError:
		m.log.Warn("download rejected", "id", string(id), "err", sanitize.Text(d.errMsg))
		m.emit(EngineEvent{Kind: EventError, ID: id, Err: errors.New(d.errMsg)})
	case d.info != nil:
		m.emit(EngineEvent{Kind: EventMetadataReady, ID: id})
	}
	m.schedule()
	m.save()
	return id
}

// writeMetainfo saves the metainfo as torrents/<infohash>.torrent.
func (m *Manager) writeMetainfo(ih metainfo.Hash, mi *metainfo.MetaInfo) error {
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		return fmt.Errorf("encoding metainfo: %w", err)
	}
	path := m.torrentFile(ih)
	tmp, err := os.CreateTemp(filepath.Dir(path), ".torrent-*")
	if err != nil {
		return fmt.Errorf("saving metainfo: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(buf.Bytes())
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		return fmt.Errorf("saving metainfo: %w", err)
	}
	return nil
}

func (m *Manager) chooseDefaultSelection(d *download) {
	if d.selectionSet || d.info == nil {
		return
	}
	rel, _, lengths := infoFiles(d.info)
	files := make([]selFile, len(rel))
	for i := range rel {
		files[i] = selFile{Path: rel[i], Length: lengths[i]}
	}
	d.selection = defaultSelection(files, d.release.Kind, d.wantSeason, d.wantEpisode)
	d.selectionSet = true
	d.noteSelected()
	m.updateSizes(d)
}

// noteSelected adds the current selection to everSelected.
func (d *download) noteSelected() {
	if !d.selectionSet {
		return
	}
	for _, i := range d.selection {
		if !slices.Contains(d.everSelected, i) {
			d.everSelected = append(d.everSelected, i)
		}
	}
	slices.Sort(d.everSelected)
}

// updateSizes recomputes the selected size and completed bytes from the
// last known per-file progress.
func (m *Manager) updateSizes(d *download) {
	if d.info == nil {
		return
	}
	_, _, lengths := infoFiles(d.info)
	var size, done int64
	for _, i := range d.selection {
		if i < 0 || i >= len(lengths) {
			continue
		}
		size += lengths[i]
		switch {
		case i < len(d.fileDone):
			done += d.fileDone[i]
		case d.completed:
			done += lengths[i]
		}
	}
	d.size = size
	if d.fileDone != nil || d.completed {
		d.completedBytes = done
	}
}

// schedule loads downloads into the client: running and seeding ones that
// are not loaded, then queued ones in list order while active slots remain.
func (m *Manager) schedule() {
	if m.sess == nil {
		return
	}
	active := 0
	for _, id := range m.order {
		d := m.downloads[id]
		switch {
		case isActive(d.state):
			if d.t == nil {
				m.load(d)
			}
			if isActive(d.state) {
				active++
			}
		case d.state == StateSeeding && d.t == nil:
			m.load(d)
		}
	}
	for _, id := range m.order {
		if active >= m.cfg.MaxActive {
			break
		}
		d := m.downloads[id]
		if d.state != StateQueued {
			continue
		}
		// With known metadata the download starts transferring at once.
		d.state = StateMetadata
		if d.info != nil {
			d.state = StateDownloading
		}
		m.load(d)
		if isActive(d.state) {
			active++
		}
		m.persist(d)
	}
}

// spec builds the library's description of d.
func (m *Manager) spec(d *download) (*torrent.TorrentSpec, error) {
	var spec *torrent.TorrentSpec
	mi, err := metainfo.LoadFromFile(m.torrentFile(d.ih))
	switch {
	case err == nil:
		if spec, err = torrent.TorrentSpecFromMetaInfoErr(mi); err != nil {
			return nil, err
		}
	case errors.Is(err, fs.ErrNotExist) && d.magnet != "":
		if spec, err = torrent.TorrentSpecFromMagnetUri(d.magnet); err != nil {
			return nil, err
		}
		spec.DisplayName = d.name
	case errors.Is(err, fs.ErrNotExist):
		return nil, errors.New("saved metainfo is missing")
	default:
		return nil, fmt.Errorf("reading saved metainfo: %w", err)
	}
	spec.InfoHash = d.ih
	spec.DeferStorageOpen = true
	trackers := d.trackers
	if d.magnet != "" && len(slices.Concat(trackers...)) == 0 {
		trackers = defaultTrackers()
	}
	if m.noPeerDiscovery {
		trackers = nil
	}
	spec.Trackers = trackers
	return spec, nil
}

// load adds d to the client and starts watching it.
func (m *Manager) load(d *download) {
	if m.sess == nil || d.t != nil {
		return
	}
	spec, err := m.spec(d)
	if err != nil {
		m.fail(d, err)
		return
	}
	b := m.sess.binder
	var udpTrackers []string
	if b != nil {
		// UDP tracker hosts are resolved through the interface before the
		// library sees them.
		var keep [][]string
		for _, tier := range spec.Trackers {
			var kept []string
			for _, u := range tier {
				if strings.HasPrefix(strings.ToLower(u), "udp") {
					udpTrackers = append(udpTrackers, u)
				} else {
					kept = append(kept, u)
				}
			}
			if len(kept) > 0 {
				keep = append(keep, kept)
			}
		}
		spec.Trackers = keep
	}
	t, _, err := m.sess.cl.AddTorrentSpec(spec)
	if err != nil {
		m.fail(d, fmt.Errorf("adding torrent: %w", err))
		return
	}
	d.t = t
	d.gen++
	d.storageOpen = false
	d.loadedAt = m.clock.Now()
	d.lastUp, d.lastDown = 0, 0
	d.dlRate.reset()
	d.ulRate.reset()
	gen := d.gen
	m.wg.Add(1)
	go m.watch(d.id, gen, t)
	if len(udpTrackers) > 0 {
		ctx := m.sessCtx
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			rctx, cancel := context.WithTimeout(ctx, trackerResolveTimeout)
			defer cancel()
			resolved := b.resolveUDPTrackers(rctx, udpTrackers)
			if len(resolved) == 0 || ctx.Err() != nil {
				return
			}
			tiers := make([][]string, len(resolved))
			for i, u := range resolved {
				tiers[i] = []string{u}
			}
			t.AddTrackers(tiers)
		}()
	}
}

// cleanupUnselected deletes leftovers of files the user does not want,
// once d has left the client. See deleteUnselected.
func (m *Manager) cleanupUnselected(d *download) {
	if d.info == nil || !d.selectionSet {
		return
	}
	if err := deleteUnselected(m.downloadDir, d.info, d.selection, d.everSelected); err != nil {
		m.log.Warn("removing unselected files", "id", string(d.id), "err", sanitize.Text(err.Error()))
	}
}

// unload drops d's torrent from the client.
func (m *Manager) unload(d *download) {
	if d.t == nil {
		return
	}
	t := d.t
	st := t.Stats()
	m.countTransfer(d, st.BytesReadUsefulData.Int64(), st.BytesWrittenData.Int64())
	d.t = nil
	d.gen++
	d.storageOpen = false
	d.connSeeders, d.connPeers = 0, 0
	d.dlBps, d.ulBps = 0, 0
	d.dlRate.zero()
	d.ulRate.zero()
	t.Drop()
}

// fail puts d in the error state, dropping it from the client.
func (m *Manager) fail(d *download, err error) {
	m.unload(d)
	d.state = StateError
	d.errMsg = err.Error()
	m.log.Warn("download failed", "id", string(d.id), "name", sanitize.Text(d.name), "err", sanitize.Text(d.errMsg))
	m.emit(EngineEvent{Kind: EventError, ID: d.id, Err: err})
	m.persist(d)
	m.save()
}

// watch forwards a loaded torrent's library events to the loop until the
// torrent is dropped.
func (m *Manager) watch(id ID, gen uint64, t *torrent.Torrent) {
	defer m.wg.Done()
	sub := t.SubscribePieceStateChanges()
	defer sub.Close()
	gotInfo := t.GotInfo()
	values := sub.Values
	for {
		select {
		case <-gotInfo:
			gotInfo = nil
			m.send(func() { m.onInfo(id, gen) })
		case _, ok := <-values:
			if !ok {
				values = nil
				continue
			}
			m.poke(id)
		case <-t.Closed():
			return
		case <-m.quit:
			return
		}
	}
}

func (m *Manager) poke(id ID) {
	m.pokeMu.Lock()
	m.pending[id] = true
	m.pokeMu.Unlock()
	select {
	case m.pokeCh <- struct{}{}:
	default:
	}
}

func (m *Manager) handlePokes() {
	m.pokeMu.Lock()
	ids := m.pending
	m.pending = make(map[ID]bool)
	m.pokeMu.Unlock()
	for id := range ids {
		if d := m.downloads[id]; d != nil {
			m.refresh(d)
			m.checkProgress(d)
		}
	}
}

// onInfo runs when a loaded torrent has its metadata: the paths are checked
// before any storage is opened, the metainfo is saved and the file
// selection applied.
func (m *Manager) onInfo(id ID, gen uint64) {
	d := m.downloads[id]
	if d == nil || d.gen != gen || d.t == nil {
		return
	}
	t := d.t
	info := t.Info()
	if err := checkInfoPaths(info); err != nil {
		m.fail(d, err)
		return
	}
	if _, err := os.Stat(m.torrentFile(d.ih)); err != nil {
		mi := metainfo.MetaInfo{InfoBytes: t.Metainfo().InfoBytes, AnnounceList: d.trackers}
		if err := m.writeMetainfo(d.ih, &mi); err != nil {
			m.fail(d, err)
			return
		}
	}
	d.info = info
	d.name = info.BestName()
	if err := t.OpenStorage(context.Background(), nil); err != nil {
		m.fail(d, err)
		return
	}
	d.storageOpen = true
	m.chooseDefaultSelection(d)
	m.applySelection(d)
	if d.state == StateMetadata || d.state == StateNoMetadata {
		d.state = StateDownloading
	}
	if !d.announced {
		d.announced = true
		m.emit(EngineEvent{Kind: EventMetadataReady, ID: id})
	}
	m.refresh(d)
	m.checkProgress(d)
	m.persist(d)
	m.save()
}

func (m *Manager) applySelection(d *download) {
	if d.t == nil || !d.storageOpen {
		return
	}
	files := d.t.Files()
	for i, f := range files {
		prio := torrent.PiecePriorityNone
		if slices.Contains(d.selection, i) {
			prio = torrent.PiecePriorityNormal
		}
		f.SetPriority(prio)
	}
}

// refresh reads per-file verified progress from the library.
func (m *Manager) refresh(d *download) {
	if d.t == nil || !d.storageOpen || d.info == nil {
		return
	}
	var complete []bool
	checking := false
	for _, run := range d.t.PieceStateRuns() {
		checking = checking || run.Checking || run.Hashing || run.QueuedForHash || run.Marking
		for range run.Length {
			complete = append(complete, run.Complete)
		}
	}
	pl := d.info.PieceLength
	files := d.t.Files()
	done := make([]int64, len(files))
	for i, f := range files {
		off, n := f.Offset(), f.Length()
		if n == 0 || pl <= 0 {
			continue
		}
		for p := off / pl; p <= (off+n-1)/pl && int(p) < len(complete); p++ {
			if !complete[p] {
				continue
			}
			start, end := max(off, p*pl), min(off+n, (p+1)*pl)
			done[i] += end - start
		}
	}
	d.fileDone = done
	prev := d.completedBytes
	m.updateSizes(d)
	// Pieces of files kept as .part are re-verified when the torrent is
	// loaded again; until that ends the known progress stands.
	if checking && d.completedBytes < prev {
		d.completedBytes = min(prev, d.size)
	}
}

// checkProgress moves a finished download to seeding and applies the
// seeding policy.
func (m *Manager) checkProgress(d *download) {
	if d.t == nil {
		return
	}
	switch d.state {
	case StateDownloading:
		if d.storageOpen && d.size > 0 && d.completedBytes >= d.size {
			d.state = StateSeeding
			d.completed = true
			m.log.Info("download completed", "id", string(d.id), "name", sanitize.Text(d.name))
			m.emit(EngineEvent{Kind: EventCompleted, ID: d.id})
			m.persist(d)
			m.save()
			m.checkSeeding(d)
			m.schedule()
		}
	case StateSeeding:
		m.checkSeeding(d)
	}
}

// ratio is sent bytes over the selected size; 0 while the size is unknown.
func ratio(uploaded, size int64) float64 {
	if size <= 0 {
		return 0
	}
	return float64(uploaded) / float64(size)
}

// seeding measures d against the seeding limits. checkSeeding stops seeding
// exactly when it reports Reached, and the same figures are shown to the
// user.
func (m *Manager) seeding(d *download) Seeding {
	return seedingProgress(m.cfg.SeedRatio, m.cfg.SeedTime.Std(), d.uploaded, d.size, d.seedingTime)
}

// seedingProgress compares the ratio (uploaded over the selected size) with
// goal and the seeding time with limit. A goal of 0 turns seeding off; a
// limit of 0 means no time limit.
func seedingProgress(goal float64, limit time.Duration, uploaded, size int64, seeded time.Duration) Seeding {
	s := Seeding{RatioGoal: max(goal, 0), TimeLimit: max(limit, 0)}
	if s.RatioGoal == 0 {
		s.Progress, s.Reached = 1, true
		return s
	}
	ratioDone := size > 0 && ratio(uploaded, size) >= s.RatioGoal
	ratioShare := ratio(uploaded, size) / s.RatioGoal
	if !ratioDone && size > 0 {
		s.BytesLeft = max(int64(math.Ceil(s.RatioGoal*float64(size)))-uploaded, 1)
	}
	timeDone, timeShare := false, 0.0
	if s.TimeLimit > 0 {
		timeDone = seeded >= s.TimeLimit
		timeShare = float64(seeded) / float64(s.TimeLimit)
		if !timeDone {
			s.TimeLeft = s.TimeLimit - seeded
		}
	}
	s.Reached = ratioDone || timeDone
	s.EndsBy = SeedByRatio
	if !ratioDone && (timeDone || timeShare > ratioShare) {
		s.EndsBy = SeedByTime
	}
	switch p := max(ratioShare, timeShare); {
	case s.Reached:
		s.Progress = 1
	case p >= 1:
		s.Progress = math.Nextafter(1, 0)
	default:
		s.Progress = p
	}
	return s
}

// checkSeeding ends seeding once the ratio or the time cap is reached.
func (m *Manager) checkSeeding(d *download) {
	if d.state != StateSeeding || !m.seeding(d).Reached {
		return
	}
	m.unload(d)
	d.state = StateDone
	m.cleanupUnselected(d)
	m.log.Info("seeding done", "id", string(d.id), "name", sanitize.Text(d.name),
		"uploaded", d.uploaded, "seeding_time", d.seedingTime)
	m.emit(EngineEvent{Kind: EventSeedingDone, ID: d.id})
	m.persist(d)
	m.save()
}

// sample reads transfer counters of loaded torrents and accumulates
// uploaded bytes and seeding time.
func (m *Manager) sample(now time.Time) {
	dt := max(now.Sub(m.lastTick), 0)
	m.lastTick = now
	for _, id := range m.order {
		d := m.downloads[id]
		if d.t == nil {
			continue
		}
		st := d.t.Stats()
		read := st.BytesReadUsefulData.Int64()
		written := st.BytesWrittenData.Int64()
		d.dlBps = d.dlRate.sample(read, now)
		d.ulBps = d.ulRate.sample(written, now)
		nothingLeft := d.size > 0 && d.completedBytes >= d.size
		if nothingLeft || !isActive(d.state) {
			d.dlRate.zero()
			d.dlBps = 0
		}
		m.countTransfer(d, read, written)
		d.connSeeders, d.connPeers = st.ConnectedSeeders, st.ActivePeers
		if d.state == StateSeeding {
			d.seedingTime += dt
		}
		if d.state == StateMetadata && d.info == nil && now.Sub(d.loadedAt) >= metadataTimeout {
			d.state = StateNoMetadata
			m.persist(d)
		}
	}
}

// countTransfer adds what d's torrent received and sent since the last
// count to d and to the totals. read and written are the torrent's running
// counters, which start at zero each time it is loaded.
func (m *Manager) countTransfer(d *download, read, written int64) {
	if written > d.lastUp {
		d.uploaded += written - d.lastUp
		m.totals.Uploaded += written - d.lastUp
	}
	d.lastUp = written
	if read > d.lastDown {
		d.downloaded += read - d.lastDown
		m.totals.Downloaded += read - d.lastDown
	}
	d.lastDown = read
}

// tick runs once per sample interval.
func (m *Manager) tick() {
	now := m.clock.Now()
	m.sample(now)
	for _, id := range slices.Clone(m.order) {
		if d := m.downloads[id]; d != nil {
			m.refresh(d)
			m.checkProgress(d)
		}
	}
	m.schedule()
	if now.Sub(m.lastSave) >= saveInterval {
		for _, id := range m.order {
			m.persist(m.downloads[id])
		}
		m.save()
	}
	if now.Sub(m.lastScrape) >= scrapeInterval {
		m.lastScrape = now
		m.startScrape()
	}
}

// startScrape refreshes swarm figures from the trackers in the background.
func (m *Manager) startScrape() {
	if m.noPeerDiscovery || m.sess == nil || m.scraping {
		return
	}
	jobs := make(map[string][]metainfo.Hash)
	for _, id := range m.order {
		d := m.downloads[id]
		if !isRunState(d.state) && d.state != StatePaused {
			continue
		}
		trackers := d.trackers
		if d.magnet != "" && len(slices.Concat(trackers...)) == 0 {
			trackers = defaultTrackers()
		}
		for _, u := range slices.Concat(trackers...) {
			if scrapable(u) {
				jobs[u] = append(jobs[u], d.ih)
			}
		}
	}
	if len(jobs) == 0 {
		return
	}
	m.scraping = true
	b := m.sess.binder
	ctx := m.sessCtx
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		if b != nil {
			resolved := make(map[string][]metainfo.Hash)
			for u, hs := range jobs {
				for _, r := range b.resolveUDPTrackers(ctx, []string{u}) {
					resolved[r] = append(resolved[r], hs...)
				}
			}
			jobs = resolved
		}
		res := scrapeAll(ctx, jobs, b, m.log)
		m.send(func() {
			m.scraping = false
			for ih, s := range res {
				d := m.downloads[ID(ih.HexString())]
				if d == nil {
					continue
				}
				if s.seeders >= 0 {
					d.swarmSeeders = s.seeders
				}
				if s.leechers >= 0 {
					d.swarmLeechers = s.leechers
				}
				m.persist(d)
			}
		})
	}()
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func (m *Manager) get(id ID) (*download, error) {
	d := m.downloads[id]
	if d == nil {
		return nil, ErrNotFound
	}
	return d, nil
}

// Pause stops a download until Resume. Paused downloads stay paused across
// restarts.
func (m *Manager) Pause(id ID) error {
	return m.call(func() error {
		d, err := m.get(id)
		if err != nil {
			return err
		}
		if !isRunState(d.state) {
			return nil
		}
		m.sample(m.clock.Now())
		m.refresh(d)
		// A download whose last piece arrived since the last check is
		// recorded as complete before it is paused.
		m.checkProgress(d)
		if isRunState(d.state) {
			m.unload(d)
			d.state = StatePaused
		}
		m.persist(d)
		m.schedule()
		m.save()
		return nil
	})
}

// Resume restarts a paused or failed download: a complete one seeds, any
// other joins the queue.
func (m *Manager) Resume(id ID) error {
	return m.call(func() error {
		d, err := m.get(id)
		if err != nil {
			return err
		}
		switch d.state {
		case StatePaused:
		case StateError:
			if d.info == nil && !exists(m.torrentFile(d.ih)) && d.magnet == "" {
				return fmt.Errorf("cannot retry: %s", d.errMsg)
			}
			d.errMsg = ""
		default:
			return nil
		}
		d.state = StateQueued
		if d.completed {
			d.state = StateSeeding
		}
		m.persist(d)
		m.schedule()
		m.save()
		return nil
	})
}

// Remove drops a download from the list. With deleteData its files are
// deleted, and then its directories that are left empty; nothing outside
// the download directory is touched.
func (m *Manager) Remove(id ID, deleteData bool) error {
	return m.call(func() error {
		d, err := m.get(id)
		if err != nil {
			return err
		}
		m.unload(d)
		delete(m.downloads, id)
		m.order = slices.DeleteFunc(m.order, func(x ID) bool { return x == id })
		m.store.Delete(string(id))
		if err := os.Remove(m.torrentFile(d.ih)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			m.log.Warn("removing saved metainfo", "err", err)
		}
		m.schedule()
		m.save()
		if d.info == nil {
			return nil
		}
		if deleteData {
			if err := deleteTorrentData(m.downloadDir, d.info); err != nil {
				return fmt.Errorf("deleting data: %w", err)
			}
			return nil
		}
		m.cleanupUnselected(d)
		return nil
	})
}

// Move changes a download's place in the list and saves the new order.
// Queued downloads that fit in a free slot start at once; running ones are
// never stopped. A move past either end leaves the download where it is.
func (m *Manager) Move(id ID, req MoveRequest) (int, error) {
	if err := req.Validate(); err != nil {
		return 0, err
	}
	pos := 0
	err := m.call(func() error {
		from := slices.Index(m.order, id)
		if from < 0 {
			return ErrNotFound
		}
		to := req.Target(from, len(m.order))
		pos = to + 1
		if to == from {
			return nil
		}
		Reorder(m.order, from, to)
		hashes := make([]string, len(m.order))
		for i, x := range m.order {
			hashes[i] = string(x)
		}
		m.store.Reorder(hashes)
		m.emit(EngineEvent{Kind: EventMoved, ID: id})
		m.schedule()
		m.save()
		return nil
	})
	return pos, err
}

// Files lists the torrent's files.
func (m *Manager) Files(id ID) ([]File, error) {
	var out []File
	err := m.call(func() error {
		d, err := m.get(id)
		if err != nil {
			return err
		}
		if d.info == nil {
			return ErrNoMetadata
		}
		m.refresh(d)
		rel, _, lengths := infoFiles(d.info)
		out = make([]File, len(rel))
		for i := range rel {
			f := File{
				Index: i, Path: sanitize.Text(rel[i]), DiskPath: rel[i],
				Length: lengths[i], Selected: slices.Contains(d.selection, i),
			}
			switch {
			case i < len(d.fileDone):
				f.Completed = d.fileDone[i]
			case d.completed && f.Selected:
				f.Completed = f.Length
			}
			out[i] = f
		}
		return nil
	})
	return out, err
}

// SetFileSelection selects exactly the given files. It takes effect at once
// on a running download; a finished download with newly selected files
// downloads them.
func (m *Manager) SetFileSelection(id ID, indices []int) error {
	return m.call(func() error {
		d, err := m.get(id)
		if err != nil {
			return err
		}
		if d.info == nil {
			return ErrNoMetadata
		}
		n := len(d.info.UpvertedFiles())
		sel := slices.Clone(indices)
		slices.Sort(sel)
		sel = slices.Compact(sel)
		for _, i := range sel {
			if i < 0 || i >= n {
				return fmt.Errorf("file index %d out of range", i)
			}
		}
		d.selection = sel
		d.selectionSet = true
		d.noteSelected()
		m.applySelection(d)
		m.refresh(d)
		m.updateSizes(d)
		incomplete := d.completedBytes < d.size
		switch {
		case d.state == StateSeeding && incomplete:
			d.state = StateDownloading
			d.completed = false
		case d.state == StateDone && incomplete:
			d.state = StateQueued
			d.completed = false
		case (d.state == StatePaused || d.state == StateError) && incomplete:
			d.completed = false
		}
		m.checkProgress(d)
		m.persist(d)
		m.schedule()
		m.save()
		return nil
	})
}

// AddPeer connects a running download to the peer at addr ("host:port").
// Tests use it to join engines without trackers or DHT.
func (m *Manager) AddPeer(id ID, addr string) error {
	return m.call(func() error {
		d, err := m.get(id)
		if err != nil {
			return err
		}
		if d.t == nil {
			return ErrNotLoaded
		}
		d.t.AddPeers([]torrent.PeerInfo{{Addr: torrent.StringAddr(addr), Source: torrent.PeerSourceDirect, Trusted: true}})
		return nil
	})
}

// ListenAddrs returns the addresses the client accepts peers on; empty
// while the network is down.
func (m *Manager) ListenAddrs() []string {
	var out []string
	_ = m.call(func() error {
		if m.sess == nil {
			return nil
		}
		for _, a := range m.sess.cl.ListenAddrs() {
			out = append(out, a.String())
		}
		return nil
	})
	return out
}
