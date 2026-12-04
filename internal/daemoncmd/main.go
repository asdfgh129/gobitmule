// Package daemoncmd owns the udd daemon entrypoint. It is importable so the
// unified GoBitMule binary can start the same daemon without duplicating flags.
package daemoncmd

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/asdfgh129/gobitmule/internal/app"
	"github.com/asdfgh129/gobitmule/internal/version"
)

// ProgramName is used in help/version/error output by the calling binary.
var ProgramName = "udd"

// Run parses daemon flags and blocks until the daemon exits.
func Run(args []string) {
	fs := flag.NewFlagSet(ProgramName, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var opts app.Options
	showVersion := fs.Bool("version", false, "print build version and exit")
	fs.StringVar(&opts.ConfigPath, "config", "", "path to config.yaml")
	fs.StringVar(&opts.Listen, "listen", "", "override listen address, e.g. 127.0.0.1:0")
	fs.StringVar(&opts.Dir, "dir", "", "override download directory")
	fs.StringVar(&opts.DBPath, "db", "", "override SQLite database path")
	fs.StringVar(&opts.LogLevel, "log-level", "", "debug|info|warn|error")
	fs.BoolVar(&opts.InsecurePlugins, "insecure-plugins", false,
		"skip plugin rule-pack signature verification (local development only)")
	fs.BoolVar(&opts.OpenBrowser, "open-browser", true,
		"open the Web console in the default browser at startup (loopback listeners only)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		os.Exit(2)
	}
	if *showVersion {
		fmt.Println(ProgramName, version.String())
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := app.Run(ctx, opts); err != nil {
		fmt.Fprintln(os.Stderr, ProgramName+":", err)
		os.Exit(1)
	}
}
