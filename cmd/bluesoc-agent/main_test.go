package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"bluesoc/internal/privatefs"
)

func TestPendingResumesAtReceiptBoundary(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 264; i++ {
		b.WriteString(syntheticRow(i, i))
	}
	batches, err := pending([]byte(b.String()), 6, 264)
	if err != nil || len(batches) != 3 || len(batches[0].rows) != 128 || batches[0].through != 134 || batches[1].through != 262 || batches[2].through != 264 {
		t.Fatalf("batch boundary: %v %d", err, len(batches))
	}
	if rest, err := pending([]byte(b.String()), 264, 264); err != nil || len(rest) > 0 {
		t.Fatal("resent a committed record")
	}
	for _, bad := range []string{"{}\n", "{\"sequence\":1}", syntheticRow(4, 1) + syntheticRow(4, 2), syntheticRow(4, 1) + syntheticRow(3, 2), "{\"sequence\":-1}\n"} {
		if partial, err := pending([]byte(bad), 0, 4); err == nil || len(partial) > 0 {
			t.Fatal("accepted damaged spool")
		}
	}
}
func TestPrivateStateAndAtomicReplacement(t *testing.T) {
	d := filepath.Join(t.TempDir(), "agent")
	if err := privatefs.MkdirAll(d); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(d, "ack")
	for _, v := range []string{"1", "502"} {
		if err := privatefs.WriteFile(path, []byte(v)); err != nil {
			t.Fatal(err)
		}
		if b, err := privatefs.ReadFile(path, 16); err != nil || string(b) != v {
			t.Fatal("invalid receipt", err)
		}
	}
	if _, err := privatefs.ReadFile(path, 1); err == nil {
		t.Fatal("ignored size bound")
	}
	if runtime.GOOS == "windows" {
		return
	} // DACL checks live in privatefs.
	other := filepath.Join(d, "grant")
	if err := os.Symlink(path, other); err != nil {
		t.Fatal(err)
	}
	if _, err := privatefs.ReadFile(other, 16); err == nil {
		t.Fatal("followed symlink")
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := privatefs.ReadFile(path, 16); err == nil {
		t.Fatal("accepted non-private file")
	}
}
