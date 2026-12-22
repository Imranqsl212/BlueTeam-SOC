package main

import (
	"bluesoc/internal/privatefs"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
)

// A portable Lite install has a private root independent of the current
// directory. Keep the legacy serve interface available for existing deployments.
func liteHome(home string, receiver *fleetOptions) (string, error) {
	if home == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return "", errors.New("choose a private data directory with -home")
		}
		home = filepath.Join(base, "BlueSOC", "lite")
	}
	root, err := filepath.Abs(home)
	if err != nil {
		return "", err
	}
	if receiver.listen != "" {
		addr, _, err := net.SplitHostPort(receiver.listen)
		ip := net.ParseIP(addr)
		if err != nil || !(ip.IsPrivate() || ip.IsLoopback()) {
			return "", errors.New("choose a private interface IP and port for -fleet-listen, for example 192.168.1.10:9443")
		}
		receiver.dir = filepath.Join(root, "receiver")
	} else if receiver.host != "" || receiver.rule != "" {
		return "", errors.New("enable the receiver explicitly with -fleet-listen IP:port")
	}
	if err = privatefs.MkdirAll(root); err != nil {
		return "", err
	}
	db := filepath.Join(root, "evidence.db")
	for _, p := range []string{root, db, db + "-wal", db + "-shm", db + "-journal", filepath.Join(root, "receiver")} {
		_, err := os.Lstat(p)
		if os.IsNotExist(err) && p != root {
			continue
		}
		dir := p == root || p == filepath.Join(root, "receiver")
		if err != nil || (dir && privatefs.CheckDir(p) != nil) || (!dir && privatefs.CheckDatabaseFile(p) != nil) {
			return "", fmt.Errorf("expected a private %s owned by this account inside a private -home directory (0700 directories, 0600 files, no symlinks)", filepath.Base(p))
		}
	}
	return db, nil
}

// A guided launch already holds the home lock. Claim any new database with
// the same owner policy as the home itself, before SQLite writes its header.
// Reopening existing evidence must never repair or replace a foreign file.
func prepareLiteDatabase(path string) error {
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		if err != nil {
			return err
		}
		return privatefs.CheckDatabaseFile(path)
	}
	f, err := privatefs.OpenNew(path)
	if err != nil {
		return err
	}
	return f.Close()
}
