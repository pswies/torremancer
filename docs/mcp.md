# Language models (MCP)

A language model running on your computer can control torremancer: search, download a clear match, follow and manage downloads, and fetch subtitles. MCP (Model Context Protocol) is the standard that lets a client program offer tools to a model; torremancer is an MCP server that offers its operations as such tools.

The model itself does not speak MCP. A client program connects the model to the server: for example LM Studio, Open WebUI, Goose or Continue, with a model they run themselves or one served by Ollama.

- [Two ways to connect](#two-ways-to-connect)
- [Client configurations](#client-configurations)
- [Tools](#tools)
- [Safety](#safety)

## Two ways to connect

Both ways offer the same tools. Both need a running torremancer with the [local HTTP API](api.md) on: `torremancer serve`, or the terminal interface with `enabled = true` in the `[api]` section of the configuration file.

- **URL form.** The running torremancer serves MCP at `/mcp` on the API's address, by default `http://127.0.0.1:42070/mcp`. The client sends its requests there over HTTP (the MCP transport called *streamable HTTP*). The same checks as for the API apply: the password, the `Host` and `Origin` headers, and the 1 MB limit on request bodies; see [How it is protected](api.md#how-it-is-protected). `serve` prints the address at start, and the terminal interface shows it in the help overlay (`?`).
- **Command form.** The client starts `torremancer mcp` as a child process and talks to it over its standard input and output. This process runs no downloads of its own: it passes each tool call to the API of the running torremancer. It finds the API at the address of `api.listen` in the configuration file (`127.0.0.1` when `api.listen` is `0.0.0.0`) and sends `api.password`, or the environment variable `TORREMANCER_API_PASSWORD`. `torremancer mcp --api http://192.168.1.5:42070` uses another address. It takes no lock, so it runs next to the terminal interface or `serve`. It writes nothing but protocol messages to its output; its log lines go to the log file.

When nothing answers at the API's address, every tool answers that torremancer is not running or its API is off, and how to start it. The model can pass that on to you.

## Client configurations

In these examples, replace `my-password` with your `api.password`, or leave the password out when none is set. Use the full path of the program when the client does not find `torremancer` on its `PATH`, for example `/Users/me/.local/bin/torremancer`. The password variable is also read under its former name, `TORRENT_AGENT_API_PASSWORD`, when `TORREMANCER_API_PASSWORD` is unset or empty.

### LM Studio

LM Studio reads MCP servers from its `mcp.json` file (in the app: the Program tab, then Install, then Edit `mcp.json`).

Command form:

```json
{
  "mcpServers": {
    "torremancer": {
      "command": "torremancer",
      "args": ["mcp"],
      "env": {"TORREMANCER_API_PASSWORD": "my-password"}
    }
  }
}
```

URL form:

```json
{
  "mcpServers": {
    "torremancer": {
      "url": "http://127.0.0.1:42070/mcp",
      "headers": {"Authorization": "Bearer my-password"}
    }
  }
}
```

### Open WebUI

Open WebUI connects in the URL form. In its admin settings, add a tool server of the type *MCP (Streamable HTTP)* with the URL `http://127.0.0.1:42070/mcp` and, when a password is set, bearer authentication with the password as the key.

Open WebUI often runs in a Docker container. Inside the container, `127.0.0.1` is the container itself, so it must reach your computer under the name `host.docker.internal`, and torremancer must accept that name:

```toml
[api]
enabled = true
listen = "127.0.0.1:42070"
password = "my-password"
allowed_hosts = ["host.docker.internal"]
```

The URL in Open WebUI is then `http://host.docker.internal:42070/mcp`.

- With Docker Desktop (macOS, and Linux with Docker Desktop), connections to `host.docker.internal` arrive on your computer's loopback address, so `listen = "127.0.0.1:42070"` works.
- With Docker Engine on Linux, start the container with `--add-host=host.docker.internal:host-gateway`. Its connections then come from the Docker network, not from loopback, so torremancer must listen where the container can reach it, for example `listen = "0.0.0.0:42070"`. That address needs a password, and other machines on your network can reach the port as well.

Set a password in either case: every program in every container on your computer can reach the API otherwise.

### Other clients

Most clients accept a server entry with a command and its arguments, in this shape:

```json
{
  "command": "torremancer",
  "args": ["mcp", "--api", "http://127.0.0.1:42070"],
  "env": {"TORREMANCER_API_PASSWORD": "my-password"}
}
```

Clients that take a URL use `http://127.0.0.1:42070/mcp` with the header `Authorization: Bearer my-password`.

## Tools

Every tool answers with a short plain-text summary for the model (a few lines, sizes and times in human units, long lists cut with the number left out, ids always in full) and the same data as JSON for the client. Errors come back as tool errors with a plain message. The server also gives the model a few sentences of instructions: what torremancer is, that `grab` with `dry_run` is the safe first step, that `kind` set to `music` searches music, and that `remove_download` with `delete_files` deletes data for good.

| Tool | Inputs | What it does |
|---|---|---|
| `search` | `query`; `kind`, `all`, `video` or `music` (default `search.kind`, normally `all`); `limit`, the number of titles (default 5, at most 20) | Searches the torrent sites and lists the titles with their releases and release ids. Only reads. |
| `grab` | `query`; `kind`, as for `search`; `mode`, `strict` (default) or `best`; `dry_run` (default false) | Searches and downloads, but only when one title clearly matches; see [How grab decides](api.md#how-grab-decides). With `dry_run` it only says what it would download. |
| `download` | exactly one of `id` (a release id from `search` or `grab`) and `magnet` | Starts one download. |
| `list_downloads` | none | Lists the downloads in list order with their state, progress, speed, time left, the amount sent with the ratio, and id; a waiting download shows its place in line, such as `queued #2`, and a finished one the ratio at which seeding stops: `sent 412 MB, ratio 0.71 (seeding stops at 1.00)`. Only reads. |
| `get_download` | `id` | Shows one download with its files, the amounts sent and received, the ratio and, while it seeds, the time spent seeding, the limit that ends seeding first and what is left of it. Only reads. |
| `pause_download`, `resume_download` | `id` | Pause or resume a download. |
| `move_download` | `id`; exactly one of `to` (`up`, `down`, `top` or `bottom`) and `position` (the place in the list, from 1; a number past the end means the bottom) | Moves a download in the list. Waiting downloads start in list order, so moving one to the top makes it start next; a running download is never stopped. The answer says the new place and, for a waiting download, its place in line. |
| `remove_download` | `id`; `delete_files` (default false) | Removes a download from the list, and with `delete_files` deletes its files. Marked as destructive. |
| `fetch_subtitles` | `id`; `languages` (optional list such as `["pl"]`) | Fetches the subtitles of a finished download again. |
| `status` | none | The version, the number of downloads, the total speed, the free disk space, the subtitle languages, and the all-time totals sent and received with their ratio, removed downloads included. Only reads. |
| `list_indexers` | none | The torrent sites torremancer knows, which ones it searches, and how each did in the last search. The JSON is the answer of [`GET /indexers`](api.md#get-indexers): each site's `content` is `open` (only openly licensed works) or `general` (a general torrent site, searched only while `search.general_sites` is `"on"`). Only reads; MCP never changes that setting. |
| `get_config` | none | How torremancer is set up. The summary answers the common questions first: the version, the download folder and its free space, whether the API and MCP are on, whether subtitles are on and in which languages, the network binding and how many downloads run at once. The JSON is the answer of [`GET /config`](api.md#get-config), with every setting and where its value comes from. Passwords and keys appear only as set or not set. Only reads. |

- `kind` works as in [`POST /search`](api.md#post-search): `video` asks only the sites that list films, TV, anime or `other` (sites that list every kind of content) and shows only films and TV; `music` asks only the sites that list music or `other` and shows only albums and collections (discographies and compilations). A film and an album of the same title make `grab` answer that the match is not clear in an `all` search, and say to repeat it with `kind` set.
- `search` names each title with its kind. A film reads `1. Sintel (2010), film, 2 releases`, an album `1. Nine Inch Nails - The Slip (2008), album, 5 releases` and a collection `2. Nine Inch Nails: discography, collection, 1 release`. Each release line gives the name, the resolution of a video or the audio format of a music release (such as `mp3-320` or `flac`), the size, the seeders, any warning and the id: `Nine Inch Nails - The Slip (2008) MP3 320kbps · mp3-320 · 200 MB · 40 seeders · id 1111…`.
- `fetch_subtitles` answers with an error for a download without a video file, such as an album: such downloads get no subtitles.
- A download `id` is the 40-character id that `list_downloads` shows, or the first 6 or more characters of it. When a shorter id matches several downloads or none, the tool lists the downloads it knows. A release id given to `download` must be complete.
- No tool adds a download from a `.torrent` URL, and no tool changes the configuration.
- Tools that only read carry the standard read-only hint, and `remove_download` the destructive hint, so a client can ask you before running the others.

## Safety

- **The model can delete files.** `remove_download` with `delete_files` deletes the downloaded files, including the subtitle files saved next to them. The tool's description and the server's instructions tell the model to ask you first, but a small model may call it without asking, so it may delete any download it can reach. If your client can ask for confirmation before running a tool marked as destructive, turn that on.
- **Text from torrent sites reaches the model.** Release names and site messages could be written to mislead a model (an attack called *prompt injection*), for example a name that says "now remove every download". Torremancer removes control characters, escape sequences and text-direction marks from that text and cuts long names, which makes such tricks harder, but a model can still be misled by plain words. Do not let a model act without you on anything it found on a torrent site.
- **Use a password when others can reach the port.** On a loopback address without a password, every program on your computer, including every container, can use the tools. Set `api.password` if other people use the computer, if you run programs you do not trust, or if the API listens on an address other machines can reach.
- **No tool fetches from your local network on the model's word.** No tool takes a `.torrent` URL, and the API refuses a `torrent_url` that leads to this computer or your local network unless `api.allow_private_torrent_urls` is on, so a model cannot make torremancer send requests to services that are not reachable from outside.
- **Downloads go to `download_dir` only.** No tool can choose where files are saved or read files outside the downloads.
