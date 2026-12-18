# Torremancer user guide

This guide describes how to install, use and configure torremancer; the [README](../README.md) is the short introduction.

- [Installing](#installing)
- [Getting started](#getting-started)
- [The interface](#the-interface)
- [Key bindings](#key-bindings)
- [Commands and flags](#commands-and-flags)
- [Configuration](#configuration)
- [How the best release is chosen](#how-the-best-release-is-chosen)
- [Searching music](#searching-music)
- [Subtitles](#subtitles)
- [Sites (indexers)](#sites-indexers)
- [Searching by a translated title](#searching-by-a-translated-title)
- [Binding torrent traffic to a network interface](#binding-torrent-traffic-to-a-network-interface)
- [Seeding](#seeding)
- [Where files are kept](#where-files-are-kept)
- [Moving from torrent-agent](#moving-from-torrent-agent)
## Installing

Torremancer is a single program file with no dependencies. Builds exist for Linux and macOS, each for `amd64` (Intel and AMD processors) and `arm64` (Apple silicon, and ARM servers such as Raspberry Pi 4 and later). The [README](../README.md#install) shows the short way to install it.

### What a release contains

Each release on the [Releases page](https://github.com/pswies/torremancer/releases) has:

- **One archive per system**, named `torremancer_<version>_<os>_<arch>.tar.gz`, for example `torremancer_0.7.0_darwin_arm64.tar.gz`. It holds the program, the README and the licence.
- **Linux packages** for Debian and Ubuntu (`torremancer_<version>_<arch>.deb`, where the architecture is written `amd64` or `arm64`) and for Fedora and similar systems (`torremancer-<version>-1.<arch>.rpm`, where the architecture is written `x86_64` or `aarch64`).
- **A software bill of materials (SBOM)** next to every archive and package, named after it with `.sbom.json` added. It lists every library built into the program, in the SPDX format, for security scanners.
- **`checksums.txt`**, the SHA-256 checksums of all the files above.
- **`checksums.txt.sigstore.json`**, a signature of `checksums.txt` that shows it was made by this project's release workflow. [Checking a download](#checking-a-download) explains how to use it.

The file names contain the version without its leading `v`, so a download link names the release: `https://github.com/pswies/torremancer/releases/download/v0.7.0/torremancer_0.7.0_linux_amd64.tar.gz`. The four archives are:

| System | Archive |
|---|---|
| macOS, Apple silicon | `torremancer_<version>_darwin_arm64.tar.gz` |
| macOS, Intel | `torremancer_<version>_darwin_amd64.tar.gz` |
| Linux, Intel or AMD | `torremancer_<version>_linux_amd64.tar.gz` |
| Linux, ARM | `torremancer_<version>_linux_arm64.tar.gz` |

### Checking a download

`checksums.txt` lets you check that a file was not damaged or altered. Download it into the same folder as the file, then run the command for your system. It compares the file's SHA-256 checksum with the one listed and should print `OK` after the file's name:

```sh
# macOS
shasum -a 256 --check --ignore-missing checksums.txt
# Linux
sha256sum --check --ignore-missing checksums.txt
```

`--ignore-missing` skips the files listed in `checksums.txt` that you did not download.

The checksum check proves only that the file matches `checksums.txt`. Someone who could replace the file could also replace `checksums.txt`. The two checks below show that the files come from this project. Releases up to v0.7.0 carry checksums only. Both checks work for v0.7.1 and later.

#### Checking that `checksums.txt` comes from this project

The release workflow signs `checksums.txt` with [cosign](https://docs.sigstore.dev/cosign/system_config/installation/), a tool of the [Sigstore](https://www.sigstore.dev) project. The signing is keyless: there is no long-lived key to keep secret or to steal. Instead, GitHub vouches for the workflow run, and Sigstore issues a short-lived certificate naming that workflow. The signature, the certificate and an entry in Sigstore's public log go into one file, `checksums.txt.sigstore.json`. This file is called a Sigstore bundle.

Download the bundle into the same folder as `checksums.txt`:

```sh
curl -LO "$BASE/checksums.txt.sigstore.json"
```

`$BASE` is the release's download address, as set in the [README](../README.md#b-program-archive-macos-and-linux). Then check the signature:

```sh
cosign verify-blob \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp '^https://github\.com/pswies/torremancer/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  checksums.txt
```

It should print `Verified OK`. The two `--certificate` options say who must have signed: the `release.yml` workflow of this repository, run for a version tag, with GitHub as the identity provider. A file signed by anyone else fails the check. Check the signature first, then run the checksum check above.

#### Checking the build provenance of a file

Build provenance is a signed record of how a file was built: the repository, the commit, the workflow and the run. The release workflow records it for every file listed in `checksums.txt`. GitHub keeps these records, called attestations, with the repository.

The [GitHub CLI](https://cli.github.com) (`gh`) checks a downloaded file against them. It must be signed in to GitHub (`gh auth login`):

```sh
gh attestation verify torremancer_0.7.1_linux_amd64.tar.gz --repo pswies/torremancer
```

In a terminal, it prints `✓ Verification succeeded!`, followed by the workflow that built the file. In a script, it prints nothing on success; its exit status is 0 when the check passes and not 0 when it fails. This check does not need `checksums.txt`.

### The macOS download mark

On macOS, a file downloaded through a web browser is marked as coming from the internet, and the system may refuse to start it. Files downloaded with `curl` are not marked. If you used a browser, remove the mark after unpacking:

```sh
xattr -d com.apple.quarantine ~/.local/bin/torremancer
```

### Installing with Homebrew

The Homebrew tap [pswies/homebrew-tap](https://github.com/pswies/homebrew-tap) holds a cask for torremancer. A cask is Homebrew's recipe for a ready-built program. It works on macOS and on Linux, for `amd64` and `arm64`:

```sh
brew install pswies/tap/torremancer   # install
brew upgrade torremancer              # update to the latest release
brew uninstall torremancer            # remove
```

The first command also adds the tap. The cask downloads the archive for your system from the Releases page, checks its SHA-256 checksum and puts `torremancer` on Homebrew's `PATH`. On macOS, it removes the download mark after installing. The release workflow updates the cask after each release. Pre-releases are not added to the tap.

Removing the cask keeps your settings, downloads and the state file, as described in [Where files are kept](#where-files-are-kept).

### Linux packages

A package puts the program in `/usr/bin`, the README in `/usr/share/doc/torremancer`, and the licence where the system expects it: `/usr/share/doc/torremancer/copyright` from the `.deb` package, `/usr/share/licenses/torremancer/LICENSE` from the `.rpm` package. The system's package manager can then upgrade or remove it:

```sh
# Debian, Ubuntu
sudo apt install ./torremancer_0.7.0_amd64.deb
# Fedora, RHEL
sudo dnf install ./torremancer-0.7.0-1.x86_64.rpm
# openSUSE
sudo zypper install ./torremancer-0.7.0-1.x86_64.rpm
```

The package installs only the program and these documents. Settings, downloads and the state file stay in your home directory, as described in [Where files are kept](#where-files-are-kept), so removing the package keeps them.

### Installing with Go

You need Go 1.26 or newer:

```sh
go install github.com/pswies/torremancer/cmd/torremancer@latest
```

This puts `torremancer` in `$(go env GOPATH)/bin`, usually `~/go/bin`. A program installed this way knows its version, such as `v0.7.2`, but not its commit or build date, so `torremancer version` prints only the version. See [Building from source](../README.md#e-build-from-source) for the other ways to build.

## Getting started

1. Run `torremancer`.
2. On the first start, a dialog asks which languages you want subtitles in, such as `en` or `pl, en`. Your answer is saved in the configuration file, `~/.config/torremancer/config.toml`, together with the main settings at their defaults, an empty `[subtitles.opensubtitles]` section for your OpenSubtitles.com credentials, and the `[api]` section with the [local HTTP API](integrations.md#local-http-api) turned off (the ranking weights are left out; see [Configuration](#configuration)).
3. Next, a question asks whether to search the general torrent sites too; see [General torrent sites](#general-torrent-sites). `y` turns them on; `n`, Enter or `Esc` keeps them off. Your answer is saved in the configuration file as `search.general_sites`.
4. Type a query, such as `sintel` or `pioneer one s01e05`, and press Enter. Results appear while the search runs and are regrouped in place. The line under the search bar shows each site's answer as it arrives; see [The search status line](#the-search-status-line).
5. Results are grouped by title. Each group lists its releases (the different copies of the same title), with the recommended one marked `★`. Press Enter on a title to download its recommended release, or press `→` to open the group and pick a release yourself.
6. The download appears in the lower panel with its progress, speed, time left, and peer counts; see [The download list](#the-download-list).
7. Files land in `~/Downloads/torremancer`, under the names the torrent uses.
8. When the download finishes, subtitles are fetched for each video and saved next to it as `<video name>.<language>.<ext>`, for example `Sintel.2010.1080p.mkv` gets `Sintel.2010.1080p.en.srt`. Video players pick these up on their own.

Quitting pauses everything. The next start resumes every download where it stopped.

## The interface

### The search status line

The line under the search bar shows how each site answered, as far as the width allows, in this order: the other titles the query is also searched under (`also as: Night of the Living Dead`, see [Searching by a translated title](#searching-by-a-translated-title)), sites that failed (`✗ kickasstorrents timeout`, the reason shortened), sites that were skipped (`eztv skipped: no IMDb id`), then sites that answered with results, most results first (`apibay ✓34`). Sites that answered with no results are not listed one by one. What was left out is summed up at the end, such as `+7 ✓ · 4 empty` (7 more sites with results, 4 with none), followed by the number of sites still pending (`2 pending`). The help overlay (`?`) lists every site's outcome of the last search in full, and the other titles with the catalogues they came from.

### The download list

Each download shows its name, a progress bar with the percentage, the size of the selected files, the download and upload speed, then on a second line (in windows at least 80 columns wide):

- `S:12(410)`: connected to 12 seeders (peers that have the whole torrent); the swarm has 410 in all.
- `L:3(38)`: connected to 3 leechers (peers still downloading); the swarm has 38 in all. A `?` means the swarm size is not known yet.
- `↑ 412 MB · ratio 0.71 / 1.00`: the amount sent to other peers, the ratio (sent ÷ size of the selected files), and after the slash the ratio at which seeding stops (`torrent.seed_ratio`). With `seed_ratio = 0` there is no goal and the slash part is left out. Sizes here use decimal units: 1 MB is 1,000,000 bytes.
- `ETA 0:48`: time left at the current speed; `∞` when the download is stalled or waiting for peers; empty when it is not downloading.
- the state: `queued #2`, `metadata`, `no metadata`, `downloading`, `seeding`, `done`, `paused`, `error` or `network down`. The reason for `network down` is in the status bar and in the details (`i`).
- the subtitle status per language, such as `subs en ✓ pl ≈` (see [Status symbols](#status-symbols)).

These marks are short. In a terminal at least 100 columns wide, the download under the cursor is also explained in words in a **Details** pane to the right of the list, shown while the download list has focus (press `Tab` to move there). The pane is 44 columns wide, or 52 in a terminal of 120 columns or more, and the list keeps working in the space left beside it. It shows, most important first:

- the download's name;
- **State**: what it is doing, such as `downloading, 43%`, `queued, number 2 in line`, `paused at 43%`, `waiting for the file list from peers`, `seeding`, `finished`, or the reason it failed;
- **Size**: how much of the selected files is there, such as `1.3 GB of 2.1 GB`, and `(3 of 5 files selected)` when you chose only some files;
- **Speed**: `receiving 1.2 MB/s · sending 30 kB/s`, or `idle`;
- **Subtitles**: one line per language with its mark and its meaning in words, such as `✓ English: found, exact match`; a download without a video file says `not applicable, no video file`;
- **Time left** while downloading, such as `about 12 min`, or `not known (stalled)`;
- **Peers**: the seeders and leechers connected, and the totals in the whole swarm when the sites or trackers gave them;
- **Sent**: the amount sent and the ratio, with the goal at which seeding stops, and a reminder that the ratio is sent ÷ size of the selected files;
- **Seeding**, once the download is complete: when seeding stops (`stops at ratio 1.0 or after 48 h, whichever comes first`, with the seeding time left), or that it has stopped;
- **Folder**: where the files are, with your home folder written as `~`;
- **Added**: when the download was added.

When the window is too short for all of it, the download area grows up to half the screen height and the last lines are left out. The details dialog (`i`) shows the same download with more technical fields, such as the info-hash.

While a download is seeding, its bar shows seeding progress instead of download progress. That bar starts with `seed`, is drawn with `▓` instead of `█` and in a different colour, and the percentage next to it is the seeding progress: `seed ▓▓▓░░  71%`. See [Seeding](#seeding) for how it is measured.

The status bar at the bottom shows the network binding, the API state and startup warnings on the right, then the all-time totals: `↑ 12.4 GB ↓ 31.0 GB ratio 0.40`, the amount sent, the amount received and the overall ratio (sent ÷ received). The totals count across restarts and include downloads you have since removed from the list. They appear once anything has been sent or received, and are left out when the window is too narrow for them next to the other items.

At most `torrent.max_active` downloads run at once (3 by default). The others wait as `queued`, and the number after it is their place in line: `queued #1` starts next. They start in the order of the list, and new downloads go to the bottom. To change which one starts next, move it: `K` or `Shift+↑` moves the selected download one place up, `J` or `Shift+↓` one place down, `T` to the top and `B` to the bottom. A move never stops a running download; it only decides which waiting download starts when a slot frees up, such as when a download finishes or you pause one. Running, paused and finished downloads have a place in the list too. The order is saved, so it is the same after a restart.

### Quitting, closing the terminal, and one instance at a time

`q` or `Ctrl+C` quits; while downloads are active it asks first. Closing the terminal window (which sends the hang-up signal, `SIGHUP`), `kill` (`SIGTERM`) and `Ctrl+C` sent as a signal all shut the program down the same clean way: downloads pause, the download list is saved, and the program exits. Nothing keeps running in the background.

Only one torremancer can use a data folder at a time, because two would overwrite each other's download list. The terminal interface and `torremancer serve` lock `~/.local/share/torremancer/torremancer.lock` while they run; a second one started meanwhile exits at once with a message naming the data folder. The other commands (`version`, `config path`, `indexers list`, `indexers check`, `mcp`, and the `titles` commands) take no lock and work while the interface runs.

### What gets downloaded

For a movie or TV torrent, only the useful files are selected: video files (`mkv mp4 avi m4v webm mov ts`) and subtitle files (`srt ass ssa sub idx vtt`). Sample clips, executables and everything else are left out. If your query names one episode (`show s02e05`) and you download a season pack, only that episode is selected. Any other kind of torrent is downloaded in full. Press `f` on a download to change the selection, before or during the download.

A torrent whose file paths are absolute or contain `..` is refused, so no torrent can write outside the download folder.

## Key bindings

| Where | Key | Action |
|---|---|---|
| Anywhere | `/` | Go to the search bar. |
| Anywhere | `Tab` | Switch between the results and the downloads. |
| Anywhere | `Esc` | Close a dialog, or close the results. In the search bar, go back to the list. |
| Anywhere | `?` | Show help, the symbol legend, startup warnings, and every site's outcome of the last search. |
| Anywhere | `Ctrl+T` | Switch what the search looks for: all results, then films and TV only, then music only, then all again. The kind is shown beside the search bar as `all`, `films & tv` or `music`. When results are shown, the last search runs again with the new kind. See [Searching music](#searching-music). |
| Anywhere | `c` | Show the settings in effect, read-only: see [Seeing the settings in effect](#seeing-the-settings-in-effect). `Esc` or `c` closes it. In the search bar `c` is typed. |
| Anywhere | `q`, `Ctrl+C` | Quit. Asks first while downloads are active. In the search bar `q` is typed; `Ctrl+C` always works. |
| Lists and dialogs | `↑`/`↓`, `j`/`k`, `PgUp`/`PgDn`, `Home`/`End` (`g`/`G`) | Move. |
| Search bar | `Enter` | Search; a running search is cancelled. |
| Search bar | `Tab`, `↓` | Go to the list. |
| Results, on a title | `Enter` | Download the recommended release (`★`). If no release qualifies, the group opens instead. |
| Results, on a title | `→`, `Space` | Open the group to see its releases. |
| Results | `←` | Close the group (on a release, also moves to its title). |
| Results, on a release | `Enter` | Download this release. A release already in the list is not added again; the list moves to it. |
| Results | `i` | Details: every site that listed the release, the parsed fields, and the warning flags. |
| Downloads | `p` | Pause or resume. |
| Downloads | `K`, `Shift+↑` / `J`, `Shift+↓` | Move the download one place up / down the list. Waiting downloads start in list order. |
| Downloads | `T` / `B` | Move the download to the top / bottom of the list. |
| Downloads | `f` | Choose which files to download: `Space` toggles a file, `a` selects all, `n` none, `Enter` applies, `Esc` cancels. Available once the torrent's file list is known. |
| Downloads | `s` | Choose a different subtitle: pick the language (when several are configured), then a candidate; `Enter` replaces the saved file. Candidates whose year, season or episode disagree with the video are greyed out. |
| Downloads | `d` | Remove from the list, keep the files (asks first, default Yes). |
| Downloads | `D` | Remove from the list and delete the downloaded files, including the subtitle files torremancer saved next to the videos (asks first, default No). |
| Downloads | `o` | Open the download's folder in Finder or the Linux file manager. |
| Downloads | `i` | Details: location, progress, peers, the amounts sent and received, the ratio and its goal, the time spent seeding and the time limit, which of the two limits ends seeding first and how much is left, release and subtitle status. |
| Confirmations | `y`/`n`, `←`/`→` and `Enter` | Answer. |

The program needs a terminal at least 60 columns wide and 12 rows high; a smaller window shows a notice asking for a larger one. In a narrow window, less important columns are hidden first, in a fixed order: the listing sites, leecher counts, HDR, the group's best-release summary, upload speed, the amount sent with the ratio, codec, peer counts, flags, size, release count, progress bar, time left, download speed and subtitle status.

## Commands and flags

| Command | What it does |
|---|---|
| `torremancer` | Starts the terminal interface. |
| `torremancer serve [--listen <host:port>]` | Runs the downloads and the [local HTTP API](integrations.md#local-http-api) without the terminal interface, until stopped. `--listen` replaces `api.listen` for this run. |
| `torremancer mcp [--api <url>]` | Offers torremancer's tools to a [language model](integrations.md#language-models-mcp) over standard input and output, for a client program that starts it. It passes each tool call to the API of a running torremancer; `--api` replaces the address that `api.listen` gives. |
| `torremancer indexers list` | Lists every indexer definition, its kind and categories, whether it is enabled, and whether it is built in (`embedded`) or yours (`user`). |
| `torremancer indexers check [id...]` | Runs a test search against the live site of each indexer whose definition is enabled, or only of the ones named, even disabled ones. See [Sites (indexers)](#sites-indexers). |
| `torremancer titles list` | Lists every title source, whether it is enabled, whether it is asked once per language, and whether it is built in (`embedded`) or yours (`user`). |
| `torremancer titles check [id...]` | Runs each enabled title source's test lookup against the live catalogue, or only those of the ones named, even disabled ones. See [Searching by a translated title](#searching-by-a-translated-title). |
| `torremancer titles lookup <query>` | Shows which other titles a search for the query also uses, and what each title source answered. |
| `torremancer config path` | Prints where the configuration file is. |
| `torremancer config show [--json]` | Prints the settings in effect and where each value comes from, the build and the files in use; `--json` prints the same as JSON. See [Seeing the settings in effect](#seeing-the-settings-in-effect). |
| `torremancer version` | Prints the version and, when the build records them, the commit it was built from and the build date. |

| Flag | Meaning |
|---|---|
| `--config <path>` | Use this configuration file instead of the default one. Your own indexer definitions and title sources are then read from the `indexers` and `titles` folders next to that file. |
| `--debug` | Write more detail to the log file. |

Flags go before the command: `torremancer --config ~/tm.toml indexers list`.

## Configuration

The configuration file is `config.toml` in the configuration folder:

- `$XDG_CONFIG_HOME/torremancer/config.toml` when the `XDG_CONFIG_HOME` environment variable is set to an absolute path;
- `~/.config/torremancer/config.toml` otherwise, on both macOS and Linux;
- or the file given with `--config`.

`torremancer config path` prints the one in use. The file is created on the first run with permissions `0600` (readable only by you), because it can hold your OpenSubtitles password. The first-run file holds `download_dir` (written as `~/Downloads/torremancer`, not expanded), `[search]` with `general_sites` empty until you answer the [general torrent sites](#general-torrent-sites) question, `[quality]`, `[torrent]`, `[subtitles]`, `[subtitles.opensubtitles]` with `api_key`, `username` and `password` empty, ready to fill in, and `[api]` with the API turned off, an empty password and no extra host names. The `[quality.weights]` tables are left out and keep their defaults. Durations are written briefly, such as `"48h"` or `"1m30s"`.

Every key is optional; a missing key takes its default. A misspelt key or an invalid value stops the program at start with a message naming the key. Invalid values are all reported together.

Sizes in gigabytes mean 10^9 bytes. Durations are written as strings with a unit, such as `"90s"`, `"30m"` or `"48h"`.

### Seeing the settings in effect

The same read-only report is available in four places:

- in the terminal interface, press `c`;
- `torremancer config show`, or `config show --json`;
- `GET /api/v1/config` of the [local HTTP API](api.md#get-config);
- the MCP tool `get_config`, for a [language model](mcp.md).

It lists every key of `config.toml` with the value in effect, after the defaults, the file, the environment variables and the command-line flags have been applied, and the origin of each value: `default`, `config file`, `environment` or `command line`. A value from the environment names its variable, as in `environment: TORREMANCER_API_PASSWORD`. The terminal interface leaves out `default` to keep the screen quiet. Paths are shown in full, not with `~`. The scoring weights are shown as `default` or `changed`, with the changed keys listed. `api.password` and the three OpenSubtitles.com credentials are shown only as `set` or `not set`, never their value, in every place.

The report also gives the version and build, the configuration file and whether it exists, the data folder, the log and state files, the folders for your own indexers and title sources, the download folder and its free space. A running app adds its state: whether the API is on and its address (or why it is off), the network binding and the peer port in use, whether subtitles are on and which providers can be asked, how many search engines and title sources are enabled, the definition files that were skipped, and the downloads by state.

`config show` reads only the file and the environment, so it works without a running app and does not ask one; it leaves out the running app's state and says so in its last line. It never creates the configuration file.

### The whole file with its defaults

```toml
download_dir = "~/Downloads/torremancer"

[search]
timeout = "15s"
show_adult = false
disabled_indexers = []
kind = "all"
general_sites = ""

[quality]
resolutions = ["1080p", "720p", "2160p"]
prefer_codec = "x265"
max_size_gb = 8

[quality.music]
formats = ["mp3-320", "mp3-v0", "flac", "mp3"]

[torrent]
max_active = 3
seed_ratio = 1.0
seed_time = "48h"
listen_port = 0
download_limit_kbps = 0
upload_limit_kbps = 0
bind_interface = ""

[subtitles]
languages = ["en"]
hearing_impaired = "avoid"
skip_if_embedded = true
providers = ["opensubtitles", "opensubtitles-legacy", "gestdown", "yify", "subf2m"]

[subtitles.opensubtitles]
api_key = ""
username = ""
password = ""

[api]
enabled = false
listen = "127.0.0.1:42070"
password = ""
allowed_hosts = []
allow_private_torrent_urls = false
```

### Keys

| Key | Default | Meaning |
|---|---|---|
| `download_dir` | `"~/Downloads/torremancer"` | Where downloads are saved. Must be an absolute path or start with `~/`. |
| `search.timeout` | `"15s"` | How long a whole search may take, between `1s` and `5m`. Each site also has its own limit of 10 seconds. |
| `search.show_adult` | `false` | Show results in adult categories, and use indexers that list only adult content. |
| `search.disabled_indexers` | `[]` | Indexer ids to leave out of searches, such as `["rutor"]`. |
| `search.kind` | `"all"` | What a search looks for when it names nothing else: `all`, `video` (films and TV only) or `music` (albums and collections only). `Ctrl+T` in the terminal interface changes it until the program quits; the API and MCP take a `kind` per search. See [Searching music](#searching-music). |
| `search.general_sites` | `""` | Whether the 14 general torrent sites are searched: `"on"` or `"off"`. Empty means you have not answered yet; the general sites are off then, and the terminal interface asks at its next start. The sites of openly licensed works are always searched. See [General torrent sites](#general-torrent-sites). |
| `quality.resolutions` | `["1080p", "720p", "2160p"]` | Preferred resolutions, best first. Allowed: `2160p`, `1080p`, `720p`, `576p`, `480p`. A resolution not listed earns no resolution bonus. |
| `quality.prefer_codec` | `"x265"` | Video codec that earns a bonus: `x264`, `x265`, `av1`, `xvid`, or `""` for none. |
| `quality.max_size_gb` | `8` | Largest release the automatic pick (Enter on a title) may choose. `0` means no limit. You can still pick a larger release by hand. |
| `quality.music.formats` | `["mp3-320", "mp3-v0", "flac", "mp3"]` | Preferred audio formats of music releases, best first. Allowed: `flac`, `alac`, `ape`, `wav`, `mp3-320`, `mp3-v0`, `mp3`, `aac`, `ogg`, `opus`. An empty list, `[]`, leaves the order of music releases to their seeders. See [Searching music](#searching-music). |
| `torrent.max_active` | `3` | How many downloads run at once, from 1 to 50. The rest wait and start in the order of the download list, which you can change (see [The download list](#the-download-list)). Seeding downloads do not count. |
| `torrent.seed_ratio` | `1.0` | Stop seeding once you have uploaded this many times the downloaded size. `0` turns seeding off. |
| `torrent.seed_time` | `"48h"` | Stop seeding after this much time spent seeding while the program runs, even if the ratio is not reached. `"0s"` means no time limit. |
| `torrent.listen_port` | `0` | Port for incoming peer connections. `0` lets the BitTorrent library choose. |
| `torrent.download_limit_kbps` | `0` | Download speed limit in kilobytes per second. `0` means no limit. |
| `torrent.upload_limit_kbps` | `0` | Upload speed limit in kilobytes per second. `0` means no limit. |
| `torrent.bind_interface` | `""` | Network interface that all torrent traffic must use, such as `"utun4"` or `"wg0"`. Empty uses the normal route. See [Binding torrent traffic to a network interface](#binding-torrent-traffic-to-a-network-interface). |
| `subtitles.languages` | `["en"]` | Subtitle languages as two-letter ISO 639-1 codes, optionally with a region: `"en"`, `"pl"`, `"pt-br"`. An empty list, `[]`, fetches no subtitles; the terminal interface then asks for languages at start. |
| `subtitles.hearing_impaired` | `"avoid"` | Subtitles for the hearing impaired (with sound descriptions): `avoid` ranks them lower, `allow` treats them like any other, `prefer` ranks them higher. |
| `subtitles.skip_if_embedded` | `true` | Do not fetch a language that the video file already carries as a text subtitle track (checked in MKV and WebM files). |
| `subtitles.providers` | all five | Subtitle sources to ask, in order. See [Subtitles](#subtitles). |
| `subtitles.opensubtitles.api_key` | `""` | Your OpenSubtitles.com API key. |
| `subtitles.opensubtitles.username` | `""` | Your OpenSubtitles.com user name, for the higher daily limit. |
| `subtitles.opensubtitles.password` | `""` | Your OpenSubtitles.com password. |
| `api.enabled` | `false` | Start the [local HTTP API](integrations.md#local-http-api) with the terminal interface. `torremancer serve` starts it regardless. |
| `api.listen` | `"127.0.0.1:42070"` | Address of the API, as `host:port`. The host is an IP address or `localhost`; the port is between 1 and 65535. |
| `api.password` | `""` | Password the API asks for. Empty means none; one is required when `api.listen` is not a loopback address. |
| `api.allowed_hosts` | `[]` | Other host names under which clients may reach the API and the MCP endpoint, such as `["host.docker.internal"]` for a client in a Docker container. Bare names only: no `http://`, port, path or `*`. See [the MCP page](mcp.md#open-webui). |
| `api.allow_private_torrent_urls` | `false` | Let a `torrent_url` sent to the API fetch its `.torrent` file from any address. When `false`, torremancer fetches it only from public internet addresses and refuses this computer, your local network and other private addresses (see [the API reference](api.md#how-it-is-protected)). Links found by a search, such as those of a Jackett or Prowlarr indexer on your network, are fetched either way. |

The three OpenSubtitles values and the API password can come from environment variables instead, which take precedence over the file and are never written into it (the file keeps its own value, which may be empty):

| Variable | Replaces |
|---|---|
| `TORREMANCER_OPENSUBTITLES_API_KEY` | `subtitles.opensubtitles.api_key` |
| `TORREMANCER_OPENSUBTITLES_USERNAME` | `subtitles.opensubtitles.username` |
| `TORREMANCER_OPENSUBTITLES_PASSWORD` | `subtitles.opensubtitles.password` |
| `TORREMANCER_API_PASSWORD` | `api.password` |

Each variable is also read under its name from the program's former name, torrent-agent: `TORRENT_AGENT_OPENSUBTITLES_API_KEY`, `TORRENT_AGENT_OPENSUBTITLES_USERNAME`, `TORRENT_AGENT_OPENSUBTITLES_PASSWORD` and `TORRENT_AGENT_API_PASSWORD`. A former name counts only when the variable under the current name is unset or empty.

None of these values ever appears in the log.

### Ranking weights

The `[quality.weights]` table tunes how releases are scored. You rarely need it; the defaults follow the rules in [How the best release is chosen](#how-the-best-release-is-chosen). Each key you set replaces only that value.

```toml
[quality.weights]
resolution = 40   # the first preferred resolution, or music format, earns all of it, later ones less
codec = 10        # bonus for quality.prefer_codec
seeders = 10      # multiplied by log10(1 + seeders)
size = 10         # bonus when the size lies inside the window for its resolution
trusted = 8       # bonus when the site marks the uploader as trusted

[quality.weights.sources]   # bonus (or, when negative, penalty) per source
remux = 26
bluray = 30
web-dl = 30
webrip = 22
hdtv = 12
dvdrip = 10
unknown = 0
screener = -40
telecine = -50
telesync = -60
cam = -80

[quality.weights.size_windows]   # preferred size per resolution, in GB
"2160p" = { min_gb = 4, max_gb = 30 }
"1080p" = { min_gb = 1, max_gb = 10 }
"720p" = { min_gb = 0.5, max_gb = 4 }
"576p" = { min_gb = 0.3, max_gb = 2.5 }
"480p" = { min_gb = 0.3, max_gb = 2 }

[quality.weights.penalties]   # subtracted from the score
no_seeders = 50
three_d = 20
dubbed = 15
suspicious = 100
```

## How the best release is chosen

Results from all sites are merged: the same torrent listed by several sites (recognised by its info-hash, the torrent's unique fingerprint) becomes one release that keeps every site's listing and the highest seeder count. When a site's torrent file for a release cannot be fetched or read, for example because the site sent only part of it, torremancer starts the download from the release's other links or its info-hash instead. Releases are then grouped by title and year for movies (a release without a year joins the year most releases of that title carry), by title, season and episode for TV episodes, and by title and season for season packs. Music releases are grouped into albums and collections; see [Searching music](#searching-music). Results that cannot be read as a movie, an episode or music go into one group called `Other results`.

Within a group, each release gets a score from its resolution, its source (BluRay and WEB-DL first; WEBRip, HDTV and DVDRip lower; screener, telecine, telesync and cam copies far below), the preferred codec, the number of seeders, whether its size is plausible for its resolution, and whether the uploader is trusted. Releases with no seeders, in 3D, or dubbed lose points.

A release is flagged:

- `cam` when it is a cam or telesync copy, filmed in a cinema;
- `suspicious` when its size is implausible for its quality (for example a 1080p film under 300 MB) or its name looks like a program or a password-protected archive.

The recommended release (`★`) is the highest-scored one no larger than `quality.max_size_gb`. Flagged releases are never recommended while any alternative exists. When nothing qualifies, Enter on the title opens the group so you can choose.

## Searching music

A search finds albums as well as films and TV. Type the album title, with or without the artist, such as `The Slip` or `nine inch nails the slip`, and the album appears as a title of its own, `Nine Inch Nails - The Slip (2008)` with the kind `album`. Its releases show the audio format, size and seeders where video releases show resolution and source.

**Which results are music.** A release is music when a site files it under music and no site files it under films, TV, anime, books, software, games or adult content (a site's `other` category counts neither way). A release that no site gives a category, other than `other`, is music when its name carries an audio mark, such as `FLAC`, `MP3`, `320kbps`, `V0`, `24bit`, `44.1kHz`, `Vinyl` or `2CD`, and nothing that marks video: a resolution, a video source, a video codec, a season or an episode. So `Sintel.2010.1080p.BluRay.FLAC.x264` stays a film. Which categories a site can give depends on its definition; see [the indexer format](indexers.md#categories).

**Albums and collections.** The many ways sites spell one album, such as `Nine Inch Nails - The Slip [2CD] (2008) [mp3@320]` and `Nine_Inch_Nails-The_Slip-2CD-2008-GROUP`, form one album: the artist and title are read from the name, and edition words (`2CD`, `Limited Edition`, `Deluxe`, `Remastered` and the like) and text in brackets are left out. The year shown is the one most releases give. A release whose name gives the album but no artist, such as `2008 - The Slip`, joins the album of the one artist with that title and year; when several artists fit, it stays a title of its own. A discography or compilation, recognised by words such as `Discography`, `Collection` or `Anthology`, a range of years such as `1989-2020`, or the artist `VA` or `Various Artists`, forms a group of its own kind, `collection`, such as `Nine Inch Nails: discography`. Collections come after albums, films and TV, unless the query itself asks for one (`nine inch nails discography`).

**Ranking.** An album matches a query when the query equals its artist and title, or its title alone. Within an album, a release earns points for its audio format by its place in `quality.music.formats` (by default MP3 at 320 kbit/s first, then MP3 V0, then FLAC, then other MP3), as a resolution does for video, plus the same points for seeders and a trusted uploader as a video release. The video rules (source, codec, size window, cam, 3D, dubbed) do not apply. A music release is `suspicious` when its name ends like a program or mentions a password; an archive or a small size is no reason. The recommended release (`★`) is the highest-scored one without a warning flag and no larger than `quality.max_size_gb`.

**The search kind.** `Ctrl+T` switches between three kinds of search; `search.kind` sets the kind each start begins with:

| Kind | Shown as | Sites asked | Titles shown |
|---|---|---|---|
| `all` | `all` | every enabled site | films, TV, albums, collections and `Other results` |
| `video` | `films & tv` | sites that list films, TV, anime or `other` | films and TV only |
| `music` | `music` | sites that list music or `other` | albums and collections only |

A site whose categories include `other` lists every kind of content and is asked for every kind. A site left out because of the kind is shown as skipped, with the reason, in the search status line and in the help overlay. A music search looks up no other titles and no IMDb id, and reads only a year from the query, so words such as `s01` stay part of the title.

Music downloads get no subtitles: a download without a video file starts no subtitle search and shows no subtitle status.

## Subtitles

Subtitles are fetched automatically when a download finishes, for each selected video file (sample clips excluded) and each language in `subtitles.languages`. A download without a selected video file, such as an album, gets no subtitles. The file is saved next to the video as `<video name>.<language>.<ext>`. An existing subtitle file is never overwritten automatically.

### Where subtitles come from

For each video and language, in this order:

1. **The torrent itself.** If the torrent contains a subtitle file whose name shows the language, such as `Movie.en.srt`, `Subs/English.srt` or `2_Polish.srt`, it is copied next to the video under the standard name. Nothing is downloaded.
2. **The video file.** If the video is an MKV or WebM file that already carries a text subtitle track in that language, nothing is downloaded (unless `subtitles.skip_if_embedded` is `false`).
3. **Subtitle sites**, in the order of `subtitles.providers`. The search stops early when a subtitle made for exactly this video file is found.

| Provider id | Site | Needs | Searches by |
|---|---|---|---|
| `opensubtitles` | OpenSubtitles.com | your API key; an account for the higher daily limit | file fingerprint, IMDb id, title, season and episode |
| `opensubtitles-legacy` | OpenSubtitles.org | nothing | file fingerprint and size, IMDb id |
| `gestdown` | Gestdown | nothing | show name, season and episode (TV only) |
| `yify` | YIFY Subtitles | nothing | IMDb id (movies only) |
| `subf2m` | Subf2m | nothing | title |

The *file fingerprint* is the standard OpenSubtitles hash, computed from the file's size and its first and last 64 KiB. A subtitle that carries the same fingerprint was timed for exactly this file.

### How a subtitle is chosen

A fingerprint match always wins. Otherwise, a subtitle must agree on the year and on the season and episode, and is then ranked by how closely its release name matches the downloaded file (same release group, source, resolution and edition), then by its rating and download count. Subtitles made by machine translation are ranked lower, and subtitles for the hearing impaired follow `subtitles.hearing_impaired`.

Downloaded subtitles are unpacked from zip or gzip archives when needed and saved as UTF-8 text without a byte-order mark. Obvious advertisement cues at the start or end of `.srt` files (such as "subtitles by …" or site promotions) are removed.

If the chosen subtitle is wrong (out of sync, wrong cut), press `s` on the download. The picker lists every candidate for a language with its score, provider and release name; choosing one replaces the saved file.

### Status symbols

Each download shows the subtitle outcome per language, such as `subs en ✓ pl ≈`:

| Symbol | Meaning |
|---|---|
| `✓` | Exact: a fingerprint match, or a subtitle that came with the torrent. It should be in sync. |
| `≈` | Matched by name only. It is usually right, but may be out of sync. A subtitle file that was already next to the video, and so was kept rather than replaced, also shows `≈`. |
| `✗` | Nothing was found. |
| `▣` | The video file already carries a text subtitle track in this language, so nothing was fetched. |
| `…` | Still searching. Languages still searching when the program quits are searched again on the next start. |

The same legend is in the help overlay (`?`).

### OpenSubtitles.com API key

OpenSubtitles.com is the largest source, and it needs a free API key:

1. Create an account at [opensubtitles.com](https://www.opensubtitles.com).
2. Open the API consumers page ([opensubtitles.com/consumers](https://www.opensubtitles.com/consumers)), create a new consumer, and copy its API key.
3. Put the key in `config.toml`, or in an environment variable. The file already has the `[subtitles.opensubtitles]` section with all three keys empty; fill in `api_key`, and optionally `username` and `password`:

   ```toml
   [subtitles.opensubtitles]
   api_key = "your key"
   username = "your user name"   # optional, raises the daily limit
   password = "your password"    # optional
   ```

   ```sh
   export TORREMANCER_OPENSUBTITLES_API_KEY="your key"
   ```

OpenSubtitles.com limits subtitle downloads per day: 5 without logging in, 20 with a free account. With a user name and password set, torremancer logs in and gets your account's limit. When the limit is used up, the provider is skipped until the limit resets, and the next provider in the list is asked instead. Without an API key, the provider is skipped; an empty `api_key` counts as no key.

## Sites (indexers)

An *indexer* is a torrent site that torremancer searches. Each one is described by a small YAML file called a *definition*. These are built in:

| Id | Site | Kind | Lists | Group |
|---|---|---|---|---|
| `academictorrents` | Academic Torrents | RSS | research data sets and papers | open |
| `apibay` | The Pirate Bay | JSON | all kinds | general |
| `bitsearch` | Bitsearch | JSON | all kinds | general |
| `eztv` | EZTV | JSON | TV (needs the title's IMDb id) | general |
| `fosstorrents` | FOSS Torrents | RSS | free and open-source software | open |
| `internet-archive` | Internet Archive | JSON | public-domain and openly licensed films, music, books, software | open |
| `kickasstorrents` | Kickass Torrents | HTML | all kinds | general |
| `knaben` | Knaben | JSON | all kinds | general |
| `limetorrents` | LimeTorrents | RSS | all kinds | general |
| `linuxtracker` | LinuxTracker | HTML | Linux distributions | open |
| `nyaa` | Nyaa | RSS | anime and Asian media | general |
| `rutor` | RuTor | HTML | all kinds, mostly Russian | general |
| `subsplease` | SubsPlease | JSON | anime | general |
| `tokyotosho` | Tokyo Toshokan | RSS | anime and Asian media | general |
| `torrentdownloads` | Torrent Downloads | HTML | all kinds | general |
| `torrentgalaxy` | TorrentGalaxy | HTML | all kinds | general |
| `torrents-csv` | Torrents-CSV | JSON | all kinds | general |
| `yts` | YTS | JSON | movies | general |

"Kind" is how the site answers: a JSON API, an RSS feed, or an HTML page. "Group" is the definition's `content` field: `open` for the four sites that list only openly licensed works, `general` for the 14 general torrent sites; see [General torrent sites](#general-torrent-sites). Some sites are blocked on some networks; where a site has mirror addresses, the definition lists them and they are tried in order. `eztv` is asked only when the title's IMDb id can be found, which torremancer looks up from the title and year.

- `torremancer indexers list` shows every definition, whether it lists open or general content (the CONTENT column), and whether it is enabled. An indexer can be off because its definition says so, because it is in `search.disabled_indexers`, because it lists only adult content and `search.show_adult` is `false`, or, shown as `off (general sites)`, because it is a general torrent site and `search.general_sites` is not `"on"`.
- `torremancer indexers check` runs the test search of each enabled definition against the live site and prints how many results came back and which fields were filled. The general torrent sites are left out unless `search.general_sites` is `"on"` or you name them. Use it to find sites that have changed or gone offline. `torremancer indexers check yts nyaa` checks only those two. The command exits with status 1 if any indexer failed.

You can add your own definitions, or replace a built-in one, by putting YAML files in `~/.config/torremancer/indexers/` (or `$XDG_CONFIG_HOME/torremancer/indexers/`, or the `indexers` folder next to the file given with `--config`). A file of yours with the same `id` as a built-in definition replaces it. A file with a mistake is skipped and reported in the status bar and by `indexers list`. The format is described in [the indexer format](indexers.md).

Sites that need a login or show a browser challenge (such as a Cloudflare "checking your browser" page) cannot be used.

### General torrent sites

Four built-in sites list only openly licensed works: `academictorrents`, `fosstorrents`, `internet-archive` and `linuxtracker`. They are always searched. The other 14 are general torrent sites, such as The Pirate Bay, YTS and Nyaa. They list copyrighted films, shows and music next to free ones. Downloading or sharing copyrighted material without permission is illegal in many countries, and you are responsible for what you download. The general sites are off until you turn them on.

The setting is `search.general_sites` in `config.toml`:

- `""` (empty, the default): you have not answered yet. The general sites are off.
- `"on"`: the general sites are searched too.
- `"off"`: they are not searched.

The terminal interface asks once. On the first run the question comes right after the subtitle languages; on an existing installation whose file has no answer yet, it comes at the next start. `y` saves `"on"`; `n`, Enter or `Esc` saves `"off"`. The answer is written to the configuration file and takes effect at once, without a restart: the next search uses it, and a search already running keeps its sites. A notice then says how to change it later, such as `General sites: on. Change with search.general_sites in the config file.` If you skipped the subtitle languages with `Esc` on the first run, the file is written without languages, so that question comes back at the next start.

To change your answer, edit `search.general_sites` in the configuration file and restart torremancer. `search.disabled_indexers` still leaves out the sites it names, whatever this setting says.

`serve`, `mcp`, `indexers check` and searches through the API and MCP never ask; while the setting is empty they treat it as `"off"`, and the API and MCP never change it. `serve` then prints once at start, on the error output and in the log, how to turn the general sites on.

A definition of your own, in your `indexers` folder, is your own choice: it is always searched, whatever its `content` field says. This holds also when it replaces a built-in general site.

## Searching by a translated title

You can search in your own language. A search for `noc żywych trupów`, the Polish title, also finds the torrents named `Night.of.the.Living.Dead.1968…`, and the status line shows `also as: Night of the Living Dead`.

While the sites are searched as you typed, torremancer asks a few public catalogues which other titles the work has: IMDb, Cinemeta (a film and series catalogue built from IMDb data), Wikidata and Wikipedia. A source for Kitsu (an anime catalogue) is built in but off, because Kitsu answers too slowly for a search to wait; [the title-source format](title-sources.md#where-definitions-live) shows how to turn it on. Up to 3 of those titles are kept, and every site is searched once more under each, with the year, season, episode and quality words of your query kept. There is no machine translation: an alternative title is used only when a catalogue lists it, and titles that look like a guess are left out (see [the rules](title-sources.md#which-titles-are-used)). Sites that search only by IMDb id use the IMDb id found this way. The help overlay (`?`) lists the other titles of the last search, the catalogues they came from, and how each catalogue answered.

- Wikidata and Wikipedia are asked once per language in `subtitles.languages`, except English. With `languages = ["pl", "en"]`, they are asked in Polish.
- The title part of every query is sent to these catalogues. Turn a catalogue off if you do not want that.
- Answers are saved for 30 days (1 day when nothing was found) in `titles-cache.json` in the data folder. Changing, adding, removing or turning off a title source makes later searches ask the catalogues again.
- A catalogue that fails or refuses the request never makes a search fail; the search goes on with the query as typed.

Each catalogue is described by a small YAML file, a *title source*. You can add your own or replace a built-in one by putting YAML files in `~/.config/torremancer/titles/` (or `$XDG_CONFIG_HOME/torremancer/titles/`, or the `titles` folder next to the file given with `--config`). A file with the same `id` as a built-in source replaces it; add `enabled: false` to turn it off. A file with a mistake is skipped and reported. The format and the rules are described in [the title-source format](title-sources.md).

- `torremancer titles list` shows every title source.
- `torremancer titles check` runs the test lookup of each enabled source against the live catalogue (`titles check kitsu` also runs a disabled one); it exits with status 1 if any failed.
- `torremancer titles lookup "noc żywych trupów"` shows what a search for that query would also be searched under.

## Binding torrent traffic to a network interface

Set `torrent.bind_interface` to the name of a network interface, typically a VPN tunnel such as `utun4` on macOS or `wg0` on Linux, to make all BitTorrent traffic use that interface and nothing else. `ifconfig` (macOS) or `ip addr` (Linux) lists the interface names.

```toml
[torrent]
bind_interface = "wg0"
```

**What is bound:** connections to and from peers (TCP and uTP), the DHT (the distributed table used to find peers without a tracker), tracker announces over HTTP and UDP, web seeds, and the name lookups (DNS) for trackers, web seeds and DHT start-up nodes. Every socket is tied both to the interface's address and to the interface itself, so the system sends that traffic out of the interface or drops it. Automatic port forwarding on your router (UPnP), local peer discovery, and WebRTC peers are turned off in this mode, because their sockets cannot be bound.

**What is not bound:** searches on the indexer sites, downloads of `.torrent` files from those sites, IMDb and title look-ups, and subtitle downloads all use your normal network route.

**When the interface is down:** if the interface does not exist, is down, or has no address when torremancer starts, the BitTorrent client does not start. Downloads show `network down`, the status bar says why, and searching still works. torremancer checks the interface every 2 seconds. When it disappears or its address changes, the client is shut down at once; when it comes back, the client is restarted and downloads resume. This makes the setting work as a kill switch: torrent traffic never falls back to your normal connection.

**Linux without privileges:** tying a socket to an interface by name (`SO_BINDTODEVICE`) may need the `CAP_NET_RAW` capability on Linux. When the system refuses it, torremancer keeps running with sockets bound to the interface's address only, logs a warning, and shows this in the status bar. In that mode the kill switch is weaker: the system routes traffic by its routing table, and with some VPN set-ups traffic from the interface's address could still leave through another interface. To get full binding, grant the capability once:

```sh
sudo setcap cap_net_raw+ep "$(command -v torremancer)"
```

macOS binds to the interface (`IP_BOUND_IF`) without extra privileges.

## Seeding

When a download finishes, torremancer keeps sharing it with other peers (seeding) until one of these happens:

- its ratio reaches `torrent.seed_ratio` (default 1.0, as much sent as the size you downloaded), or
- it has been seeding for `torrent.seed_time` (default 48 hours), counting only time while torremancer is running.

The **ratio** of a download is the bytes sent to other peers divided by the size of the files selected for download. The size, not the amount received, is the denominator, so data received twice or for files you later deselected does not lower the ratio. The ratio shown in the list, the details, the API and the MCP summaries is the same figure the program compares with `seed_ratio`.

**Seeding progress** is how far the download is toward whichever limit is closer to being reached, each measured as a share of the limit: the ratio divided by `seed_ratio`, and the seeding time divided by `seed_time`. With a ratio of 0.50 out of 1.00 and 12 of 48 hours seeded, progress is 50% and the ratio limit comes first. Progress reaches 100% exactly when seeding stops. The details view (`i`) names the limit that comes first and how much is left: the amount still to send, or the seeding time left.

The torrent then leaves the BitTorrent client and shows `done`; its files stay where they are. Files of the torrent that were never selected for download are deleted at that point, so partly downloaded leftovers (pieces shared with selected files) do not stay in the download folder. The amounts sent and received and the seeding time are kept across restarts. Set `seed_ratio = 0` to turn seeding off: a download is then `done` as soon as it finishes, and no ratio goal is shown. `seed_time = "0s"` means no time limit, so only the ratio ends seeding.

The status bar's all-time totals add up what every download sent and received, including downloads removed from the list later; removing a download does not lower them. The overall ratio there is total sent ÷ total received. A state file written by version 0.3.0 or earlier has no totals and no received amounts: on the first start each download's received amount is set to its completed size, and the totals start from the sums over the downloads in the list. Earlier versions can still read the state file; they ignore the totals and the received amounts, and drop them when they save.

## Where files are kept

| What | Where |
|---|---|
| Downloads | `download_dir`, default `~/Downloads/torremancer` |
| Configuration | `~/.config/torremancer/config.toml` |
| Your indexer definitions | `~/.config/torremancer/indexers/*.yaml` |
| Your title sources | `~/.config/torremancer/titles/*.yaml` |
| Download list and progress | `~/.local/share/torremancer/state.json` |
| Saved torrent files, for resuming without asking peers again | `~/.local/share/torremancer/torrents/<info-hash>.torrent` |
| Record of verified pieces | `~/.local/share/torremancer/.torrent.bolt.db` |
| Log | `~/.local/share/torremancer/torremancer.log` |
| Single-instance lock | `~/.local/share/torremancer/torremancer.lock` |
| Saved answers of title look-ups | `~/.local/share/torremancer/titles-cache.json` |

`XDG_CONFIG_HOME` replaces `~/.config` and `XDG_DATA_HOME` replaces `~/.local/share` when they are set to absolute paths. This applies on macOS too.

The log grows to 5 MB, then is moved to `torremancer.log.1` and a new one is started, so it never takes more than about 10 MB. Run with `--debug` to log more detail.

## Moving from torrent-agent

The program was called torrent-agent before. Its folders, `~/.config/torrent-agent` and `~/.local/share/torrent-agent` (or the same names under `XDG_CONFIG_HOME` and `XDG_DATA_HOME`), are moved to the new names when torremancer starts:

- **Settings folder.** When `~/.config/torremancer` does not exist and `~/.config/torrent-agent` does, the folder is renamed to `~/.config/torremancer`, with `config.toml`, `indexers/` and `titles/` in it. With `--config`, the settings folder is not touched.
- **Data folder.** When `~/.local/share/torremancer` does not exist and `~/.local/share/torrent-agent` does, the folder is renamed to `~/.local/share/torremancer`, with the download list, the saved torrent files, the record of verified pieces and the saved title look-ups. Its log, `torrent-agent.log`, becomes `torremancer.log`, and the lock file `torrent-agent.lock` is removed. If torrent-agent is still running, torremancer stops with `the program under its former name, torrent-agent, is using <folder>; quit it, then start torremancer again`, and nothing is moved.
- **When the new folder exists**, the former one is left as it is.

Each move is reported once: a line on the terminal for the commands and `serve`, such as `Moved settings from ~/.config/torrent-agent to ~/.config/torremancer`, or a notice in the status bar of the terminal interface. The folders are renamed, never copied: if a rename fails, for example because the two places are on different disks, torremancer stops with an error that names both paths, and you can move the folder yourself.

Downloaded files stay where they are. A `download_dir` in the config file keeps its value, so downloads continue in `~/Downloads/torrent-agent` if the file says so.

`config path` and `config show` move nothing. While only the former folder exists, they show the former folder as the one in use and print a line on the error output saying the next start of torremancer moves it.

The environment variables also keep their former names; see [Keys](#keys).
