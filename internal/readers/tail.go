//go:build darwin || linux || windows

package readers

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

const (
	maxTailBytes = 1 << 20
	maxTailRows  = 1000
	maxTailLine  = 256 << 10
)

var ErrTailReset = errors.New("tail source identity or history changed; reset checkpoint after review")

// TailCheckpoint is intentionally opaque to callers. It binds a canonical
// file path and OS file identity to the byte offset after the last complete
// NDJSON line, plus that line's SHA-256. It is not a durable event ID; callers
// should persist it only alongside their source identity and ingest results.
type tailCheckpoint struct {
	Version int    `json:"v"`
	Path    string `json:"p"`
	Device  uint64 `json:"d"`
	Inode   uint64 `json:"i"`
	High    uint64 `json:"ih,omitempty"`
	Offset  int64  `json:"o"`
	Digest  string `json:"h"`
}

// TailBatch is a bounded set of complete source lines. Rows omit the newline.
// Partial is true when the file ends in an incomplete line; the checkpoint
// does not advance over that tail, so the next call rereads it after append.
type TailBatch struct {
	Rows       [][]byte
	Checkpoint string
	Partial    bool
}

// ReadTail reads at most 1 MiB and 1000 complete NDJSON rows from a local
// regular file. Pass an empty checkpoint to start at byte zero. A partial
// trailing line is retained for the next call. Rotation, truncation, path
// replacement or changed bytes immediately before the offset return
// ErrTailReset; callers must make the reset visible and explicitly choose a
// new baseline. Re-reading a checkpoint returns no already-committed rows.
func ReadTail(path, token string) (TailBatch, error) {
	f, err := OpenLocalSource(path)
	if err != nil {
		return TailBatch{}, err
	}
	defer f.Close()
	canonical, err := sourcePath(f.File)
	if err != nil {
		return TailBatch{}, err
	}
	state := tailCheckpoint{Version: 1, Path: canonical, Device: f.id.device, Inode: f.id.inode, High: f.id.high}
	if token != "" {
		if len(token) > base64.RawURLEncoding.EncodedLen(4096) {
			return TailBatch{}, errors.New("invalid opaque tail checkpoint")
		}
		decoded, err := base64.RawURLEncoding.DecodeString(token)
		// Missing fields in a token must never inherit the new file's identity.
		state = tailCheckpoint{}
		if err != nil || len(decoded) > 4096 || json.Unmarshal(decoded, &state) != nil || state.Version != 1 || state.Offset < 0 {
			return TailBatch{}, errors.New("invalid opaque tail checkpoint")
		}
		if state.Path != canonical || state.Device != f.id.device || state.Inode != f.id.inode ||
			state.High != f.id.high || f.InitialSize() < state.Offset {
			return TailBatch{}, ErrTailReset
		}
		if err := verifyTailAnchor(f.File, state); err != nil {
			return TailBatch{}, err
		}
	}

	if _, err := f.Seek(state.Offset, io.SeekStart); err != nil {
		return TailBatch{}, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxTailBytes+1))
	if err != nil {
		return TailBatch{}, err
	}
	batch := TailBatch{Rows: make([][]byte, 0, maxTailRows)}
	consumed := int64(0)
	lastDigest := state.Digest
	var used int
	for used < len(data) && len(batch.Rows) < maxTailRows && used < maxTailBytes {
		rel := bytes.IndexByte(data[used:], '\n')
		if rel < 0 {
			if len(data)-used > maxTailLine {
				return TailBatch{}, errors.New("incomplete NDJSON line exceeds 256 KiB")
			}
			batch.Partial = true
			break
		}
		end := used + rel
		if end+1 > maxTailBytes {
			break
		}
		if end-used == 0 || end-used > maxTailLine {
			return TailBatch{}, errors.New("expected non-empty NDJSON line up to 256 KiB")
		}
		row := append([]byte(nil), data[used:end]...)
		if !json.Valid(row) {
			return TailBatch{}, errors.New("invalid NDJSON source line")
		}
		batch.Rows = append(batch.Rows, row)
		lastDigest = digestLine(row)
		used = end + 1
		consumed = int64(used)
	}
	state.Offset += consumed
	state.Digest = lastDigest
	batch.Checkpoint, err = encodeTailCheckpoint(state)
	if err != nil {
		return TailBatch{}, err
	}
	if err := f.Verify(state.Offset); err != nil {
		return TailBatch{}, err
	}
	return batch, nil
}

func digestLine(row []byte) string {
	sum := sha256.Sum256(row)
	return hex.EncodeToString(sum[:])
}

func encodeTailCheckpoint(cp tailCheckpoint) (string, error) {
	data, err := json.Marshal(cp)
	if err != nil {
		return "", err
	}
	if len(data) > 4096 {
		return "", errors.New("source path exceeds the tail checkpoint limit")
	}
	return base64.RawURLEncoding.EncodeToString(data), nil
}

func verifyTailAnchor(f *os.File, cp tailCheckpoint) error {
	if cp.Offset == 0 {
		if cp.Digest != "" {
			return ErrTailReset
		}
		return nil
	}
	if cp.Digest == "" {
		return ErrTailReset
	}
	start := cp.Offset - 1
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return err
	}
	var last [1]byte
	if _, err := io.ReadFull(f, last[:]); err != nil || last[0] != '\n' {
		return errors.Join(ErrTailReset, err)
	}
	from := start - maxTailLine
	if from < 0 {
		from = 0
	}
	if _, err := f.Seek(from, io.SeekStart); err != nil {
		return err
	}
	window, err := io.ReadAll(io.LimitReader(f, start-from+1))
	if err != nil || int64(len(window)) != start-from+1 || window[len(window)-1] != '\n' {
		return errors.Join(ErrTailReset, err)
	}
	lineStart := 0
	if i := bytes.LastIndexByte(window[:len(window)-1], '\n'); i >= 0 {
		lineStart = i + 1
	}
	line := window[lineStart : len(window)-1]
	if len(line) == 0 || len(line) > maxTailLine || digestLine(line) != cp.Digest {
		return fmt.Errorf("%w: last complete line digest changed", ErrTailReset)
	}
	return nil
}
