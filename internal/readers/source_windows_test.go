package readers

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	win32 "golang.org/x/sys/windows"
)

func TestWindowsSourceRefusesAmbiguousNames(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "source.jsonl")
	if err := os.WriteFile(path, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, candidate := range []string{
		filepath.Join(dir, "NUL.txt"), path + ":extra", path + ".", path + " ",
		`\\?\` + path, `\\.\` + path,
	} {
		if _, err := ReadTail(candidate, ""); !errors.Is(err, ErrSourceType) {
			t.Fatalf("expected a local regular source error, got %v", err)
		}
	}
}

func TestWindowsSourceRefusesParentReparse(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "input")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "fixture"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(source, alias); err != nil {
		if errors.Is(err, win32.ERROR_PRIVILEGE_NOT_HELD) {
			t.Skip("Windows symlink creation privilege unavailable")
		}
		t.Fatal(err)
	}
	if _, err := ReadTail(filepath.Join(alias, "fixture"), ""); err == nil {
		t.Fatal("opened through a directory reparse point")
	}
}
