// GoBitMule is the single daily-use binary: it starts the daemon by default
// and exposes the former udctl commands as CLI subcommands.
//
//	GoBitMule                       start the daemon
//	GoBitMule --config config.yaml  start the daemon with flags
//	GoBitMule ctl list              CLI via explicit subcommand
//	GoBitMule list                  same CLI without the ctl prefix
//	GoBitMule daemon --config ...   explicit daemon subcommand
package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/asdfgh129/gobitmule/internal/ctlcmd"
	"github.com/asdfgh129/gobitmule/internal/daemoncmd"
)

// cliCommands are accepted without the `ctl` prefix for a short CLI syntax.
// Anything starting with '-' is a daemon flag and never reaches this set.
var cliCommands = map[string]bool{
	"add": true, "list": true, "show": true, "pause": true, "resume": true,
	"cancel": true, "rm": true, "resolve": true, "capabilities": true,
	"stats": true, "health": true, "config": true, "plugin": true,
	"version": true, "backup": true, "restore": true, "migrate": true,
}

type routeKind int

const (
	routeDaemon routeKind = iota
	routeCLI
	routeHelp
	routeUnknown
)

// route is kept separate from main so the dispatch table can be unit-tested
// without starting a daemon or a CLI command.
func route(args []string) (routeKind, []string) {
	if len(args) == 0 {
		return routeDaemon, args
	}
	switch args[0] {
	case "ctl":
		return routeCLI, args[1:]
	case "daemon":
		return routeDaemon, args[1:]
	case "help", "--help", "-h":
		return routeHelp, nil
	}
	if cliCommands[args[0]] {
		return routeCLI, args
	}
	if strings.HasPrefix(args[0], "-") {
		return routeDaemon, args
	}
	return routeUnknown, args
}

func main() {
	kind, args := route(os.Args[1:])
	daemoncmd.ProgramName = "GoBitMule"
	switch kind {
	case routeDaemon:
		daemoncmd.Run(args)
	case routeCLI:
		ctlcmd.ProgramName = "GoBitMule"
		ctlcmd.Run(args)
	case routeHelp:
		unifiedUsage()
	default:
		fmt.Fprintf(os.Stderr, "GoBitMule: 未知命令 %q\n", args[0])
		unifiedUsage()
		os.Exit(2)
	}
}

func unifiedUsage() {
	fmt.Fprintln(os.Stderr, `GoBitMule — 单二进制入口

启动 daemon:
  GoBitMule [--config config.yaml] [--listen 127.0.0.1:50196] [--open-browser=false]

控制已运行的 daemon:
  GoBitMule ctl <command>      例如 GoBitMule ctl add <magnet> / ctl list
  GoBitMule <command>          支持 add/list/show/pause/resume/cancel/rm/resolve/
                               capabilities/stats/health/config/plugin/version/
                               backup/restore/migrate
  GoBitMule daemon [flags]     显式启动 daemon（等同第一行）

查看 CLI 完整用法: GoBitMule ctl -h`)
}
