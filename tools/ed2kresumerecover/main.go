// Command ed2kresumerecover rescans an eD2k part file and restores the
// verified-piece bitmap in the engine resume JSON. It is a repair tool for
// resumes that lost their transfer record; it never marks a piece whose data
// on disk cannot be accounted for.
//
// Modes mirror the startup self-heal path in the eD2k transport:
//   - resume still has expected hashes: a piece is marked only when its on-disk
//     MD4 matches the stored hash (authoritative).
//   - hashes were lost: -size is required (full file size from the ed2k link)
//     and a fully-present piece is re-derived from its own bytes, which is the
//     eD2k piece hash definition. A trailing partial piece is never marked.
//
// Run with the daemon STOPPED; otherwise autosave overwrites the repaired
// resume file within 10 seconds.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/asdfgh129/gobitmule/internal/ed2k/protocol"
	ed2ktransport "github.com/asdfgh129/gobitmule/internal/transport/ed2k"
)

func main() {
	statePath := flag.String("state", "", "engine resume JSON (ed2k-resume/<hash>.json)")
	target := flag.String("target", "", "part file to rescan")
	size := flag.Int64("size", 0, "full file size from the ed2k link (required when resume hashes are lost)")
	apply := flag.Bool("apply", false, "write recovered bitmap back to the resume JSON")
	flag.Parse()
	if *statePath == "" || *target == "" {
		fmt.Fprintln(os.Stderr, "usage: ed2kresumerecover -state <resume.json> -target <part-file> [-size <full-size>] [-apply]")
		os.Exit(2)
	}

	base := strings.TrimSuffix(strings.ToLower(filepath.Base(*statePath)), ".json")
	fileHash, hashErr := protocol.HashFromString(base)
	if hashErr != nil {
		fmt.Fprintf(os.Stderr, "cannot derive file hash from resume file name %q\n", base)
		os.Exit(1)
	}

	res, err := ed2ktransport.RebuildResumeFromDisk(*statePath, *target, *size,
		fileHash, *apply, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("file=%s onDisk=%d fullSize=%d pieces=%d matched=%d bytesRecoverable=%d mode=%s\n",
		*target, res.OnDisk, res.FullSize, res.Matched, res.Matched, res.BytesRecovered, res.Mode)
	fmt.Printf("matchedIndexes=%v\n", res.MatchedIndexes)
	if !*apply {
		fmt.Println("dry run: pass -apply to write the bitmap back")
	}
}
