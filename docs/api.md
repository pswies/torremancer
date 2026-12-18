# Local HTTP API

While torremancer runs, other programs on your computer can control it over HTTP: search, download a clear match, manage downloads, fetch subtitles again, and read the status. The API sends and receives JSON over plain HTTP. It is off unless you turn it on.

- [Turning it on](#turning-it-on)
- [How it is protected](#how-it-is-protected)
- [Requests and errors](#requests-and-errors)
- [Endpoints](#endpoints)
- [How grab decides](#how-grab-decides)
- [MCP for language models](#mcp-for-language-models)

## Turning it on

There are two ways:

- **With the terminal interface.** Set `enabled = true` in the `[api]` section of the configuration file. The status bar then shows `API 127.0.0.1:42070`, and the help overlay (`?`) shows the address. When the API cannot start, for example because its port is taken, the interface starts anyway and the status bar says why the API is off.
- **Without the terminal interface.** Run `torremancer serve`. It runs the same download engine and the API until you stop it with `Ctrl+C`, `kill` or by closing the terminal; downloads pause and the download list is saved, as when you quit the interface. It writes one line per event (a download added, completed, paused, moved, removed, and so on) to its output and everything else to the log file. `torremancer serve --listen 127.0.0.1:8080` uses another address for that run. If the port is taken, `serve` exits with an error.

The interface and `serve` share one lock on the data folder, so only one of them runs at a time. With the interface, the API works on the same downloads you see: a download added over the API appears in the list within a second, and the reverse.

On a first run, when there is no configuration file yet, `serve` writes the default file with no subtitle languages and says so: subtitles are skipped until you fill in `subtitles.languages`.

```toml
[api]
enabled = false            # the terminal interface starts the API only when true
listen = "127.0.0.1:42070" # host:port; the host is an IP address or localhost
password = ""              # empty means no password; required when listen is not loopback
allowed_hosts = []         # other host names clients may use, such as ["host.docker.internal"]
allow_private_torrent_urls = false # true lets a torrent_url be fetched from this computer or your local network
```

The environment variable `TORREMANCER_API_PASSWORD` replaces `api.password`. It is never written into the file. Its former name, `TORRENT_AGENT_API_PASSWORD`, is read too when `TORREMANCER_API_PASSWORD` is unset or empty.

## How it is protected

By default the API listens on `127.0.0.1`, the loopback address, so only programs on the same computer can reach it. The rules below protect it from those programs and from web pages you open in a browser.

- **Password.** With `api.password` set, every request except `GET /api/v1/health` must carry it, either as `Authorization: Bearer <password>` or as the password of HTTP Basic authentication (`curl -u any:<password>`); the user name is ignored. The password is compared in a way that takes the same time whatever is sent, and it never appears in the log. After 5 wrong passwords from one address within a minute, that address gets `429 Too Many Requests` for a minute, even with the right password.
- **Other programs and users of this computer.** On a loopback address without a password, every program run by any user of this computer can use the API: search, download, and remove downloads with their files. Set a password if other people use this computer or if you run programs you do not trust.
- **Other computers.** If `listen` is not a loopback address (for example `0.0.0.0:42070`, which accepts connections from your network), a password is required. Without one, the API refuses to start and the message names `api.password`. There is no encryption (no HTTPS), so on a network anyone who can watch the traffic can read the password; use this only on a network you trust.
- **Web pages.** A web page could try to send requests to `127.0.0.1` from your browser. The API refuses them in four ways:
  - It sends no CORS headers (the headers that let a page read answers from another site), and it answers every `OPTIONS` request (the browser's question "may I send this?") with `403`.
  - The `Host` header must be the listen address, or `localhost`, `127.0.0.1` or `[::1]`, or a name listed in `api.allowed_hosts`, with the API's port. A page on a site whose name was made to point at your computer (an attack called DNS rebinding) sends its own site name and gets `403`. When the API listens on every address (`0.0.0.0`), any IP address with the port is accepted, but still no other name than `localhost` and the listed ones: clients on other computers must use the IP address, as in `http://192.168.1.5:42070/api/v1`, or a name you list, such as `allowed_hosts = ["nas.local"]` for `http://nas.local:42070`.
  - `api.allowed_hosts` holds bare host names, compared without regard to case: no `http://`, no port, no path and no `*`. List only names that you control, such as `host.docker.internal`, which Docker gives your computer inside a container.
  - A request with an `Origin` header (browsers add it to requests from pages) must name the same host and port as the `Host` header, or it gets `403`. A client that reaches the API under a name of `api.allowed_hosts` sends that name in both.
  - The body of a `POST` or `DELETE` request must be declared as `Content-Type: application/json`; anything else gets `415`. HTML forms cannot send that type.
- **Input.** Bodies are limited to 1 MB, and unknown fields are refused. Ids must be info-hashes (40 hexadecimal digits). Magnet links must carry an info-hash and are at most 8 KB long; torrent URLs must start with `http://` or `https://` and are at most 2 KB long, and the torrent file is fetched with the same size and time limits as one picked in the interface.
- **Torrent URLs reach only the public internet.** Torremancer fetches a `torrent_url` itself, so without a limit anyone who can use the API, or a language model driving the MCP tools, could make it send requests to services that are not reachable from outside: on this computer, on your local network, or on special addresses such as `169.254.169.254`, where cloud machines answer questions about themselves. So the torrent file is fetched only from public internet addresses. The check is made on the IP address each connection goes to, after the host name is resolved and after every redirect, and refuses: this computer (`127.0.0.0/8`, `::1`, `0.0.0.0`, `::`, `0.0.0.0/8`), private networks (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `fc00::/7`, and `100.64.0.0/10`, which carrier-grade NAT and Tailscale use), link-local addresses (`169.254.0.0/16`, `fe80::/10`), multicast addresses, and the reserved range `240.0.0.0/4` with the broadcast address `255.255.255.255`. An IPv6 address that wraps an IPv4 address (`::ffff:192.168.1.10`) is checked as that IPv4 address. These fetches go out directly, without any proxy set in the environment. A refused fetch answers `400` with the code `private_address`. To fetch torrent files from your own network, set `api.allow_private_torrent_urls = true`. Links found by a search (an `id`) are not checked, because an indexer you run yourself, such as Jackett or Prowlarr, gives links on your own network. In every case the answer is never passed back; the request only learns whether it was a torrent file. No request can choose where files are saved: downloads always go to `download_dir`.
- **Text from torrent sites** is cleaned of control characters and terminal escape sequences before it is sent, as in the interface.

## Requests and errors

All paths start with `/api/v1`. Every answer is JSON. In the examples, `$TA` holds the base address and `$AUTH` the password header:

```sh
TA=http://127.0.0.1:42070/api/v1
AUTH="Authorization: Bearer my-password"   # leave out -H "$AUTH" when no password is set
```

An error looks like this, with a status code that fits:

```json
{"error": {"code": "not_found", "message": "no download has this id"}}
```

| Status | Codes | When |
|---|---|---|
| `400` | `bad_request`, `invalid_json` | The input is wrong: an empty query, an unknown search `kind`, an id that is not an info-hash, an unknown field, more than one JSON object. |
| `400` | `private_address` | A `torrent_url`, or a redirect from it, leads to an address that is not on the public internet, and `api.allow_private_torrent_urls` is off. The message names the address, as in `torrent_url leads to 192.168.1.10, an address on a private network; set api.allow_private_torrent_urls to allow it`. |
| `401` | `unauthorized` | The password is missing or wrong. |
| `403` | `forbidden_host`, `forbidden_origin`, `preflight_refused` | The request looks like it comes from a web page; see above. |
| `404` | `not_found`, `unknown_result` | No such endpoint or download, or no recent search found a release with that id. |
| `409` | `already_present`, `not_complete`, `no_languages`, `no_video` | The download is already in the list (the answer carries its `id`), is not complete yet, no subtitle language is set, or the download has no video file to fetch subtitles for. |
| `413` | `body_too_large` | The body is larger than 1 MB. |
| `415` | `unsupported_media_type` | A body that is not declared as JSON. |
| `429` | `too_many_attempts` | Too many wrong passwords; `Retry-After` says how many seconds to wait. |
| `502` | `failed` | Adding failed at the other end, for example the torrent file could not be fetched. |
| `503` | `engine_unavailable` | The download engine has stopped. |
| `504` | `timeout` | The request took too long. |

Sizes are in bytes and speeds in bytes per second. A seeder or leecher count of `-1` means the site did not say.

A search or grab is given at most 27 seconds, so that its answer arrives before the server's 30-second limit for writing an answer. With the default `search.timeout` of 15 seconds this changes nothing; a longer search timeout is cut short over the API.

## Endpoints

### `GET /health`

Answers without a password, for checks that the server runs.

```sh
curl -s $TA/health
```

```json
{"ok": true}
```

### `GET /status`

The version, how long the server has run in seconds, the total download and upload speed, the number of downloads in each state, the free space where downloads are saved, whether traffic is bound to a network interface, the subtitle languages, and the all-time totals.

```sh
curl -s -H "$AUTH" $TA/status
```

```json
{
  "version": "v0.2.0",
  "uptime_seconds": 126,
  "download_rate": 60957.3,
  "upload_rate": 0,
  "downloads": {"total": 1, "by_state": {"downloading": 1}},
  "disk_free_bytes": 13476769792,
  "download_dir": "/home/me/Downloads/torremancer",
  "network": {"interface": "", "up": true, "degraded": false},
  "subtitles": {"configured": true, "languages": ["pl", "en"]},
  "totals": {"uploaded": 12400000000, "downloaded": 31000000000, "ratio": 0.4}
}
```

`totals` adds up the bytes every download sent (`uploaded`) and received (`downloaded`), across restarts and including downloads removed from the list since. Its `ratio` is `uploaded` divided by `downloaded`, and 0 before anything was received.

### `GET /config`

How torremancer is set up: the build, the files it uses, every setting in effect with where its value comes from, and the state of the running app. Nothing can be changed here. `torremancer config show --json` prints the same answer without `runtime`, and the terminal interface shows it on `c`.

```sh
curl -s -H "$AUTH" $TA/config
```

```json
{
  "application": {"version": "v0.4.0", "commit": "1a2b3c4", "built": "2026-03-01T12:00:00Z", "go": "go1.26.0",
                  "os": "darwin", "arch": "arm64", "uptime_seconds": 512},
  "files": {"config_file": "/Users/me/.config/torremancer/config.toml", "config_file_exists": true,
            "data_dir": "/Users/me/.local/share/torremancer", "log_file": "/Users/me/.local/share/torremancer/torremancer.log",
            "state_file": "/Users/me/.local/share/torremancer/state.json", "indexers_dir": "/Users/me/.config/torremancer/indexers",
            "titles_dir": "/Users/me/.config/torremancer/titles", "download_dir": "/Users/me/Downloads/torremancer",
            "download_dir_free_bytes": 44222881792},
  "settings": [
    {"key": "download_dir", "value": "/Users/me/Downloads/torremancer", "origin": "config file"},
    {"key": "search.timeout", "value": "15s", "origin": "default"},
    {"key": "quality.weights", "value": "changed", "changed": ["sources.cam"], "origin": "config file"},
    {"key": "torrent.max_active", "value": 3, "origin": "default"},
    {"key": "subtitles.languages", "value": ["pl", "en"], "origin": "config file"},
    {"key": "subtitles.opensubtitles.api_key", "secret": true, "set": true, "origin": "environment", "variable": "TORREMANCER_OPENSUBTITLES_API_KEY"},
    {"key": "api.listen", "value": "127.0.0.1:42070", "origin": "command line"},
    {"key": "api.password", "secret": true, "set": true, "origin": "config file"}
  ],
  "runtime": {
    "api": {"on": true, "address": "http://127.0.0.1:42070/api/v1", "password_required": true,
            "mcp_address": "http://127.0.0.1:42070/mcp"},
    "network": {"interface": "", "up": true, "degraded": false, "listen_port": 42069},
    "subtitles": {"on": true, "languages": ["pl", "en"], "providers": [
      {"id": "opensubtitles", "name": "OpenSubtitles.com", "available": true,
       "availability": "available without logging in, so with the smaller daily download limit"},
      {"id": "gestdown", "name": "Gestdown", "available": true, "availability": "available"}]},
    "search": {"engines_enabled": 12, "engines_total": 15, "title_sources_enabled": 3, "title_sources_total": 4,
               "load_problems": []},
    "downloads": {"total": 2, "by_state": {"downloading": 1, "seeding": 1}, "max_active": 3}
  }
}
```

- `settings` lists every key of `config.toml` in the file's order (shortened above). A value keeps its JSON type: string, number, boolean or list. Durations are strings such as `"15s"`. Paths are shown in full, without `~`.
- `origin` is `default`, `config file`, `environment` (one of the `TORREMANCER_…` variables) or `command line` (`serve --listen`).
- `variable`, present only when `origin` is `environment`, names the environment variable the value comes from: a `TORREMANCER_…` name, or its former `TORRENT_AGENT_…` name when only that one is set.
- `api.password` and the three `subtitles.opensubtitles` credentials have no `value`: `"secret": true` and `set` say only whether one is set. This holds with the right password too.
- `quality.weights` is `"default"` or `"changed"`; `changed` then lists the keys below `quality.weights` that differ from the defaults.
- `download_dir_free_bytes` is `null` when the free space cannot be read, such as before the folder exists.
- `runtime.api.off_reason` says why the API is off; it appears only in the terminal interface's report, since an API that is off does not answer. `runtime.network.listen_port` is the peer port in use, `0` while the network is down. `runtime.search.load_problems` lists your own definition files that were skipped because they could not be read or are invalid.

### `GET /indexers`

Every torrent site torremancer knows (an *indexer*), whether searches use it, and how it did in the most recent search, from the API or the interface. `last_search` is `null` for a site the last search did not ask.

```sh
curl -s -H "$AUTH" $TA/indexers
```

```json
{
  "last_query": "sintel 2010",
  "indexers": [
    {"id": "apibay", "name": "The Pirate Bay", "categories": ["movies", "tv", "music", "books", "software", "games", "other"],
     "content": "general", "enabled": true, "last_search": {"id": "apibay", "outcome": "ok", "results": 21}},
    {"id": "rutor", "name": "RuTor", "categories": ["movies", "tv", "anime", "music", "books", "software", "games", "other"],
     "content": "general", "enabled": true, "last_search": {"id": "rutor", "outcome": "failed", "results": 0, "reason": "timeout"}}
  ]
}
```

`content` is `open` for a site that lists only openly licensed works, `general` for a general torrent site, and empty for a definition of your own that does not say. `enabled` is `false` for a general site while `search.general_sites` is not `"on"`; see [General torrent sites](guide.md#general-torrent-sites). The API never changes that setting.

`outcome` is `ok`, `failed` or `skipped`, with the `reason` for the last two.

### `POST /search`

Runs a full search, as the interface does, including the search under other titles of the work (see [Searching by a translated title](guide.md#searching-by-a-translated-title)), and answers when it is finished. Body: `query`; `kind`, what to look for (see below); and `limit`, the largest number of groups to return (default 20, at most 100).

`kind` is one of:

| Kind | Sites asked | Groups returned |
|---|---|---|
| `all` | every enabled site | films, TV, albums, collections and "Other results" |
| `video` | the sites that list films, TV, anime or `other` | films and TV only |
| `music` | the sites that list music or `other` | albums and collections only |

Without `kind`, the search uses `search.kind` from the configuration file, `all` by default. Any other value answers `400`. A site left out because of the kind shows in `indexers` as `skipped`, with the reason. A `music` search reads only a year from the query, never a season or an episode, and does not look up other titles of the work.

```sh
curl -s -H "$AUTH" -H "Content-Type: application/json" -d '{"query": "sintel 2010", "limit": 3}' $TA/search
```

The groups come in rank order, the best match first. Each lists up to 20 of its releases, best first; `release_count` is the number before that cap, and `best: true` marks the recommended release (the `★` in the interface). `id` is the release's info-hash, which `POST /downloads` takes for 30 minutes; it is `null` for a release whose site gave no info-hash, which can be downloaded only through `grab` or the interface.

```json
{
  "query": "sintel 2010",
  "kind": "all",
  "other_titles": [],
  "groups": [
    {
      "title": "Sintel", "artist": "", "year": 2010, "kind": "movie", "season": 0, "episode": 0,
      "releases": [
        {"id": "210e1b11fb3b620dc04ba8598d02f3f10be68098", "name": "Sintel.2010.1080p.BluRay.DD5.1-aac.x264",
         "size": 1130210160, "seeders": 1, "leechers": 0, "resolution": "1080p", "source": "bluray", "codec": "x264",
         "format": "", "flags": [], "indexers": ["bitsearch"], "best": true},
        {"id": null, "name": "Sintel 2010 x264 DMRip 1080p mkv", "size": 1073741824, "seeders": 16, "leechers": 0,
         "resolution": "1080p", "source": "", "codec": "x264", "format": "", "flags": [], "indexers": ["torrentdownloads"], "best": false}
      ],
      "release_count": 107
    }
  ],
  "indexers": [{"id": "apibay", "outcome": "ok", "results": 21}, {"id": "rutor", "outcome": "failed", "results": 0, "reason": "timeout"}, "…"]
}
```

`kind` in the answer repeats the search kind used. A group's `kind` is `movie`, `episode`, `season_pack`, `album`, `collection` (a discography or a compilation) or `other`. For an album, `title` is "Artist - Album", such as `Nine Inch Nails - The Slip`, and `artist` names the artist; for a collection, `title` is `Nine Inch Nails: discography` or `Various Artists: <title>`. `artist` is an empty string for films and TV, and when no release names the artist. A release's `format` is the audio format of a music release, one of `flac`, `alac`, `ape`, `wav`, `mp3-320`, `mp3-v0`, `mp3`, `aac`, `ogg` and `opus`, or an empty string when the name gives none and for video. Music releases have empty `resolution`, `source` and `codec` unless their name gives one. `flags` can hold `cam`, `suspicious`, `trusted`, `no-seeders`, `proper`, `repack`, `3d` and `dubbed`.

### `POST /grab`

Searches and downloads the result, but only when the match is obvious; see [How grab decides](#how-grab-decides). Body: `query`; `kind`, as for `POST /search`; `mode`, `strict` (the default) or `best`; and `dry_run`, which decides without downloading. The answer's `kind` repeats the search kind used.

```sh
curl -s -H "$AUTH" -H "Content-Type: application/json" -d '{"query": "noc żywych trupów", "dry_run": true}' $TA/grab
```

```json
{
  "decision": "would_download",
  "reason": "one clear match",
  "kind": "all",
  "download": {"id": "9f323a36776e552e74026ba515c3bb2e995c40da", "name": "night.of.the.living.dead.1968.1080p.bluray.x264.mkv"},
  "chosen": {"id": "9f323a36776e552e74026ba515c3bb2e995c40da", "name": "night.of.the.living.dead.1968.1080p.bluray.x264.mkv",
             "size": 1288490189, "seeders": 497, "leechers": 58, "resolution": "1080p", "source": "bluray", "codec": "x264",
             "format": "", "flags": ["trusted"], "indexers": ["apibay", "bitsearch", "knaben", "limetorrents", "torrentgalaxy"], "best": true,
             "group": {"title": "Night of the Living Dead", "artist": "", "year": 1968, "kind": "movie", "season": 0, "episode": 0}},
  "candidates": [
    {"title": "Night of the Living Dead", "artist": "", "year": 1968, "kind": "movie", "season": 0, "episode": 0, "release": {"id": "9f323a36…", "name": "night.of.the.living.dead.1968.1080p.bluray.x264.mkv", "…": "…"}},
    {"title": "The Night Shift", "artist": "", "year": 2010, "kind": "movie", "season": 0, "episode": 0, "release": {"…": "…"}}
  ],
  "other_titles": ["Night of the Living Dead"],
  "indexers": [{"id": "apibay", "outcome": "ok", "results": 19}, "…"]
}
```

`decision` is one of:

| Decision | Meaning |
|---|---|
| `downloaded` | The release was added; `download` names it. |
| `already_present` | The release is already in the download list; nothing was added. |
| `would_download` | `dry_run` was set; this release would have been added. |
| `ambiguous` | The match is not clear. `reason` names the rule that failed, and `chosen` shows the group's recommended release. |
| `no_match` | No group has a recommended release. |

Every decision answers `200`. `candidates` lists the first five groups with the release each would give in the mode asked for (`null` when a group has none; `best` tells whether it is the recommended one), so a program can show a choice and add one by its `id`.

An ambiguous answer, for example:

```json
{"decision": "ambiguous",
 "reason": "more than one title matches: Night Harbor (2019) and Night Harbor (1987), Night Harbor season 1; name the year, season or episode to choose", "…": "…"}
```

### `GET /downloads`

Every download, in list order. At most `torrent.max_active` downloads run at once; the waiting ones start in this order. [`POST /downloads/{id}/move`](#post-downloadsidmove) changes it.

```sh
curl -s -H "$AUTH" $TA/downloads
```

```json
{
  "downloads": [
    {
      "id": "43f4001de4ab25d521c63684e2b69804193ed9d9",
      "name": "Sintel.2010.1080p.WEB.H264-CLASSiCALHD",
      "state": "downloading",
      "progress": 0.145,
      "size": 576700012, "completed": 83886080,
      "download_rate": 7798940.4, "upload_rate": 0,
      "connected_seeders": 12, "connected_leechers": 0,
      "swarm_seeders": 57, "swarm_leechers": 26,
      "seconds_left": 63,
      "uploaded": 0, "downloaded": 83886080, "ratio": 0,
      "added_at": "2026-11-22T21:31:05.812866Z",
      "path": "/home/me/Downloads/torremancer/Sintel.2010.1080p.WEB.H264-CLASSiCALHD",
      "release": {"title": "Sintel", "artist": "", "year": 2010, "kind": "movie", "season": 0, "episode": 0},
      "subtitles": {"pl": "exact", "en": "pending"},
      "position": 1
    },
    {
      "id": "b0e1e9b3c5d7f2a4c6e8d0b2a4c6e8f0a2b4c6d8",
      "name": "Elephants.Dream.2006.1080p",
      "state": "seeding",
      "…": "…",
      "uploaded": 431915008, "downloaded": 611319808, "ratio": 0.71,
      "seeding": {"ratio_goal": 1.0, "seconds": 5400, "seconds_limit": 172800, "progress": 0.71, "ends_by": "ratio"},
      "position": 2
    },
    {
      "id": "dfd8a2e2c3b1e5d7e8e9c9b5b3a3f1e0d2c4b6a8",
      "name": "Big.Buck.Bunny.2008.1080p",
      "state": "queued",
      "…": "…",
      "position": 3,
      "queue_position": 1
    }
  ]
}
```

- `state` is one of `queued`, `metadata`, `no metadata`, `downloading`, `seeding`, `done`, `paused`, `error` and `network down`, with `error` holding the reason when there is one.
- `position` is the download's place in the list, from 1. `queue_position` is a `queued` download's place in line among the waiting ones, from 1: `1` starts next. It is left out for a download that is not waiting.
- `progress` goes from 0 to 1 and, like `size` and `completed`, counts the selected files only.
- `seconds_left` is `null` when the download is not running or is stalled.
- `uploaded` is the bytes sent to other peers and `downloaded` the bytes of useful data received from them, both counted across restarts. A download from version 0.3.0 or earlier starts with `downloaded` equal to its completed size, as those versions did not count it.
- `ratio` is `uploaded` divided by `size`, the size of the selected files (0 while the size is unknown). It is the figure compared with `torrent.seed_ratio` to decide when seeding stops.
- `seeding` is present once the download is complete:
  - `ratio_goal` is `torrent.seed_ratio`; it is left out when `seed_ratio` is 0, which turns seeding off.
  - `seconds` is the time spent seeding, and `seconds_limit` is `torrent.seed_time`, left out when there is no time limit.
  - `progress` goes from 0 to 1 toward whichever limit is closer to being reached, each measured as a share of the limit (`ratio ÷ ratio_goal` or `seconds ÷ seconds_limit`). It is 1 exactly when seeding stops, and always 1 for a `done` download.
  - `ends_by` names that limit, `ratio` or `time`; it is left out when seeding is turned off.
- `subtitles` has one status per language: `pending` (searching or not yet searched), `exact`, `approximate` (matched by name), `none` or `embedded` (the video carries a subtitle track in that language). See [Status symbols](guide.md#status-symbols).

### `POST /downloads`

Adds one download. The body has exactly one of `id` (a release id from a search in the last 30 minutes, by the API or the interface), `magnet` or `torrent_url`. The same files are selected as when you pick a release in the interface: the videos and subtitles of a film or series, only the episode asked for from a season pack. It answers `201` with the download, or `409` with the existing id when it is already in the list. For an `id`, when a site's torrent file cannot be fetched or read, torremancer starts the download from the release's other links or its info-hash instead.

`torrent_url` is the `http` or `https` address of a `.torrent` file, which torremancer fetches. It must lead to a public internet address, also after redirects; one that leads to this computer or your local network gets `400` with the code `private_address` unless `api.allow_private_torrent_urls` is on (see [How it is protected](#how-it-is-protected)).

```sh
curl -s -H "$AUTH" -H "Content-Type: application/json" -d '{"id": "43f4001de4ab25d521c63684e2b69804193ed9d9"}' $TA/downloads
curl -s -H "$AUTH" -H "Content-Type: application/json" -d '{"magnet": "magnet:?xt=urn:btih:43f4001de4ab25d521c63684e2b69804193ed9d9&dn=Sintel"}' $TA/downloads
```

```json
{"download": {"id": "43f4001de4ab25d521c63684e2b69804193ed9d9", "name": "Sintel.2010.1080p.WEB.H264-CLASSiCALHD", "state": "metadata", "…": "…"}}
```

```json
{"error": {"code": "already_present", "message": "the download is already in the list", "id": "43f4001de4ab25d521c63684e2b69804193ed9d9"}}
```

### `GET /downloads/{id}`

One download, as in the list, plus its files once the torrent's file list is known: the path inside the torrent, the size, whether it is selected, and its progress from 0 to 1.

```sh
curl -s -H "$AUTH" $TA/downloads/43f4001de4ab25d521c63684e2b69804193ed9d9
```

```json
{"download": {"id": "43f4001de4ab25d521c63684e2b69804193ed9d9", "…": "…",
  "files": [
    {"path": "classicalhd-sintel.2010.en-1080p.mkv", "size": 576700012, "selected": true, "progress": 0.145},
    {"path": "classicalhd-sintel.2010.en-1080p.nfo", "size": 9038, "selected": false, "progress": 0}
  ]}}
```

### `POST /downloads/{id}/pause` and `POST /downloads/{id}/resume`

Pause or resume, as `p` does in the interface. A paused download stays paused across restarts. Both answer with the download.

```sh
curl -s -X POST -H "$AUTH" $TA/downloads/43f4001de4ab25d521c63684e2b69804193ed9d9/pause
```

```json
{"download": {"id": "43f4001de4ab25d521c63684e2b69804193ed9d9", "state": "paused", "…": "…"}}
```

### `POST /downloads/{id}/move`

Moves a download in the list, as `K`, `J`, `T` and `B` do in the interface. The body has exactly one of:

- `"to"`: `"up"` or `"down"` (one place), `"top"` or `"bottom"`;
- `"position"`: the place in the whole list, from 1. A number past the end means the bottom.

Moving the first download up or the last one down changes nothing and is not an error. A move never stops a running download: the order decides only which waiting download starts when a slot frees up, and when a slot is free at the time of the move, the first waiting download starts at once. The order is saved and kept across restarts. New downloads go to the bottom.

It answers `200` with the new `position` and, when the download is waiting, its `queue_position`. A body with both fields, with neither, with an unknown `to` or with a `position` below 1 gets `400`; an unknown id gets `404`.

```sh
curl -s -H "$AUTH" -H "Content-Type: application/json" -d '{"to": "top"}' \
  $TA/downloads/dfd8a2e2c3b1e5d7e8e9c9b5b3a3f1e0d2c4b6a8/move
curl -s -H "$AUTH" -H "Content-Type: application/json" -d '{"position": 3}' \
  $TA/downloads/dfd8a2e2c3b1e5d7e8e9c9b5b3a3f1e0d2c4b6a8/move
```

```json
{"id": "dfd8a2e2c3b1e5d7e8e9c9b5b3a3f1e0d2c4b6a8", "position": 1, "queue_position": 1}
```

### `DELETE /downloads/{id}`

Removes the download from the list. The files stay unless the body says `{"delete_files": true}`; then the downloaded files and the subtitle files torremancer saved next to the videos are deleted too, as `D` does in the interface.

```sh
curl -s -X DELETE -H "$AUTH" -H "Content-Type: application/json" -d '{"delete_files": true}' \
  $TA/downloads/43f4001de4ab25d521c63684e2b69804193ed9d9
```

```json
{"files_deleted": true, "id": "43f4001de4ab25d521c63684e2b69804193ed9d9", "removed": true}
```

### `POST /downloads/{id}/subtitles`

Fetches the subtitles of a completed download again, in the background. The body may name the languages, as in `{"languages": ["pl"]}`; without it the configured languages are fetched. The other languages keep their status. It answers `202` at once; follow the progress in the download's `subtitles`. A download that is not complete gets `409` with `not_complete`, and one without a video file, such as an album, gets `409` with `no_video`: such a download never gets subtitles and shows none in `subtitles`.

```sh
curl -s -X POST -H "$AUTH" -H "Content-Type: application/json" -d '{"languages": ["pl"]}' \
  $TA/downloads/43f4001de4ab25d521c63684e2b69804193ed9d9/subtitles
```

```json
{"id": "43f4001de4ab25d521c63684e2b69804193ed9d9", "languages": ["pl"]}
```

## How grab decides

The search runs as for `POST /search`. The candidate is the best-ranked group that has a recommended release. Without one, the decision is `no_match`.

With `"mode": "best"`, the candidate's recommended release is taken.

With `"mode": "strict"`, the default, a query that asks for a discography or a compilation (`nine inch nails discography`), or a search whose best-ranked group is a collection, is `ambiguous` at once, with the reason "a discography or compilation is never downloaded automatically; choose a release from the search results"; `chosen` is then absent. Otherwise the candidate's release is taken only when all of these hold; otherwise the decision is `ambiguous` and `reason` names the first rule that failed:

1. The group's title is the title you searched for, or one of its other titles, compared in simplified form (lowercase, without accents and punctuation). Sharing some words is not enough: `sintel` does not match `Sintel: The Making Of`. An album matches when the query is its artist and album (`nine inch nails the slip`) or its album alone (`the slip`).
2. If your query names a year, a season or an episode, the group has the same. A query that names a season but no episode (`pioneer one s01`) wants that season's season pack.
3. No other group also passes rules 1 and 2. Two films of the same title from different years are rivals unless the query names the year; a show's title alone, with several seasons found, is ambiguous too. A film and an album of the same title are rivals in an `all` search; `reason` then says to repeat with `kind` set to `video` or `music`. When only albums are rivals, such as two artists' albums of one title, `reason` ends with "name the artist or the year to choose". An album release whose name gives no artist joins the album of the one artist whose album has the same title and year, so it is no rival of it.
4. A release of the group has at least 5 seeders, as reported by the sites (an unknown count is not enough), no warning flag (`cam`, `suspicious`, `no-seeders`, `3d` or `dubbed`), and passes the rules the recommended release must pass (not suspicious, not larger than `quality.max_size_gb`). The recommended release is taken when it qualifies. Otherwise the highest-ranked release of the group that qualifies is taken; `reason` then says so, for example "one clear match; the recommended release has 1 seeder, so the next best with enough seeders was chosen", and `chosen` has `best: false`. When no release of the group qualifies, the decision is `ambiguous`.
5. The group is a film, a TV or an album group. A collection (a discography or a compilation) is never taken, in either mode; in `best` mode the next group with a recommended release is the candidate. Results that look like none of these (the "Other results" group) are taken only when a release's name is exactly the query, apart from case and punctuation, and it carries no warning flag (cam copy, suspicious, no seeders).

The recommended release already follows the quality rules of [How the best release is chosen](guide.md#how-the-best-release-is-chosen), including `quality.max_size_gb`.

## MCP for language models

The same server answers MCP (Model Context Protocol) requests at `/mcp`, outside `/api/v1`, so that a language model can use these operations as tools. It sits behind every check above: the password, the `Host` and `Origin` headers, and the 1 MB body limit. `POST` carries the protocol's messages as JSON, `GET` opens the stream of server messages and `DELETE` ends a session. A session that sends nothing for an hour ends; the client then starts a new one. The tools, client configurations and safety notes are in [mcp.md](mcp.md).
