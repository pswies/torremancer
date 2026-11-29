# Indexer definitions

An *indexer* is a torrent site that torremancer searches. Each indexer is described by one YAML file, called a *definition*. The definition says where to send a search and how to read the answer. One generic engine runs every definition; there is no site-specific code.

The definitions that ship with torremancer are built into the binary. You can add your own, or replace a built-in one, without rebuilding anything.

- [Where definitions live](#where-definitions-live)
- [Format reference](#format-reference)
- [Field rules](#field-rules)
- [Placeholders](#placeholders)
- [Worked examples](#worked-examples)
- [Adding your own definition](#adding-your-own-definition)
- [Testing a definition with `indexers check`](#testing-a-definition-with-indexers-check)

## Where definitions live

| Source | Location |
|---|---|
| Built-in | Inside the binary (`internal/indexer/definitions/*.yaml` in the source tree). |
| Yours | `~/.config/torremancer/indexers/*.yaml` (or `*.yml`). If `XDG_CONFIG_HOME` is set, the folder is `$XDG_CONFIG_HOME/torremancer/indexers/`. With `--config <file>`, it is the `indexers` folder next to that file. |

Built-in definitions load first, then yours. A file of yours with the same `id` as a built-in definition replaces it completely.

Every definition is checked when it loads. If one of your files has a mistake, torremancer skips that file, keeps running, and reports the file name and the problem: in the status bar of the terminal interface, and on the error output of `torremancer indexers list` and `indexers check`.

## Format reference

A complete definition, with every key:

```yaml
id: apibay                  # required; lowercase letters, digits and dashes
name: The Pirate Bay        # required; shown in the interface
kind: json                  # required; json | rss | html
categories: [movies, tv, music, books, software, games, other]   # required
content: general            # required in built-in definitions, optional in yours; open | general
adult: false                # optional; true = the whole site is adult-only
enabled: true               # optional; default true
base_urls:                  # required; mirrors, tried in order
  - https://apibay.org
search:
  method: GET               # optional; GET (default) or POST
  path: /q.php              # required; added to the base URL, may carry "?a=b"
  query: {q: "{{query}}", cat: "0"}   # optional; query-string parameters
  # body: '{"query": "{{query}}"}'    # optional; JSON body, needs method POST
  # requires: imdb_id                 # optional; see below
  # client_filter: true               # optional; see below
results:
  rows: "@this"             # where the result rows are; see below
  # expand: torrents        # optional, json only; see below
  skip_if: {field: infohash, equals: "0000000000000000000000000000000000000000"}
  fields:                   # required; see "Field rules"
    title:     {from: name}
    infohash:  {from: info_hash}
    size:      {from: size, parse: bytes}
    seeders:   {from: seeders, parse: int}
    leechers:  {from: leechers, parse: int}
    published: {from: added, parse: unix}
    category:  {from: category, map: {"205": tv, "2*": movies, "5*": adult}, default: other}
    imdb_id:   {from: imdb}
    trusted:   {from: status, in: [vip, trusted]}
# detail:                   # optional; see below
#   kind: html
#   fields: {magnet: {from: "a[href^='magnet:']", attr: href}}
test:
  query: sintel             # required; used by "indexers check"
  # imdb_id: tt1748166      # required when search.requires is imdb_id
```

Unknown keys are errors, so a misspelt key is reported instead of silently ignored.

### Top-level keys

| Key | Meaning |
|---|---|
| `id` | Unique name of the indexer. Used in `search.disabled_indexers` in `config.toml` and on the command line. |
| `name` | Human-readable name. |
| `kind` | The response format: `json` (an API), `rss` (an RSS or other XML feed), or `html` (a web page read with CSS selectors). |
| `categories` | What the site carries. Allowed values: `movies`, `tv`, `anime`, `music`, `books`, `software`, `games`, `adult`, `other`. When the definition lists exactly one category, results without a `category` field get that one; otherwise they get `other`. The list also decides which searches ask the site; see [Categories](#categories). |
| `content` | What kind of site it is: `open` for a site that lists only openly licensed works, `general` for a general torrent site, which also lists copyrighted material. Every built-in definition sets it; see [Content: open and general sites](#content-open-and-general-sites). In a definition of your own it is optional and only shown, in `indexers list`, the API and MCP. |
| `adult` | `true` when the whole site is adult-only. Such indexers do not run unless `search.show_adult = true` in `config.toml`. |
| `enabled` | `false` keeps the definition loaded (it appears in `indexers list`) but out of searches. |
| `base_urls` | One or more mirrors of the site. Only `http` and `https` are accepted, with no query string. A trailing `/` is removed. If a mirror fails (network error, error status, or an answer that cannot be read as the expected `kind`), the next one is tried. Each mirror gets an equal share of the time the indexer has left, so a mirror that does not answer still leaves time for the others. |

### Content: open and general sites

The built-in definitions are classified as follows:

- `open`: `academictorrents`, `fosstorrents`, `internet-archive`, `linuxtracker`. They are always searched.
- `general`: `apibay`, `bitsearch`, `eztv`, `kickasstorrents`, `knaben`, `limetorrents`, `nyaa`, `rutor`, `subsplease`, `tokyotosho`, `torrentdownloads`, `torrentgalaxy`, `torrents-csv`, `yts`. They are searched only while `search.general_sites = "on"` in `config.toml`; see [General torrent sites](guide.md#general-torrent-sites) in the user guide.

A definition of your own is your own choice and is always searched, whatever its `content` says, also when it replaces a built-in general site. `search.disabled_indexers` still leaves out any site it names.

### Categories

A definition's categories matter twice: once for the site as a whole, and once for each result.

- **Which searches ask the site.** A search has a kind, `all`, `video` or `music` (see `search.kind` in the [user guide](guide.md#searching-music)). A `video` search asks only the sites whose `categories` list `movies`, `tv`, `anime` or `other`; a `music` search asks only those that list `music` or `other`; an `all` search asks every enabled site. A definition that lists `other` describes a site that lists every kind of content, such as an index of every torrent, and is asked for every kind. A site left out is reported as skipped, such as `skipped: lists no music`. So a site that carries music must list `music` or `other`, or music searches never reach it.
- **How a result is read.** The category of each result, from its `category` field or from the definition's single category, helps tell films, TV and music apart. A result filed under `music` by every site that lists it, or under `music` and `other`, is read as an album or a collection even when its name is unclear. A result filed under `other`, or without a category, is read from its name alone, so a site that can tell its categories apart should map them with a `category` rule rather than leave every result as `other`.

A definition cannot pass a category to the site in its search request; the search is the same for every kind, and only the results are sorted by kind.

### `search`

| Key | Meaning |
|---|---|
| `method` | `GET` (default) or `POST`. |
| `path` | Added to the base URL. It may include a query string after `?`. |
| `query` | Query-string parameters, as a map. They are added after any query string in `path`. |
| `body` | A JSON request body, sent with `Content-Type: application/json`. Needs `method: POST`. It must be valid JSON once the placeholders are filled in. |
| `requires` | `imdb_id` for sites that can only search by IMDb id. Torremancer looks the id up from the query's title and year. If it cannot find one, the indexer is skipped for that search, and the status bar shows `skipped: no IMDb id` (this is not an error). |
| `client_filter` | `true` for feeds that cannot search, such as a "latest torrents" feed. Torremancer downloads the feed and keeps only rows whose title contains every word of the query, ignoring case and punctuation. |

### `results`

| Key | Meaning |
|---|---|
| `rows` | Where the result rows are. For `json`: a [gjson path](https://github.com/tidwall/gjson/blob/master/SYNTAX.md) to an array (`@this` is the whole response; `@values` turns an object's values into rows). For `html`: a CSS selector that matches one element per row. For `rss`: the name of the row element; it defaults to `item` and can be left out. A feed answer with no such element counts as zero results, not an error, as long as it is recognisably a feed: it has an opening or closing `rss`, `channel`, `feed` or `rdf:RDF` tag (for example a bare `</channel></rss>`). Anything else, such as an empty body or an HTML error page, is an error, and the next mirror is tried. |
| `expand` | `json` only. A path inside each row to an array. Every element of that array becomes its own result. Use this when one entry holds several torrents, such as one movie in several qualities. Inside an expanded row, `from: parent.<path>` reads from the outer entry. |
| `skip_if` | `{field: <name>, equals: <value>}`. Rows whose field has this final value (compared without regard to case) are left out silently. Use it for placeholder rows such as "No results returned". |
| `fields` | How to read each field of a result. See [Field rules](#field-rules). |

A result needs a `title`, and at least one of `infohash`, `magnet` or `torrent_url`, or a `details_url` together with a `detail` step. Rows that lack these are dropped and counted; `indexers check` reports the count.

### `detail`

Some sites list results without a magnet link or hash and only show them on each torrent's own page. For those, add a `detail` step. The page at the result's `details_url` is fetched only when you pick that result to download, never during the search.

| Key | Meaning |
|---|---|
| `kind` | The format of the details page: `html` (default), `json` or `rss`. |
| `fields` | Field rules applied to the whole page. They fill in only fields the result does not have yet. They must include at least one of `infohash`, `magnet` or `torrent_url`. |

### `test`

| Key | Meaning |
|---|---|
| `query` | A search that should return results on this site. `indexers check` runs it. |
| `imdb_id` | The IMDb id that goes with `query`, for definitions with `requires: imdb_id`. |

## Field rules

`results.fields` and `detail.fields` map a field name to a *rule*. These are the field names a result has:

| Field | Meaning | Value after reading |
|---|---|---|
| `title` | The release name. | Text. |
| `infohash` | The torrent's v1 info-hash. | 40 hex digits or 32 base32 characters, either case; stored as lowercase hex. Anything else is ignored. |
| `magnet` | A magnet link. | Must start with `magnet:?`. |
| `torrent_url` | A link to the `.torrent` file. | Relative links are resolved against the page address. Only `http` and `https` links are kept. |
| `details_url` | The torrent's page on the site. | As `torrent_url`. |
| `size` | Total size. | Bytes; see `parse`. 0 means unknown. |
| `seeders`, `leechers` | Swarm counts. | Whole numbers; commas are ignored. Unknown is shown as -1. |
| `published` | Upload date. | A time; see `parse`. |
| `category` | One of the category names above. | Use `map` to translate the site's own codes. Any other value is ignored. |
| `imdb_id` | IMDb id. | `tt1727587` or just the digits. |
| `trusted` | Whether the site vouches for the uploader. | `true`, `yes`, `1` or `on` mean yes; use `in` to turn a site's label into one of these. |

When only a magnet link is found, the info-hash is taken from it. When only an info-hash is found, a magnet link is built from it.

Any other name is a *helper field*: it is read like the others but is only there to be used in a `template`. A helper field that no template uses is reported as an unknown field, which catches typos.

### Rule keys

Each rule is applied in this order: `from` (with `attr`) or `template`, then `regex`, `in`, `map`, `default`, and finally `parse`.

| Key | Meaning |
|---|---|
| `from` | Where the value is, relative to the row. For `json`: a gjson path such as `name` or `files.0.size`; inside an expanded row, `parent.<path>` reads from the outer entry. For `html`: a CSS selector; the first match's text is used, with runs of whitespace reduced to one space. For `rss`: the name of a descendant element, written as it appears in the feed, including a namespace prefix such as `nyaa:infoHash`. |
| `attr` | `html` and `rss` only. Read this attribute of the element instead of its text, e.g. `{from: a.download, attr: href}` or `{from: enclosure, attr: url}`. |
| `template` | Build the value from other fields instead of reading it. `{{name}}` is replaced by the final value of field `name`, as is. A template cannot refer to another templated field. Example: `{template: "https://archive.org/download/{{id}}/{{id}}_archive.torrent"}` with a helper field `id: {from: identifier}`. |
| `regex` | A regular expression ([Go syntax](https://pkg.go.dev/regexp/syntax)) applied to the value. The first capture group becomes the value, or the whole match if there is no group. No match gives an empty value. |
| `in` | A list of words. The value becomes `true` if it equals one of them (ignoring case), `false` otherwise. |
| `map` | Translates the value. Keys are compared without regard to case. A key ending in `*` matches any value starting with the text before it, and a bare `*` matches anything. An exact key wins over a `*` key, and a longer `*` key wins over a shorter one. A value with no matching key becomes empty, so `default` applies. |
| `default` | Used when the value is empty, or when there is no `from` or `template` at all, e.g. `trusted: {default: "true"}`. |
| `parse` | How to read `size`, `seeders`, `leechers` and `published`. See the table below. Other fields do not take `parse`. |

Every string read from a site has terminal control characters and escape sequences removed before anything else happens.

Some sites send text that was garbled on their side: UTF-8 read as Windows-1252 and encoded again, so `Синтел` arrives as `Ð¡Ð¸Ð½Ñ‚ÐµÐ»` and `─` as `â”€`. Torremancer repairs this in titles and helper fields, but never in links, hashes, magnet links or IMDb ids, or in helper fields used to build them. The repair applies only when the whole string decodes cleanly this way, so correct accented text such as `Fantômas` is never changed, and a string that is only partly garbled is left as it is.

### `parse` rules

| Rule | Fields | Reads |
|---|---|---|
| `int` | `size`, `seeders`, `leechers` | A whole number. Commas, spaces and underscores are ignored. |
| `bytes` | `size` | A number of bytes, read like `int`. |
| `human_size` | `size` | A number with an optional unit: `B`, `KB`, `MB`, `GB`, `TB`, `PB`, also as `KiB`, `MiB` and so on, or a bare letter such as `2.1G`. Both spellings mean powers of 1024, as torrent sites use them. Accepts `1,234.5 MB` and `1,5 GB`. |
| `unix` | `published` | Seconds since 1970; values above 10^12 are read as milliseconds. |
| `rfc1123` | `published` | The date form RSS feeds use: `Mon, 02 Jan 2006 15:04:05 -0700`, with a zone name such as `GMT` instead of the offset, a one-digit day, or no weekday. |
| `rfc3339` | `published` | `2006-01-02T15:04:05Z07:00`, with or without fractional seconds. Also `2006-01-02T15:04:05` and `2006-01-02 15:04:05`, read as UTC. |
| `layout:<layout>` | `published` | Any other form, given as a [Go time layout](https://pkg.go.dev/time#pkg-constants): the reference date `Mon Jan 2 15:04:05 MST 2006` written the way the site writes dates. For example, `layout:02/01/06 15:04` reads `25/08/14 10:30`. Times without a zone are read as UTC. |

Without `parse`, `size` is read as `int` and then `human_size`; `published` tries `rfc3339`, `rfc1123`, then `unix`. A value that cannot be read leaves the field unknown; the row is still kept.

## Placeholders

`search.path`, `search.query` values and `search.body` can contain these placeholders:

| Placeholder | Replaced by |
|---|---|
| `{{query}}` | The search text as typed, with surrounding spaces removed. |
| `{{imdb_id}}` | The IMDb id with its prefix, e.g. `tt1748166`. Empty when unknown. |
| `{{imdb_num}}` | The IMDb id without `tt`, e.g. `0903747`. Empty when unknown. |
| `{{limit}}` | The number of results wanted, 50 unless the caller asks for another number. |

This is plain text substitution; there is no template language and nothing is executed. Each value is escaped for where it appears:

| Where | Escaping | `big buck/bunny` becomes |
|---|---|---|
| In `path`, before `?` | Path segment | `big%20buck%2Fbunny` |
| In `path`, after `?` | Query string | `big+buck%2Fbunny` |
| In a `query` value | Query string | `big+buck%2Fbunny` |
| In `body` | Inside a JSON string | `big buck/bunny` (quotes and backslashes escaped) |

In `body`, put a placeholder inside quotes when it is text (`"{{query}}"`), and without quotes when it is a number (`{{limit}}`).

## Worked examples

### JSON: one result per torrent of each movie

The YTS API returns movies, each with a list of torrents in different qualities. `expand` makes one result per torrent, and `parent.` reads the movie's own fields. The title is assembled from helper fields.

```yaml
id: yts
name: YTS
kind: json
categories: [movies]
base_urls: [https://movies-api.accel.li, https://yts.pw]
search:
  path: /api/v2/list_movies.json
  query: {query_term: "{{query}}", limit: "{{limit}}", sort_by: seeds}
results:
  rows: data.movies
  expand: torrents
  fields:
    title: {template: "{{movie}} {{quality}} {{source}} {{codec}}-YTS"}
    movie: {from: parent.title_long}
    quality: {from: quality}
    source: {from: type, map: {bluray: BluRay, web: WEBRip}}
    codec: {from: video_codec}
    infohash: {from: hash}
    torrent_url: {from: url}
    details_url: {from: parent.url}
    size: {from: size_bytes, parse: bytes}
    seeders: {from: seeds, parse: int}
    leechers: {from: peers, parse: int}
    published: {from: date_uploaded_unix, parse: unix}
    imdb_id: {from: parent.imdb_code}
    trusted: {default: "true"}
test: {query: sintel}
```

A `POST` API works the same way, with the request in `body`:

```yaml
search:
  method: POST
  path: /v1
  body: '{"query": "{{query}}", "size": {{limit}}, "order_by": "seeders"}'
```

### RSS: a feed with namespaced elements

Nyaa's search feed carries the hash, seeders and size in elements with the `nyaa:` prefix. `rows` is left out because the rows are the `<item>` elements.

```yaml
id: nyaa
name: Nyaa
kind: rss
categories: [anime, music, books, tv, software, games, other]
base_urls: [https://nyaa.si]
search:
  path: "/?page=rss&q={{query}}&c=0_0&f=0"
results:
  fields:
    title: {from: title}
    infohash: {from: "nyaa:infoHash"}
    torrent_url: {from: link}
    details_url: {from: guid}
    size: {from: "nyaa:size", parse: human_size}
    seeders: {from: "nyaa:seeders", parse: int}
    leechers: {from: "nyaa:leechers", parse: int}
    published: {from: pubDate, parse: rfc1123}
    category: {from: "nyaa:categoryId", map: {"1_*": anime, "2_*": music, "3_*": books, "4_*": tv, "6_1": software, "6_2": games}, default: other}
    trusted: {from: "nyaa:trusted", in: ["yes"]}
test: {query: sintel}
```

When a feed has no search at all, point `path` at the feed and set `client_filter: true`. When a value sits inside other text, cut it out with `regex`, for example `size: {from: description, regex: 'Size: ([0-9.]+ [KMGT]i?B)', parse: human_size}`.

### HTML: a results table and a details page

Each result is a table row. The search page has no magnet link, so a `detail` step reads it from the torrent's own page when the result is picked.

```yaml
id: kickasstorrents
name: Kickass Torrents
kind: html
categories: [movies, tv, anime, music, books, software, games, adult, other]
base_urls: [https://kickasstorrents.to, https://katcr.to]
search:
  path: "/usearch/{{query}}/"
results:
  rows: "table.data tr:has(a.cellMainLink)"
  fields:
    title: {from: "a.cellMainLink"}
    details_url: {from: "a.cellMainLink", attr: href}
    size: {from: "td.nobr", parse: human_size}
    seeders: {from: "td.green", parse: int}
    leechers: {from: "td.red", parse: int}
    category:
      from: "div.markeredBlock span strong a"
      attr: href
      regex: "^/([a-z]+)/"
      map: {movies: movies, tv: tv, anime: anime, music: music, books: books, apps: software, games: games, xxx: adult}
      default: other
    trusted: {from: "i.ka-verify", attr: title, in: [Verified Uploader]}
detail:
  fields:
    magnet: {from: "a[href^='magnet:']", attr: href}
    infohash: {from: "span:contains('Torrent hash:')", regex: "([0-9A-Fa-f]{40})"}
test: {query: sintel}
```

CSS selectors follow the [cascadia](https://github.com/andybalholm/cascadia) dialect, which includes `:has()`, `:contains()` and `:nth-child()`.

## Adding your own definition

1. Find the address the site uses for a search. Your browser's developer tools (Network tab) show the request a search sends and what comes back. Prefer an API or RSS feed over an HTML page: they change less often.
2. Copy the built-in definition closest to your site from `internal/indexer/definitions/` in the source tree, or start from the [format reference](#format-reference).
3. Give it a new `id` (or an existing one, to replace that built-in definition), and save it as `~/.config/torremancer/indexers/<id>.yaml`.
4. Run `torremancer indexers list`. Your definition should appear with source `user`. If it has a mistake, the error output names the file and the problem.
5. Test it as described below.

To turn off an indexer without editing its file, add its `id` to `search.disabled_indexers` in `config.toml`.

Sites that need a login or show a browser challenge (such as a Cloudflare "checking your browser" page) cannot be used.

## Testing a definition with `indexers check`

```sh
torremancer indexers check            # every enabled definition
torremancer indexers check my-site    # only these ids, even if disabled
```

This runs the `test.query` of each enabled definition, or of the named ones even when disabled, against the live site, with the same 10-second limit a real search has, and prints one line per indexer:

```
INDEXER  MIRROR      RESULTS  HASH  MAGNET  SIZE  SEEDERS  TIME   ERROR
apibay   apibay.org  100      100   100     100   100      640ms
my-site  -           -        -     -       -     -        1.2s   all mirrors failed: a.example: ...; b.example: ...
```

| Column | Meaning |
|---|---|
| `MIRROR` | The base URL that answered. |
| `RESULTS` | Results kept after the field rules. |
| `HASH`, `MAGNET`, `SIZE`, `SEEDERS` | How many of those results have an info-hash, a magnet link, a size, and a seeder count. Low numbers point at a field rule that does not match. |
| `TIME` | How long the search took. |
| `ERROR` | Why the indexer failed. A search that returns no results also counts as a failure; the message then says how many rows were found, dropped (no title or no way to reach the torrent), skipped (`skip_if`) and filtered (`client_filter` or the result limit). |

The command exits with status 1 if any indexer failed. `indexers check` contacts the real sites, so run it by hand; it is not part of the automated tests.
