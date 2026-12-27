//go:build !windows && !bluesoc_site_lab

package servicevps

import (
	"os"
	"path/filepath"
	"testing"
)

// Inert fixtures only. These tests never launch the Linux guest or a product.
func TestReviewHomeGuard(t *testing.T) {
	for _, change := range []string{"same", "extra", "nested", "link", "late", "missing", "mode", "replaced", "sample-link", "empty"} {
		t.Run(change, func(t *testing.T) {
			must := func(err error) {
				if err != nil {
					t.Fatal(err)
				}
			}
			root := filepath.Join(t.TempDir(), "home")
			cache := filepath.Join(root, ".cache")
			runtimeDir := filepath.Join(cache, "rosetta")
			sample := filepath.Join(root, "sample")
			must(os.Mkdir(root, 0700))
			if change != "late" && change != "empty" {
				must(os.MkdirAll(runtimeDir, 0700))
				if _, err := inspectReviewHome(root, "", false); err == nil {
					t.Fatal("accepted a translator directory without translation")
				}
			}
			before, err := inspectReviewHome(root, "", true)
			must(err)
			must(os.Mkdir(sample, 0700))
			if !before.unchanged(root, "sample") {
				t.Fatal("rejected the initial contents")
			}
			switch change {
			case "same", "empty":
				return
			case "extra":
				must(os.WriteFile(filepath.Join(root, "unexpected"), []byte("one"), 0600))
			case "nested":
				must(os.WriteFile(filepath.Join(runtimeDir, "unexpected"), []byte("two"), 0600))
			case "link":
				must(os.Remove(runtimeDir))
				must(os.Symlink(sample, runtimeDir))
			case "late":
				must(os.MkdirAll(runtimeDir, 0700))
			case "missing":
				must(os.Remove(runtimeDir))
				must(os.Remove(cache))
			case "mode":
				must(os.Chmod(runtimeDir, 0750))
			case "replaced":
				must(os.Rename(runtimeDir, filepath.Join(sample, "old")))
				must(os.Mkdir(runtimeDir, 0700))
			case "sample-link":
				must(os.Remove(sample))
				must(os.Symlink(runtimeDir, sample))
			}
			if before.unchanged(root, "sample") {
				t.Fatal("accepted changed contents")
			}
		})
	}
}
