package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/pswies/torremancer/internal/api"
	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/core"
	"github.com/pswies/torremancer/internal/report"
	"github.com/pswies/torremancer/internal/sanitize"
	"github.com/pswies/torremancer/internal/torrent"
)

// runServe runs the engine and the HTTP API without the terminal
// interface until ctx ends or the server fails. listen, when set,
// replaces api.listen.
func runServe(ctx context.Context, env *Env, listen string) error {
	cfg := env.Config
	log := env.Logger
	if listen != "" {
		cfg.SetListenFromCommandLine(listen)
	}
	listen = cfg.API.Listen
	if err := api.CheckListen(listen, cfg.API.Password); err != nil {
		return err
	}
	out := &lineWriter{w: env.Stdout}

	if env.FirstRun {
		cfg.Subtitles.Languages = nil
		if err := config.Save(env.Paths.ConfigFile, cfg); err != nil {
			return fmt.Errorf("writing the default config file: %w", err)
		}
		log.Info("wrote the default config file", "path", env.Paths.ConfigFile)
		out.printf("wrote the default config file %s", env.Paths.ConfigFile)
	}
	if len(cfg.Subtitles.Languages) == 0 {
		log.Warn("no subtitle languages are set; subtitles are skipped", "config", env.Paths.ConfigFile)
		out.printf("no subtitle languages are set, so subtitles are skipped until subtitles.languages is filled in in %s", env.Paths.ConfigFile)
	}

	if !cfg.Search.GeneralSitesDecided() {
		hint := generalSitesHint(env.Paths.ConfigFile)
		log.Info(hint)
		_, _ = fmt.Fprintln(env.Stderr, hint)
	}

	rt, err := startRuntime(ctx, env, func(c core.Change) { out.printf("%s: %s", c.Kind, describe(c.Name, c.ID)) })
	if err != nil {
		return err
	}
	rt.startPump(func(ev torrent.EngineEvent) {
		name := ""
		if st, ok := rt.core.Download(ev.ID); ok {
			name = st.Name
		}
		line := ev.Kind.String()
		if ev.ID != "" {
			line += ": " + describe(name, ev.ID)
		}
		if ev.Err != nil {
			line += ": " + sanitize.Text(ev.Err.Error())
		}
		out.printf("%s", line)
	})
	for _, w := range rt.warnings {
		out.printf("warning: %s", w)
	}

	srv, err := rt.startAPI(listen, func(addr string) {
		state := apiReport(addr, cfg.API.Password)
		rt.setAPIState(func() report.API { return state })
	})
	if err != nil {
		return errors.Join(fmt.Errorf("cannot start the API: %w", err), rt.close())
	}
	out.printf("API listening on http://%s/api/v1", srv.Addr())
	out.printf("MCP for language models on http://%s%s", srv.Addr(), api.MCPPath)

	var serveErr error
	select {
	case <-ctx.Done():
		out.printf("stopping")
	case <-srv.Done():
		serveErr = srv.Err()
		out.printf("the API stopped: %v", serveErr)
	}
	apiErr := srv.Shutdown()
	if apiErr != nil {
		apiErr = fmt.Errorf("api: %w", apiErr)
	}
	shutErr := rt.close()
	out.printf("stopped")
	return errors.Join(serveErr, apiErr, shutErr)
}

// generalSitesHint tells how to turn the general torrent sites on.
func generalSitesHint(configFile string) string {
	return fmt.Sprintf("General torrent sites are off. To search them too, set search.general_sites = %q in %s; "+
		"you are responsible for what you download.", config.GeneralSitesOn, configFile)
}

// describe names a download for an output line.
func describe(name string, id torrent.ID) string {
	if name == "" {
		return string(id)
	}
	return fmt.Sprintf("%s (%s)", sanitize.Text(name), id)
}

// lineWriter writes whole lines with a timestamp, one at a time.
type lineWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lineWriter) printf(format string, args ...any) {
	line := strings.TrimRight(fmt.Sprintf(format, args...), "\n")
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = fmt.Fprintf(l.w, "%s %s\n", time.Now().Format(time.DateTime), line)
}
