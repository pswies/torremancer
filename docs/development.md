# Developing torremancer

This page describes how torremancer is built, how to test it, and how releases are made; the [README](../README.md) is the short introduction and explains [building from source](../README.md#e-build-from-source).

## How it is built

Torremancer is written in Go and ships as one program file with everything compiled in. The table says, for each key part, whether it comes from a third-party library or is the project's own code. "Own code" names the package under `internal/` and says in a few words how it works.

| Part | Realised by |
|---|---|
| Terminal interface | [Bubble Tea](https://github.com/charmbracelet/bubbletea) v2 (event loop), [Bubbles](https://github.com/charmbracelet/bubbles) (text input) and [Lip Gloss](https://github.com/charmbracelet/lipgloss) (styling and layout). The screens, lists, dialogs and the rule for hiding columns in narrow windows are own code (`internal/tui`). |
| BitTorrent client | [anacrolix/torrent](https://github.com/anacrolix/torrent): peers, trackers, the distributed hash table (DHT, the tracker-less way to find peers), magnet links and piece verification. It records verified pieces in a [bbolt](https://github.com/etcd-io/bbolt) database. |
| Download management | Own code (`internal/torrent`) around that library: the download list, pause and resume across restarts, file selection, seeding limits, speed and time-left figures, safe file paths, and deleting data. Speed limits use [golang.org/x/time/rate](https://pkg.go.dev/golang.org/x/time/rate). |
| Binding to a network interface | Own code (`internal/torrent`): every torrent socket is opened through one function that ties it to the chosen interface, with the socket options `SO_BINDTODEVICE` on Linux and `IP_BOUND_IF` on macOS from [golang.org/x/sys](https://pkg.go.dev/golang.org/x/sys). |
| Searching the sites | Own code (`internal/indexer`): one generic engine runs every site from a YAML definition, queries all sites at once, falls back through mirrors, and streams results as they arrive. No site has code of its own. |
| Reading site answers | [gjson](https://github.com/tidwall/gjson) for JSON, [goquery](https://github.com/PuerkitoBio/goquery) for HTML with CSS selectors, Go's `encoding/xml` for RSS feeds, and [go.yaml.in/yaml](https://github.com/yaml/go-yaml) for the definitions. The field rules (regex, map, templates, size and date parsing) and the repair of garbled titles are own code. |
| Understanding release names | [autobrr/rls](https://github.com/autobrr/rls) splits a name such as `Sintel.2010.1080p.BluRay.x264-GRP` into title, year, resolution, source, codec and group. |
| Grouping and ranking results | Own code (`internal/release`): rules, no machine learning. It merges duplicates by info-hash, groups releases by normalised title, year, season and episode, scores each release with the weights from the configuration, and marks the best one. It sits behind an interface, so another interpreter can replace it. |
| Other titles of a query | Own code (`internal/titles`): each catalogue is a YAML definition run by the same request and field-rule code as the indexers; all are asked at once, and their answers are accepted only by fixed rules (a reported match, or the first answer of two catalogues that agree) and saved in a JSON file. |
| IMDb id lookup | Own code (`internal/imdb`): asks IMDb's public title-suggestion service, then the Cinemeta catalogue, and keeps the answer whose title, year and kind match. |
| Subtitle search | Own code (`internal/subtitles`): one small client per source (OpenSubtitles.com, the older OpenSubtitles service, Gestdown, YIFY Subtitles, Subf2m). Candidates are ranked by file hash first, then by how well the release name matches the video. |
| Subtitle files | Own code for the OpenSubtitles file hash, unpacking zip and gzip archives safely, and removing advertising lines. [go-mkvparse](https://github.com/remko/go-mkvparse) detects subtitle tracks already inside an MKV file. [chardet](https://github.com/wlynxg/chardet) and [golang.org/x/text](https://pkg.go.dev/golang.org/x/text) detect the text encoding and convert it to UTF-8. |
| Web requests | Own code (`internal/httpx`) on Go's `net/http`: a time limit, a response size limit, at most two requests per site at once, one retry, and no addresses with secrets in error messages. |
| Text from remote sites | Own code (`internal/sanitize`): removes terminal escape sequences, control characters and text-direction marks before anything is shown. |
| Configuration | [go-toml](https://github.com/pelletier/go-toml) reads and writes the file. Defaults, validation and the secret type that never prints its value are own code (`internal/config`). `internal/config` also records where each value comes from and describes every key from one table; it reads each secret only through a yes-or-no check, so the settings report (`internal/report`, one function for the four places that show it) cannot carry a secret's value. |
| Saved state | Own code (`internal/store`): one JSON file, written to a temporary file and then renamed, so a crash never leaves it half-written. |
| Logging | Go's `log/slog`, with own code for the size-limited log file (`internal/logging`). |
| Single instance | Own code (`internal/app`): an exclusive lock on a file in the data folder (`flock`). |
| Local HTTP API | Own code (`internal/api`) on Go's `net/http` server and its pattern router, with `encoding/json`. The password check, the limit on wrong passwords and the checks against web pages are own code; the operations it offers are shared with the terminal interface (`internal/core`). |
| MCP server for language models | The official [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) runs the protocol over HTTP and over standard input and output. The tools, their short text answers and the matching of shortened ids are own code (`internal/mcp`); they call the same operations as the HTTP API, directly in the running program or through a small client of the API (`internal/apiclient`) for `torremancer mcp`. |

## Development commands

```sh
make check   # lint, tests, build for this system, and the Go vulnerability check
make test    # tests only, with the race detector
make build   # writes dist/torremancer
```

The tests never contact a live site: indexers, title sources and subtitle providers are tested against saved responses served by a local test server, and the download engine is tested with a second BitTorrent client on the loopback interface. `torremancer indexers check` and `torremancer titles check` are the only parts that talk to the real sites, and they are run by hand.

Every pull request runs the linter, the tests on Linux and macOS, builds for all four platforms, the vulnerability check, and a scan for committed secrets. Pushing a tag publishes a release; see [Releases](#releases).

## Releases

Releases are built by [GoReleaser](https://goreleaser.com) from `.goreleaser.yaml`, in the `Release` workflow of GitHub Actions. Pushing a tag whose name starts with `v`, such as `v0.7.0`, starts it. The workflow:

1. runs the tests with the race detector;
2. builds the program for Linux and macOS, each for `amd64` and `arm64`, without C code and with `-trimpath`, so the binaries do not contain the paths of the build machine;
3. packs one `tar.gz` archive per system, with the README and the licence, and builds the `.deb` and `.rpm` packages for Linux;
4. writes a software bill of materials (SBOM) in the SPDX format for every archive and package, with [Syft](https://github.com/anchore/syft);
5. writes `checksums.txt` with the SHA-256 checksum of every file;
6. signs `checksums.txt` with [cosign](https://github.com/sigstore/cosign), keyless: the workflow's GitHub OIDC token gets a short-lived Sigstore certificate, and the signature, certificate and transparency log entry go into `checksums.txt.sigstore.json`;
7. writes the Homebrew cask `dist/homebrew/Casks/torremancer.rb`, with the download address and SHA-256 checksum of each archive. It is not a release file, and GoReleaser does not push it anywhere;
8. uploads the release files to a draft release, with a list of changes taken from the commit messages. Commits whose subject starts with `docs`, `test`, `chore`, `ci`, `build` or `style` are left out of that list. A tag with a suffix, such as `v1.0.0-rc.1`, makes it a pre-release. A draft is visible only to the maintainers;
9. records a signed build provenance attestation for every file listed in `checksums.txt`, with [`actions/attest`](https://github.com/actions/attest). GitHub stores it with the repository;
10. keeps the cask as a workflow artifact named `homebrew-cask`;
11. publishes the draft with `gh release edit --draft=false`. A release is marked as the latest one, and a pre-release keeps its mark.

The repository has GitHub's immutable releases turned on: once published, a release and its files cannot be changed. Publishing is therefore the last step of the `release` job. If an earlier step fails, the draft stays unpublished, and running the workflow again replaces it.

A second job, `homebrew-tap`, runs after the `release` job succeeds. It writes the cask to `Casks/torremancer.rb` on the `main` branch of [pswies/homebrew-tap](https://github.com/pswies/homebrew-tap), with the commit message `torremancer <version>`. The cask's download addresses work only once the release is published, so this job comes last. It writes through the GitHub contents API with the repository secret `HOMEBREW_TAP_TOKEN`, a fine-grained token that can write only to the tap. The job skips pre-releases. If it fails, re-run only this job from the workflow run's page; the release itself is already complete.

The file times inside the build come from the commit, so the same commit builds the same bytes.

Before changing `.goreleaser.yaml`, check it with the same GoReleaser version the workflow uses:

```sh
go run github.com/goreleaser/goreleaser/v2@v2.20.3 check
```

A user checks a downloaded file against `checksums.txt`, checks the signature of `checksums.txt` with cosign, and checks a file's provenance with `gh attestation verify`; the [user guide](guide.md#checking-a-download) shows how.
