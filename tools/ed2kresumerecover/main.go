// Command ed2kresumerecover rescans an eD2k part file against the piece hashes
// already stored in the engine resume state, and (with -apply) restores the
// verified-piece bitmap. It is a repair tool for resumes that were discarded
// by an earlier path bug; it never marks a piece that does not hash-match.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	goed2k "github.com/asdfgh129/gobitmule/internal/ed2k"
	"github.com/asdfgh129/gobitmule/internal/ed2k/protocol"
)

func main() {
	statePath := flag.String("state", "", "engine resume JSON (ed2k-resume/<hash>.json)")
	target := flag.String("target", "", "part file to rescan")
	apply := flag.Bool("apply", false, "write recovered bitmap back to the resume JSON")
	flag.Parse()
	if *statePath == "" || *target == "" {
		fmt.Fprintln(os.Stderr, "usage: ed2kresumerecover -state <resume.json> -target <part-file> [-apply]")
		os.Exit(2)
	}

	store := goed2k.NewFileClientStateStore(*statePath)
	state, err := store.Load()
	if err != nil {
		panic(err)
	}
	var tr *goed2k.ClientTransferState
	for i := range state.Transfers {
		if filepath.Clean(state.Transfers[i].TargetPath) == filepath.Clean(*target) {
			tr = &state.Transfers[i]
			break
		}
	}
	if tr == nil || tr.ResumeData == nil || len(tr.ResumeData.Hashes) == 0 {
		fmt.Fprintln(os.Stderr, "no matching transfer with piece hashes in the resume state")
		os.Exit(1)
	}
	rd := tr.ResumeData
	pieces := rd.Pieces.Len()
	if pieces > len(rd.Hashes) {
		pieces = len(rd.Hashes)
	}

	f, err := os.Open(*target)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	buf := make([]byte, goed2k.PieceSize)
	matched := make([]int, 0, pieces)
	for i := 0; i < pieces; i++ {
		n, readErr := io.ReadFull(f, buf)
		if n == 0 {
			break
		}
		if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
			panic(readErr)
		}
		h, hashErr := protocol.HashFromData(buf[:n])
		if hashErr != nil {
			panic(hashErr)
		}
		if h.Equal(rd.Hashes[i]) {
			matched = append(matched, i)
		}
		if readErr == io.ErrUnexpectedEOF {
			break
		}
	}
	st, _ := os.Stat(*target)
	fmt.Printf("file=%s size=%d pieces=%d hashMatched=%d bytesRecoverable=%d\n",
		*target, st.Size(), pieces, len(matched), int64(len(matched))*goed2k.PieceSize)
	fmt.Printf("matchedIndexes=%v\n", matched)

	if *apply {
		done := make(map[int]bool, len(matched))
		for _, i := range matched {
			rd.Pieces.SetBit(i)
			done[i] = true
		}
		// Partial blocks belonging to a now-verified piece must not be
		// replayed over it during restore.
		kept := rd.DownloadedBlocks[:0]
		for _, b := range rd.DownloadedBlocks {
			if !done[b.PieceIndex] {
				kept = append(kept, b)
			}
		}
		rd.DownloadedBlocks = kept
		if err := store.Save(state); err != nil {
			panic(err)
		}
		fmt.Printf("applied: verified pieces=%d/%d, partial blocks kept=%d\n",
			rd.Pieces.Count(), rd.Pieces.Len(), len(rd.DownloadedBlocks))
	}
}
