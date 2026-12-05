# Torremancer

Torremancer is a torrent search and download tool for the terminal on macOS and Linux. You type a query, it searches many torrent sites at once, and it downloads the release you pick with its own built-in BitTorrent client. When the download finishes, it fetches subtitles in your languages.

You see the results from every site merged into one list and grouped by title. You press Enter on a title, watch it download, and find `Movie.en.srt` next to `Movie.mkv` when it finishes.

- **Searches many sites at once.** Eighteen sites are built in, and you can describe more in small YAML files.
- **Picks a good release.** Each title has a recommended release, chosen by resolution, source, codec, size and seeders, with suspicious files and copies filmed in a cinema ranked far down.
- **Films, TV and music.** It recognises films, episodes, season packs, albums and discographies. A search in your own language also finds the original title.
- **Subtitles in your languages.** It takes them from the torrent, or fetches them from five subtitle sites, and saves them under the name video players expect.
- **Controllable by other programs.** A local HTTP API and an MCP server let scripts and language models search and download.
- **Runs on macOS and Linux**, as a single program file with no dependencies.

## Install

Pick one of five ways. Each gives you the same program; releases are on the [Releases page](https://github.com/pswies/torremancer/releases).

| Way | For | Updates |
|---|---|---|
| [A. Homebrew](#a-homebrew-macos-and-linux) | macOS and Linux, with Homebrew | `brew upgrade torremancer` |
| [B. Program archive](#b-program-archive-macos-and-linux) | macOS and Linux | Repeat the steps with the new version |
| [C. Linux package](#c-linux-package-debian-ubuntu-fedora) | Debian, Ubuntu, Fedora | Install the new package over the old one |
| [D. Go](#d-go-any-system-with-go) | Anyone with Go 1.26 or newer | Run the same command again |
| [E. Build from source](#e-build-from-source) | Trying the latest code, or changing it | `git pull`, then build again |

### A. Homebrew (macOS and Linux)

With [Homebrew](https://brew.sh), one command installs the latest release:

```sh
brew install pswies/tap/torremancer
```

Homebrew downloads the same archive as in B and checks its checksum. To update, run `brew upgrade torremancer`.

### B. Program archive (macOS and Linux)

The first line looks up the latest release, and the shell works out your system and processor. To pick another release, set `VERSION` by hand instead, such as `VERSION=0.7.1`.

```sh
VERSION=$(curl -fsSLI -o /dev/null -w '%{url_effective}' https://github.com/pswies/torremancer/releases/latest | sed 's|.*/v||')
OS=$(uname -s | tr '[:upper:]' '[:lower:]')            # darwin or linux
ARCH=$(uname -m)
case "$ARCH" in x86_64) ARCH=amd64 ;; aarch64) ARCH=arm64 ;; esac
FILE="torremancer_${VERSION}_${OS}_${ARCH}.tar.gz"
BASE="https://github.com/pswies/torremancer/releases/download/v${VERSION}"
curl -LO "$BASE/$FILE"
curl -LO "$BASE/checksums.txt"
```

Check that the archive is intact. The command should print the archive's name followed by `OK`:

```sh
shasum -a 256 --check --ignore-missing checksums.txt   # macOS
sha256sum --check --ignore-missing checksums.txt       # Linux
```

To also check that the files come from this project, see [Checking a download](docs/guide.md#checking-a-download) in the guide.

Unpack it and put the program on your `PATH`:

```sh
tar -xzf "$FILE"
mkdir -p ~/.local/bin
mv torremancer ~/.local/bin/
torremancer version
```

If you downloaded the archive with a web browser on macOS, remove the download mark the system puts on it: `xattr -d com.apple.quarantine ~/.local/bin/torremancer`.

### C. Linux package (Debian, Ubuntu, Fedora)

The package puts the program in `/usr/bin`, and the package manager can remove it later. Download the package for your system and processor, then install it. As in B, you can set `VERSION` by hand to pick another release:

```sh
VERSION=$(curl -fsSLI -o /dev/null -w '%{url_effective}' https://github.com/pswies/torremancer/releases/latest | sed 's|.*/v||')
BASE="https://github.com/pswies/torremancer/releases/download/v${VERSION}"

# Debian, Ubuntu (processor: amd64 or arm64)
curl -LO "$BASE/torremancer_${VERSION}_amd64.deb"
sudo apt install "./torremancer_${VERSION}_amd64.deb"

# Fedora (processor: x86_64 or aarch64)
curl -LO "$BASE/torremancer-${VERSION}-1.x86_64.rpm"
sudo dnf install "./torremancer-${VERSION}-1.x86_64.rpm"
```

### D. Go (any system with Go)

With Go 1.26 or newer, build and install the latest release in one step. The program goes to `$(go env GOPATH)/bin`, usually `~/go/bin`, which must be on your `PATH`:

```sh
go install github.com/pswies/torremancer/cmd/torremancer@latest
```

### E. Build from source

You need Go 1.26 or newer and `git`. Clone the repository and build:

```sh
git clone https://github.com/pswies/torremancer.git
cd torremancer
make build
./dist/torremancer version
```

`make build` writes the program to `dist/torremancer`, which you can run from there or move to `~/.local/bin`. It is one static file, built without C code, and `torremancer version` prints the version, commit and build date, taken from `git describe` (such as `v0.7.0` on a tagged commit). A plain `go build ./cmd/torremancer` works too. Its program takes the version from Go's own build record instead: the tag on a tagged commit, otherwise a longer Go version such as `v0.7.2-0.20261205141812-9d81615c84ec`, with `+dirty` added when there are uncommitted changes. [Development](docs/development.md) has the test and release commands.

The [user guide](docs/guide.md#installing) lists every release file and explains how to [check any download](docs/guide.md#checking-a-download), packages included.

## Quick start

1. Run `torremancer`. On the first start it asks which languages you want subtitles in, such as `en` or `pl, en`.
2. Type a query, such as `sintel` or `pioneer one s01e05`, and press Enter.
3. Results are grouped by title, with the recommended release marked `★`. Press Enter on a title to download that release, or `→` to choose another one.
4. The download appears in the lower panel. Files land in `~/Downloads/torremancer`, with subtitles next to each video.
5. Press `?` for help and every key, and `q` to quit. Quitting pauses the downloads; the next start resumes them.

## Documentation

- [User guide](docs/guide.md): the interface and its keys, commands and flags, the configuration file, how the best release is chosen, music, subtitles, the sites searched, translated titles, network binding, seeding, and where files are kept.
- [Integrations](docs/integrations.md): the local HTTP API and the MCP server for language models.
- [Development](docs/development.md): how torremancer is built, the development commands, and how releases are made.
- [Contributing](CONTRIBUTING.md): how to ask a question, report a bug, propose a change and send a pull request.

## Legal note

Torremancer is a search and download tool. It does not host or provide any content. You are responsible for what you download and share, and for following the law where you live. Only download content you have the right to download, such as public-domain works, openly licensed films and software, and your own files. Remember that a BitTorrent client also uploads what you download to other people while it seeds. General torrent sites, which also list copyrighted material, are off until you turn them on: torremancer asks about them once, at the first start.

## Licence

Torremancer is released under the MIT licence; see [LICENSE](LICENSE).
