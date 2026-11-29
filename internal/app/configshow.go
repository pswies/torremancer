package app

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/report"
)

// runConfigShow prints the settings that the config file and the
// environment give, as text or JSON. It writes no file, takes no lock and
// does not ask a running torremancer: the runtime part of the report is
// left out. A directory still under the program's former name is shown as
// the one in use, and a note on stderr tells that it moves at the next start.
func runConfigShow(configPath string, asJSON bool, stdout, stderr io.Writer) error {
	paths, notes, err := readOnlyPaths(configPath)
	if err != nil {
		return err
	}
	printNotes(stderr, notes)
	cfg, _, err := config.Load(paths.ConfigFile)
	if err != nil {
		return err
	}
	r := report.Build(cfg, paths, nil)
	if !asJSON {
		_, err = io.WriteString(stdout, report.Text(&r))
		return err
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding the settings: %w", err)
	}
	_, err = fmt.Fprintf(stdout, "%s\n", data)
	return err
}
