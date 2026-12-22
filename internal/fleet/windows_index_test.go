//go:build cgo

package fleet

import (
	"bytes"
	"path/filepath"
	"testing"

	"bluesoc/internal/privatefs"
)

// The native Windows job selects TestWindows*. Exercise the actual SQLite
// stage and its publication with the same path shape as the desktop probe.
func TestWindowsIndexedReceiverPublication(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Synthetic receiver #1")
	v1 := openTest(t, dir, nil)
	grant := mustGrant(t, v1, testSpec)
	original := registryBytes(t, dir, "registry.json")
	first := openIndexTest(t, dir, nil)
	marker := registryBytes(t, dir, "registry.json")
	if first.indexID == "" || bytes.Equal(marker, original) || !bytes.Equal(marker, first.marker()) {
		t.Fatal("indexed receiver did not publish its marker")
	}
	// Check the final names after both moves. CheckFile requires a protected
	// DACL on Windows, unlike CheckDatabaseFile for SQLite-created sidecars.
	for _, name := range []string{indexName, "registry.json"} {
		if err := privatefs.CheckFile(filepath.Join(dir, name)); err != nil {
			t.Fatalf("published %s lost its private owner or permissions: %v", name, err)
		}
	}
	reopened := openIndexTest(t, dir, nil)
	if reopened.indexID != first.indexID || reopened.CAPEM() != v1.CAPEM() ||
		!bytes.Equal(registryBytes(t, dir, "registry.json"), marker) {
		t.Fatal("receiver identity or generation changed on restart")
	}
	devices, pending, err := reopened.EnrollmentStatus(testWorkspace, testSpec.Alias, digest([]byte(grant.Token)))
	if err != nil || !pending || len(devices) != 0 {
		t.Fatal("migration lost the pending grant")
	}
	if files, err := filepath.Glob(filepath.Join(dir, ".index-*")); err != nil || len(files) != 0 {
		t.Fatal("index staging file remained after successful publication")
	}
}
