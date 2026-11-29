// Package mcp offers torremancer's operations as tools of an MCP server
// (Model Context Protocol), so that a language model can search, download
// and manage downloads. The tools call a Backend: the API server itself
// when served at /mcp, or a client of a running torremancer's API for the
// mcp command.
package mcp

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pswies/torremancer/internal/api"
	"github.com/pswies/torremancer/internal/report"
)

// Backend is what the tools need: the operations of the HTTP API.
// *api.Server and *apiclient.Client both implement it.
type Backend interface {
	Status(ctx context.Context) (api.Status, error)
	Config(ctx context.Context) (report.Report, error)
	Indexers(ctx context.Context) (api.IndexerList, error)
	Search(ctx context.Context, req api.SearchRequest) (api.SearchResult, error)
	Grab(ctx context.Context, req api.GrabRequest) (api.GrabResult, error)
	ListDownloads(ctx context.Context) ([]api.Download, error)
	AddDownload(ctx context.Context, req api.AddRequest) (api.Download, error)
	GetDownload(ctx context.Context, id string) (api.Download, error)
	PauseDownload(ctx context.Context, id string) (api.Download, error)
	ResumeDownload(ctx context.Context, id string) (api.Download, error)
	RemoveDownload(ctx context.Context, id string, deleteFiles bool) (api.Removed, error)
	FetchSubtitles(ctx context.Context, id string, langs []string) (api.SubtitlesStarted, error)
	MoveDownload(ctx context.Context, id string, req api.MoveRequest) (api.Moved, error)
}

// SessionIdleTimeout ends an HTTP session that has sent no request for
// this long; the client then starts a new one.
const SessionIdleTimeout = time.Hour

// Instructions tells the model what the server is for and how to use it
// safely.
const Instructions = "Torremancer searches torrent sites and downloads films, TV shows and music to this computer, " +
	"then fetches subtitles for the videos. To get something, first call grab with dry_run set to true: it says what would be " +
	"downloaded, or why the match is not clear, without downloading. Then call grab again without dry_run. " +
	"For music, set kind to music in search and grab. " +
	"Use search only to show the user the choices, and download only for a release the user picked. " +
	"Use list_downloads to follow the downloads; move_download changes which waiting download starts next. remove_download with delete_files set to true deletes the " +
	"downloaded files for good, so ask the user before doing that. get_config shows how torremancer is set up."

// NewServer returns an MCP server whose tools call b. version is
// torremancer's version; log receives the library's warnings and errors.
func NewServer(b Backend, version string, log *slog.Logger) *sdk.Server {
	s := sdk.NewServer(&sdk.Implementation{Name: "torremancer", Title: "Torremancer", Version: version}, &sdk.ServerOptions{
		Instructions: Instructions,
		Logger:       libraryLogger(log),
		Capabilities: &sdk.ServerCapabilities{Tools: &sdk.ToolCapabilities{}},
	})
	addTools(s, &tools{b: b})
	return s
}

// Handler serves s over streamable HTTP. It must be mounted behind the
// API's guard, which checks the Host and Origin headers, the password and
// the body size; the library's own Host check is turned off because it
// refuses the names of api.allowed_hosts.
func Handler(s *sdk.Server, log *slog.Logger) http.Handler {
	return sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return s }, &sdk.StreamableHTTPOptions{
		DisableLocalhostProtection: true,
		MaxRequestBodyBytes:        api.MaxBodyBytes,
		SessionTimeout:             SessionIdleTimeout,
		Logger:                     libraryLogger(log),
	})
}

// RunStdio serves s over newline-delimited JSON on in and out until the
// client closes in or ctx ends. Nothing but protocol messages is written to
// out.
func RunStdio(ctx context.Context, s *sdk.Server, in io.Reader, out io.Writer) error {
	err := s.Run(ctx, &sdk.IOTransport{Reader: io.NopCloser(in), Writer: nopWriteCloser{out}})
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, sdk.ErrConnectionClosed) || errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// libraryLogger keeps the library's warnings and errors; it logs every
// session's start and end at the info level.
func libraryLogger(log *slog.Logger) *slog.Logger {
	if log == nil {
		return nil
	}
	return slog.New(warnings{log.Handler()})
}

type warnings struct{ slog.Handler }

func (w warnings) Enabled(ctx context.Context, l slog.Level) bool {
	return l >= slog.LevelWarn && w.Handler.Enabled(ctx, l)
}

func (w warnings) WithAttrs(attrs []slog.Attr) slog.Handler {
	return warnings{w.Handler.WithAttrs(attrs)}
}

func (w warnings) WithGroup(name string) slog.Handler { return warnings{w.Handler.WithGroup(name)} }

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
