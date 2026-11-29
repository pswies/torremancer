package torrent

import (
	"context"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/tracker"
	trHttp "github.com/anacrolix/torrent/tracker/http"
	"github.com/anacrolix/torrent/tracker/udp"
	"github.com/anacrolix/torrent/types/infohash"

	"github.com/pswies/torremancer/internal/sanitize"
)

const (
	scrapeInterval = 5 * time.Minute
	scrapeTimeout  = 15 * time.Second
	// scrapeBatch is the most info-hashes asked of a tracker at once; a UDP
	// scrape packet holds at most 74.
	scrapeBatch = 64
)

// swarm is a scrape result; -1 = unknown.
type swarm struct{ seeders, leechers int }

// scrapeAll asks every tracker about the info-hashes it serves and returns
// the highest counts reported per info-hash. Failures are logged at debug
// level and otherwise ignored.
func scrapeAll(ctx context.Context, jobs map[string][]metainfo.Hash, b *binder, log *slog.Logger) map[metainfo.Hash]swarm {
	out := make(map[metainfo.Hash]swarm)
	for trackerURL, hashes := range jobs {
		for start := 0; start < len(hashes); start += scrapeBatch {
			batch := hashes[start:min(start+scrapeBatch, len(hashes))]
			res, err := scrapeOne(ctx, trackerURL, batch, b, log)
			if err != nil {
				log.Debug("tracker scrape failed", "tracker", sanitize.Text(trackerURL), "err", sanitize.Text(err.Error()))
				continue
			}
			for i, r := range res {
				if i >= len(batch) {
					break
				}
				cur, ok := out[batch[i]]
				if !ok {
					cur = swarm{-1, -1}
				}
				cur.seeders = max(cur.seeders, int(r.Seeders))
				cur.leechers = max(cur.leechers, int(r.Leechers))
				out[batch[i]] = cur
			}
		}
		if ctx.Err() != nil {
			break
		}
	}
	return out
}

func scrapeOne(ctx context.Context, trackerURL string, hashes []metainfo.Hash, b *binder, log *slog.Logger) (udp.ScrapeResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, scrapeTimeout)
	defer cancel()
	opts := tracker.NewClientOpts{Slogger: log}
	if b != nil {
		opts.Http = trHttp.NewClientOpts{DialContext: b.dialContext}
		opts.ListenPacket = b.listenPacket
	} else {
		opts.Http = trHttp.NewClientOpts{DialContext: (&net.Dialer{}).DialContext}
	}
	cl, err := tracker.NewClient(trackerURL, opts)
	if err != nil {
		return nil, err
	}
	defer func() { _ = cl.Close() }()
	ihs := make([]infohash.T, len(hashes))
	copy(ihs, hashes)
	return cl.Scrape(ctx, ihs)
}

// scrapable reports whether a tracker URL speaks a protocol that supports
// scraping.
func scrapable(u string) bool {
	lower := strings.ToLower(u)
	return strings.HasPrefix(lower, "udp://") || strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}
