package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/sanitize"
)

// runIndexersList prints every indexer definition and whether it is enabled.
func runIndexersList(_ context.Context, env *Env) error {
	defs, problems := indexer.Load(env.Paths.IndexersDir)
	writeLoadProblems(env.Stderr, problems)
	tw := tabwriter.NewWriter(env.Stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tNAME\tKIND\tCATEGORIES\tCONTENT\tSTATUS\tSOURCE")
	for _, d := range defs {
		cats := make([]string, len(d.Categories))
		for i, c := range d.Categories {
			cats[i] = string(c)
		}
		content := "-"
		if d.Content != "" {
			content = string(d.Content)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", sanitize.Text(d.ID), sanitize.Text(d.Name), d.Kind,
			sanitize.Text(strings.Join(cats, ",")), content, indexerStatus(d, env.Config.Search), d.Source)
	}
	return tw.Flush()
}

func indexerStatus(d *indexer.Definition, s config.Search) string {
	switch {
	case !d.Enabled:
		return "disabled (definition)"
	case slices.Contains(s.DisabledIndexers, d.ID):
		return "disabled (config)"
	case d.Adult && !s.ShowAdult:
		return "disabled (adult)"
	case d.NeedsGeneralSites() && !s.GeneralSitesEnabled():
		return "off (general sites)"
	}
	return "enabled"
}

func writeLoadProblems(w io.Writer, problems []*indexer.LoadError) {
	for _, p := range problems {
		_, _ = fmt.Fprintf(w, "skipped invalid definition %s\n", sanitize.Text(p.Error()))
	}
}

// runIndexersCheck runs the test query of the given indexers, or of every
// indexer whose definition is enabled when ids is empty, against the live
// sites. Without ids, the general torrent sites are left out unless
// search.general_sites is on.
func runIndexersCheck(ctx context.Context, env *Env, ids []string) error {
	defs, problems := indexer.Load(env.Paths.IndexersDir)
	writeLoadProblems(env.Stderr, problems)
	selected, err := selectIndexers(defs, ids, env.Config.Search.GeneralSitesEnabled())
	if err != nil {
		return err
	}
	results := checkIndexers(ctx, indexer.NewEngine(env.HTTP), selected, indexer.DefaultIndexerTimeout)
	if err := writeCheck(env.Stdout, results); err != nil {
		return err
	}
	failed := 0
	for _, r := range results {
		if r.Err != nil {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("indexers check: %d of %d indexers failed", failed, len(results))
	}
	return nil
}

func selectIndexers(defs []*indexer.Definition, ids []string, generalSites bool) ([]*indexer.Definition, error) {
	if len(ids) == 0 {
		return slices.DeleteFunc(slices.Clone(defs), func(d *indexer.Definition) bool {
			return !d.Enabled || (d.NeedsGeneralSites() && !generalSites)
		}), nil
	}
	byID := map[string]*indexer.Definition{}
	for _, d := range defs {
		byID[d.ID] = d
	}
	out := make([]*indexer.Definition, 0, len(ids))
	for _, id := range ids {
		d, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("unknown indexer %q", sanitize.Text(id))
		}
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out, nil
}

// checkResult is the outcome of one indexer's test query.
type checkResult struct {
	ID      string
	Mirror  string // host of the mirror that answered
	Results int
	// Counts of results carrying each field.
	Hash, Magnet, Size, Seeders int
	Elapsed                     time.Duration
	Err                         error
}

// checkIndexers runs every definition's test query in parallel and returns
// the outcomes in the order of defs. An indexer that answers with no
// results has failed.
func checkIndexers(ctx context.Context, eng *indexer.Engine, defs []*indexer.Definition, timeout time.Duration) []checkResult {
	out := make([]checkResult, len(defs))
	var wg sync.WaitGroup
	for i, d := range defs {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			start := time.Now()
			res, err := eng.Fetch(ctx, d, indexer.Query{Text: d.Test.Query, IMDbID: d.Test.IMDbID})
			cr := checkResult{ID: d.ID, Elapsed: time.Since(start), Err: err}
			if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
				cr.Err = fmt.Errorf("timed out after %s (%w)", timeout, err)
			}
			if err == nil {
				cr.Mirror = hostOf(res.Mirror)
				cr.Results = len(res.Results)
				for i := range res.Results {
					r := &res.Results[i]
					cr.Hash += count(r.InfoHash != "")
					cr.Magnet += count(r.Magnet != "")
					cr.Size += count(r.Size > 0)
					cr.Seeders += count(r.Seeders >= 0)
				}
				if cr.Results == 0 {
					cr.Err = fmt.Errorf("no results for test query %q (%d rows, %d dropped, %d skipped, %d filtered)",
						d.Test.Query, res.Rows, res.Dropped, res.Skipped, res.Filtered)
				}
			}
			out[i] = cr
		})
	}
	wg.Wait()
	return out
}

func count(b bool) int {
	if b {
		return 1
	}
	return 0
}

func hostOf(base string) string {
	if u, err := url.Parse(base); err == nil && u.Host != "" {
		return u.Host
	}
	return base
}

func writeCheck(w io.Writer, results []checkResult) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "INDEXER\tMIRROR\tRESULTS\tHASH\tMAGNET\tSIZE\tSEEDERS\tTIME\tERROR")
	for _, r := range results {
		mirror, n, hash, magnet, size, seeders, errText := "-", "-", "-", "-", "-", "-", ""
		if r.Mirror != "" {
			mirror = r.Mirror
			n, hash, magnet = strconv.Itoa(r.Results), strconv.Itoa(r.Hash), strconv.Itoa(r.Magnet)
			size, seeders = strconv.Itoa(r.Size), strconv.Itoa(r.Seeders)
		}
		if r.Err != nil {
			errText = r.Err.Error()
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", sanitize.Text(r.ID), sanitize.Text(mirror),
			n, hash, magnet, size, seeders, r.Elapsed.Round(10*time.Millisecond), sanitize.Text(errText))
	}
	return tw.Flush()
}
