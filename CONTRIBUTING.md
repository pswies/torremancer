# Contributing

Thank you for helping with torremancer. This page says how to ask a question, report a problem, propose a change and send a pull request.

## Asking a question

Ask in [Discussions](https://github.com/pswies/torremancer/discussions), for example how to set something up or whether torremancer can do something. Issues are for bugs and feature proposals.

## Reporting a bug or proposing a feature

Open an [issue](https://github.com/pswies/torremancer/issues/new/choose) and pick the bug or feature template. For a bug, include the output of `torremancer version`, your system, the steps that show the problem, and what you expected instead. Remove passwords and API keys from any configuration you paste.

For a larger change, open an issue first, so that you and the maintainer can agree on the approach before you write the code.

## Security problems

Do not report a security problem in a public issue or pull request. Use the private form described in [SECURITY.md](SECURITY.md).

## Building and testing

You need Go 1.26 or newer and `git`.

```sh
make build   # writes dist/torremancer
make check   # lint, tests, build, and the Go vulnerability check
```

[Development](docs/development.md) explains how the program is built, how the tests work and how releases are made.

## Pull requests

- **One change per pull request.** A bug fix and an unrelated clean-up go in separate pull requests.
- **The title is the commit subject.** Pull requests are squash-merged, so the title becomes the subject of the single commit on `main`. Write it as that subject.
- **Every fixed bug gets a regression test**: a test that fails without the fix and passes with it.
- **`make check` passes.** The same checks run on every pull request.
- **Documentation matches the change.** If the change affects what users see, update the README or the files in `docs/`.

## Content in examples and tests

Torremancer is a search and download tool. It does not host or provide any content; see the [Legal note](README.md#legal-note) in the README.

- **Examples and tests use only public-domain or openly licensed works**, such as the open films *Sintel* and *Big Buck Bunny*, or the series *Pioneer One*. This applies to search queries, release names, saved site responses and screenshots.
- **Every built-in site definition sets `content`.** Use `open` for a site that lists only openly licensed works, and `general` for a general torrent site, which also lists copyrighted material. General sites are searched only when the user turns them on. [Content: open and general sites](docs/indexers.md#content-open-and-general-sites) lists how each built-in site is classified.
