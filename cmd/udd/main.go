// udd is the standalone daemon entrypoint. The unified GoBitMule binary uses
// internal/daemoncmd directly; this wrapper is kept for compatibility.
package main

import (
	"os"

	"github.com/asdfgh129/gobitmule/internal/daemoncmd"
)

func main() {
	daemoncmd.ProgramName = "udd"
	daemoncmd.Run(os.Args[1:])
}
