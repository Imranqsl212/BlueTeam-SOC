package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bluesoc/internal/privatefs"
)

func removalFixture(t *testing.T) (string, payload) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "synthetic pair")
	p := synthetic("remove")
	if err := setup(p, "install", "-dir", dir); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(root, "independent.txt")
	if err := os.WriteFile(other, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if data, err := os.ReadFile(other); err != nil || string(data) != "unrelated" {
			t.Error("removal affected an independent file")
		}
	})
	return dir, p
}

func TestRemovalRestoresVerifiedPairAfterUnlinkFailure(t *testing.T) {
	for index, label := range []string{"agent", "companion", "manifest", "empty directory"} {
		t.Run(label, func(t *testing.T) {
			dir, p := removalFixture(t)
			removed := 0
			err := remove(dir, p, p.identity(), func(path string) error {
				if removed == index {
					return os.ErrPermission
				}
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				removed++
				return nil
			})
			if removed != index || err == nil || !strings.Contains(err.Error(), "restored and verified") {
				t.Fatalf("expected a reported failure and rollback after %d deletions, got %v", index, err)
			}
			if err := setup(p, "verify", "-dir", dir); err != nil {
				t.Fatal("restored pair is unusable", err)
			}
			if err := setup(p, "remove", "-dir", dir); err != nil {
				t.Fatal("could not retry removal", err)
			}
			entries, err := os.ReadDir(filepath.Dir(dir))
			if err != nil || len(entries) != 1 || entries[0].Name() != "independent.txt" {
				t.Fatal("retry left installation or recovery files")
			}
		})
	}
}

func TestRemovalConflictPreservesForeignData(t *testing.T) {
	for _, fault := range []string{"reappeared member", "changed survivor", "occupied destination"} {
		t.Run(fault, func(t *testing.T) {
			dir, p := removalFixture(t)
			var stage, foreign string
			data := []byte("synthetic foreign contents")
			err := remove(dir, p, p.identity(), func(path string) error {
				if filepath.Base(path) == names()[0] {
					return os.Remove(path)
				}
				if filepath.Base(path) != names()[1] {
					t.Fatal("unexpected deletion after failure")
				}
				stage = filepath.Dir(path)
				switch fault {
				case "reappeared member":
					foreign = filepath.Join(stage, names()[0])
				case "changed survivor":
					foreign = filepath.Join(stage, manifestName)
				case "occupied destination":
					if err := privatefs.Mkdir(dir); err != nil {
						t.Fatal(err)
					}
					foreign = filepath.Join(dir, "keep.txt")
				}
				if err := privatefs.WriteFile(foreign, data); err != nil {
					t.Fatal(err)
				}
				return os.ErrPermission
			})
			if stage == "" || err == nil || !strings.Contains(err.Error(), filepath.Base(stage)) ||
				strings.Contains(err.Error(), filepath.Dir(dir)) || strings.Contains(err.Error(), string(data)) {
				t.Fatal("expected a safe recovery location without private details")
			}
			if got, err := os.ReadFile(foreign); err != nil || !bytes.Equal(got, data) {
				t.Fatal("rollback replaced an unrelated file")
			}
			if got, err := os.ReadFile(filepath.Join(stage, names()[1])); err != nil || !bytes.Equal(got, p.endpoint) {
				t.Fatal("the surviving companion was lost")
			}
			if fault == "occupied destination" {
				if err := setup(p, "verify", "-dir", stage); err != nil {
					t.Fatal("the separately retained pair failed verification", err)
				}
			} else if _, err := os.Lstat(dir); !os.IsNotExist(err) {
				t.Fatal("republished an incomplete or changed installation")
			}
		})
	}
}

func TestRemovalRejectsReplacedStage(t *testing.T) {
	for _, step := range []string{"before unlink", "before rollback"} {
		t.Run(step, func(t *testing.T) {
			dir, p := removalFixture(t)
			saved := filepath.Join(filepath.Dir(dir), "original stage")
			var stage string
			err := remove(dir, p, p.identity(), func(path string) error {
				if stage != "" {
					t.Fatal("tried to delete a member of the replacement directory")
				}
				if filepath.Base(path) == names()[0] {
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
					if step == "before rollback" {
						return nil
					}
				}
				stage = filepath.Dir(path)
				if err := moveNew(stage, saved); err != nil {
					t.Fatal(err)
				}
				if err := privatefs.Mkdir(stage); err != nil {
					t.Fatal(err)
				}
				// Identical names and bytes. Only the captured directory ID
				// distinguishes the replacement from the original staging area.
				if err := writeMember(filepath.Join(stage, names()[1]), p.endpoint); err != nil {
					t.Fatal(err)
				}
				if err := writeMember(filepath.Join(stage, manifestName), p.identity().bytes()); err != nil {
					t.Fatal(err)
				}
				if step == "before rollback" {
					return os.ErrPermission
				}
				return nil
			})
			if err == nil || stage == "" || !strings.Contains(err.Error(), filepath.Base(stage)) {
				t.Fatal("expected a retained staging conflict")
			}
			if _, err := os.Lstat(dir); !os.IsNotExist(err) {
				t.Fatal("published the replacement directory")
			}
			for _, path := range []string{saved, stage} {
				if items, err := os.ReadDir(path); err != nil || len(items) != 2 {
					t.Fatal("unexpected change to the original or replacement directory")
				}
				if got, err := os.ReadFile(filepath.Join(path, names()[1])); err != nil || !bytes.Equal(got, p.endpoint) {
					t.Fatal("companion changed during the conflict")
				}
				if got, err := os.ReadFile(filepath.Join(path, manifestName)); err != nil || !bytes.Equal(got, p.identity().bytes()) {
					t.Fatal("manifest changed during the conflict")
				}
			}
		})
	}
}

func TestRemovalRechecksSurvivorBeforeDeletion(t *testing.T) {
	for _, fault := range []string{"companion", "manifest", "reappeared agent"} {
		t.Run(fault, func(t *testing.T) {
			dir, p := removalFixture(t)
			target := names()[1]
			after := names()[0]
			if fault == "manifest" {
				target, after = manifestName, names()[1]
			} else if fault == "reappeared agent" {
				target = names()[0]
			}
			var foreign string
			data := []byte("preserve this new content")
			err := remove(dir, p, p.identity(), func(path string) error {
				if foreign != "" {
					t.Fatal("tried to unlink after an unexpected file change")
				}
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if filepath.Base(path) == after {
					foreign = filepath.Join(filepath.Dir(path), target)
					if err := writeMember(foreign, data); err != nil {
						t.Fatal(err)
					}
				}
				return nil
			})
			if err == nil || foreign == "" || !strings.Contains(err.Error(), filepath.Base(filepath.Dir(foreign))) {
				t.Fatal("expected a retained conflict before the next unlink")
			}
			if got, err := os.ReadFile(foreign); err != nil || !bytes.Equal(got, data) {
				t.Fatal("foreign data was lost")
			}
			if _, err := os.Lstat(dir); !os.IsNotExist(err) {
				t.Fatal("republished a changed installation")
			}
		})
	}
}

func TestRemovalRejectsReplacedMember(t *testing.T) {
	for _, step := range []string{"before unlink", "before rollback"} {
		t.Run(step, func(t *testing.T) {
			dir, p := removalFixture(t)
			saved := filepath.Join(filepath.Dir(dir), "original companion")
			var replacement string
			err := remove(dir, p, p.identity(), func(path string) error {
				if replacement != "" {
					t.Fatal("tried to delete a replacement file")
				}
				if filepath.Base(path) == names()[0] {
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
					if step == "before rollback" {
						return nil
					}
				}
				replacement = filepath.Join(filepath.Dir(path), names()[1])
				// Keep the original alive so its file ID cannot be reused.
				if err := moveNew(replacement, saved); err != nil {
					t.Fatal(err)
				}
				if err := writeMember(replacement, p.endpoint); err != nil {
					t.Fatal(err)
				}
				if step == "before rollback" {
					return os.ErrPermission
				}
				return nil
			})
			if err == nil || replacement == "" || !strings.Contains(err.Error(), filepath.Base(filepath.Dir(replacement))) {
				t.Fatal("expected a retained conflict with an identical replacement")
			}
			if _, err := os.Lstat(dir); !os.IsNotExist(err) {
				t.Fatal("published a replacement file")
			}
			for _, path := range []string{replacement, saved} {
				if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, p.endpoint) {
					t.Fatal("unexpected change to the original or replacement companion")
				}
			}
		})
	}
}

func TestRemovalRejectsRenamedEntryBeforeStaging(t *testing.T) {
	dir, p := removalFixture(t)
	tmp := filepath.Join(dir, "renaming")
	renamed := filepath.Join(dir, strings.ToUpper(names()[0]))
	if err := moveNew(filepath.Join(dir, names()[0]), tmp); err != nil {
		t.Fatal(err)
	}
	if err := moveNew(tmp, renamed); err != nil {
		t.Fatal(err)
	}
	if err := setup(p, "remove", "-dir", dir); err == nil {
		t.Fatal("accepted a case-variant filename")
	}
	if got, err := os.ReadFile(renamed); err != nil || !bytes.Equal(got, p.agent) {
		t.Fatal("moved or deleted an installation with a case-variant filename")
	}
}
