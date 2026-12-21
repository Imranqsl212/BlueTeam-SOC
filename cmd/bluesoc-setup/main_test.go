package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func synthetic(label string) payload {
	return payload{agent: []byte("synthetic agent " + label), endpoint: []byte("synthetic endpoint " + label)}
}

func setup(p payload, args ...string) error {
	return execute(args, p, digest(p.agent), digest(p.endpoint), io.Discard)
}

func TestOfflineSetupSideBySideAndRollback(t *testing.T) {
	parent := t.TempDir()
	from, to := filepath.Join(parent, "v1"), filepath.Join(parent, "v2")
	state := filepath.Join(parent, "synthetic-state")
	if err := os.WriteFile(state, []byte("keep this"), 0600); err != nil {
		t.Fatal(err)
	}
	previous, next := synthetic("original"), synthetic("next")
	for _, step := range []struct {
		bundle payload
		args   []string
	}{
		{previous, []string{"install", "-dir", from}},
		{previous, []string{"verify", "-dir", from}},
		{next, []string{"update", "-from", from, "-dir", to}},
		{next, []string{"verify", "-dir", to}},
		{previous, []string{"verify", "-dir", from}},
		{next, []string{"remove", "-dir", to}},
		{previous, []string{"verify", "-dir", from}},
		{previous, []string{"remove", "-dir", from}},
	} {
		if err := setup(step.bundle, step.args...); err != nil {
			t.Fatalf("%s: %v", step.args[0], err)
		}
	}
	entries, err := os.ReadDir(parent)
	if err != nil || len(entries) != 1 {
		t.Fatal("unexpected installation leftovers", err)
	}
	if b, err := os.ReadFile(state); err != nil || string(b) != "keep this" {
		t.Fatal("changed external state", err)
	}
}

func TestFreshTargetAndExactBundleRequired(t *testing.T) {
	root := t.TempDir()
	dest := filepath.Join(root, "kit")
	p := synthetic("original")
	if err := os.Mkdir(dest, 0700); err != nil {
		t.Fatal(err)
	}
	if err := setup(p, "install", "-dir", dest); err == nil {
		t.Fatal("reused a pre-existing empty directory")
	}
	from := filepath.Join(root, "source")
	if err := setup(p, "install", "-dir", from); err != nil {
		t.Fatal(err)
	}
	if err := moveNew(from, dest); err == nil {
		t.Fatal("clobbered an empty directory during publish")
	}
	other := synthetic("other")
	for _, action := range []string{"install", "remove", "verify"} {
		if err := setup(other, action, "-dir", from); err == nil {
			t.Fatal("accepted unrelated installer", action)
		}
	}
	if err := setup(other, "update", "-from", from, "-dir", filepath.Join(from, "new")); err == nil {
		t.Fatal("nested an update inside the source")
	}
	if err := setup(p, "verify", "-dir", from); err != nil {
		t.Fatal(err)
	}
}

func TestNeverRemoveModifiedOrUnexpectedFiles(t *testing.T) {
	for _, fault := range []string{"tampered", "manifest", "extra", "state", "missing", "hardlink"} {
		t.Run(fault, func(t *testing.T) {
			root := t.TempDir()
			dest := filepath.Join(root, "kit")
			p := synthetic("first")
			if err := setup(p, "install", "-dir", dest); err != nil {
				t.Fatal(err)
			}
			other := filepath.Join(dest, names()[1])
			var err error
			switch fault {
			case "tampered":
				err = os.WriteFile(other, []byte("unrelated"), 0700)
			case "manifest":
				err = os.WriteFile(filepath.Join(dest, manifestName), []byte("{}"), 0600)
			case "extra":
				err = os.WriteFile(filepath.Join(dest, "unrelated"), []byte("unrelated"), 0600)
			case "state":
				err = os.Mkdir(filepath.Join(dest, "private-state"), 0700)
			case "missing":
				err = os.Remove(other)
			case "hardlink":
				err = os.Link(other, filepath.Join(root, "another"))
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, action := range []string{"remove", "verify", "install"} {
				if err := setup(p, action, "-dir", dest); err == nil {
					t.Fatal("accepted changed destination", action)
				}
			}
			if err := setup(p, "update", "-from", dest, "-dir", filepath.Join(root, "new")); err == nil {
				t.Fatal("accepted corrupt source")
			}
			if b, err := os.ReadFile(filepath.Join(dest, names()[0])); err != nil || !bytes.Equal(b, p.agent) {
				t.Fatal("removal was partially applied", err)
			}
		})
	}
}

func TestUntrustedTargetsAndPayloadsFailClosed(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "kit")
	p := synthetic("one")
	for _, args := range [][]string{
		nil, {"install"}, {"install", "-dir", "."}, {"install", "-dir", ".."}, {"install", "-dir", dest, "-dir", dest},
		{"run", "-dir", dest}, {"update", "-dir", dest}, {"install", "-dir", dest, "-from", dir},
		{"install", "-dir", dest, "-grant", "unrelated"}, {"remove", "-dir", dest, "extra"},
	} {
		if err := setup(p, args...); err == nil {
			t.Fatal("accepted invalid options", args)
		}
	}
	if err := setup(payload{}, "install", "-dir", dest); err == nil {
		t.Fatal("empty payload")
	}
	if err := execute([]string{"install", "-dir", dest}, p, strings.Repeat("0", 64), digest(p.endpoint), io.Discard); err == nil {
		t.Fatal("failed open on invalid build hash")
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatal("created a directory during a rejected operation")
	}
	if runtime.GOOS != "windows" {
		if err := setup(p, "install", "-dir", dest); err != nil {
			t.Fatal(err)
		}
		alias := filepath.Join(dir, "link")
		if err := os.Symlink(dest, alias); err != nil {
			t.Fatal(err)
		}
		if err := setup(p, "remove", "-dir", alias); err == nil {
			t.Fatal("followed a link")
		}
		if err := os.Chmod(filepath.Join(dest, names()[0]), 0755); err != nil {
			t.Fatal(err)
		}
		if err := setup(p, "remove", "-dir", dest); err == nil {
			t.Fatal("accepted public executable")
		}
	}
}
