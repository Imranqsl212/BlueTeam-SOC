package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	samples "bluesoc/tests/serviceinput"
)

func TestServiceExpiryBackupRestartAndBoundedWorker(t *testing.T) {
	const w = serviceTestSpace
	f := serviceFixture(t)
	f.setup(w, "app")
	past := time.Now().UTC().Add(-48 * time.Hour)
	var first []samples.Sample
	for i := range 3 {
		var batch []samples.Sample
		for j := range 20 {
			batch = append(batch, samples.Control(past.Add(time.Duration(i*20+j)*time.Minute))...)
		}
		if i == 0 {
			first = batch
		}
		if got := f.importSamples(w, "shop", batch, "app")["app"]; got.Accepted != 400 || got.Invalid != 0 {
			t.Fatal(got)
		}
	}
	if report, err := f.s.Retention(t.Context(), w, ""); err == nil || report != nil || !strings.Contains(err.Error(), "service journal") {
		t.Fatal("unsupported purge", err)
	}
	f.ageReceipts(past)
	before := f.reviewAge(24)
	if before.Eligible != 1199 || before.Protected != 1 || before.Batch != 1000 {
		t.Fatal(before)
	}
	st := f.expire(before)
	if st.Expired != 1000 || st.Records != 200 || st.Eligible != 199 {
		t.Fatal("exceeded first batch", st)
	}
	saved := filepath.Join(t.TempDir(), "service.db")
	dest := filepath.Join(t.TempDir(), "restored.db")
	if err := f.s.Backup(t.Context(), saved); err != nil {
		t.Fatal(err)
	}
	if err := Restore(t.Context(), saved, dest); err != nil {
		t.Fatal(err)
	}
	clone, err := Open(dest, Seed{}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer clone.DB.Close()
	if err = clone.ConfigureServices(t.Context(), "", "lite", false, nil); err != nil {
		t.Fatal(err)
	}
	copy := serviceTest{t, clone, clone.Handler("127.0.0.1", http.NotFoundHandler())}
	if got := copy.storage(); got.Expired != 1000 || got.Eligible != 199 || got.Hours != 24 {
		t.Fatal("lost policy")
	}
	stop := clone.StartServiceWorkers(t.Context())
	defer stop()
	deadline := time.Now().Add(4 * time.Second)
	for copy.storage().Expired < 1199 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	if got := copy.storage(); got.Records != 1 || got.Expired != 1199 || got.Eligible != 0 || got.Paused != "" {
		t.Fatal("worker did not resume", got)
	}
	repeated := copy.importSamples(w, "shop", first, "app")["app"]
	if repeated.Accepted != 0 || repeated.Duplicates != 400 || repeated.Conflicts != 0 {
		t.Fatal("restarted replay", repeated)
	}
	if f.storage().Records != 200 {
		t.Fatal("changed source in copy test")
	}
	var bad bool
	if err = clone.DB.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_foreign_key_check)").Scan(&bad); err != nil || bad {
		t.Fatal("orphaned evidence", err)
	}
	var auditRows int
	if err = clone.DB.QueryRow("SELECT count(*) FROM audit WHERE w=? AND action LIKE 'services/storage/expired/shop/%'", w).Scan(&auditRows); err != nil || auditRows != 2 {
		t.Fatal(auditRows, err)
	}
}

func TestServiceExpiryWorkerPausesAndRejectsPriorPolicy(t *testing.T) {
	const w = serviceTestSpace
	f := serviceFixture(t)
	f.setup(w, "app")
	past := time.Now().Add(-72 * time.Hour)
	f.importSamples(w, "shop", samples.Control(past), "app")
	active := f.expire(f.reviewAge(1))
	if active.Hours != 1 || active.Expired != 0 {
		t.Fatal(active)
	}
	var target expiryTarget
	if err := f.s.DB.QueryRow("SELECT w,sid,revision FROM service_retention").Scan(&target.w, &target.sid, &target.revision); err != nil {
		t.Fatal(err)
	}
	f.ageReceipts(past)
	if _, err := f.s.DB.Exec(`CREATE TRIGGER test_bad_storage BEFORE DELETE ON events BEGIN SELECT RAISE(ABORT,'synthetic fault'); END;`); err != nil {
		t.Fatal(err)
	}
	if enabled, _, err := f.s.sweepServices(t.Context(), time.Now()); !enabled || err == nil {
		t.Fatal("missing failure")
	}
	if st := f.storage(); st.Records != 20 || st.Paused != "storage" || st.Expired != 0 {
		t.Fatal("leaked partial deletion", st)
	}
	f.call(w, storagePath+"/preview", obj{"hours": 24}, 400, nil)
	if _, err := f.s.DB.Exec("DROP TRIGGER test_bad_storage"); err != nil {
		t.Fatal(err)
	}
	f.expire(f.reviewAge(0))
	if more, err := f.s.expireTarget(t.Context(), target, time.Now()); more || err != nil || f.storage().Records != 20 {
		t.Fatal("in-flight old policy ignored the stop", err)
	}
	dir := f.s.serviceDir
	f.s.serviceDir = filepath.Join(dir, "missing")
	if st := f.storage(); st.Disk != "unavailable" || st.Paused != "disk" {
		t.Fatal("unreadable disk not reported")
	}
	f.call(w, storagePath+"/preview", obj{"hours": 1}, 400, nil)
	f.s.serviceDir = dir
	if st := f.expire(f.reviewAge(24)); st.Expired != 19 || st.Paused != "" {
		t.Fatal(st)
	}
}

func TestServiceExpiryRefusesCorruptedOriginalAndResetsAfterRepair(t *testing.T) {
	const w = serviceTestSpace
	f := serviceFixture(t)
	f.setup(w, "app")
	now := time.Now().UTC()
	f.importSamples(w, "shop", samples.Control(now.Add(-time.Minute)), "app")
	f.expire(f.reviewAge(1))
	var id string
	var original []byte
	if err := f.s.DB.QueryRow("SELECT id,raw FROM originals WHERE w=? ORDER BY rowid LIMIT 1", w).Scan(&id, &original); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DB.Exec("UPDATE originals SET raw='bad' WHERE w=? AND id=?", w, id); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.sweepServices(t.Context(), now.Add(2*time.Hour)); !errors.Is(err, errServiceMode) {
		t.Fatal(err)
	}
	if st := f.storage(); st.Expired != 0 || st.Paused != "storage" {
		t.Fatal(st)
	}
	if _, err := f.s.DB.Exec("UPDATE originals SET raw=? WHERE w=? AND id=?", original, w, id); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.sweepServices(t.Context(), now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if st := f.storage(); st.Expired != 19 || st.Paused != "" {
		t.Fatal(st)
	}
}

func TestServiceExpiryNoForeignOrUnconfirmedWrites(t *testing.T) {
	f := serviceFixture(t)
	if work, more, err := f.s.sweepServices(t.Context(), time.Now()); work || more || err != nil {
		t.Fatal("unexpected idle sweep", err)
	}
	const w = serviceTestSpace
	f.setup(w, "app")
	past := time.Now().Add(-24 * time.Hour)
	f.importSamples(w, "shop", samples.Control(past), "app")
	f.ageReceipts(past)
	st := f.storage()
	if st.Records != 20 || st.Hours != 0 || st.Protected != 1 {
		t.Fatal(st)
	}
	if yes, _, err := f.s.sweepServices(t.Context(), time.Now()); yes || err != nil {
		t.Fatal(yes, err)
	}
	if err := f.s.transaction(t.Context(), func(tx *sql.Tx) error {
		status, err := f.s.storageHeader(t.Context(), tx, w, "shop")
		if err != nil {
			return err
		}
		plan, err := dueExpiry(t.Context(), tx, w, "shop", serviceStamp(time.Now()))
		if err != nil {
			return err
		}
		if len(plan.batch) != 19 {
			t.Fatal(len(plan.batch))
		}
		if err = f.s.expireServiceBatch(t.Context(), tx, status, plan, time.Now()); err == nil {
			t.Fatal("missing approval")
		}
		status.WorkspaceExpired = expiryReceiptLimit
		status.local, status.actor, status.revision, status.Hours = true, "local", hash("synthetic"), 1
		if err = f.s.expireServiceBatch(t.Context(), tx, status, plan, time.Now()); !errors.Is(err, errServiceCapacity) {
			t.Fatal("ignored fingerprint cap", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	other := shopDefinition()
	other.ID, other.Domain = "other", "other.test"
	f.call(w, "services", other, 200, nil)
	v := f.reviewAge(1)
	f.call(w, "services/other/storage/apply", v.confirmation(), 409, nil)
	if f.storage().Records != 20 {
		t.Fatal("foreign confirmation")
	}
	cancelled, stop := context.WithCancel(t.Context())
	stop()
	if _, _, err := f.s.sweepServices(cancelled, time.Now()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if f.storage().Records != 20 {
		t.Fatal("cancelled deletion")
	}
}

func TestServiceExpiryOldSchemaDoesNotEnableDeletion(t *testing.T) {
	f := serviceFixture(t)
	const w = serviceTestSpace
	f.setup(w, "app")
	f.importSamples(w, "shop", samples.Control(time.Now().Add(-30*time.Hour)), "app")
	if _, err := f.s.DB.Exec(`DROP TABLE service_evidence; DROP TABLE service_expiry_reviews; DROP TABLE service_retention;
     DROP TABLE service_expired; DROP INDEX service_expiry_order;`); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "earlier.db")
	if err := f.s.Backup(t.Context(), backup); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(backup)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "new.db")
	if err = Restore(t.Context(), backup, path); err != nil {
		t.Fatal(err)
	}
	upgraded, err := Open(path, Seed{}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.DB.Close()
	if err = upgraded.ConfigureServices(t.Context(), "", "lite", false, nil); err != nil {
		t.Fatal(err)
	}
	x := serviceTest{t, upgraded, upgraded.Handler("127.0.0.1", http.NotFoundHandler())}
	st := x.storage()
	if st.Hours != 0 || st.Records != 20 || st.WorkspaceExpired != 0 || st.Eligible != 0 {
		t.Fatal(st)
	}
	after, err := os.ReadFile(backup)
	if err != nil || hash(string(after)) != hash(string(before)) {
		t.Fatal("changed earlier backup", err)
	}
}
