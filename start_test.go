package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateLiteHome(t *testing.T) {
	root := t.TempDir()
	fresh := filepath.Join(root, "fresh")
	options := fleetOptions{listen: "192.168.1.13:9443"}
	db, err := liteHome(fresh, &options)
	if err != nil || db != filepath.Join(fresh, "evidence.db") || options.dir != filepath.Join(fresh, "receiver") {
		t.Fatal("unexpected portable home", err)
	}
	for _, addr := range []string{"0.0.0.0:9443", "[::]:9443", "198.51.100.20:9000", "localhost:80", ":8443"} {
		if _, err = liteHome(fresh, &fleetOptions{listen: addr}); err == nil {
			t.Fatal("accepted unsafe default bind", addr)
		}
	}
	if err = os.Symlink("missing", db); err != nil {
		t.Fatal(err)
	}
	if _, err = liteHome(fresh, &fleetOptions{}); err == nil {
		t.Fatal("followed evidence symlink")
	}
	if err = os.Chmod(fresh, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err = liteHome(fresh, &fleetOptions{}); err == nil {
		t.Fatal("accepted a non-private home")
	}
}

func TestGuidedHomeExclusiveUntilClose(t *testing.T) {
	db := filepath.Join(t.TempDir(), "evidence.db")
	a, err := lockLiteHome(db)
	if err != nil {
		t.Fatal(err)
	}
	if duplicate, err := lockLiteHome(db); err == nil {
		duplicate.Close()
		t.Fatal("duplicate launcher acquired active home")
	}
	if err = a.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := lockLiteHome(db)
	if err != nil {
		t.Fatal(err)
	}
	b.Close()
	if _, err = os.Stat(db); !os.IsNotExist(err) {
		t.Fatal("lock opened the database")
	}
}
