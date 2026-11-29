package app

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/sanitize"
	"github.com/pswies/torremancer/internal/titles"
)

func loadTitleSources(env *Env) []*titles.Definition {
	defs, problems := titles.Load(env.Paths.TitlesDir)
	for _, p := range problems {
		_, _ = fmt.Fprintf(env.Stderr, "skipped invalid title source %s\n", sanitize.Text(p.Error()))
	}
	return defs
}

// runTitlesList prints every title source definition.
func runTitlesList(_ context.Context, env *Env) error {
	defs := loadTitleSources(env)
	tw := tabwriter.NewWriter(env.Stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tNAME\tSTATUS\tPER LANGUAGE\tSOURCE")
	for _, d := range defs {
		status := "enabled"
		if !d.Enabled {
			status = "disabled"
		}
		perLang := "no"
		if d.PerLanguage() {
			perLang = "yes"
			if langs := d.Languages(titles.Languages(env.Config.Subtitles.Languages)); len(langs) > 0 {
				perLang += " (" + strings.Join(langs, ", ") + ")"
			} else {
				perLang += " (none of yours)"
			}
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", sanitize.Text(d.ID), sanitize.Text(d.Name), status, perLang, d.Source)
	}
	return tw.Flush()
}

// titleCheck is the outcome of one definition's test query.
type titleCheck struct {
	def    *titles.Definition
	report indexer.TitleSourceReport
	alts   []indexer.AltTitle
	err    error
}

// runTitlesCheck runs the test query of the given title sources, disabled
// ones included, or of every enabled one when ids is empty, against the
// live catalogues.
func runTitlesCheck(ctx context.Context, env *Env, ids []string) error {
	defs := loadTitleSources(env)
	selected := slices.DeleteFunc(slices.Clone(defs), func(d *titles.Definition) bool { return !d.Enabled })
	if len(ids) > 0 {
		selected = nil
		for _, id := range ids {
			i := slices.IndexFunc(defs, func(d *titles.Definition) bool { return d.ID == id })
			if i < 0 {
				return fmt.Errorf("unknown title source %q", sanitize.Text(id))
			}
			if !slices.Contains(selected, defs[i]) {
				selected = append(selected, defs[i])
			}
		}
	}
	resolver := titles.New(titles.Options{HTTP: env.HTTP, Logger: env.Logger})
	checks := make([]titleCheck, len(selected))
	var wg sync.WaitGroup
	for i, d := range selected {
		wg.Go(func() {
			rep, alts := resolver.Check(ctx, d)
			c := titleCheck{def: d, report: rep, alts: alts, err: rep.Err}
			want := release.NormaliseTitle(d.Test.Expect)
			if c.err == nil && !slices.ContainsFunc(alts, func(a indexer.AltTitle) bool { return release.NormaliseTitle(a.Title) == want }) {
				c.err = fmt.Errorf("expected %q for %q (%d rows)", d.Test.Expect, d.Test.Query, rep.Rows)
			}
			checks[i] = c
		})
	}
	wg.Wait()
	if err := writeTitlesCheck(env.Stdout, checks); err != nil {
		return err
	}
	failed := 0
	for _, c := range checks {
		if c.err != nil {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("titles check: %d of %d title sources failed", failed, len(checks))
	}
	return nil
}

func writeTitlesCheck(w io.Writer, checks []titleCheck) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "SOURCE\tLANGUAGE\tQUERY\tROWS\tTITLES FOUND\tTIME\tERROR")
	for _, c := range checks {
		rows, found, errText := "-", "-", ""
		if c.report.Err == nil {
			rows = strconv.Itoa(c.report.Rows)
			found = altList(c.alts)
		}
		if c.err != nil {
			errText = c.err.Error()
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", sanitize.Text(c.def.ID), orDash(c.def.Test.Language),
			sanitize.Text(c.def.Test.Query), rows, found, c.report.Elapsed.Round(10*time.Millisecond), sanitize.Text(errText))
	}
	return tw.Flush()
}

// runTitlesLookup prints what a search for query would be searched under
// besides itself, asking every enabled title source without the cache.
func runTitlesLookup(ctx context.Context, env *Env, query string) error {
	title, year, _ := release.QueryTitle(query)
	if strings.TrimSpace(title) == "" {
		return usageError("titles lookup: the query has no title")
	}
	resolver := titles.New(titles.Options{
		Definitions: loadTitleSources(env),
		HTTP:        env.HTTP,
		Languages:   env.Config.Subtitles.Languages,
		CacheFile:   env.Paths.TitlesCacheFile,
		Logger:      env.Logger,
	})
	l := resolver.LookupLive(ctx, title, year)
	w := env.Stdout
	what := fmt.Sprintf("Title looked up: %s", sanitize.Text(title))
	if year > 0 {
		what += fmt.Sprintf(" (year %d)", year)
	}
	_, _ = fmt.Fprintln(w, what)
	if langs := titles.Languages(env.Config.Subtitles.Languages); len(langs) > 0 {
		_, _ = fmt.Fprintf(w, "Languages (from subtitles.languages): %s\n", strings.Join(langs, ", "))
	}
	_, _ = fmt.Fprintln(w)
	if len(l.Alternatives) == 0 {
		_, _ = fmt.Fprintln(w, "No other title found; a search uses only the query as typed.")
	} else {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "ALSO SEARCHED AS\tYEAR\tKIND\tIMDB ID\tMATCH\tFROM")
		for _, a := range l.Alternatives {
			match := "first match"
			if a.Verified {
				match = "matched"
			}
			yearText := "-"
			if a.Year > 0 {
				yearText = strconv.Itoa(a.Year)
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", sanitize.Text(a.Title), yearText, orDash(string(a.Kind)),
				orDash(a.IMDbID), match, sanitize.Text(strings.Join(a.Sources, ", ")))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	if l.IMDbID != "" {
		_, _ = fmt.Fprintf(w, "IMDb id of the title itself: %s\n", l.IMDbID)
	}
	_, _ = fmt.Fprintln(w)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "SOURCE\tLANGUAGE\tROWS\tKEPT\tTIME\tERROR")
	for _, rep := range l.Sources {
		rows, kept, errText := strconv.Itoa(rep.Rows), strconv.Itoa(rep.Accepted), ""
		if rep.Err != nil {
			rows, kept, errText = "-", "-", rep.Err.Error()
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", sanitize.Text(rep.ID), orDash(rep.Language), rows, kept,
			rep.Elapsed.Round(10*time.Millisecond), sanitize.Text(errText))
	}
	return tw.Flush()
}

func altList(alts []indexer.AltTitle) string {
	if len(alts) == 0 {
		return "-"
	}
	names := make([]string, len(alts))
	for i, a := range alts {
		names[i] = sanitize.Text(a.Title)
	}
	return strings.Join(names, ", ")
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
