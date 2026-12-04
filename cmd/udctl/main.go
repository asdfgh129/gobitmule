// udctl is the standalone CLI entrypoint. The unified GoBitMule binary uses
// internal/ctlcmd directly; this wrapper keeps the old command available.
package main

import (
	"os"

	"github.com/asdfgh129/gobitmule/internal/ctlcmd"
)

func main() {
	ctlcmd.ProgramName = "udctl"
	ctlcmd.Run(os.Args[1:])
}
