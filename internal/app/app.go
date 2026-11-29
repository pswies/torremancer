// Package app parses the command line and wires the application together.
package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/pswies/torremancer/internal/apiclient"
	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/httpx"
	"github.com/pswies/torremancer/internal/logging"
	"github.com/pswies/torremancer/internal/version"
)

// Exit codes returned by Run.
const (
	ExitOK    = 0
	ExitError = 1
	ExitUsage = 2
)

// usageError is a command-line mistake; the usage text has been printed.
type usageError string

func (e usageError) Error() string { return string(e) }

const usage = `Usage: torremancer [flags] [command]

Commands:
  (none)                  start the terminal UI
  serve [--listen addr]   run downloads and the HTTP API without the terminal UI
  mcp [--api url]         offer tools to a language model over standard input and output,
                          using the HTTP API of a running torremancer
  indexers list           list indexer definitions
  indexers check [id...]  run each definition's test query against the live site
  titles list             list title source definitions
  titles check [id...]    run each title source's test query against the live catalogue
  titles lookup <query>   show the other titles a search for query also uses
  config path             print the config file location
  config show [--json]    print the settings in effect, with where each value comes from;
                          secrets show only as set or not set
  version                 print version information

Flags (before the command):
`

// Env is everything a command needs once configuration and logging are set
// up.
type Env struct {
	Config *config.Config
	// FirstRun is true when no config file existed.
	FirstRun bool
	Paths    config.Paths
	Logger   *slog.Logger
	HTTP     *httpx.Client
	Stdin    io.Reader
	Stdout   io.Writer
	Stderr   io.Writer
	// Moved has one line for each directory of the program's former name
	// moved at this start.
	Moved []string
}

// Run executes the command line args (without the program name) and returns
// the process exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	err := run(ctx, args, stdout, stderr)
	var uerr usageError
	switch {
	case err == nil:
		return ExitOK
	case errors.Is(err, flag.ErrHelp):
		return ExitOK
	case errors.As(err, &uerr):
		_, _ = fmt.Fprintf(stderr, "torremancer: %v\n", err)
		return ExitUsage
	default:
		_, _ = fmt.Fprintf(stderr, "torremancer: %v\n", err)
		return ExitError
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("torremancer", flag.ContinueOnError)
	// The flag package prints the usage text itself on a parse error; the
	// error message is printed once, by Run.
	fs.SetOutput(io.Discard)
	debug := fs.Bool("debug", false, "log at debug level")
	configPath := fs.String("config", "", "config file `path` (default $XDG_CONFIG_HOME/torremancer/config.toml)")
	fs.Usage = func() {
		fs.SetOutput(stderr)
		_, _ = fmt.Fprint(stderr, usage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return usageError(err.Error())
	}
	rest := fs.Args()

	cmd := ""
	listen := ""
	apiURL := ""
	if len(rest) > 0 {
		cmd = rest[0]
	}
	switch cmd {
	case "version":
		if len(rest) > 1 {
			return usageErr(fs, "version takes no arguments")
		}
		_, _ = fmt.Fprintln(stdout, version.String())
		return nil
	case "config":
		switch {
		case len(rest) == 2 && rest[1] == "path":
			paths, notes, err := readOnlyPaths(*configPath)
			if err != nil {
				return err
			}
			printNotes(stderr, notes)
			_, _ = fmt.Fprintln(stdout, paths.ConfigFile)
			return nil
		case len(rest) >= 2 && rest[1] == "show":
			cfs := flag.NewFlagSet("config show", flag.ContinueOnError)
			cfs.SetOutput(io.Discard)
			asJSON := cfs.Bool("json", false, "print JSON")
			if err := cfs.Parse(rest[2:]); err != nil {
				if errors.Is(err, flag.ErrHelp) {
					fs.Usage()
					return err
				}
				return usageErr(fs, "config show: "+err.Error())
			}
			if cfs.NArg() > 0 {
				return usageErr(fs, "config show takes no arguments besides --json")
			}
			return runConfigShow(*configPath, *asJSON, stdout, stderr)
		}
		return usageErr(fs, "want: config path | config show [--json]")
	case "indexers":
		if len(rest) < 2 || (rest[1] != "list" && rest[1] != "check") {
			return usageErr(fs, "want: indexers list | indexers check [id...]")
		}
		if rest[1] == "list" && len(rest) > 2 {
			return usageErr(fs, "indexers list takes no arguments")
		}
	case "titles":
		if len(rest) < 2 || (rest[1] != "list" && rest[1] != "check" && rest[1] != "lookup") {
			return usageErr(fs, "want: titles list | titles check [id...] | titles lookup <query>")
		}
		if rest[1] == "list" && len(rest) > 2 {
			return usageErr(fs, "titles list takes no arguments")
		}
		if rest[1] == "lookup" && strings.TrimSpace(strings.Join(rest[2:], " ")) == "" {
			return usageErr(fs, "titles lookup needs a query")
		}
	case "serve":
		sfs := flag.NewFlagSet("serve", flag.ContinueOnError)
		sfs.SetOutput(io.Discard)
		sfs.StringVar(&listen, "listen", "", "API address `host:port`, replacing api.listen for this run")
		if err := sfs.Parse(rest[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fs.Usage()
				return err
			}
			return usageErr(fs, "serve: "+err.Error())
		}
		if sfs.NArg() > 0 {
			return usageErr(fs, "serve takes no arguments besides --listen")
		}
		if listen != "" {
			if err := config.ValidateListen(listen); err != nil {
				return usageErr(fs, "--listen: "+err.Error())
			}
		}
	case "mcp":
		mfs := flag.NewFlagSet("mcp", flag.ContinueOnError)
		mfs.SetOutput(io.Discard)
		mfs.StringVar(&apiURL, "api", "", "address `url` of the API, replacing the one api.listen gives")
		if err := mfs.Parse(rest[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fs.Usage()
				return err
			}
			return usageErr(fs, "mcp: "+err.Error())
		}
		if mfs.NArg() > 0 {
			return usageErr(fs, "mcp takes no arguments besides --api")
		}
		if apiURL != "" {
			if _, err := apiclient.ParseBaseURL(apiURL); err != nil {
				return usageErr(fs, "--api: "+err.Error())
			}
		}
	case "":
	default:
		return usageErr(fs, fmt.Sprintf("unknown command %q", strings.Join(rest, " ")))
	}

	moved, err := moveLegacyDirs(*configPath)
	// The terminal interface shows the moves as a notice instead.
	if cmd != "" || err != nil {
		printNotes(stderr, moved)
	}
	if err != nil {
		return err
	}
	env, closeEnv, err := setup(*configPath, *debug, stdout, stderr)
	if err != nil {
		return err
	}
	defer closeEnv()
	env.Moved = moved
	env.Logger.Info("starting", "version", version.Version, "command", cmd)
	for _, m := range moved {
		env.Logger.Info(m)
	}

	switch {
	case cmd == "":
		return runTUI(ctx, env)
	case cmd == "serve":
		return runServe(ctx, env, listen)
	case cmd == "mcp":
		return runMCP(ctx, env, apiURL)
	case cmd == "titles" && rest[1] == "list":
		return runTitlesList(ctx, env)
	case cmd == "titles" && rest[1] == "check":
		return runTitlesCheck(ctx, env, rest[2:])
	case cmd == "titles":
		return runTitlesLookup(ctx, env, strings.Join(rest[2:], " "))
	case rest[1] == "list":
		return runIndexersList(ctx, env)
	default:
		return runIndexersCheck(ctx, env, rest[2:])
	}
}

// printNotes writes each note on a line of its own, after the program's
// name.
func printNotes(w io.Writer, notes []string) {
	for _, n := range notes {
		_, _ = fmt.Fprintf(w, "torremancer: %s\n", n)
	}
}

func usageErr(fs *flag.FlagSet, msg string) error {
	fs.Usage()
	return usageError(msg)
}

// setup loads the configuration and opens the log. The returned function
// closes the log.
func setup(configPath string, debug bool, stdout, stderr io.Writer) (*Env, func(), error) {
	paths, err := config.DefaultPaths(configPath)
	if err != nil {
		return nil, nil, err
	}
	cfg, found, err := config.Load(paths.ConfigFile)
	if err != nil {
		return nil, nil, err
	}
	logger, closer, err := logging.Open(paths.LogFile, debug)
	if err != nil {
		return nil, nil, err
	}
	env := &Env{
		Config:   cfg,
		FirstRun: !found,
		Paths:    paths,
		Logger:   logger,
		HTTP:     httpx.New(httpx.Options{}),
		Stdin:    os.Stdin,
		Stdout:   stdout,
		Stderr:   stderr,
	}
	return env, func() { _ = closer.Close() }, nil
}
