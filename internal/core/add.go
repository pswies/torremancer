package core

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/sanitize"
	"github.com/pswies/torremancer/internal/torrent"
)

// Limits on links given to AddLink.
const (
	MaxMagnetLength     = 8 << 10
	MaxTorrentURLLength = 2 << 10
)

// Resolver fills in the link fields of a result from its details page.
type Resolver interface {
	Resolve(ctx context.Context, r indexer.Result) (indexer.Result, error)
}

// Adder queues a download.
type Adder interface {
	Add(ctx context.Context, req torrent.AddRequest) (torrent.ID, error)
}

// NewAddRequest describes release r of group g, found by a search for
// query, for the engine: the parsed release fields, the indexer's swarm
// figures, an IMDb id from any source, and the season and episode the
// query asked for, which narrow the default file selection of a season
// pack. The link fields are left for AddRelease to fill.
func NewAddRequest(query string, g release.Group, r release.Release) torrent.AddRequest {
	q := release.ParseQuery(query)
	info := torrent.ReleaseInfo{
		Kind:         g.Kind,
		Season:       g.Season,
		Episode:      g.Episode,
		ReleaseGroup: r.ReleaseGroup,
		Source:       r.Source,
		Resolution:   r.Resolution,
	}
	if g.Kind != release.KindOther {
		info.Title, info.Year = g.Title, g.Year
	}
	for i := range r.Sources {
		if id := r.Sources[i].IMDbID; id != "" {
			info.IMDbID = id
			break
		}
	}
	return torrent.AddRequest{
		InfoHash:      r.InfoHash,
		Name:          r.Title,
		Release:       info,
		SwarmSeeders:  r.Seeders,
		SwarmLeechers: r.Leechers,
		WantSeason:    q.Season,
		WantEpisode:   q.Episode,
	}
}

// AddRelease adds release r of group g, found by a search for query. The
// link comes from the release's sources (see PickSource); when none has
// one, each source with a details page is resolved in turn until one
// gives a link.
func AddRelease(ctx context.Context, res Resolver, eng Adder, query string, g release.Group, r release.Release) (torrent.ID, error) {
	req := NewAddRequest(query, g, r)
	sources := slices.Clone(r.Sources)
	if !PickSource(&req, sources) {
		resolved := false
		var lastErr error
		for i := range sources {
			if sources[i].DetailsURL == "" {
				continue
			}
			got, err := res.Resolve(ctx, sources[i])
			if err != nil {
				lastErr = err
				continue
			}
			if PickSource(&req, []indexer.Result{got}) {
				resolved = true
				break
			}
		}
		if !resolved {
			if lastErr == nil {
				lastErr = errors.New("no magnet link or torrent file found")
			}
			return "", lastErr
		}
	}
	return eng.Add(ctx, req)
}

// PickSource fills the link fields of req from the best of sources: a
// magnet that lists trackers, then a .torrent URL, then any magnet, then a
// bare info-hash. It reports whether one was found.
func PickSource(req *torrent.AddRequest, sources []indexer.Result) bool {
	for i := range sources {
		if m := sources[i].Magnet; m != "" && strings.Contains(m, "tr=") {
			req.Magnet = m
			return true
		}
	}
	for i := range sources {
		if u := sources[i].TorrentURL; u != "" {
			req.TorrentURL = u
			return true
		}
	}
	for i := range sources {
		if m := sources[i].Magnet; m != "" {
			req.Magnet = m
			return true
		}
	}
	for i := range sources {
		if h := sources[i].InfoHash; h != "" {
			req.Magnet = indexer.MagnetFromInfoHash(h, sources[i].Title)
			return true
		}
	}
	return false
}

// ParseID checks that s is an info-hash, 40 hexadecimal digits, and returns
// it in lowercase.
func ParseID(s string) (torrent.ID, error) {
	if len(s) != 40 {
		return "", invalid("an id is an info-hash of 40 hexadecimal digits")
	}
	h := release.NormaliseInfoHash(s)
	if h == "" {
		return "", invalid("an id is an info-hash of 40 hexadecimal digits")
	}
	return torrent.ID(h), nil
}

// present returns the ids of the listed downloads.
func (s *Service) present() map[torrent.ID]bool {
	snap := s.engine.Snapshot()
	out := make(map[torrent.ID]bool, len(snap))
	for i := range snap {
		out[snap[i].ID] = true
	}
	return out
}

// AddRelease adds release r of group g found by query. It fails with an
// *AlreadyPresentError when the download is already listed.
func (s *Service) AddRelease(ctx context.Context, query string, g release.Group, r release.Release) (torrent.ID, error) {
	before := s.present()
	if r.InfoHash != "" && before[torrent.ID(r.InfoHash)] {
		return "", &AlreadyPresentError{ID: torrent.ID(r.InfoHash)}
	}
	id, err := AddRelease(ctx, s.searcher, s.engine, query, g, r)
	return s.added(id, err, before)
}

func (s *Service) added(id torrent.ID, err error, before map[torrent.ID]bool) (torrent.ID, error) {
	if err != nil {
		return "", err
	}
	if before[id] {
		return "", &AlreadyPresentError{ID: id}
	}
	s.changed(ChangeAdded, id)
	return id, nil
}

// AddByID adds the release with info-hash id from a recent search.
func (s *Service) AddByID(ctx context.Context, id string) (torrent.ID, error) {
	hash, err := ParseID(id)
	if err != nil {
		return "", err
	}
	if s.present()[hash] {
		return "", &AlreadyPresentError{ID: hash}
	}
	query, g, r, ok := s.recentRelease(string(hash))
	if !ok {
		return "", ErrUnknownResult
	}
	return s.AddRelease(ctx, query, g, r)
}

// AddLink adds a download from exactly one of a magnet link and the URL of
// a .torrent file. The magnet must carry a BitTorrent v1 info-hash; the
// URL must be http or https. A .torrent file is fetched through the
// engine's client for caller URLs (torrent.AddRequest.CallerURL), with its
// size and time limits and its address check.
func (s *Service) AddLink(ctx context.Context, magnet, torrentURL string) (torrent.ID, error) {
	switch {
	case magnet != "" && torrentURL != "":
		return "", invalid("give a magnet link or a torrent URL, not both")
	case magnet != "":
		if len(magnet) > MaxMagnetLength {
			return "", invalid("the magnet link is too long")
		}
		hash := release.MagnetInfoHash(magnet)
		if hash == "" {
			return "", invalid("the magnet link has no BitTorrent v1 info-hash")
		}
		id := torrent.ID(hash)
		before := s.present()
		if before[id] {
			return "", &AlreadyPresentError{ID: id}
		}
		req := torrent.AddRequest{Magnet: magnet, InfoHash: hash, SwarmSeeders: -1, SwarmLeechers: -1}
		if q, err := url.ParseQuery(magnet[len("magnet:?"):]); err == nil {
			req.Name = sanitize.Text(q.Get("dn"))
		}
		req.Release = releaseInfo(req.Name)
		got, err := s.engine.Add(ctx, req)
		return s.added(got, err, before)
	case torrentURL != "":
		if len(torrentURL) > MaxTorrentURLLength {
			return "", invalid("the torrent URL is too long")
		}
		u, err := url.Parse(torrentURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "", invalid("the torrent URL must be an http or https address")
		}
		before := s.present()
		req := torrent.AddRequest{TorrentURL: u.String(), CallerURL: true, SwarmSeeders: -1, SwarmLeechers: -1}
		got, err := s.engine.Add(ctx, req)
		return s.added(got, err, before)
	}
	return "", invalid("give a magnet link or a torrent URL")
}

// releaseInfo parses a download name into the release fields used for
// display and subtitles.
func releaseInfo(name string) torrent.ReleaseInfo {
	if name == "" {
		return torrent.ReleaseInfo{}
	}
	p := release.ParseName(name)
	info := torrent.ReleaseInfo{
		Kind: p.Kind, Season: p.Season, Episode: p.Episode,
		ReleaseGroup: p.Group, Source: p.Source, Resolution: p.Resolution,
	}
	if p.Kind != release.KindOther {
		info.Title, info.Year = p.Title, p.Year
	}
	return info
}
