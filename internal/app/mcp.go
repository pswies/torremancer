package app

import (
	"context"

	"github.com/pswies/torremancer/internal/apiclient"
	"github.com/pswies/torremancer/internal/mcp"
	"github.com/pswies/torremancer/internal/version"
)

// runMCP serves the MCP tools over standard input and output until the
// client closes standard input. It holds no engine and takes no lock: each
// tool call goes to the HTTP API of a running torremancer at apiURL, or
// at the address api.listen gives. Standard output carries protocol
// messages only; everything else goes to the log file.
func runMCP(ctx context.Context, env *Env, apiURL string) error {
	cfg := env.Config
	base := apiURL
	if base == "" {
		var err error
		if base, err = apiclient.BaseURLForListen(cfg.API.Listen); err != nil {
			return err
		}
	}
	client, err := apiclient.New(apiclient.Options{BaseURL: base, Password: cfg.API.Password})
	if err != nil {
		return err
	}
	log := env.Logger.With("component", "mcp")
	log.Info("mcp: serving over standard input and output", "api", client.BaseURL())
	err = mcp.RunStdio(ctx, mcp.NewServer(client, version.Version, log), env.Stdin, env.Stdout)
	log.Info("mcp: stopped")
	return err
}
