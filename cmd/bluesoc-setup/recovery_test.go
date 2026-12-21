package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"bluesoc/internal/privatefs"
)

func TestUpgradeRejectsAliasedPreviousDirectory(t *testing.T) {
	for _, tc := range []struct {
		action string
		child  bool
	}{
		{"update", true},
		{"recover", true},
		{"recover", false},
	} {
		name := tc.action + "/same"
		if tc.child {
			name = tc.action + "/inside"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			parent := filepath.Join(root, "kits")
			if err := os.Mkdir(parent, 0700); err != nil {
				t.Fatal(err)
			}
			from := filepath.Join(parent, "previous")
			p := synthetic("same-version")
			if err := setup(p, "install", "-dir", from); err != nil {
				t.Fatal(err)
			}
			alias := filepath.Join(parent, "PREVIOUS")
			if runtime.GOOS != "windows" {
				// Neither the source nor the target's immediate parent
				// is a link. The alias is in a higher path component.
				link := filepath.Join(root, "alias")
				if err := os.Symlink(root, link); err != nil {
					t.Fatal(err)
				}
				alias = filepath.Join(link, "kits", "previous")
			}
			a, err := os.Stat(alias)
			if runtime.GOOS == "windows" && os.IsNotExist(err) {
				t.Skip("case-sensitive Windows test volume")
			}
			b, statErr := os.Stat(from)
			if err != nil || statErr != nil || !os.SameFile(a, b) {
				t.Fatal("expected two names for the same installation")
			}
			to := alias
			if tc.child {
				to = filepath.Join(alias, "next")
			}
			if err := setup(p, tc.action, "-from", from, "-dir", to); err == nil {
				t.Error("accepted an alias of the previous installation as a separate destination")
			}
			if err := setup(p, "verify", "-dir", from); err != nil {
				t.Fatal("the previous installation can no longer be verified", err)
			}
			if err := setup(p, "remove", "-dir", from); err != nil {
				t.Fatal("the previous installation can no longer be removed", err)
			}
		})
	}
}

func TestRecoverUpdateBeforeAndAfterAtomicPublication(t *testing.T) {
	root := t.TempDir()
	from := filepath.Join(root, "предыдущая установка")
	to := filepath.Join(root, "updated pair")
	old, next := synthetic("previous"), synthetic("candidate")
	if err := setup(old, "install", "-dir", from); err != nil {
		t.Fatal(err)
	}
	// 2e158c4 used a canonical unversioned schema-1 manifest.
	legacy := old.identity().bytes()
	legacy = bytes.ReplaceAll(legacy, []byte(`,"version":"0.2.0"`), nil)
	if err := privatefs.WriteFile(filepath.Join(from, manifestName), legacy); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(root, ".bluesoc-install-interrupted")
	if err := privatefs.Mkdir(stage); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(stage, names()[0])
	if err := privatefs.WriteFile(orphan, []byte("partial")); err != nil {
		t.Fatal(err)
	}
	args := []string{"recover", "-from", from, "-dir", to}
	for i := range 2 {
		if err := setup(next, args...); err != nil {
			t.Fatalf("recover phase %d: %v", i, err)
		}
		if err := setup(next, "verify", "-dir", to); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(orphan); err != nil || string(b) != "partial" {
			t.Fatal("recovery trusted or changed an unrelated staging directory")
		}
		if b, err := os.ReadFile(filepath.Join(from, manifestName)); err != nil || !bytes.Equal(b, legacy) {
			t.Fatal("rewrote previous manifest")
		}
		b, err := os.ReadFile(filepath.Join(to, manifestName))
		var current struct{ Version string }
		if err != nil || json.Unmarshal(b, &current) != nil || current.Version != "0.2.0" {
			t.Fatal("missing local version in candidate manifest")
		}
	}
	if setup(old, args...) == nil || setup(next, "recover", "-from", from, "-dir", from) == nil {
		t.Fatal("reused an unrelated installation or the previous directory")
	}
	foreign := filepath.Join(to, "keep")
	if err := privatefs.WriteFile(foreign, []byte("preserve")); err != nil {
		t.Fatal(err)
	}
	if setup(next, args...) == nil {
		t.Fatal("accepted a changed installation during recovery")
	}
	if b, err := os.ReadFile(foreign); err != nil || string(b) != "preserve" {
		t.Fatal("damaged an unrelated file")
	}
}
