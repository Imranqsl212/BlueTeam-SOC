package main

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"bluesoc/internal/privatefs"
)

// On Windows Lstat may defer the file ID lookup until SameFile, when the
// path may already name a different directory. Stat the open handle now.
// Close it before rename or removal so we do not block those operations.
func removalDirectoryID(path string) (os.FileInfo, error) {
	if err := privatefs.CheckDir(path); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Stat()
}

func sameRemovalDirectory(path string, original os.FileInfo) bool {
	current, err := removalDirectoryID(path)
	return err == nil && os.SameFile(original, current)
}

func removalMemberID(path string) (os.FileInfo, error) {
	f, err := privatefs.OpenRead(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Stat()
}

// Require the exact directory entries even on case-insensitive volumes.
// Identical contents do not authorize deleting a replacement file.
func removalEntriesMatch(stage string, index int, ids [3]os.FileInfo) bool {
	expected := names()
	entries, err := os.ReadDir(stage)
	if err != nil || len(entries) != len(expected)-index {
		return false
	}
	for _, entry := range entries {
		if !slices.Contains(expected[index:], entry.Name()) {
			return false
		}
	}
	// Check the next deletion target last, after any expensive byte checks.
	for i := len(expected) - 1; i >= index; i-- {
		info, err := removalMemberID(filepath.Join(stage, expected[i]))
		if err != nil || !os.SameFile(ids[i], info) {
			return false
		}
		if runtime.GOOS != "windows" && expected[i] != manifestName && info.Mode().Perm() != 0700 {
			return false
		}
	}
	return true
}

// The only deletion targets are the three verified installation members
// and their empty directory. Tests inject a failing unlink at each boundary.
func remove(dir string, p payload, m manifest, unlink func(string) error) error {
	original, err := removalDirectoryID(dir)
	if err != nil {
		return err
	}
	var ids [3]os.FileInfo
	for i, name := range names() {
		ids[i], err = removalMemberID(filepath.Join(dir, name))
		if err != nil {
			return fmt.Errorf("cannot verify %s", name)
		}
	}
	if err := inspect(dir, &m); err != nil {
		return err
	}
	if !removalEntriesMatch(dir, 0, ids) || !sameRemovalDirectory(dir, original) {
		return errors.New("unexpected installation entries. Check filenames and retry")
	}
	stage := filepath.Join(filepath.Dir(dir), ".bluesoc-remove-"+rand.Text())
	if err := moveNew(dir, stage); err != nil {
		return err
	}
	conflict := fmt.Errorf("removal interrupted. Cannot safely restore the installation. Inspect the sibling directory %q", filepath.Base(stage))
	sameStage := func() bool {
		return sameRemovalDirectory(stage, original)
	}
	if !sameStage() || inspect(stage, &m) != nil {
		return conflict
	}
	data := [3][]byte{p.agent, p.endpoint, m.bytes()}
	rollback := func(removed int) error {
		if !sameStage() || !removalEntriesMatch(stage, removed, ids) {
			return conflict
		}
		for i, member := range data[:removed] {
			if !sameStage() {
				return conflict
			}
			id, err := restoreMember(stage, original, names()[i], member)
			if err != nil {
				return conflict
			}
			ids[i] = id
		}
		if !sameStage() || inspect(stage, &m) != nil {
			return conflict
		}
		if !removalEntriesMatch(stage, 0, ids) || !sameStage() || moveNew(stage, dir) != nil {
			return conflict
		}
		return errors.New("removal interrupted. The original installation was restored and verified. Stop both programs before retrying removal")
	}
	for i := 0; i <= len(data); i++ {
		if !sameStage() {
			return conflict
		}
		target := stage
		if i < len(data) {
			target = filepath.Join(stage, names()[i])
			got, err := privatefs.ReadFile(target, int64(len(data[i])))
			if err != nil || !bytes.Equal(got, data[i]) {
				return conflict
			}
		}
		if !removalEntriesMatch(stage, i, ids) || !sameStage() {
			return conflict
		}
		if err := unlink(target); err != nil {
			return rollback(i)
		}
	}
	return nil
}

// privatefs.WriteFile normally replaces a destination. Write the embedded
// member in a new private directory so a file that reappeared at its old
// name is never replaced, even between a presence check and publication.
func restoreMember(stage string, original os.FileInfo, name string, data []byte) (os.FileInfo, error) {
	scratch := filepath.Join(stage, ".restore-"+rand.Text())
	if err := privatefs.Mkdir(scratch); err != nil {
		return nil, err
	}
	scratchID, err := removalDirectoryID(scratch)
	if err != nil {
		return nil, err
	}
	unchanged := func() bool {
		return sameRemovalDirectory(stage, original) && sameRemovalDirectory(scratch, scratchID)
	}
	defer func() {
		if unchanged() {
			_ = os.Remove(scratch)
		}
	}()
	if !unchanged() {
		return nil, errors.New("recovery directory changed")
	}
	src := filepath.Join(scratch, name)
	if err := writeMember(src, data); err != nil {
		return nil, err
	}
	id, err := removalMemberID(src)
	if err != nil {
		return nil, err
	}
	if !unchanged() {
		return nil, errors.New("recovery directory changed")
	}
	if err := moveNew(src, filepath.Join(stage, name)); err != nil {
		if current, statErr := removalMemberID(src); statErr == nil && os.SameFile(id, current) && unchanged() {
			_ = os.Remove(src)
		}
		return nil, err
	}
	return id, nil
}
