//go:build darwin || linux || windows

package readers

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func TestReadTailPartialAppendAndReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "source.jsonl")
	if err := os.WriteFile(path, []byte("{\"id\":1}\n{\"id\":"), 0600); err != nil {
		t.Fatal(err)
	}
	first, err := ReadTail(path, "")
	if err != nil || len(first.Rows) != 1 || string(first.Rows[0]) != `{"id":1}` || !first.Partial {
		t.Fatalf("initial tail: %+v, %v", first, err)
	}
	// Replaying the same opaque checkpoint cannot return the first committed row.
	replay, err := ReadTail(path, first.Checkpoint)
	if err != nil || len(replay.Rows) != 0 || !replay.Partial {
		t.Fatalf("replay: %+v, %v", replay, err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString("2}\n{\"id\":3}\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := ReadTail(path, first.Checkpoint)
	if err != nil || len(second.Rows) != 2 || string(second.Rows[0]) != `{"id":2}` || string(second.Rows[1]) != `{"id":3}` || second.Partial {
		t.Fatalf("continued tail: %+v, %v", second, err)
	}
	if _, err := ReadTail(path, second.Checkpoint); err != nil {
		t.Fatal(err)
	}
}

func TestReadTailReportsRotationTruncationAndAnchorChange(t *testing.T) {
	t.Run("rotation", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "source.jsonl")
		if err := os.WriteFile(path, []byte("{\"id\":1}\n"), 0600); err != nil {
			t.Fatal(err)
		}
		batch, err := ReadTail(path, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path, path+".old"); err != nil {
			t.Fatal(err)
		}
		// A byte-identical replacement must still invalidate the checkpoint.
		if err := os.WriteFile(path, []byte("{\"id\":1}\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadTail(path, batch.Checkpoint); !errors.Is(err, ErrTailReset) {
			t.Fatalf("rotation did not request reset: %v", err)
		}
	})
	t.Run("truncate", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "source.jsonl")
		if err := os.WriteFile(path, []byte("{\"id\":1}\n{\"id\":2}\n"), 0600); err != nil {
			t.Fatal(err)
		}
		batch, err := ReadTail(path, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{}\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadTail(path, batch.Checkpoint); !errors.Is(err, ErrTailReset) {
			t.Fatalf("truncation did not request reset: %v", err)
		}
	})
	t.Run("anchor changed", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "source.jsonl")
		if err := os.WriteFile(path, []byte("{\"id\":1}\n"), 0600); err != nil {
			t.Fatal(err)
		}
		batch, err := ReadTail(path, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{\"id\":9}\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadTail(path, batch.Checkpoint); !errors.Is(err, ErrTailReset) {
			t.Fatalf("changed anchor did not request reset: %v", err)
		}
	})
}

func TestLocalSourceRefusesLinksAndReplacementDuringRead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "source.jsonl")
	write := func() {
		t.Helper()
		if err := os.WriteFile(path, []byte("{}\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	if _, err := ReadTail(dir, ""); err == nil {
		t.Fatal("accepted a directory")
	}
	t.Run("symlink", func(t *testing.T) {
		if err := os.Symlink(path, path+".symlink"); err != nil {
			if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
				t.Skip("Windows symlink creation privilege unavailable")
			}
			t.Fatal(err)
		}
		if _, err := ReadTail(path+".symlink", ""); err == nil {
			t.Fatal("followed a symbolic link")
		}
	})
	f, err := OpenLocalSource(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := os.Rename(path, path+".previous"); err != nil {
		t.Fatal(err)
	}
	write()
	if err := f.Verify(3); !errors.Is(err, ErrTailReset) {
		t.Fatalf("replaced source was accepted: %v", err)
	}
	if err := os.Link(path, path+".link"); err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{path, path + ".link"} {
		if _, err := ReadTail(alias, ""); !errors.Is(err, ErrSourceType) {
			t.Fatalf("accepted a file with multiple hard links: %v", err)
		}
	}
}

func TestTailCheckpointRequiresCompleteFileIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture.jsonl")
	if err := os.WriteFile(path, []byte("{}\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	batch, err := ReadTail(path, "")
	if err != nil || len(batch.Rows) != 1 {
		t.Fatalf("cannot tail CRLF data: %v", err)
	}
	if replay, err := ReadTail(path, batch.Checkpoint); err != nil || len(replay.Rows) != 0 {
		t.Fatalf("cannot resume CRLF data: %v", err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(batch.Checkpoint)
	var cp tailCheckpoint
	if err != nil || json.Unmarshal(raw, &cp) != nil {
		t.Fatal("bad checkpoint")
	}
	cp.High ^= 1
	changed, err := encodeTailCheckpoint(cp)
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{changed, base64.RawURLEncoding.EncodeToString([]byte(`{"v":1}`))} {
		if _, err := ReadTail(path, token); !errors.Is(err, ErrTailReset) {
			t.Fatalf("accepted missing or changed identity: %v", err)
		}
	}
}

func TestReadTailBoundedBatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "source.jsonl")
	data := strings.Repeat("{}\n", maxTailRows+7)
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	first, err := ReadTail(path, "")
	if err != nil || len(first.Rows) != maxTailRows {
		t.Fatalf("first batch rows=%d err=%v", len(first.Rows), err)
	}
	second, err := ReadTail(path, first.Checkpoint)
	if err != nil || len(second.Rows) != 7 {
		t.Fatalf("second batch rows=%d err=%v", len(second.Rows), err)
	}
	if replay, err := ReadTail(path, ""); err != nil || len(replay.Rows) != maxTailRows {
		t.Fatalf("stable initial replay rows=%d err=%v", len(replay.Rows), err)
	}
}
