//go:build unix

package fleet

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestReceiverDirectoryAliases(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "location")
	dir := filepath.Join(real, "receiver")
	openIndexTest(t, dir, nil)
	link := filepath.Join(root, "alias")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(link, "receiver")
	lease, err := AcquireReceiver(alias)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil || lease.Dir() != canonical {
		t.Fatal("did not freeze the actual registry path", err)
	}
	dst := testDir(t)
	for _, source := range []string{dir, alias, canonical} {
		requireError(t, ExportLegacy(source, dst), ErrRegistryBusy)
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	for _, nested := range []string{dir, filepath.Join(alias, "rollback")} {
		requireError(t, ExportLegacy(dir, nested), ErrInvalid)
	}
	// Some APFS volumes are case insensitive. Two names for the same physical
	// directory must never permit a nested export.
	upper := filepath.Join(real, "RECEIVER")
	if _, err := os.Stat(upper); err == nil {
		requireError(t, ExportLegacy(dir, filepath.Join(upper, "rollback")), ErrInvalid)
	}
	if err := ExportLegacy(alias, dst); err != nil {
		t.Fatal(err)
	}
}

func TestReceiverRejectsUnsafeLocksAndDirectories(t *testing.T) {
	for _, fault := range []string{"lock-link", "lock-hardlink", "lock-directory", "lock-public", "lock-fifo", "registry-link", "registry-public"} {
		t.Run(fault, func(t *testing.T) {
			dir, dst := testDir(t), testDir(t)
			openIndexTest(t, dir, nil)
			lock := filepath.Join(dir, receiverLock)
			target := filepath.Join(t.TempDir(), "target")
			if err := os.WriteFile(target, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			var err error
			switch fault {
			case "lock-link":
				err = os.Symlink(target, lock)
			case "lock-hardlink":
				err = os.Link(target, lock)
			case "lock-directory":
				err = os.Mkdir(lock, 0700)
			case "lock-public":
				if err = os.WriteFile(lock, nil, 0600); err == nil {
					err = os.Chmod(lock, 0644)
				}
			case "lock-fifo":
				err = syscall.Mkfifo(lock, 0600)
			case "registry-link":
				alias := testDir(t)
				err = os.Symlink(dir, alias)
				dir = alias
			case "registry-public":
				err = os.Chmod(dir, 0755)
			}
			if err != nil {
				t.Fatal(err)
			}
			if lease, err := AcquireReceiver(dir); err == nil {
				lease.Close()
				t.Fatal("unsafe lease accepted")
			} else if errors.Is(err, ErrRegistryBusy) {
				t.Fatal("unsafe file reported as contention")
			}
			if err := ExportLegacy(dir, dst); err == nil || errors.Is(err, ErrRegistryBusy) {
				t.Fatal("unsafe export lock accepted or reported as contention", err)
			}
			if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("unsafe export left a destination")
			}
			if data, err := os.ReadFile(target); err != nil || string(data) != "original" {
				t.Fatal("unexpected write through alias")
			}
		})
	}
}
