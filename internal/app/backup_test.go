package app

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/privatefs"
)

func snapshotFixture(t *testing.T, path string) *Store {
	t.Helper()
	get := func(name string) string {
		b, err := os.ReadFile("../../testdata/third-export/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	s, err := Open(path, Seed{get("events.jsonl"), get("rule-a.yml"), get("rule-b.yml")}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.DB.Close() })
	if _, err = s.DB.Exec("PRAGMA journal_mode=WAL"); err != nil {
		t.Fatal(err)
	}
	if err = s.Bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestBackupRestore(t *testing.T) {
	ctx := t.Context()
	src := filepath.Join(t.TempDir(), "live.db")
	writer := snapshotFixture(t, src)
	// Keep the source open in WAL mode. Include uncheckpointed data, a saved
	// regression and enough pages to exercise multiple backup steps.
	if err := writer.transaction(ctx, func(tx *sql.Tx) error {
		cs, err := cases(tx, Demo)
		if err != nil {
			return err
		}
		p, _, err := preview(tx, Demo, cs[0].ID, writer.Seed.B)
		if err != nil {
			return err
		}
		_, err = saveTest(tx, Demo, Test{CaseID: cs[0].ID, Rule: writer.Seed.B, Positive: []string{"e06"}, Negative: []string{"e03", "e04"}, Snapshot: p.Candidate.Snapshot})
		if err != nil {
			return err
		}
		_, err = tx.Exec("INSERT INTO history VALUES(?,?,?,?)", Demo, cs[0].ID, now(), encode(obj{"note": strings.Repeat("x", 1300000)}))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	reader, err := Open(src, Seed{}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.DB.Close()
	before, err := reader.Search(ctx, Demo, "")
	if err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "local copy #1.db")
	if err = reader.Backup(ctx, backup); err != nil {
		t.Fatal(err)
	}
	if err = reader.Backup(ctx, backup); !errors.Is(err, os.ErrExist) {
		t.Fatal("overwriting backup allowed", err)
	}
	if _, err = writer.DB.Exec("DELETE FROM tests"); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "fresh", "restored.db")
	if err = Restore(ctx, backup, target); err != nil {
		t.Fatal(err)
	}
	if err = Restore(ctx, backup, target); !errors.Is(err, os.ErrExist) {
		t.Fatal("overwriting restore allowed", err)
	}
	for _, p := range []string{backup, target} {
		if err := privatefs.CheckFile(p); err != nil {
			t.Fatal("a published copy lost its private file owner or mode", err)
		}
		fi, err := os.Stat(p)
		if err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0600 {
			t.Fatal("expect private file", fi, err)
		}
	}
	restored, err := Open(target, Seed{}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.DB.Close()
	after, err := restored.Search(ctx, Demo, "")
	if err != nil || encode(before) != encode(after) {
		t.Fatal("restored event set differs", err)
	}
	result, err := restored.Run(ctx, Demo, "", "")
	if err != nil || !result.Pass || !slices.Equal(result.Matches, []string{"e06"}) {
		t.Fatal(result, err)
	}
	var raw string
	if err = restored.DB.QueryRow("SELECT raw FROM originals WHERE w=? AND id='e01'", Demo).Scan(&raw); err != nil || raw != strings.Split(writer.Seed.Data, "\n")[0] {
		t.Fatal("raw event mismatch", err)
	}
}

func TestRestoreMigratesCopyOnly(t *testing.T) {
	src := filepath.Join(t.TempDir(), "version1.db")
	db, err := sql.Open("sqlite3", src)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(migration); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "version3.db")
	if err = Restore(t.Context(), src, target); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(target, Seed{}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.DB.Close()
	var old, latest int
	if err = db.QueryRow("PRAGMA user_version").Scan(&old); err != nil {
		t.Fatal(err)
	}
	if err = restored.DB.QueryRow("PRAGMA user_version").Scan(&latest); err != nil {
		t.Fatal(err)
	}
	if old != 1 || latest != 3 {
		t.Fatal("unexpected versions", old, latest)
	}
}

func TestSnapshotRefusesInvalidInput(t *testing.T) {
	for label, change := range map[string]string{
		"unsupported schema":   "PRAGMA user_version=998",
		"unversioned":          "PRAGMA user_version=0",
		"altered evidence":     "UPDATE originals SET raw='altered'",
		"missing evidence":     "DELETE FROM originals",
		"corrupt incident":     "UPDATE incidents SET data='x'",
		"incomplete migration": "DROP TABLE submissions",
		"cross-scope":          "UPDATE events SET data=json_set(data,'$.workspace','elsewhere')",
	} {
		t.Run(label, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "source.db")
			db := snapshotFixture(t, src)
			if _, err := db.DB.Exec(change); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			if err := Restore(t.Context(), src, filepath.Join(dir, "bad.db")); err == nil {
				t.Fatal("published invalid backup")
			}
			files, err := os.ReadDir(dir)
			if err != nil || len(files) != 0 {
				t.Fatal("stale output", files, err)
			}
		})
	}
}

func TestSnapshotPathPolicy(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source.db")
	s := snapshotFixture(t, src)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	target := filepath.Join(dir, "new.db")
	if err := s.Backup(ctx, target); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation", err)
	}
	if err := s.Backup(t.Context(), src); !errors.Is(err, os.ErrExist) {
		t.Fatal("source clobber", err)
	}
	other := filepath.Join(dir, "bad.db")
	if err := os.WriteFile(other, []byte("not sqlite"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Restore(t.Context(), other, target); err == nil {
		t.Fatal("restored malformed input")
	}
	if err := os.WriteFile(target+"-journal", []byte("stale"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Restore(t.Context(), src, target); !errors.Is(err, os.ErrExist) {
		t.Fatal("ignored old journal", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("unexpected publication", err)
	}
}

func TestBackupConcurrentPublication(t *testing.T) {
	path := filepath.Join(t.TempDir(), "live.db")
	snapshotFixture(t, path)
	dest := filepath.Join(t.TempDir(), "single.db")
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- Restore(t.Context(), path, dest) }()
	}
	a, b := <-results, <-results
	if !((a == nil && errors.Is(b, os.ErrExist)) || (b == nil && errors.Is(a, os.ErrExist))) {
		t.Fatalf("expected one successful restore and one refusal, got %v and %v", a, b)
	}
	s, err := Open(dest, Seed{}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	var count int
	if err = s.DB.QueryRow("SELECT count(*) FROM events WHERE w=?", Demo).Scan(&count); err != nil || count != 8 {
		t.Fatal("partial publication", count, err)
	}
}
