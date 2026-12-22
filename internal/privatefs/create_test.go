package privatefs

import (
	"path/filepath"
	"testing"
)

func TestOpenNewProtectsTheFirstWrite(t *testing.T) {
	file := filepath.Join(privateDir(t), "synthetic #1.db")
	f, err := OpenNew(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("original"); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := CheckFile(file); err != nil {
		t.Fatal("owner or ACL changed after close", err)
	}
	if duplicate, err := OpenNew(file); err == nil {
		duplicate.Close()
		t.Fatal("existing file reopened for writing")
	}
	if data, err := ReadFile(file, 64); err != nil || string(data) != "original" {
		t.Fatal("existing content changed", err)
	}
}
