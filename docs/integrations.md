# Integrations

This page introduces the two ways other programs control torremancer, the local HTTP API and the MCP server for language models; the [README](../README.md) is the short introduction.

## Local HTTP API

Other programs on your computer can control torremancer over HTTP while it runs: search, download a clear match, list, pause, resume, reorder and remove downloads, fetch subtitles again, and read the status and the settings in effect. Answers are JSON. The API is off by default.

- Set `api.enabled = true` to start it with the terminal interface; the status bar then shows `API 127.0.0.1:42070`, or why the API could not start.
- Or run `torremancer serve`, which runs the downloads and the API without the terminal interface and prints one line per event.

```sh
curl -s http://127.0.0.1:42070/api/v1/downloads
curl -s -H "Content-Type: application/json" -d '{"query": "noc żywych trupów", "dry_run": true}' http://127.0.0.1:42070/api/v1/grab
```

`grab` searches and downloads only when the match is clear: one title that matches your query, with the year, season or episode you asked for, and a good release with at least 5 seeders. Otherwise it answers why not and lists the candidates.

The API listens only on this computer unless you change `api.listen`, and then it needs a password. It refuses requests from web pages. Every endpoint, with examples, and the protection in detail are in [docs/api.md](api.md).

## Language models (MCP)

A language model on your computer can use torremancer through tools: search, download a clear match, follow, pause, resume, reorder and remove downloads, fetch subtitles, and read the settings in effect. torremancer is an MCP server (Model Context Protocol, the standard that lets a client program offer tools to a model). The model needs a client program that speaks MCP, such as LM Studio, Open WebUI, Goose or Continue; a model served by Ollama works through such a client.

There are two ways to connect, with the same tools; both need torremancer running with the API on (`torremancer serve`, or `api.enabled = true`; see [Configuration](guide.md#configuration)):

- **URL form:** the client sends its requests to `http://127.0.0.1:42070/mcp`, behind the same password and checks as the API.
- **Command form:** the client starts `torremancer mcp`, which passes each tool call to the running torremancer's API.

The model can delete downloaded files with `remove_download`, and the names of torrents it reads come from torrent sites, so let it act only on what you asked for. Ready-to-paste configurations for LM Studio, Open WebUI and other clients, the list of tools, and the safety notes are in [docs/mcp.md](mcp.md).
