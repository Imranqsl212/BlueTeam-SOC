package app

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
	"bluesoc/internal/readers"
)

// The cursor and event writes share one SQLite transaction. Scope is derived
// from the operator's stable alias, never a path or a field inside the export.
type fileCursor struct {
	Bytes  int    `json:"bytes"`
	Lines  int    `json:"lines"`
	Digest string `json:"digest"`
}
type SyncReport struct {
	Workspace  string         `json:"workspace"`
	RuleDigest string         `json:"rule_digest,omitempty"`
	Committed  bool           `json:"committed"`
	Before     int            `json:"before"`
	Through    int            `json:"through"`
	Pending    int            `json:"pending"`
	Partial    bool           `json:"partial_line"`
	Summary    ingest.Summary `json:"summary"`
}

var fileAlias = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

func readExport(path string) ([]byte, error) {
	const capBytes = 16 << 20
	bad := errors.New("select a readable regular file up to 16 MiB")
	f, err := readers.OpenLocalSource(path)
	if errors.Is(err, readers.ErrSourceType) {
		return nil, bad
	}
	if err != nil {
		return nil, errSyncSourceUnavailable
	}
	defer f.Close()
	if f.InitialSize() > capBytes {
		return nil, bad
	}
	b, err := io.ReadAll(io.LimitReader(f, capBytes+1))
	if err != nil || len(b) > capBytes || int64(len(b)) < f.InitialSize() {
		return nil, bad
	}
	if err := f.Verify(int64(len(b))); err != nil {
		return nil, errors.New("source changed during read, check rotation before continuing")
	}
	return b, nil
}

// Preview uses read-only SQL. Include duplicates within the selected page.
func pagePreview(tx *sql.Tx, cfg ingest.Settings, rows string) (ingest.Summary, error) {
	seen := map[string]string{}
	var count, size int
	if err := tx.QueryRow("SELECT count(*),coalesce(sum(length(raw)),0) FROM originals WHERE w=?", cfg.Workspace).Scan(&count, &size); err != nil {
		return ingest.Summary{}, err
	}
	return ingest.Read(strings.NewReader(rows), cfg, time.Now(), func(e model.Event, raw []byte) (string, error) {
		h, ok := seen[e.ID]
		if !ok {
			err := tx.QueryRow("SELECT hash FROM events WHERE w=? AND id=?", cfg.Workspace, e.ID).Scan(&h)
			if err == sql.ErrNoRows {
				count++
				size += len(raw)
				if count > maxRows || size > 16<<20 {
					return "", errors.New("workspace limit exceeded (10,000 rows or 16 MiB)")
				}
				seen[e.ID] = e.Hash
				return "accepted", nil
			}
			if err != nil {
				return "", err
			}
		}
		if h != e.Hash {
			return "conflict", nil
		}
		return "duplicate", nil
	})
}

func (s *Store) SyncFile(ctx context.Context, path, format, source string, batch int, apply bool) (SyncReport, error) {
	result := SyncReport{Summary: ingest.Summary{Issues: []ingest.Issue{}}}
	if batch < 1 || batch > 500 || !fileAlias.MatchString(source) {
		return result, errors.New("use a 1–64 character source alias and a batch of 1–500")
	}
	version := 0
	for _, m := range readers.Manifests() {
		if m.ID == format {
			version = m.Version
		}
	}
	if version == 0 {
		return result, errors.New("choose a registered export format")
	}
	data, err := readExport(path)
	if err != nil {
		return result, err
	}
	w := "stream-" + hash(encode([]any{format, version, source}))[:16]
	result.Workspace = w
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		var prior fileCursor
		var raw string
		err := tx.QueryRow("SELECT data FROM history WHERE w=? AND case_id='@file' ORDER BY rowid DESC LIMIT 1", w).Scan(&raw)
		if err == nil {
			if decode(raw, &prior) != nil || prior.Bytes < 1 || prior.Bytes > len(data) || hash(string(data[:prior.Bytes])) != prior.Digest ||
				prior.Lines != bytes.Count(data[:prior.Bytes], []byte{'\n'}) || data[prior.Bytes-1] != '\n' {
				return errors.New("source prefix changed or truncated, check rotation and use a new source alias")
			}
		} else if err != sql.ErrNoRows {
			return err
		}
		// The active revision is read under the same lock as the cursor.
		// load also reads the persisted pair, including for a running follower.
		active := s.Seed.A
		if prior.Lines > 0 {
			if err := tx.QueryRow("SELECT a FROM spaces WHERE w=? AND source=?", w, source).Scan(&active); err != nil {
				return err
			}
		}
		result.RuleDigest = hash(active)
		result.Before = prior.Lines
		result.Through = prior.Lines
		result.Partial = len(data) > 0 && data[len(data)-1] != '\n'
		result.Pending = bytes.Count(data[prior.Bytes:], []byte{'\n'})
		end := prior.Bytes
		for i := 0; i < batch && result.Pending > 0; i++ {
			n := bytes.IndexByte(data[end:], '\n') + 1
			if end+n-prior.Bytes > 1<<20 {
				break
			}
			end += n
			result.Pending--
			result.Through++
		}
		if end == prior.Bytes {
			if result.Pending > 0 || len(data)-end > ingest.MaxRowBytes+1 {
				return errors.New("line too long for connector page")
			}
			return nil
		}
		lines, err := readers.Convert(format, string(data[prior.Bytes:end]))
		if err != nil {
			return fmt.Errorf("page beginning at source line %d: %w", prior.Lines+1, err)
		}
		cfg := ingest.Settings{Workspace: w, Source: source, LineOffset: prior.Lines}
		if apply {
			result.Summary, err = load(tx, cfg, strings.NewReader(lines), active, s.Seed.B)
		} else {
			result.Summary, err = pagePreview(tx, cfg, lines)
		}
		if err != nil {
			return err
		}
		if result.Summary.Invalid+result.Summary.Conflicts > 0 {
			return errors.New("page contains invalid or conflicting events, cursor unchanged")
		}
		if !apply {
			return nil
		}
		cursor := fileCursor{end, result.Through, hash(string(data[:end]))}
		if _, err = tx.Exec("INSERT INTO history VALUES(?,'@file',?,?)", w, now(), encode(cursor)); err != nil {
			return err
		}
		_, err = tx.Exec("INSERT INTO audit(stamp,w,actor,action) VALUES(?,?,'local','sync file')", now(), w)
		return err
	})
	result.Committed = err == nil && apply && result.Through > result.Before
	return result, err
}
