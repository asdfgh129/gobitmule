package ed2ktransport

// Disk-backed resume reconstruction. The engine's resume JSON is the index of
// which pieces are already on disk; when that index is lost (bug, crash before
// autosave, manual deletion) the .part file still holds the real bytes. This
// file rebuilds the index from the data — eD2k defines a piece hash as the MD4
// of that piece's bytes, so a fully-present piece can always be re-derived.
//
// Two safety rules:
//   - Only pieces whose full bytes are on disk are marked. A trailing partial
//     piece is never promoted to complete.
//   - When the resume still carries expected hashes, a piece is marked only on
//     an exact match; the hashes are authoritative over whatever is on disk.
//     Rebuild-from-disk is the fallback only when those hashes are gone.

import (
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	goed2k "github.com/asdfgh129/gobitmule/internal/ed2k"
	"github.com/asdfgh129/gobitmule/internal/ed2k/protocol"
)

// RebuildResumeFromDiskResult describes one reconstruction pass.
type RebuildResumeFromDiskResult struct {
	Mode           string // "expected-hash" or "rebuild-from-disk"
	OnDisk         int64
	FullSize       int64
	Pieces         int
	Matched        int
	MatchedIndexes []int
	BytesRecovered int64
	Changed        bool
}

// RebuildResumeFromDisk repairs a resume file whose transfer bitmap is missing
// or empty but whose part file still holds downloaded bytes. It is used by the
// startup self-heal path and by the CLI repair tool.
//
// fullSize is the file size from the ed2k link (essential in rebuild mode: the
// piece count cannot be guessed from a partial file). fileHash is the transfer's
// eD2k hash, needed only when the resume lost the whole transfer record. apply
// writes the repaired state back; with apply=false the call is a dry run.
func RebuildResumeFromDisk(statePath, target string, fullSize int64, fileHash protocol.Hash,
	apply bool, logger *slog.Logger) (*RebuildResumeFromDiskResult, error) {
	res := &RebuildResumeFromDiskResult{}
	store := goed2k.NewFileClientStateStore(statePath)
	state, err := store.Load()
	if err != nil {
		return nil, fmt.Errorf("load resume state: %w", err)
	}

	var tr *goed2k.ClientTransferState
	wantPath := filepath.Clean(target)
	if decoded, err := url.QueryUnescape(wantPath); err == nil {
		wantPath = filepath.Clean(decoded)
	}
	for i := range state.Transfers {
		candidate := filepath.Clean(state.Transfers[i].TargetPath)
		if decoded, err := url.QueryUnescape(candidate); err == nil {
			candidate = filepath.Clean(decoded)
		}
		// The aggregate state file holds several transfers. Match by the
		// authoritative hash first: the target path can differ in escaping or
		// drive-letter casing, while the hash cannot.
		if fileHash != (protocol.Hash{}) && state.Transfers[i].Hash.Equal(fileHash) {
			tr = &state.Transfers[i]
			break
		}
		if candidate == wantPath {
			tr = &state.Transfers[i]
			break
		}
	}

	var expected []protocol.Hash
	if tr != nil && tr.ResumeData != nil {
		expected = tr.ResumeData.Hashes
	}
	rebuildMode := len(expected) == 0
	if rebuildMode && fullSize <= 0 {
		return nil, fmt.Errorf("resume has no piece hashes: full file size is required to rebuild from disk")
	}
	res.Mode = "expected-hash"
	if rebuildMode {
		res.Mode = "rebuild-from-disk"
	}

	effectiveSize := fullSize
	if tr != nil && tr.Size > 0 {
		if fullSize > 0 && tr.Size != fullSize {
			if logger != nil {
				logger.Warn("ed2k resume size disagrees with ed2k link; using link size",
					"resume", tr.Size, "link", fullSize)
			}
		} else if fullSize == 0 {
			effectiveSize = tr.Size
		}
	}
	if effectiveSize <= 0 {
		return nil, fmt.Errorf("no usable full file size for %s", target)
	}
	res.FullSize = effectiveSize
	numPieces := int((effectiveSize + goed2k.PieceSize - 1) / goed2k.PieceSize)
	if numPieces <= 0 {
		return nil, fmt.Errorf("full file size %d yields no pieces", effectiveSize)
	}
	res.Pieces = numPieces

	f, err := os.Open(target)
	if err != nil {
		return nil, fmt.Errorf("open part file: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat part file: %w", err)
	}
	res.OnDisk = info.Size()

	buf := make([]byte, goed2k.PieceSize)
	rebuilt := make([]protocol.Hash, numPieces)
	matched := make([]int, 0, numPieces)
	for i := 0; i < numPieces; i++ {
		want := goed2k.PieceSize
		if rem := effectiveSize - int64(i)*goed2k.PieceSize; rem < want {
			want = rem
		}
		// A piece is resumable only when ALL of its bytes are present.
		if int64(i)*goed2k.PieceSize+int64(want) > res.OnDisk {
			break
		}
		n, readErr := io.ReadFull(f, buf[:want])
		if readErr != nil {
			return nil, fmt.Errorf("read piece %d: %w", i, readErr)
		}
		h, hashErr := protocol.HashFromData(buf[:n])
		if hashErr != nil {
			return nil, fmt.Errorf("hash piece %d: %w", i, hashErr)
		}
		rebuilt[i] = h
		keep := false
		if rebuildMode {
			keep = true
		} else if i < len(expected) && h.Equal(expected[i]) {
			keep = true
		}
		if keep {
			matched = append(matched, i)
			res.BytesRecovered += int64(n)
		}
	}
	res.Matched = len(matched)
	res.MatchedIndexes = matched

	// In rebuild mode every piece hash was derived from disk bytes. If the
	// file is fully present, verify the reconstructed hash set against the
	// authoritative file hash from the ed2k link before trusting it. A mismatch
	// means some on-disk piece is corrupt; marking it complete would freeze in
	// bad data, so fail closed and let the caller start from zero.
	if rebuildMode && fileHash != (protocol.Hash{}) && res.OnDisk >= effectiveSize {
		if !protocol.HashFromHashSet(rebuilt).Equal(fileHash) {
			return nil, fmt.Errorf("rebuilt hash set does not match ed2k file hash %s; part file may be corrupt", fileHash.String())
		}
	}

	if logger != nil {
		logger.Info("ed2k resume disk scan", "file", filepath.Base(target),
			"mode", res.Mode, "onDisk", res.OnDisk, "fullSize", effectiveSize,
			"pieces", numPieces, "matched", len(matched), "bytes", res.BytesRecovered)
	}
	if !apply || len(matched) == 0 {
		return res, nil
	}

	// Recreate the transfer record if the whole entry was lost. The ed2k link
	// hash is authoritative; only the standalone repair CLI (which has no
	// link) falls back to the lower-case hash encoded in a legacy file name.
	// The shared engine state file is named engine-state.json, so deriving
	// from its name here would always fail and discard the recovered bitmap.
	if tr == nil {
		hash := fileHash
		if hash == (protocol.Hash{}) {
			base := strings.TrimSuffix(strings.ToLower(filepath.Base(statePath)), ".json")
			fromName, herr := protocol.HashFromString(base)
			if herr != nil || !strings.EqualFold(fromName.String(), base) {
				return nil, fmt.Errorf("cannot derive transfer hash from resume file name %q", base)
			}
			hash = fromName
		}
		state.Transfers = append(state.Transfers, goed2k.ClientTransferState{
			Hash:       hash,
			Size:       effectiveSize,
			CreateTime: info.ModTime().UnixMilli(),
			TargetPath: target,
			ResumeData: &protocol.TransferResumeData{},
		})
		tr = &state.Transfers[len(state.Transfers)-1]
	}
	tr.Size = effectiveSize
	tr.TargetPath = target
	if tr.ResumeData == nil {
		tr.ResumeData = &protocol.TransferResumeData{}
	}
	rd := tr.ResumeData
	rd.Pieces = protocol.NewBitField(numPieces)
	// In rebuild mode we deliberately do NOT persist the disk-derived hashes:
	// they only cover pieces already present, and transfer.OnPieceHashCompleted
	// compares by index against hashSet — a partial set would make every
	// not-yet-downloaded piece look like a hash mismatch. Leaving it empty lets
	// the engine request the authoritative full set from a peer at handshake
	// (HashSetAnswer, verified against the ed2k file hash), while the recovered
	// bitmap still marks the pieces we already hold.
	if !rebuildMode && len(rd.Hashes) == 0 {
		rd.Hashes = rebuilt
	}
	done := make(map[int]bool, len(matched))
	for _, i := range matched {
		rd.Pieces.SetBit(i)
		done[i] = true
	}
	kept := rd.DownloadedBlocks[:0]
	for _, b := range rd.DownloadedBlocks {
		if !done[b.PieceIndex] {
			kept = append(kept, b)
		}
	}
	rd.DownloadedBlocks = kept
	if err := store.Save(state); err != nil {
		return nil, fmt.Errorf("save repaired resume state: %w", err)
	}
	res.Changed = true
	return res, nil
}

// ResumeBitmapMissing reports whether a resume file has no usable transfer
// bitmap for target — the trigger for startup self-heal. It is deliberately
// conservative: a non-empty bitmap is left alone so a healthy resume is never
// rescanned on every launch. fileHash is optional and lets the aggregate
// engine-state.json match a transfer even when its target path is spelled
// differently.
func ResumeBitmapMissing(statePath, target string, fileHash ...protocol.Hash) (bool, error) {
	store := goed2k.NewFileClientStateStore(statePath)
	state, err := store.Load()
	if err != nil {
		return false, fmt.Errorf("load resume state: %w", err)
	}
	wantPath := filepath.Clean(target)
	if decoded, err := url.QueryUnescape(wantPath); err == nil {
		wantPath = filepath.Clean(decoded)
	}
	var hash protocol.Hash
	if len(fileHash) > 0 {
		hash = fileHash[0]
	}
	for i := range state.Transfers {
		tr := &state.Transfers[i]
		candidate := filepath.Clean(tr.TargetPath)
		if decoded, err := url.QueryUnescape(candidate); err == nil {
			candidate = filepath.Clean(decoded)
		}
		byHash := hash != (protocol.Hash{}) && tr.Hash.Equal(hash)
		if !byHash && candidate != wantPath {
			continue
		}
		if tr.ResumeData == nil || tr.ResumeData.Pieces.Len() == 0 || tr.ResumeData.Pieces.Count() == 0 {
			return true, nil
		}
		return false, nil
	}
	return true, nil
}
