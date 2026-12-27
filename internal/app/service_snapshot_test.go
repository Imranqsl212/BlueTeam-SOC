package app

import (
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"bluesoc/internal/servicenotify"
)

func TestServiceSnapshotKeepsCaseTestsAndDoesNotStartWorkers(t *testing.T) {
	f, issue, guide, saved := prepareTestExample(t)
	original := filepath.Join(t.TempDir(), "verified.db")
	if err := f.s.Backup(t.Context(), original); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "restored.db")
	if err := Restore(t.Context(), original, path); err != nil {
		t.Fatal(err)
	}
	next, err := Open(path, Seed{}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer next.DB.Close()
	if err = next.ConfigureServices(t.Context(), "", "lite", false, nil); err != nil {
		t.Fatal(err)
	}
	cp := serviceTest{t, next, next.Handler("127.0.0.1", http.NotFoundHandler())}
	var current serviceIncident
	cp.call(serviceTestSpace, "services/shop/cases/"+issue.ID, nil, 200, &current)
	if current.Case == nil || current.ID != issue.ID || !slices.Equal(current.Case.EventIDs, issue.Case.EventIDs) {
		t.Fatal("case or evidence changed")
	}
	var ret Result
	cp.call(serviceTestSpace, "tests/"+saved.ID+"/run", obj{"rule": guide.Rule}, 200, &ret)
	if !ret.Pass {
		t.Fatal("restored case test failed")
	}
	var delivered int
	if err = next.DB.QueryRow("SELECT count(*) FROM service_notify_outbox WHERE attempts>0").Scan(&delivered); err != nil || delivered != 0 {
		t.Fatal("restore dispatched notification", err)
	}
	if next.services.Lab != nil || len(next.services.Inputs) > 0 {
		t.Fatal("restore started a lab or copied operator paths")
	}
}

func TestServiceSnapshotRejectsInconsistentIndexesAndScopes(t *testing.T) {
	f, issue, _, _ := prepareTestExample(t)
	if issue.Case == nil {
		t.Fatal("no case")
	}
	// A second valid service makes an accidentally swapped reference a
	// relational error, not a foreign-key violation.
	other := shopDefinition()
	other.ID, other.Domain = "second", "second.test"
	f.call(serviceTestSpace, "services", other, 200, nil)
	f.expire(f.reviewAge(24))
	good := filepath.Join(t.TempDir(), "only-copy.db")
	if err := f.s.Backup(t.Context(), good); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(good)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, query string }{
		{"usage", `UPDATE service_usage SET bytes=bytes+1`},
		{"journal head", `UPDATE service_spaces SET position=position+1`},
		{"receipt", `UPDATE service_events SET received='2025-01-01T00:00:00.000000001Z'`},
		{"ordinal", `UPDATE events SET data=json_set(data,'$.locator','line:1') WHERE w='svc-lab'`},
		{"status projection", `UPDATE events SET data=json_set(data,'$.attrs.status',503) WHERE w='svc-lab'`},
		{"binding", `UPDATE service_inputs SET config=json_set(config,'$.resource','other')`},
		{"service definition", `UPDATE services SET definition=json_set(definition,'$.environment','other')`},
		{"event size", `UPDATE service_events SET size=size+1`},
		{"case evidence", `UPDATE incidents SET data=json_set(data,'$.event_ids[0]','absent') WHERE w='svc-lab'`},
		{"case information", `UPDATE service_cases SET info=json_set(info,'$.service','second')`},
		{"history", `UPDATE service_history SET sid='second' WHERE case_id<>''`},
		{"pinned evidence", `UPDATE service_evidence SET sid='second'`},
		{"missing event link", `DELETE FROM service_case_events`},
		{"spurious event link", `INSERT INTO service_case_events(w,event_id,case_id)
           SELECT c.w,e.id,c.id FROM service_cases c JOIN service_events e USING(w,sid)
           WHERE e.iid='app' LIMIT 1`},
		{"policy actor", `UPDATE service_retention SET actor='missing' WHERE local=1`},
		{"partial retirement schema", `DROP TABLE service_expiry_reviews`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "damaged.db")
			if err := os.WriteFile(src, before, 0600); err != nil {
				t.Fatal(err)
			}
			copy, err := Open(src, Seed{}, false)
			if err != nil {
				t.Fatal(err)
			}
			result, err := copy.DB.Exec(tc.query)
			if closeErr := copy.DB.Close(); err != nil || closeErr != nil {
				t.Fatal(err, closeErr)
			}
			if count, err := result.RowsAffected(); err != nil || count < 1 && tc.name != "partial retirement schema" {
				t.Fatal("empty fixture", err)
			}
			dst := filepath.Join(t.TempDir(), "not-published.db")
			if err = Restore(t.Context(), src, dst); err == nil {
				t.Fatal("accepted inconsistent copy")
			}
			if _, err = os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("left destination after refusal", err)
			}
			entries, err := os.ReadDir(filepath.Dir(dst))
			if err != nil || len(entries) != 0 {
				t.Fatal("left a staged file", err)
			}
		})
	}
	after, err := os.ReadFile(good)
	if err != nil || !slices.Equal(before, after) {
		t.Fatal("changed verified backup", err)
	}
}

func TestServiceSnapshotRejectsChangedDecisionBeforePublication(t *testing.T) {
	f, g, issue := controlFixture(t)
	p := f.proposeProtection(issue.ID)
	queries, applies, rollbacks := g.counts()
	verified := filepath.Join(t.TempDir(), "pending.db")
	if err := f.s.Backup(t.Context(), verified); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "checked.db")
	if err := Restore(t.Context(), verified, path); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DB.Exec(`UPDATE service_actions SET plan=json_set(plan,'$.proposal.duration_seconds',1) WHERE id=?`, p.ID); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "damaged.db")
	if err := f.s.Backup(t.Context(), dest); err == nil {
		t.Fatal("published a changed proposal")
	}
	if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("left destination", err)
	}
	if n, a, b := g.counts(); n != queries || a != applies || b != rollbacks || a != 0 || b != 0 {
		t.Fatal("backup sent a decision")
	}
}

func TestServiceSnapshotChecksRecoveryDependenciesBeforePublishing(t *testing.T) {
	f := liveFixture(t, "app", "nginx")
	f.call(serviceTestSpace, dutyPath+"/configure", noticeOption(true, "low"), 200, nil)
	issue := f.incidentTraining()
	pristine := filepath.Join(t.TempDir(), "pending.db")
	if err := f.s.Backup(t.Context(), pristine); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(pristine)
	if err != nil {
		t.Fatal(err)
	}
	for _, legacy := range []bool{false, true} {
		label := "changed acceptance"
		if legacy {
			label = "predates the link table"
		}
		t.Run(label, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "source.db")
			if err := os.WriteFile(src, before, 0600); err != nil {
				t.Fatal(err)
			}
			staged, err := Open(src, Seed{}, false)
			if err != nil {
				t.Fatal(err)
			}
			if legacy {
				_, err = staged.DB.Exec("DROP TABLE service_notify_recovery")
			} else {
				// Preserve foreign keys. A digest from an unrelated delivery
				// must never satisfy the acceptance check on a restored copy.
				var result sql.Result
				result, err = staged.DB.Exec(`UPDATE service_notify_outbox SET kind='recovery' WHERE case_id=?`, issue.ID)
				if err == nil {
					n, e := result.RowsAffected()
					if e != nil || n != 1 {
						staged.DB.Close()
						t.Fatal("expected exactly one notification", n, e)
					}
					_, err = staged.DB.Exec(`INSERT INTO service_notify_recovery(w,sid,id,proof)
                        SELECT w,sid,id,lower(hex(zeroblob(32))) FROM service_notify_outbox WHERE case_id=?`, issue.ID)
				}
			}
			if closeErr := staged.DB.Close(); err != nil || closeErr != nil {
				t.Fatal(err, closeErr)
			}
			dst := filepath.Join(t.TempDir(), "restored.db")
			err = Restore(t.Context(), src, dst)
			if !legacy {
				if !errors.Is(err, servicenotify.ErrInvalid) {
					t.Fatal("expected a recovery validation error", err)
				}
				if files, e := os.ReadDir(filepath.Dir(dst)); e != nil || len(files) != 0 {
					t.Fatal("published an invalid copy", e)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			restored, err := Open(dst, Seed{}, false)
			if err != nil {
				t.Fatal(err)
			}
			defer restored.DB.Close()
			if err = restored.ConfigureServices(t.Context(), "", "lite", false, nil); err != nil {
				t.Fatal(err)
			}
			var queued, proofs int
			if err = restored.DB.QueryRow(`SELECT (SELECT count(*) FROM service_notify_outbox
                WHERE case_id=? AND kind='incident' AND status='queued' AND attempts=0),
                (SELECT count(*) FROM service_notify_recovery)`, issue.ID).Scan(&queued, &proofs); err != nil || queued != 1 || proofs != 0 {
				t.Fatal("legacy migration changed delivery history", queued, proofs, err)
			}
		})
	}
	if after, e := os.ReadFile(pristine); e != nil || !slices.Equal(before, after) {
		t.Fatal("changed original copy", e)
	}
}
