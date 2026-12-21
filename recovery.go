package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"bluesoc/internal/privatefs"
)

const reviewSuffix = ".review-required"

var (
	errReview   = errors.New("Team restore is locked. Compare current grants, policy and receiver state, then supply -team-approval from a trusted current team-checkpoint")
	errApproval = errors.New("restored access differs from the trusted checkpoint. Keep the installation stopped and reconcile grants, policy and device revocations")
	errCold     = errors.New("Team checkpoint needs an initialized, idle private database, current access file and the stopped receiver directory for a live installation")
)

// Check the database path before SQLite is opened. An unreadable marker must
// not turn an interrupted restoration into an unguarded Lite installation.
func pendingReview(path string) (bool, error) {
	_, err := os.Lstat(path + reviewSuffix)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil || privatefs.CheckFile(path+reviewSuffix) != nil {
		return false, errReview
	}
	return true, nil
}

// Only hash a closed, private installation. No key or account data goes to
// stdout. The authoritative digest must be kept separately from the backup.
func coldDigest(path string, limit int64) (string, error) {
	f, err := privatefs.OpenRead(path)
	if err != nil {
		return "", errCold
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() < 1 || st.Size() > limit {
		return "", errCold
	}
	h := sha256.New()
	if n, err := io.Copy(h, io.LimitReader(f, limit+1)); err != nil || n != st.Size() {
		return "", errCold
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func receiverCheckpoint(dir string) ([]string, error) {
	if privatefs.CheckDir(dir) != nil {
		return nil, errCold
	}
	var hashes []string
	for _, name := range []string{"authority.pem", "registry.json", "registry.db", "links.json"} {
		path := filepath.Join(dir, name)
		if _, err := os.Lstat(path); os.IsNotExist(err) && (name == "registry.db" || name == "links.json") {
			continue
		}
		value, err := coldDigest(path, 512<<20)
		if err != nil {
			return nil, err
		}
		hashes = append(hashes, name, value)
	}
	for _, name := range []string{"registry.db-wal", "registry.db-shm", "registry.db-journal"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			return nil, errCold
		}
	}
	return hashes, nil
}

// teamCheckpoint does not migrate, seed, bind, listen, or consult a provider.
// The grants and the live schema flag are read from one PostgreSQL snapshot.
// The policy and the receiver files must be quiescent for the entire review.
func teamCheckpoint(parent context.Context, p profiles, policyFile, receiverDir string) (string, error) {
	if p.profile != "team" || policyFile == "" {
		return "", errCold
	}
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	db, err := p.openPostgres()
	if err != nil {
		return "", errCold
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return "", errCold
	}
	defer tx.Rollback()
	var live, idle, seeded bool
	if err := tx.QueryRowContext(ctx, `SELECT to_regnamespace('bluesoc_live') IS NOT NULL,
    NOT EXISTS(SELECT FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid() AND backend_type='client backend'),
    seeded_at IS NOT NULL FROM bluesoc_team.meta WHERE singleton AND version IN (1,2)`).Scan(&live, &idle, &seeded); err != nil || !idle || !seeded || live != (receiverDir != "") {
		return "", errCold
	}
	policy, err := coldDigest(policyFile, 4<<20)
	if err != nil {
		return "", errCold
	}
	var files []string
	if live {
		files, err = receiverCheckpoint(receiverDir)
		if err != nil {
			return "", errCold
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT workspace,actor,role FROM bluesoc_team.grants ORDER BY workspace COLLATE "C",actor COLLATE "C"`)
	if err != nil {
		return "", errCold
	}
	defer rows.Close()
	h := sha256.New()
	enc := json.NewEncoder(h)
	if enc.Encode([]any{"blue-team-access-v1", policy, files}) != nil {
		return "", errCold
	}
	for rows.Next() {
		var grant [3]string
		if rows.Scan(&grant[0], &grant[1], &grant[2]) != nil || enc.Encode(grant) != nil {
			return "", errCold
		}
	}
	if rows.Err() != nil || rows.Close() != nil || tx.Commit() != nil {
		return "", errCold
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func validateApproval(ctx context.Context, p profiles, policy, receiver, database, expected string, pending bool) error {
	if len(expected) != sha256.Size*2 {
		return errApproval
	}
	if pending {
		// A failed restore leaves the lock and cannot be promoted by accident.
		marker, err := privatefs.ReadFile(database+reviewSuffix, 4096)
		var review struct {
			Database string `json:"database"`
			Manifest string `json:"manifest_sha256"`
		}
		if err != nil || json.Unmarshal(marker, &review) != nil || review.Database != p.database || len(review.Manifest) != sha256.Size*2 {
			return errReview
		}
		ready, err := privatefs.ReadFile(filepath.Join(filepath.Dir(database), "ready.json"), 4096)
		var completed struct {
			Manifest string `json:"manifest_sha256"`
		}
		if err != nil || json.Unmarshal(ready, &completed) != nil || completed.Manifest != review.Manifest {
			return errReview
		}
		if _, err := os.Lstat(database + ".reviewed"); !os.IsNotExist(err) {
			return errReview
		}
	}
	actual, err := teamCheckpoint(ctx, p, policy, receiver)
	if err != nil {
		return err
	}
	if actual != expected {
		return errApproval
	}
	return nil
}
