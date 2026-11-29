package release

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/indexer"
)

// OtherTitle is the title of the KindOther group.
const OtherTitle = "Other results"

// OtherKey is the key of the KindOther group.
const OtherKey = "other"

// RuleInterpreter is the rule-based Interpreter. It is pure and
// deterministic: the same query and results, in any order, give the same
// Interpretation. It is safe for concurrent use.
type RuleInterpreter struct {
	quality config.Quality
}

var _ Interpreter = (*RuleInterpreter)(nil)

// New returns a RuleInterpreter that scores releases with q. It keeps its
// own copy of q.
func New(q config.Quality) *RuleInterpreter {
	c := q
	c.Resolutions = make([]string, len(q.Resolutions))
	for i, r := range q.Resolutions {
		c.Resolutions[i] = strings.ToLower(strings.TrimSpace(r))
	}
	c.PreferCodec = strings.ToLower(strings.TrimSpace(q.PreferCodec))
	c.Music.Formats = make([]string, len(q.Music.Formats))
	for i, f := range q.Music.Formats {
		c.Music.Formats[i] = strings.ToLower(strings.TrimSpace(f))
	}
	c.Weights.Sources = maps.Clone(q.Weights.Sources)
	c.Weights.SizeWindows = maps.Clone(q.Weights.SizeWindows)
	return &RuleInterpreter{quality: c}
}

// Eligible reports whether r passes the rules a group's recommended
// release must pass: not suspicious, not known to have no seeders, and
// within quality.max_size_gb.
func (in *RuleInterpreter) Eligible(r *Release) bool {
	pr := newPrefs(in.quality, Query{})
	return pr.eligible(r)
}

// entry is one de-duplicated release while it is being interpreted.
type entry struct {
	key    string // de-duplication key, unique among entries
	rel    Release
	parsed Parsed
	title  string // normalised parsed title
	// nonVideo is set when the release is music, or every indexer files
	// it under music, books, software or games.
	nonVideo bool
}

// Interpret implements Interpreter:
//
//   - Rows are merged by info-hash, or by torrent URL, details URL or
//     magnet link when they have none.
//   - Each release is parsed, flagged and scored with the configured
//     preferences; a resolution or codec named in the query is preferred
//     over the configured ones. A music search reads only a year from the
//     query.
//   - A release is music when an indexer files it under music and none
//     under another kind of content but "other", or when no indexer gives
//     it a category but "other" and its name carries an audio mark and no
//     video mark (see applyCategories). Music releases are scored by
//     audio format instead of the video attributes.
//   - Releases are grouped by title and year (movies), title, season and
//     episode (episodes), title and season (season packs), artist and
//     album (albums) and artist (collections); the rest form one KindOther
//     group. A name that gives only the title of a dated movie group joins
//     that title's movies (see promoteBareTitles), and a year-less movie
//     joins the title's dominant year (see dominantYear), and a title
//     written in two scripts joins its Latin-script title (see
//     aliasTarget).
//   - Groups sharing no word with the wanted title or with any of the
//     alternative titles are dropped, as are KindOther releases sharing
//     none; an empty wanted title drops nothing. Articles and other stop
//     words count only when the title has nothing else. Groups the kind
//     does not fit are dropped too.
//   - Groups are ranked by title match (the best over the wanted title and
//     its alternatives; for an album also against the album title alone),
//     then by agreement with the query's year, season and episode, then by
//     total seeders. Collections come after the other groups unless the
//     query asks for a collection, and the KindOther group comes last.
func (in *RuleInterpreter) Interpret(q string, kind config.SearchKind, alternatives []string, results []indexer.Result) Interpretation {
	query := ParseQueryKind(q, kind)
	query.Alternatives = alternatives
	pr := newPrefs(in.quality, query)
	entries := merge(results)
	for i := range entries {
		parseEntry(&entries[i])
	}
	joinArtistlessAlbums(entries)
	years := datedMovies(entries)
	promoteBareTitles(entries, years)
	for i := range entries {
		scoreEntry(&entries[i], &pr)
	}
	groups := buildGroups(entries, years, &pr)
	return Interpretation{Groups: rankGroups(groups, query, kind)}
}

// merge de-duplicates rows into entries sorted by key. Sources are sorted
// so the result does not depend on the order of the rows.
func merge(results []indexer.Result) []entry {
	rows := map[string][]indexer.Result{}
	hashes := map[string]string{}
	for i := range results {
		key, hash := dedupeKey(&results[i])
		rows[key] = append(rows[key], results[i])
		hashes[key] = hash
	}
	keys := slices.Sorted(maps.Keys(rows))
	out := make([]entry, 0, len(keys))
	for _, key := range keys {
		sources := rows[key]
		slices.SortFunc(sources, compareResults)
		rel := Release{InfoHash: hashes[key], Seeders: -1, Leechers: -1, Sources: sources}
		trusted := false
		for i := range sources {
			s := &sources[i]
			if betterName(s.Title, rel.Title) {
				rel.Title = s.Title
			}
			rel.Size = max(rel.Size, s.Size)
			rel.Seeders = max(rel.Seeders, s.Seeders)
			rel.Leechers = max(rel.Leechers, s.Leechers)
			trusted = trusted || s.Trusted
		}
		if trusted {
			rel.Flags = append(rel.Flags, FlagTrusted)
		}
		out = append(out, entry{key: key, rel: rel})
	}
	return out
}

// dedupeKey returns the identity of a row and its normalised info-hash.
func dedupeKey(r *indexer.Result) (key, hash string) {
	hash = NormaliseInfoHash(r.InfoHash)
	if hash == "" {
		hash = hashFromMagnet(r.Magnet)
	}
	switch {
	case hash != "":
		return "hash:" + hash, hash
	case r.TorrentURL != "":
		return "url:" + r.TorrentURL, ""
	case r.DetailsURL != "":
		return "url:" + r.DetailsURL, ""
	case r.Magnet != "":
		return "magnet:" + r.Magnet, ""
	}
	return "row:" + r.IndexerID + "\x00" + r.Title, ""
}

// betterName reports whether name a is preferred over b as a release's
// name: the longer one, as indexers shorten names, then the smaller.
func betterName(a, b string) bool {
	la, lb := len([]rune(a)), len([]rune(b))
	if la != lb {
		return la > lb
	}
	return a < b
}

func compareResults(a, b indexer.Result) int {
	return cmp.Or(
		cmp.Compare(a.IndexerID, b.IndexerID),
		cmp.Compare(a.Title, b.Title),
		cmp.Compare(a.InfoHash, b.InfoHash),
		cmp.Compare(a.Magnet, b.Magnet),
		cmp.Compare(a.TorrentURL, b.TorrentURL),
		cmp.Compare(a.DetailsURL, b.DetailsURL),
		cmp.Compare(a.Size, b.Size),
		cmp.Compare(a.Seeders, b.Seeders),
		cmp.Compare(a.Leechers, b.Leechers),
		a.Published.Compare(b.Published),
		cmp.Compare(a.Category, b.Category),
		cmp.Compare(a.IMDbID, b.IMDbID),
		boolCompare(a.Trusted, b.Trusted),
	)
}

func boolCompare(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

// parseEntry parses an entry's name and corrects its kind with the
// indexers' categories.
func parseEntry(e *entry) {
	e.parsed = ParseName(e.rel.Title)
	e.nonVideo = applyCategories(&e.parsed, e.rel.Sources)
	switch e.parsed.Kind {
	case KindAlbum:
		e.title = NormaliseTitle(e.parsed.Artist + " " + e.parsed.Album)
	case KindCollection:
		e.title = NormaliseTitle(collectionName(&e.parsed))
	default:
		e.title = NormaliseTitle(e.parsed.Title)
	}
}

// collectionName is the name a collection is grouped by: its artist, the
// artist and title of a compilation of various artists, or, without an
// artist, the name without its collection words.
func collectionName(p *Parsed) string {
	switch {
	case isVariousArtists(p.Artist):
		return "various artists " + p.Album
	case p.Artist != "":
		return p.Artist
	}
	return withoutCollectionWords(p.Album)
}

// joinArtistlessAlbums folds an album release whose name gives no artist
// ("2008 - The Slip") into the album group of an artist with
// the same album title, in the way aliasTarget folds film titles. It joins
// when exactly one such group fits: the release's year is the group's
// year, the most common year of the releases that name the artist, or the
// release has no year. Only releases that name the artist decide which
// groups exist and their years, so the outcome does not depend on the
// order of the results.
func joinArtistlessAlbums(entries []entry) {
	type artistGroup struct {
		title string // normalised artist and album, the group's key title
		years []int
	}
	byAlbum := map[string]map[string]*artistGroup{}
	for i := range entries {
		e := &entries[i]
		if e.parsed.Kind != KindAlbum || e.parsed.Artist == "" {
			continue
		}
		album := NormaliseTitle(e.parsed.Album)
		if byAlbum[album] == nil {
			byAlbum[album] = map[string]*artistGroup{}
		}
		g := byAlbum[album][e.title]
		if g == nil {
			g = &artistGroup{title: e.title}
			byAlbum[album][e.title] = g
		}
		if e.parsed.Year > 0 {
			g.years = append(g.years, e.parsed.Year)
		}
	}
	for i := range entries {
		e := &entries[i]
		if e.parsed.Kind != KindAlbum || e.parsed.Artist != "" {
			continue
		}
		var fits []string
		for _, g := range byAlbum[e.title] {
			if e.parsed.Year == 0 || mostCommonYear(g.years) == e.parsed.Year {
				fits = append(fits, g.title)
			}
		}
		if len(fits) == 1 {
			e.title = fits[0]
		}
	}
}

// datedMovies counts, per normalised title, the movie releases of each
// year.
func datedMovies(entries []entry) map[string]map[int]int {
	years := map[string]map[int]int{}
	for i := range entries {
		e := &entries[i]
		if e.parsed.Kind != KindMovie || e.parsed.Year == 0 {
			continue
		}
		if years[e.title] == nil {
			years[e.title] = map[int]int{}
		}
		years[e.title][e.parsed.Year]++
	}
	return years
}

// promoteBareTitles makes a movie of every KindOther entry whose name
// gives the title of a dated movie group and nothing that marks it as TV
// or non-video content ("Sintel", "Sintel VO"). Indexers list such names,
// often for the best-seeded copy, and they belong with the film.
func promoteBareTitles(entries []entry, years map[string]map[int]int) {
	for i := range entries {
		e := &entries[i]
		if e.parsed.Kind == KindOther && !e.parsed.tvLike && !e.parsed.otherContent && !e.nonVideo && e.title != "" && len(years[e.title]) > 0 {
			e.parsed.Kind = KindMovie
		}
	}
}

// scoreEntry fills in an entry's parsed fields, flags and score.
func scoreEntry(e *entry, pr *prefs) {
	p := e.parsed
	r := &e.rel
	r.Resolution, r.Source, r.Codec = p.Resolution, p.Source, p.Codec
	r.HDR, r.Audio, r.ReleaseGroup = p.HDR, p.Audio, p.Group
	music := p.Kind.IsMusic()
	suspicious := isSuspicious(&p, r.Title, r.Size)
	if music {
		r.Format = p.Format
		suspicious = isSuspiciousMusic(r.Title)
	}

	trusted := r.HasFlag(FlagTrusted)
	r.Flags = r.Flags[:0]
	for _, f := range []struct {
		on   bool
		flag Flag
	}{
		{p.Cam && !music, FlagCam},
		{suspicious, FlagSuspicious},
		{trusted, FlagTrusted},
		{r.Seeders == 0, FlagNoSeeders},
		{p.Proper, FlagProper},
		{p.Repack, FlagRepack},
		{p.ThreeD && !music, Flag3D},
		{p.Dubbed && !music, FlagDubbed},
	} {
		if f.on {
			r.Flags = append(r.Flags, f.flag)
		}
	}
	r.Score = pr.score(r, &p)
}

// applyCategories corrects the kind with the indexers' categories.
//
// A release is music, KindAlbum or KindCollection, when either holds:
// an indexer files it under music and none under movies, TV, anime, books,
// software, games or adult; or no indexer gives it a category other than
// "other", its name carries an audio mark and it carries no video mark.
// Rows filed under "other" count neither way. A music name that gives no
// album title stays KindOther.
//
// Otherwise a release every indexer files under music, books, software or
// games is not a movie or TV release, and one filed under movies whose
// name gives a title but no season or episode is a movie. It reports
// whether the release is music or filed as non-video content.
func applyCategories(p *Parsed, rows []indexer.Result) (nonVideo bool) {
	nonVideo = len(rows) > 0
	movie, music, otherKind, uncategorised := false, false, false, true
	for i := range rows {
		switch rows[i].Category {
		case indexer.CategoryMusic, indexer.CategoryBooks, indexer.CategorySoftware, indexer.CategoryGames:
		default:
			nonVideo = false
		}
		switch rows[i].Category {
		case indexer.CategoryMusic:
			music = true
			uncategorised = false
		case indexer.CategoryOther, "":
		default:
			otherKind = true
			uncategorised = false
		}
		movie = movie || rows[i].Category == indexer.CategoryMovies
	}
	if music && !otherKind || uncategorised && p.audioMark && !p.hasVideoMark() {
		switch {
		case p.Collection:
			p.Kind = KindCollection
		case p.Album != "":
			p.Kind = KindAlbum
		default:
			p.Kind = KindOther
			return true
		}
		p.Year = p.musicYear
		return true
	}
	switch {
	case nonVideo:
		p.Kind = KindOther
	case p.Kind == KindOther && movie && !p.tvLike && NormaliseTitle(p.Title) != "":
		p.Kind = KindMovie
	}
	return nonVideo
}

// groupAcc collects the entries of one group.
type groupAcc struct {
	key     string
	kind    Kind
	title   string // normalised title shared by the entries
	year    int
	season  int
	episode int
	date    string // air date of a dated episode
	// various is set for a collection of various artists.
	various bool
	entries []*entry
}

// buildGroups assigns every entry to a group. A group's key derives from
// the parsed attributes of the result set alone, never from the order of
// the results; the key of a dated group never changes as results arrive.
func buildGroups(entries []entry, years map[string]map[int]int, pr *prefs) []Group {
	accs := map[string]*groupAcc{}
	var order []string
	for i := range entries {
		e := &entries[i]
		a := groupFor(e, years)
		if have, ok := accs[a.key]; ok {
			a = have
		} else {
			accs[a.key] = a
			order = append(order, a.key)
		}
		a.entries = append(a.entries, e)
	}

	groups := make([]Group, 0, len(order))
	for _, key := range order {
		groups = append(groups, accs[key].group(pr))
	}
	return groups
}

// groupFor returns a new accumulator describing the group e belongs to.
func groupFor(e *entry, years map[string]map[int]int) *groupAcc {
	p := &e.parsed
	a := &groupAcc{kind: p.Kind, title: e.title}
	switch p.Kind {
	case KindMovie:
		a.year = p.Year
		if a.year == 0 {
			a.year = dominantYear(years[e.title])
		}
		if title, year, ok := aliasTarget(e.title, p.Year, years); ok {
			a.title, a.year = title, year
		}
		a.key = fmt.Sprintf("movie|%s|%d", a.title, a.year)
	case KindEpisode:
		a.season, a.episode = p.Season, p.Episode
		if p.Month > 0 {
			a.date = fmt.Sprintf("%04d-%02d-%02d", p.Year, p.Month, p.Day)
			a.key = fmt.Sprintf("episode|%s|%s", e.title, a.date)
		} else {
			a.key = fmt.Sprintf("episode|%s|%d|%d", e.title, a.season, a.episode)
		}
	case KindSeasonPack:
		a.season = p.Season
		a.key = fmt.Sprintf("season|%s|%d", e.title, a.season)
	case KindAlbum:
		a.key = "album|" + e.title
	case KindCollection:
		a.various = isVariousArtists(p.Artist)
		a.key = "collection|" + e.title + " " + collectionKeyWord
	default:
		a.kind, a.title, a.key = KindOther, "", OtherKey
	}
	return a
}

// aliasTarget folds a movie title written in two scripts ("Синтел Sintel",
// "Сінтел - Sintel") into the movie group of its Latin-script part. It
// returns that title and year when the title's words are exactly the words
// of a dated movie title, in order, plus extra words written wholly in a
// non-Latin script, and the years agree: the release's year has a group of
// that title, or the release has no year and the title has a dominant
// year. Words mixing scripts prevent folding.
func aliasTarget(title string, year int, years map[string]map[int]int) (string, int, bool) {
	var latin []string
	foreign := false
	for _, w := range strings.Fields(title) {
		switch wordScript(w) {
		case scriptLatin:
			latin = append(latin, w)
		case scriptOther:
			foreign = true
		default:
			return "", 0, false
		}
	}
	if !foreign || len(latin) == 0 {
		return "", 0, false
	}
	target := strings.Join(latin, " ")
	counts := years[target]
	switch {
	case year > 0 && counts[year] > 0:
		return target, year, true
	case year == 0:
		if y := dominantYear(counts); y > 0 {
			return target, y, true
		}
	}
	return "", 0, false
}

// Scripts of a word, as aliasTarget reads them.
const (
	scriptLatin = iota // Latin letters and digits only, or digits only
	scriptOther        // letters of non-Latin scripts and digits only
	scriptMixed
)

func wordScript(w string) int {
	var latin, other bool
	for _, r := range w {
		switch {
		case unicode.IsDigit(r):
		case unicode.Is(unicode.Latin, r):
			latin = true
		default:
			other = true
		}
	}
	switch {
	case latin && other:
		return scriptMixed
	case other:
		return scriptOther
	}
	return scriptLatin
}

// dominantYear returns the year holding at least two thirds of a title's
// dated movie releases, or 0 when no year does. A year-less release of the
// title joins that year's group; otherwise it forms the title's year-less
// group.
func dominantYear(counts map[int]int) int {
	total := 0
	for _, n := range counts {
		total += n
	}
	for y, n := range counts {
		if 3*n >= 2*total {
			return y
		}
	}
	return 0
}

// group ranks the accumulated releases and builds the Group.
func (a *groupAcc) group(pr *prefs) Group {
	slices.SortFunc(a.entries, compareEntries)
	g := Group{
		Key:      a.key,
		Kind:     a.kind,
		Year:     a.year,
		Season:   a.season,
		Episode:  a.episode,
		Releases: make([]Release, len(a.entries)),
		Best:     -1,
	}
	// Spellings of the group's own title, leaving out the two-script
	// titles of releases folded in by aliasTarget while any other exists.
	var spellings, aliases []string
	years := make([]int, 0, len(a.entries))
	for i, e := range a.entries {
		g.Releases[i] = e.rel
		if e.title == a.title {
			spellings = append(spellings, e.parsed.Title)
		} else {
			aliases = append(aliases, e.parsed.Title)
		}
		if e.parsed.Year > 0 {
			years = append(years, e.parsed.Year)
		}
	}
	switch a.kind {
	case KindOther:
		g.Title = OtherTitle
		return g
	case KindEpisode, KindSeasonPack, KindAlbum:
		g.Year = mostCommonYear(years)
	case KindCollection:
		g.Year = 0
	}
	if a.kind.IsMusic() {
		a.musicTitles(&g)
		g.Best = pr.bestIndex(g.Releases)
		return g
	}
	if len(spellings) == 0 {
		spellings = aliases
	}
	g.Title = displayTitle(spellings)
	if a.date != "" {
		g.Title += " " + a.date
	}
	g.Best = pr.bestIndex(g.Releases)
	return g
}

// musicTitles sets the artist and display title of an album or a
// collection group from the spellings of its releases. Releases that name
// the artist give the spellings whenever any does.
func (a *groupAcc) musicTitles(g *Group) {
	var artists, albums, bare []string
	for _, e := range a.entries {
		p := &e.parsed
		if p.Artist == "" {
			bare = append(bare, p.Album)
			continue
		}
		artists = append(artists, p.Artist)
		albums = append(albums, p.Album)
	}
	if len(artists) > 0 {
		g.Artist = displayTitle(artists)
	}
	switch {
	case a.kind == KindAlbum && g.Artist == "":
		g.Title = displayTitle(bare)
	case a.kind == KindAlbum:
		var spellings []string
		for i := range artists {
			spellings = append(spellings, artists[i]+" - "+albums[i])
		}
		g.Title = displayTitle(spellings)
		g.Artist, _, _ = strings.Cut(g.Title, " - ")
	case a.various:
		g.Artist = VariousArtists
		g.Title = VariousArtists + ": " + displayTitle(albums)
	case g.Artist != "":
		g.Title = g.Artist + ": " + DiscographyWord
	default:
		g.Title = displayTitle(mapStrings(bare, withoutCollectionWords)) + ": " + DiscographyWord
	}
}

// Words of collection titles.
const (
	// VariousArtists is the artist of a compilation of several artists.
	VariousArtists = "Various Artists"
	// DiscographyWord follows the artist in a collection's title.
	DiscographyWord = "discography"
	// collectionKeyWord ends the key of every collection group.
	collectionKeyWord = "collection"
)

func mapStrings(s []string, f func(string) string) []string {
	out := make([]string, len(s))
	for i := range s {
		out[i] = f(s[i])
	}
	return out
}

// compareEntries ranks releases within a group: score, then seeders, then
// smaller known size, then name, then identity.
func compareEntries(a, b *entry) int {
	sizeKey := func(s int64) int64 {
		if s <= 0 {
			return 1<<63 - 1
		}
		return s
	}
	return cmp.Or(
		cmp.Compare(b.rel.Score, a.rel.Score),
		cmp.Compare(b.rel.Seeders, a.rel.Seeders),
		cmp.Compare(sizeKey(a.rel.Size), sizeKey(b.rel.Size)),
		cmp.Compare(a.rel.Title, b.rel.Title),
		cmp.Compare(a.key, b.key),
	)
}

// displayTitle picks the spelling shown for a group: a well-cased one
// (mixed upper and lower case) over one in a single case, then the most
// common, then the one with more non-ASCII letters, as names lose their
// diacritics more often than they gain them, then the smallest.
func displayTitle(spellings []string) string {
	counts := map[string]int{}
	for _, s := range spellings {
		counts[s]++
	}
	return slices.MinFunc(slices.Sorted(maps.Keys(counts)), func(a, b string) int {
		return cmp.Or(
			boolCompare(wellCased(b), wellCased(a)),
			cmp.Compare(counts[b], counts[a]),
			cmp.Compare(nonASCII(b), nonASCII(a)),
			cmp.Compare(a, b),
		)
	})
}

func nonASCII(s string) int {
	n := 0
	for _, r := range s {
		if r > unicode.MaxASCII && unicode.IsLetter(r) {
			n++
		}
	}
	return n
}

func wellCased(s string) bool {
	var upper, lower bool
	for _, r := range s {
		upper = upper || unicode.IsUpper(r)
		lower = lower || unicode.IsLower(r)
	}
	return upper && lower
}

// mostCommonYear returns the most frequent year, the earliest on a tie, or
// 0 for none.
func mostCommonYear(years []int) int {
	counts := map[int]int{}
	best := 0
	for _, y := range years {
		counts[y]++
	}
	for y, n := range counts {
		if best == 0 || n > counts[best] || n == counts[best] && y < best {
			best = y
		}
	}
	return best
}

// rankGroups drops groups that match neither the wanted title nor one of
// its alternatives, and those kind does not fit, and orders the rest.
func rankGroups(groups []Group, q Query, kind config.SearchKind) []Group {
	type wantedTitle struct{ words, significant []string }
	var titles []wantedTitle
	for _, t := range append([]string{q.Title}, q.Alternatives...) {
		if words := titleWords(t); len(words) > 0 {
			titles = append(titles, wantedTitle{words, SignificantWords(t)})
		}
	}
	matches := func(words []string) bool {
		if len(titles) == 0 || len(titleWords(q.Title)) == 0 {
			return true
		}
		return slices.ContainsFunc(titles, func(t wantedTitle) bool {
			return slices.ContainsFunc(words, func(w string) bool { return slices.Contains(t.significant, w) })
		})
	}
	similarity := func(g *Group, words []string) float64 {
		best := 0.0
		for _, t := range titles {
			want := t.words
			if g.Kind == KindCollection {
				want = slices.DeleteFunc(slices.Clone(want), func(w string) bool { return collectionWords[w] })
			}
			for _, candidate := range comparedWords(g, words) {
				best = max(best, dice(want, candidate))
			}
		}
		return best
	}
	collectionsFirst := wantsCollection(titleWords(q.Title))
	tier := func(g *Group) int {
		switch {
		case g.Kind == KindOther:
			return 2
		case g.Kind == KindCollection && !collectionsFirst:
			return 1
		}
		return 0
	}

	type ranked struct {
		g       Group
		tier    int
		dice    float64
		agree   int
		seeders int
	}
	var out []ranked
	for i := range groups {
		g := groups[i]
		if !kindFits(g.Kind, kind) {
			continue
		}
		if g.Kind == KindOther {
			g.Releases = slices.DeleteFunc(g.Releases, func(r Release) bool { return !matches(titleWords(r.Title)) })
			if len(g.Releases) == 0 {
				continue
			}
			out = append(out, ranked{g: g, tier: tier(&g)})
			continue
		}
		words := groupWords(g.Key)
		if !matches(words) {
			continue
		}
		out = append(out, ranked{
			g: g, tier: tier(&g), dice: similarity(&g, words), agree: agreement(&g, q), seeders: totalSeeders(g.Releases),
		})
	}
	slices.SortFunc(out, func(a, b ranked) int {
		return cmp.Or(
			cmp.Compare(a.tier, b.tier),
			cmp.Compare(b.dice, a.dice),
			cmp.Compare(b.agree, a.agree),
			cmp.Compare(b.seeders, a.seeders),
			cmp.Compare(a.g.Key, b.g.Key),
		)
	})
	result := make([]Group, len(out))
	for i := range out {
		result[i] = out[i].g
	}
	return result
}

// kindFits reports whether a group of kind k belongs in a search of the
// given kind.
func kindFits(k Kind, kind config.SearchKind) bool {
	switch kind {
	case config.SearchVideo:
		return k.IsVideo()
	case config.SearchMusic:
		return k.IsMusic()
	case config.SearchAll:
	}
	return true
}

// groupTitle returns the normalised title embedded in a group key.
func groupTitle(key string) string {
	parts := strings.SplitN(key, "|", 3)
	if len(parts) < 2 {
		return ""
	}
	return parts[1]
}

// groupWords returns the normalised title words embedded in a group key.
// A collection's key ends with collectionKeyWord, which is left out.
func groupWords(key string) []string {
	words := strings.Fields(groupTitle(key))
	if strings.HasPrefix(key, "collection|") && len(words) > 0 && words[len(words)-1] == collectionKeyWord {
		words = words[:len(words)-1]
	}
	return words
}

// comparedWords returns the word lists of a group that the query is
// compared with: the title words, and for an album also the album title
// without the artist.
func comparedWords(g *Group, words []string) [][]string {
	out := [][]string{words}
	if g.Kind != KindAlbum || g.Artist == "" {
		return out
	}
	artist := titleWords(g.Artist)
	if len(artist) < len(words) && slices.Equal(words[:len(artist)], artist) {
		out = append(out, words[len(artist):])
	}
	return out
}

// dice is the Dice coefficient of two word sets: 1 for the same words, 0
// for none in common.
func dice(a, b []string) float64 {
	setA, setB := wordSet(a), wordSet(b)
	if len(setA)+len(setB) == 0 {
		return 0
	}
	common := 0
	for w := range setA {
		if setB[w] {
			common++
		}
	}
	return 2 * float64(common) / float64(len(setA)+len(setB))
}

func wordSet(words []string) map[string]bool {
	s := make(map[string]bool, len(words))
	for _, w := range words {
		s[w] = true
	}
	return s
}

// agreement scores how well a group fits the query's year, season and
// episode: the exact episode or season asked for scores 3, a season pack
// holding the episode asked for 2, another episode of the season asked for
// 1, and a matching year adds 1.
func agreement(g *Group, q Query) int {
	n := 0
	if q.Year > 0 && g.Year == q.Year {
		n++
	}
	if q.Season == 0 {
		return n
	}
	if g.Season != q.Season {
		return n
	}
	switch {
	case g.Kind == KindEpisode && q.Episode > 0 && g.Episode == q.Episode,
		g.Kind == KindSeasonPack && q.Episode == 0:
		n += 3
	case g.Kind == KindSeasonPack:
		n += 2
	case g.Kind == KindEpisode:
		n++
	}
	return n
}

func totalSeeders(releases []Release) int {
	n := 0
	for i := range releases {
		n += max(releases[i].Seeders, 0)
	}
	return n
}
