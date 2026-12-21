//go:build darwin || linux

package readers

import (
	"errors"
	"path/filepath"
	"syscall"
	"testing"
)

func TestSourceRefusesFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pipe.jsonl")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTail(path, ""); !errors.Is(err, ErrSourceType) {
		t.Fatalf("expected a regular-file rejection, got %v", err)
	}
}
