package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
	"bluesoc/internal/readers"
)

func syncRows(t *testing.T) (string, string, string) {
	t.Helper()
	data, err := os.ReadFile("../readers/testdata/sysmon.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatal("expected a parent and a child")
	}
	child := lines[1]
	third := strings.NewReplacer(`"902"`, `"903"`, "B2222222-", "C3333333-", "09:00:31.", "09:00:32.").Replace(child)
	return lines[0], child, third
}

func syncWrite(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func syncPage(t *testing.T, s *Store, path string, batch int, apply bool) SyncReport {
	t.Helper()
	r, err := s.SyncFile(t.Context(), path, "sysmon", "source-12", batch, apply)
	if err != nil {
		t.Fatalf("sync failed: %v (%+v)", err, r)
	}
	if r.Workspace == Demo || !strings.HasPrefix(r.Workspace, "stream-") {
		t.Fatal("unexpected sync workspace", r.Workspace)
	}
	return r
}

// Compare persisted event, alert, audit and cursor state independently of
// the report. An attempted page can describe a range without committing it.
func checkSync(t *testing.T, s *Store, w, prefix string, count, matches, commits int) {
	t.Helper()
	var n, originals, cursors, audits, spaces int
	err := s.DB.QueryRow(`SELECT
 (SELECT count(*) FROM events WHERE w=?1),
 (SELECT count(*) FROM originals WHERE w=?1),
 (SELECT count(*) FROM history WHERE w=?1 AND case_id='@file'),
 (SELECT count(*) FROM audit WHERE w=?1 AND action='sync file'),
 (SELECT count(*) FROM spaces WHERE w=?1)`, w).Scan(&n, &originals, &cursors, &audits, &spaces)
	if err != nil || n != count || originals != count || cursors != commits || audits != commits || (spaces == 1) != (commits > 0) {
		t.Fatalf("unexpected durable state: %d events, %d originals, %d cursors, %d audit records, %d workspaces (%v)", n, originals, cursors, audits, spaces, err)
	}
	if commits > 0 {
		var raw string
		err = s.DB.QueryRow("SELECT data FROM history WHERE w=? AND case_id='@file' ORDER BY rowid DESC LIMIT 1", w).Scan(&raw)
		var c fileCursor
		if err != nil || decode(raw, &c) != nil || c.Bytes != len(prefix) || c.Lines != strings.Count(prefix, "\n") || c.Digest != fmt.Sprintf("%x", sha256.Sum256([]byte(prefix))) {
			t.Fatal("cursor did not match committed input prefix", c, err)
		}
	}
	if err = s.transaction(t.Context(), func(tx *sql.Tx) error {
		cs, err := cases(tx, w)
		if err != nil {
			return err
		}
		if (matches == 0 && len(cs) != 0) || (matches > 0 && (len(cs) != 1 || len(cs[0].Alerts) != matches || len(cs[0].EventIDs) != count)) {
			t.Fatalf("expected %d grouped alerts, got %+v", matches, cs)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSyncPreviewRestartPartialAndReplay(t *testing.T) {
	dir := t.TempDir()
	path, db := filepath.Join(dir, "fixture.jsonl"), filepath.Join(dir, "copy.db")
	store := snapshotFixture(t, db)
	parent, child, third := syncRows(t)
	// A delayed parent, a repeated child, mixed line endings, and an unfinished
	// fourth line. Never advance over the incomplete record.
	first := child + "\r\n"
	head := first + parent + "\n" + child + "\n"
	input := head + third
	syncWrite(t, path, input)
	ro, err := Open(db, store.Seed, true)
	if err != nil {
		t.Fatal(err)
	}
	preview := syncPage(t, ro, path, 500, false)
	if err = ro.DB.Close(); err != nil {
		t.Fatal(err)
	}
	w := preview.Workspace
	if preview.Before != 0 || preview.Through != 3 || preview.Pending != 0 || !preview.Partial || preview.Committed || preview.Summary.Accepted != 2 || preview.Summary.Duplicates != 1 {
		t.Fatal(preview)
	}
	checkSync(t, store, w, "", 0, 0, 0)
	one := syncPage(t, store, path, 1, true)
	if one.Workspace != w || !one.Committed || one.Before != 0 || one.Through != 1 || one.Pending != 2 || !one.Partial || one.Summary.Accepted != 1 {
		t.Fatal(one)
	}
	checkSync(t, store, w, first, 1, 1, 1)
	if err = os.Rename(path, path+".offline"); err != nil {
		t.Fatal(err)
	}
	if r, err := store.SyncFile(t.Context(), path, "sysmon", "source-12", 1, true); err == nil || r.Committed {
		t.Fatal("unavailable source advanced")
	}
	checkSync(t, store, w, first, 1, 1, 1)
	if err = store.DB.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(path+".offline", path); err != nil {
		t.Fatal(err)
	}
	resumed, err := Open(db, store.Seed, false)
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.DB.Close()
	for _, apply := range []bool{false, true} {
		r := syncPage(t, resumed, path, 2, apply)
		if r.Workspace != w || r.Before != 1 || r.Through != 3 || r.Pending != 0 || !r.Partial || r.Committed != apply || r.Summary.Accepted != 1 || r.Summary.Duplicates != 1 {
			t.Fatal(r)
		}
		if !apply {
			checkSync(t, resumed, w, first, 1, 1, 1)
		}
	}
	checkSync(t, resumed, w, head, 2, 1, 2)
	part := syncPage(t, resumed, path, 500, true)
	if !part.Partial || part.Committed || part.Before != 3 || part.Through != 3 || part.Pending != 0 {
		t.Fatal(part)
	}
	input += "\n"
	syncWrite(t, path, input)
	final := syncPage(t, resumed, path, 500, true)
	if !final.Committed || final.Before != 3 || final.Through != 4 || final.Partial || final.Summary.Accepted != 1 {
		t.Fatal(final)
	}
	checkSync(t, resumed, w, input, 3, 2, 3)
	if noOp := syncPage(t, resumed, path, 500, true); noOp.Committed || noOp.Before != 4 || noOp.Through != 4 || noOp.Summary.Accepted != 0 {
		t.Fatal(noOp)
	}
	input += child + "\n"
	syncWrite(t, path, input)
	if retry := syncPage(t, resumed, path, 500, true); !retry.Committed || retry.Summary.Duplicates != 1 || retry.Summary.Accepted != 0 {
		t.Fatal(retry)
	}
	checkSync(t, resumed, w, input, 3, 2, 4)
	if raw, err := os.ReadFile(path); err != nil || string(raw) != input {
		t.Fatal("source export modified", err)
	}
	var ordered []model.Event
	err = resumed.transaction(t.Context(), func(tx *sql.Tx) error {
		var err error
		ordered, err = events(tx, w)
		return err
	})
	if err != nil || len(ordered) != 3 {
		t.Fatal(err)
	}
	for i, expected := range []struct{ line, raw string }{{"line:2", parent}, {"line:1", child}, {"line:4", third}} {
		e := ordered[i]
		if e.Workspace != w || e.Source != "source-12" || e.Locator != expected.line || e.Attrs["original"] != expected.raw {
			t.Fatalf("wrong source reference for %s: %s", e.ID, e.Locator)
		}
	}
}

func TestSyncPageRollback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fixture.jsonl")
	s := snapshotFixture(t, filepath.Join(dir, "copy.db"))
	_, child, third := syncRows(t)
	prefix := child + "\n"
	syncWrite(t, path, prefix)
	w := syncPage(t, s, path, 2, true).Workspace
	changed := func(line string) string { return strings.Replace(line, "LedgerExport.exe", "Unrelated.exe", 1) }
	for _, test := range []struct {
		name, suffix string
		conflicts    int
	}{
		{"existing id", third + "\n" + changed(child) + "\n", 1},
		{"within same page", third + "\n" + changed(third) + "\n", 1},
		{"malformed", third + "\n{\n", 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			syncWrite(t, path, prefix+test.suffix)
			for _, apply := range []bool{false, true} {
				r, err := s.SyncFile(t.Context(), path, "sysmon", "source-12", 2, apply)
				if err == nil || r.Committed || r.Before != 1 || r.Summary.Conflicts != test.conflicts {
					t.Fatal("failed page", r, err)
				}
				if test.conflicts != 0 && (len(r.Summary.Issues) != 1 || r.Summary.Issues[0].Line != 3 || r.Summary.Issues[0].Kind != "conflict") {
					t.Fatal("expected absolute conflict line", r.Summary)
				}
				checkSync(t, s, w, prefix, 1, 1, 1)
			}
		})
	}
	syncWrite(t, path, prefix+third+"\n")
	// Exercise a database error after page evaluation and cursor insertion.
	if _, err := s.DB.Exec(`CREATE TEMP TRIGGER reject_sync BEFORE INSERT ON audit
  WHEN NEW.action='sync file' BEGIN SELECT RAISE(ABORT,'test rollback'); END`); err != nil {
		t.Fatal(err)
	}
	if r, err := s.SyncFile(t.Context(), path, "sysmon", "source-12", 2, true); err == nil || r.Committed || !strings.Contains(err.Error(), "test rollback") {
		t.Fatal("expected transaction rollback", r, err)
	}
	checkSync(t, s, w, prefix, 1, 1, 1)
	if _, err := s.DB.Exec("DROP TRIGGER reject_sync"); err != nil {
		t.Fatal(err)
	}
	if r := syncPage(t, s, path, 2, true); !r.Committed || r.Before != 1 || r.Through != 2 || r.Summary.Accepted != 1 {
		t.Fatal(r)
	}
	checkSync(t, s, w, prefix+third+"\n", 2, 2, 2)
}

func TestSyncRotationAndCancellation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fixture.jsonl")
	s := snapshotFixture(t, filepath.Join(dir, "copy.db"))
	parent, child, _ := syncRows(t)
	input := parent + "\n" + child + "\n"
	syncWrite(t, path, input)
	w := syncPage(t, s, path, 1, true).Workspace
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, apply := range []bool{false, true} {
		if r, err := s.SyncFile(ctx, path, "sysmon", "source-12", 1, apply); !errors.Is(err, context.Canceled) || r.Committed {
			t.Fatal(r, err)
		}
		checkSync(t, s, w, parent+"\n", 1, 0, 1)
	}
	rotated := strings.Replace(input, "LAB-WIN-09", "LAB-WIN-10", 1)
	for _, changed := range []string{"", parent, rotated} {
		syncWrite(t, path, changed)
		for _, apply := range []bool{false, true} {
			if r, err := s.SyncFile(t.Context(), path, "sysmon", "source-12", 1, apply); err == nil || !strings.Contains(err.Error(), "prefix") || r.Committed {
				t.Fatal("changed prefix accepted", r, err)
			}
			checkSync(t, s, w, parent+"\n", 1, 0, 1)
		}
	}
	other, err := s.SyncFile(t.Context(), path, "sysmon", "rotated", 2, true)
	if err != nil || !other.Committed || other.Workspace == w || other.Before != 0 || other.Summary.Accepted != 2 {
		t.Fatal(other, err)
	}
	checkSync(t, s, w, parent+"\n", 1, 0, 1)
	syncWrite(t, path, input)
	if r := syncPage(t, s, path, 1, true); !r.Committed || r.Before != 1 || r.Summary.Accepted != 1 {
		t.Fatal(r)
	}
	checkSync(t, s, w, input, 2, 1, 2)
}

func TestSyncInputLimits(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fixture.jsonl")
	s := snapshotFixture(t, filepath.Join(dir, "copy.db"))
	_, child, _ := syncRows(t)
	syncWrite(t, path, child+"\n")
	reject := func(file, format, alias string, batch int) {
		t.Helper()
		if r, err := s.SyncFile(t.Context(), file, format, alias, batch, true); err == nil || r.Committed {
			t.Fatalf("invalid input accepted: %s %d", alias, batch)
		}
	}
	for _, alias := range []string{"", "..", "a/b", "a b", strings.Repeat("x", 65)} {
		reject(path, "sysmon", alias, 1)
	}
	reject(path, "unknown", "source-12", 1)
	reject(path, "sysmon", "source-12", 0)
	reject(path, "sysmon", "source-12", 501)
	reject(dir, "sysmon", "source-12", 1)
	t.Run("symlink", func(t *testing.T) {
		if err := os.Symlink(path, path+".link"); err != nil {
			if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
				t.Skip("Windows symlink creation privilege unavailable")
			}
			t.Fatal(err)
		}
		if r, err := s.SyncFile(t.Context(), path+".link", "sysmon", "source-12", 1, true); err == nil || r.Committed {
			t.Fatal("followed a symbolic link")
		}
	})
	if err := os.Link(path, path+".hardlink"); err != nil {
		t.Fatal(err)
	}
	reject(path+".hardlink", "sysmon", "source-12", 1)
	if err := os.Remove(path + ".hardlink"); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, (16<<20)+1); err != nil {
		t.Fatal(err)
	}
	reject(path, "sysmon", "source-12", 1)
	for _, tooLong := range []string{strings.Repeat("x", ingest.MaxRowBytes+2), strings.Repeat("x", ingest.MaxRowBytes+2) + "\n", strings.Repeat("x", 1<<20) + "\n"} {
		syncWrite(t, path, tooLong)
		reject(path, "sysmon", "source-12", 1)
	}
	syncWrite(t, path, "")
	empty := syncPage(t, s, path, 500, true)
	if empty.Committed || empty.Partial || empty.Pending != 0 || empty.Through != 0 {
		t.Fatal(empty)
	}
	checkSync(t, s, empty.Workspace, "", 0, 0, 0)
	// A valid page may hit the byte ceiling before the requested row count.
	row := strings.TrimSuffix(child, "}") + `,"padding":"` + strings.Repeat("x", 100000) + `"}` + "\n"
	syncWrite(t, path, strings.Repeat(row, 12))
	r := syncPage(t, s, path, 500, true)
	if !r.Committed || r.Through != 10 || r.Pending != 2 || r.Summary.Accepted != 1 || r.Summary.Duplicates != 9 {
		t.Fatal(r)
	}
	checkSync(t, s, r.Workspace, strings.Repeat(row, 10), 1, 1, 1)
	if last := syncPage(t, s, path, 500, true); !last.Committed || last.Before != 10 || last.Pending != 0 || last.Summary.Duplicates != 2 {
		t.Fatal(last)
	}
	checkSync(t, s, r.Workspace, strings.Repeat(row, 12), 1, 1, 2)
}

func TestSyncPreviewChecksWorkspaceCapacity(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fixture.jsonl")
	s := snapshotFixture(t, filepath.Join(dir, "copy.db"))
	_, child, _ := syncRows(t)
	prefix := child + "\n"
	syncWrite(t, path, prefix)
	w := syncPage(t, s, path, 1, true).Workspace
	// Populate the remainder with tiny rows in one load, avoiding 20 full
	// correlation runs just to test the workspace limit on the next page.
	var rows strings.Builder
	for i := 1; i < maxRows; i++ {
		fmt.Fprintf(&rows, "{\"id\":\"filler-%d\",\"ts\":\"2026-03-10T09:10:00Z\",\"kind\":\"login\"}\n", i)
	}
	err := s.transaction(t.Context(), func(tx *sql.Tx) error {
		cfg := ingest.Settings{Workspace: w, Source: "source-12", Host: "other"}
		_, err := load(tx, cfg, strings.NewReader(rows.String()), s.Seed.A, s.Seed.B)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	// An already accepted delivery still fits. Only the next distinct event
	// should exceed capacity, in both preview and apply.
	syncWrite(t, path, prefix+prefix)
	if copy := syncPage(t, s, path, 1, false); copy.Summary.Duplicates != 1 || copy.Summary.Accepted != 0 {
		t.Fatal(copy)
	}
	parent, _, _ := syncRows(t)
	syncWrite(t, path, prefix+parent+"\n")
	for _, apply := range []bool{true, false} {
		r, err := s.SyncFile(t.Context(), path, "sysmon", "source-12", 1, apply)
		if err == nil || r.Committed || r.Before != 1 {
			t.Errorf("workspace over capacity but apply=%v returned %+v, error %v", apply, r, err)
		}
	}
	var count int
	if err = s.DB.QueryRow("SELECT count(*) FROM events WHERE w=?", w).Scan(&count); err != nil || count != maxRows {
		t.Fatal("capacity guard failed", count, err)
	}
}

func TestSyncRegisteredExportsKeepIndependentCursors(t *testing.T) {
	s := snapshotFixture(t, filepath.Join(t.TempDir(), "copy.db"))
	workspaces := map[string]bool{}
	for _, profile := range readers.Manifests() {
		t.Run(profile.ID, func(t *testing.T) {
			path := filepath.Join("../readers", profile.Sample)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			count := strings.Count(string(data), "\n")
			r, err := s.SyncFile(t.Context(), path, profile.ID, "shared-alias", 500, true)
			if err != nil || !r.Committed || r.Before != 0 || r.Through != count || r.Pending != 0 || r.Partial || r.Summary.Accepted != count || workspaces[r.Workspace] {
				t.Fatal("wrong workspace or import count", r, err)
			}
			workspaces[r.Workspace] = true
			again, err := s.SyncFile(t.Context(), path, profile.ID, "shared-alias", 500, true)
			if err != nil || again.Workspace != r.Workspace || again.Committed || again.Before != count || again.Through != count {
				t.Fatal("cursor did not resume at end of source", again, err)
			}
		})
	}
}
