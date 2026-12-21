package app

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

const retentionLocal = "local-0123456789ab"
const retentionReview = "review-abcdef012345"

func retentionFixture(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "retention.db")
	s, err := Open(path, Seed{}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.DB.Close() })
	err = s.transaction(t.Context(), func(tx *sql.Tx) error {
		for _, w := range []string{Demo, retentionLocal, retentionReview} {
			for _, query := range []string{
				`INSERT INTO spaces VALUES(?,'source','a','b','{}')`,
				`INSERT INTO events VALUES(?,'event','stamp','hash','{}')`,
				`INSERT INTO originals VALUES(?,'event',X'00FF3A52')`,
				`INSERT INTO incidents VALUES(?,'case',1,'{}')`,
				`INSERT INTO history VALUES(?,'case','stamp','{"note":"private-annotation"}')`,
				`INSERT INTO history VALUES(?,'','stamp','{"minutes":5}')`,
				`INSERT INTO revisions VALUES(?,'digest','stamp','private-rule')`,
				`INSERT INTO runs VALUES(?,'snapshot','digest','stamp','{}')`,
				`INSERT INTO tests VALUES(?,'test','{}','[{"data":"private-frozen"}]')`,
				`INSERT INTO saved VALUES(?,'search','{"filter":"private-search"}')`,
				`INSERT INTO assistance VALUES(?,'run','{}')`,
				`INSERT INTO submissions VALUES(?,'answer','{}')`,
				`INSERT INTO audit(stamp,w,actor,action) VALUES('stamp',?,'fixture','create')`,
			} {
				if _, err := tx.Exec(query, w); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return s, path
}

func retentionCall(t *testing.T, s *Store, w, digest string) retentionReport {
	t.Helper()
	v, err := s.Retention(t.Context(), w, digest)
	if err != nil {
		t.Fatal(err)
	}
	result := v.(retentionReport)
	if result.Workspace != w || len(result.Digest) != 64 || result.Purged != (digest != "") || strings.Contains(encode(v), "private-") {
		t.Fatalf("unexpected report %+v", result)
	}
	return result
}

func TestRetentionScopeAndDurability(t *testing.T) {
	s, path := retentionFixture(t)
	ro, err := Open(path, Seed{}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.DB.Close()
	before := retentionCall(t, ro, retentionLocal, "")
	second := retentionCall(t, s, retentionLocal, "")
	if encode(before) != encode(second) {
		t.Fatal("unstable preview")
	}
	if len(before.Counts) != 11 || before.Counts["history"] != 2 || before.Counts["originals"] != 1 || before.Counts["tests"] != 1 {
		t.Fatal(before.Counts)
	}
	for _, w := range []string{"", " ", Demo, "*", "local-%", retentionLocal + " ", retentionLocal + "' OR 1=1 --", "unknown"} {
		for _, confirm := range []string{"", before.Digest} {
			if got, err := s.Retention(t.Context(), w, confirm); err == nil || got != nil {
				t.Fatalf("accepted %q", w)
			}
		}
	}
	other := retentionCall(t, s, retentionReview, "")
	if before.Digest == other.Digest {
		t.Fatal("digest not bound to workspace")
	}
	if _, err := s.Retention(t.Context(), retentionReview, before.Digest); err == nil {
		t.Fatal("digest reused across workspaces")
	}
	if _, err := ro.Retention(t.Context(), retentionLocal, before.Digest); err == nil {
		t.Fatal("read-only purge succeeded")
	}
	if _, err := s.DB.Exec("UPDATE history SET data='{}' WHERE w=?", retentionReview); err != nil {
		t.Fatal(err)
	}
	removed := retentionCall(t, s, retentionLocal, before.Digest)
	if removed.Digest != before.Digest {
		t.Fatal("confirmed a different snapshot")
	}
	if _, err := s.Retention(t.Context(), retentionLocal, before.Digest); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("repeat returned %v", err)
	}
	if err := s.DB.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path, Seed{}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.DB.Close()
	for _, w := range []string{retentionLocal, retentionReview, Demo} {
		for _, table := range []string{"history", "originals", "tests", "assistance", "saved", "events", "revisions", "incidents", "submissions", "runs", "spaces", "audit"} {
			var count int64
			if err := reopened.DB.QueryRow("SELECT count(*) FROM "+table+" WHERE w=?", w).Scan(&count); err != nil {
				t.Fatal(err)
			}
			want := before.Counts[table]
			if w == retentionLocal {
				want = 0
			}
			if table == "audit" {
				want = 1
				if w == retentionLocal {
					want = 2
				}
			}
			if count != want {
				t.Fatalf("%s/%s got %d rows expected %d", w, table, count, want)
			}
		}
	}
	var action, actor string
	if err := reopened.DB.QueryRow("SELECT actor,action FROM audit WHERE w=? ORDER BY seq DESC LIMIT 1", retentionLocal).Scan(&actor, &action); err != nil || actor != "local-cli" || action != "retention.purge" {
		t.Fatal("missing purge audit", err)
	}
}

func TestRetentionRejectsChangedContent(t *testing.T) {
	s, _ := retentionFixture(t)
	digest := retentionCall(t, s, retentionLocal, "").Digest
	for _, query := range []string{
		`UPDATE history SET data='{"note":"edited"}' WHERE w=?`,
		`UPDATE originals SET raw=X'00FE3A52' WHERE w=?`,
		`UPDATE tests SET events='[]' WHERE w=?`,
		`UPDATE incidents SET version=version+1 WHERE w=?`,
		`UPDATE spaces SET summary='{"accepted":1}' WHERE w=?`,
		`UPDATE assistance SET data='{"step":1}' WHERE w=?`,
		`UPDATE saved SET query='{}' WHERE w=?`,
	} {
		if _, err := s.DB.Exec(query, retentionLocal); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Retention(t.Context(), retentionLocal, digest); err == nil || got != nil {
			t.Fatalf("stale confirmation after %s", query)
		}
		next := retentionCall(t, s, retentionLocal, "")
		if next.Digest == digest || next.Counts["events"] != 1 {
			t.Fatal("changed content accepted or rows lost")
		}
		digest = next.Digest
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Retention(ctx, retentionLocal, digest); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if got := retentionCall(t, s, retentionLocal, ""); got.Digest != digest {
		t.Fatal("cancelled transaction changed content")
	}
}

func TestRetentionRollsBackOnFailure(t *testing.T) {
	s, _ := retentionFixture(t)
	before := retentionCall(t, s, retentionReview, "")
	// This executes after the last workspace deletion, exercising rollback
	// of the entire transaction when even the final audit write fails.
	if _, err := s.DB.Exec(`CREATE TRIGGER deny_journal BEFORE INSERT ON audit
        BEGIN SELECT RAISE(ABORT,'journal unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Retention(t.Context(), retentionReview, before.Digest); err == nil || !strings.Contains(err.Error(), "journal unavailable") {
		t.Fatalf("expected audit failure, got %v", err)
	}
	if after := retentionCall(t, s, retentionReview, ""); encode(before) != encode(after) {
		t.Fatal("partial purge")
	}
}

func TestRetentionRejectsBrokenReferences(t *testing.T) {
	s, _ := retentionFixture(t)
	before := retentionCall(t, s, retentionReview, "")
	if _, err := s.DB.Exec("PRAGMA foreign_keys=OFF"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Retention(t.Context(), retentionReview, before.Digest); err == nil {
		t.Fatal("foreign keys disabled")
	}
	if _, err := s.DB.Exec("INSERT INTO originals VALUES(?,'missing',X'00')", retentionReview); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec("PRAGMA foreign_keys=ON"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Retention(t.Context(), retentionReview, ""); err == nil {
		t.Fatal("accepted orphaned evidence")
	}
}
