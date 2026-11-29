# Title sources

A film or series is often known under several titles. A Polish user may type `noc żywych trupów`, while torrents of that film are named `Night.of.the.Living.Dead.1968.1080p…`. To find them, torremancer asks a few public catalogues which other titles the work has, and then searches every site under those titles too. There is no machine translation: every other title comes from a catalogue.

Each catalogue is described by one YAML file, called a *title source* definition. The format is close to the [indexer definition format](indexers.md): the same request, row and field rules, with different fields. The definitions that ship with torremancer are built into the binary. You can add your own, replace a built-in one, or turn one off, without rebuilding anything.

- [How a lookup works](#how-a-lookup-works)
- [Which titles are used](#which-titles-are-used)
- [Where definitions live](#where-definitions-live)
- [Format reference](#format-reference)
- [Commands](#commands)
- [Worked example: adding your own source](#worked-example-adding-your-own-source)

## How a lookup works

1. When you search, the query goes to every torrent site at once, as typed.
2. At the same time, the title part of the query (without year, season, episode or quality words) is sent to every enabled title source. All sources are asked at once, and the whole lookup has 2.5 seconds; a source that has not answered by then counts as failed.
3. Each source answers with rows: works it knows, each with one or more titles. The rules in [Which titles are used](#which-titles-are-used) decide which titles become *alternatives*. A lookup keeps at most 3 alternatives.
4. Every site is searched once more per alternative, with the title replaced and everything else kept: `Noc żywych trupów 1968 1080p` is also searched as `Night of the Living Dead 1968 1080p`. Sites that can only search by IMDb id are not searched again, but they use the IMDb id of an alternative when the query's own title has none.
5. Results are grouped and ranked as usual. Groups whose title matches an alternative count as matching the query.

A source that fails, times out or refuses the request ("too many requests") is reported in the help overlay (`?`) and by the commands below. It never makes the search fail.

Some sources are asked once per language. The languages are the ones in `subtitles.languages` in `config.toml`, reduced to the language part (`pt-br` becomes `pt`). With no language left after `skip_languages`, such a source is not asked.

Answers are saved in `titles-cache.json` in the data folder (`~/.local/share/torremancer/`): an answer with alternatives for 30 days, an answer without any for 1 day. An answer is not saved when it found nothing and some source failed. A saved answer belongs to the set of enabled title sources it came from: adding, removing, editing, turning on or turning off a source starts afresh, and the answers of the earlier set are removed the next time the file is written. A damaged cache file is ignored and replaced.

The lookup sends the title you typed to each enabled catalogue. Turn off a source, as described below, if you do not want that.

## Which titles are used

Titles are compared in a simplified form: lowercase, without accents and marks (`ł` counts as `l`), with punctuation and repeated spaces removed. So `Noc żywych trupów`, `noc zywych trupow` and `NOC ŻYWYCH TRUPÓW!` are the same title.

For each source:

1. A title equal to the query's title is never an alternative. Its IMDb id is still used for sites that search by IMDb id.
2. A source that reports which title it matched (it has a `matched` field) is *verified* for a row when one of the matched titles equals the query's title. Such rows count wherever they are in the answer. Rows whose matched titles do not include the query's title are ignored.
3. A source that does not report what it matched (no `matched` field) only ranks its answers. Only its first row counts, and only when its title shares no significant word with the query's title. Small words such as `the`, `a` and `of` do not count. So `nine inch nails` does not become `Nine Inch Nails: The Slip`, and `ubuntu 24.04` does not become `Ubuntu 14.04: Everyday Usage`.
4. When the query names a year, a row with a known year must be within one year of it.

Across sources, titles that are the same in the simplified form are merged into one alternative, which keeps the IMDb id, year and kind from whichever source had them. Then:

5. If any alternative is verified, only verified alternatives are kept.
6. Otherwise, an alternative must come from at least two sources. A source asked in several languages counts once.
7. If an alternative comes from two or more sources, alternatives that come from only one source are dropped. They are usually other works that share the translated title, such as the novel a film is based on.
8. The rest are kept in the order of the first source that gave them (see `order`), at most 3.

When the query names a season or an episode, alternatives whose kind is known and is not `tv` or `anime` are not searched.

## Where definitions live

| Source | Location |
|---|---|
| Built-in | Inside the binary (`internal/titles/definitions/*.yaml` in the source tree). |
| Yours | `~/.config/torremancer/titles/*.yaml` (or `*.yml`). If `XDG_CONFIG_HOME` is set, the folder is `$XDG_CONFIG_HOME/torremancer/titles/`. With `--config <file>`, it is the `titles` folder next to that file. |

These are built in:

| Id | Catalogue | Asked | Reports its match |
|---|---|---|---|
| `imdb` | IMDb title suggestions | once | no |
| `cinemeta-movies` | Cinemeta films (built from IMDb data) | once | no |
| `cinemeta-series` | Cinemeta series | once | no |
| `wikidata` | Wikidata entity search | per language, not English | yes |
| `wikipedia` | Wikipedia of each language, via its links to the English Wikipedia | per language, not English | yes |
| `kitsu` | Kitsu anime catalogue; **off**, see below | once | yes |

Built-in definitions load first, then yours. A file of yours with the same `id` as a built-in definition replaces it completely. To turn a source off, copy its definition into your folder and add `enabled: false`.

`kitsu` is built in but off, because Kitsu takes several seconds to answer, longer than a lookup waits. To turn it on, copy its definition from the source tree, `internal/titles/definitions/kitsu.yaml`, to `~/.config/torremancer/titles/kitsu.yaml` and change `enabled: false` to `enabled: true`. From a clone of the repository:

```sh
mkdir -p ~/.config/torremancer/titles
sed 's/^enabled: false$/enabled: true/' internal/titles/definitions/kitsu.yaml > ~/.config/torremancer/titles/kitsu.yaml
```

Expect it to report `no answer within 2.5s` on slow days; anime titles then come only from the other sources.

Every definition is checked when it loads. If one of your files has a mistake, torremancer skips that file, keeps running, and reports the file name and the problem: in the status bar of the terminal interface, and on the error output of the `titles` commands.

Wikimedia (Wikidata and Wikipedia) limits how many requests an anonymous program may send. When it refuses, the help overlay shows `rate limited by the site` for that source, and the lookup goes on with the others.

## Format reference

A complete definition, with every key:

```yaml
id: wikipedia               # required; lowercase letters, digits and dashes
name: Wikipedia             # required
kind: json                  # required; json | rss | html
enabled: true               # optional; default true
order: 40                   # optional; default 100; lower comes first
base_urls:                  # required; mirrors, tried in order
  - "https://{{lang}}.wikipedia.org"
skip_languages: [en]        # optional; languages not to ask in
search:
  method: GET               # optional; GET (default) or POST
  path: /w/api.php          # required
  query: {action: query, gsrsearch: "{{query}}"}   # optional
  # body: '{"q": "{{query}}"}'                      # optional; needs POST
results:
  rows: query.pages         # where the rows are
  skip_if: {field: kind, equals: other}             # optional
  fields:
    title:   {from: langlinks.0.title}               # required
    matched: {from: "[title,redirects.#.title]"}     # optional
    year:    {from: year}                            # optional
    kind:    {from: type, map: {film: movies}}       # optional
    imdb_id: {from: imdb}                            # optional
    rank:    {from: index}                           # optional
test:
  query: Nosferatu – symfonia grozy   # required
  language: pl                        # required when {{lang}} is used
  expect: Nosferatu                   # required
```

Unknown keys are errors.

`base_urls`, `search` and `results` (`rows`, `expand`, `skip_if`) mean the same as in an [indexer definition](indexers.md#format-reference), and the field rules (`from`, `attr`, `template`, `regex`, `in`, `map`, `default`) work as described in [Field rules](indexers.md#field-rules), including the removal of terminal control characters and the repair of garbled text. `parse` is not used here. The text below covers only what differs.

### Top-level keys

| Key | Meaning |
|---|---|
| `order` | Decides which source's alternatives come first when several are equally trusted, and whose spelling of a merged title is shown. Lower comes first; ties are broken by `id`. The built-in sources use 10 to 50. |
| `skip_languages` | For a definition that uses `{{lang}}`: languages it is not asked in, as two- or three-letter lowercase codes. The built-in Wikimedia sources skip `en`, because searching English for the English title only finds the title already typed. |
| `test` | `query` is a title the source knows under another title, `expect` is that other title, and `language` is the language to ask in (only, and always, for definitions that use `{{lang}}`). `titles check` uses them. |

### Placeholders

| Placeholder | Replaced by | Allowed in |
|---|---|---|
| `{{query}}` | The title part of the search, as typed. | `search.path`, `search.query` values, `search.body` |
| `{{lang}}` | One language code from `subtitles.languages`. | the same, and `base_urls`, including the host name |

A definition that uses `{{lang}}` anywhere is asked once per language. The value is always two or three lowercase letters; anything else is never sent. Escaping is the same as for indexer placeholders; in `base_urls` the code is put in as it is.

### Fields

| Field | Meaning |
|---|---|
| `title` | The title to search under. Required; a row without one is dropped. It may give several values (see below); each is a separate title. |
| `matched` | The titles the catalogue matched the query against, such as the label in the query's language and its aliases. May give several values. A source with this field is a *verified* source; see [Which titles are used](#which-titles-are-used). |
| `year` | The year of the work. The first four-digit year in the value is used, so `2017-2021` and `2001-07-20` both work. |
| `kind` | The kind of work, as one of the indexer categories: `movies`, `tv`, `anime`, `music`, `books`, `software`, `games`, `adult`, `other`. Use `map` to translate the catalogue's own words. When a definition has a `kind` field, rows for which it gives no valid category are dropped; use `default` to keep them. |
| `imdb_id` | The IMDb id, `tt` followed by digits. Used by sites that search by IMDb id. |
| `rank` | A number giving the catalogue's ranking of the row, for answers whose rows come in no particular order. Rows are considered from the lowest rank up; rows without a rank come last. |

**Several values per field.** A rule's `from` may find more than one value: for `json`, an array (nested arrays are flattened, so a [gjson multipath](https://github.com/tidwall/gjson/blob/master/SYNTAX.md#multipaths) such as `[match.text,aliases]` gives the matched label and every alias); for `html` and `rss`, every matching element. `regex`, `map` and `default` apply to each value. Empty values and repeats are left out. `title` and `matched` use every value; the other fields use the first.

**Notes in brackets.** Wikipedia titles carry a note when several articles share a name, such as `Noc żywych trupów (film 1968)`. Remove it with a `regex` such as `'^(.+?)(?: \([^()]*\))?$'`.

## Commands

### `torremancer titles list`

Lists every title source: its id and name, whether it is enabled, whether it is asked per language (with the languages it would be asked in from your configuration), and whether it is built in (`embedded`) or yours (`user`).

### `torremancer titles check [id...]`

Runs the test query of each enabled definition against the live catalogue, or of the ids named, including disabled ones, and prints one line per source:

```
SOURCE           LANGUAGE  QUERY                       ROWS  TITLES FOUND              TIME   ERROR
imdb             -         noc żywych trupów           8     Night of the Living Dead  100ms
wikipedia        pl        Nosferatu – symfonia grozy  5     Nosferatu                 350ms
```

`TITLES FOUND` lists the titles this source alone accepts for the test query. It applies the rules for one source (1 to 4 above), not the rules that compare sources. The command exits with status 1 if any source failed or did not give its `test.expect` title. It contacts the real catalogues, without the cache.

### `torremancer titles lookup <query>`

Runs the whole lookup for a query, as a search would, and prints every alternative with its year, kind, IMDb id, whether it was verified (`matched`) or only ranked first (`first match`), and which sources gave it. It then prints each source's outcome: rows in the answer, titles kept, time taken, and the error, if any. It does not read the cache, but it saves its answer there. Use it to see what your own definition contributes next to the others.

```sh
torremancer titles lookup "noc żywych trupów 1968"
```

## Worked example: adding your own source

Suppose a film catalogue at `https://films.example` answers `GET /api/search?q=<title>` with:

```json
{"results": [
  {"original": "Night of the Living Dead", "local": "Noc żywych trupów", "other_names": ["Noc umarłych"],
   "released": "1968-10-01", "type": "feature", "imdb": "tt0063350"}
]}
```

The answer says which local title it matched, so the source can be verified. Save this as `~/.config/torremancer/titles/films-example.yaml`:

```yaml
id: films-example
name: Films Example
kind: json
order: 35
base_urls: [https://films.example]
search:
  path: /api/search
  query: {q: "{{query}}"}
results:
  rows: results
  fields:
    title: {from: original}
    matched: {from: "[local,other_names]"}
    year: {from: released}
    kind: {from: type, map: {feature: movies, series: tv}}
    imdb_id: {from: imdb}
test: {query: noc żywych trupów, expect: Night of the Living Dead}
```

Then:

1. `torremancer titles list` shows `films-example` with source `user`. If the file has a mistake, the error output names the file and the problem.
2. `torremancer titles check films-example` runs the test query and should list `Night of the Living Dead` under `TITLES FOUND`.
3. `torremancer titles lookup "noc żywych trupów"` shows `films-example` among the sources of `Night of the Living Dead`.

If the catalogue has one site per language, such as `https://pl.films.example`, write `base_urls: ["https://{{lang}}.films.example"]` and add `language: pl` to `test`.
