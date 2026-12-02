// Command ed2khashcheck verifies an eD2k file hash using the project's own
// protocol.HashFromHashSet (piece MD4s concatenated, then MD4).
package main

import (
	"fmt"
	"io"
	"os"
	"time"

	"github.com/asdfgh129/gobitmule/internal/ed2k"
	"github.com/asdfgh129/gobitmule/internal/ed2k/protocol"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: ed2khashcheck <file> <expected-hex>")
		os.Exit(2)
	}
	f, err := os.Open(os.Args[1])
	if err != nil {
		panic(err)
	}
	defer f.Close()
	start := time.Now()
	var hashes []protocol.Hash
	buf := make([]byte, goed2k.PieceSize)
	for {
		n, err := io.ReadFull(f, buf)
		if n > 0 {
			h, e := protocol.HashFromData(buf[:n])
			if e != nil {
				panic(e)
			}
			hashes = append(hashes, h)
		}
		if err == io.EOF {
			break
		}
		if err != nil && err != io.ErrUnexpectedEOF {
			panic(err)
		}
		if err == io.ErrUnexpectedEOF {
			break
		}
	}
	root := protocol.HashFromHashSet(hashes)
	want := os.Args[2]
	fmt.Printf("bytes=%d pieces=%d elapsed=%v\n", statSize(os.Args[1]), len(hashes), time.Since(start))
	fmt.Printf("computed=%s\nexpected=%s\nmatch=%v\n", root.String(), want, root.String() == want)
	if !root.Equal(protocol.MustHashFromString(want)) {
		os.Exit(1)
	}
}

func statSize(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return -1
	}
	return st.Size()
}
