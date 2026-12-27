package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
	samples "bluesoc/tests/serviceinput"
)

const storagePath = "services/shop/storage"

func (f *serviceTest) storage() serviceStorage {
	f.t.Helper()
	var st serviceStorage
	f.call(serviceTestSpace, storagePath, nil, 200, &st)
	return st
}

func (f *serviceTest) reviewAge(hours int) expiryPreview {
	f.t.Helper()
	var review expiryPreview
	f.call(serviceTestSpace, storagePath+"/preview", obj{"hours": hours}, 200, &review)
	if review.Workspace != serviceTestSpace || review.Service != "shop" || review.Hours != hours || len(review.ID) != 64 ||
		review.Batch != expiryBatch || review.Expires == "" {
		f.t.Fatal("invalid preview")
	}
	return review
}

func (v expiryPreview) confirmation() obj {
	return obj{"preview_id": v.ID, "hours": v.Hours, "confirm": true}
}
func (f *serviceTest) expire(v expiryPreview) serviceStorage {
	f.t.Helper()
	var st serviceStorage
	f.call(serviceTestSpace, storagePath+"/apply", v.confirmation(), 200, &st)
	return st
}

func (f *serviceTest) ageReceipts(at time.Time) {
	f.t.Helper()
	// This helper only shifts the local synthetic receipt. It never changes
	// the event timestamp, original content, order, digest or case version.
	if err := f.s.transaction(f.t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE service_events SET received=? WHERE w=? AND sid='shop'", serviceStamp(at), serviceTestSpace); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE events SET data=json_set(data,'$.ingested',?1,'$.observed',?1) WHERE w=?2 AND json_extract(data,'$.host')='shop'`, serviceStamp(at), serviceTestSpace)
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
}

func TestServiceStorageOnlyConfirmedReceiptAgeAndReplay(t *testing.T) {
	const w = serviceTestSpace
	f := serviceFixture(t)
	f.setup(w, "app", "nginx")
	f.setup("svc-another", "app")
	past := time.Now().UTC().Add(-48 * time.Hour)
	rows := samples.Control(past)
	f.importSamples(w, "shop", rows, "app", "nginx")
	f.importSamples("svc-another", "shop", rows, "app")
	start := f.storage()
	if start.Records != 40 || start.WorkspaceRecords != 40 || start.Bytes <= 0 || start.Bytes != start.WorkspaceBytes || start.MaxBytes != 128<<20 ||
		start.MaxRecords != 100000 || start.Disk != "ok" || start.ReserveBytes != 512<<20 || !start.Manage || start.Profile != "lite" ||
		start.Hours != 0 || start.Expired != 0 || start.Protected != 2 || start.Eligible != 0 || start.LastSweep != "" {
		t.Fatalf("fresh status %+v", start)
	}
	fresh := f.reviewAge(1)
	if fresh.Eligible != 0 || fresh.Bytes != 0 || fresh.Cutoff == "" {
		t.Fatal("old file was mistaken for a long-held receipt")
	}
	f.ageReceipts(past)
	f.call(w, storagePath+"/apply", fresh.confirmation(), 409, nil)
	previous := f.reviewAge(1)
	v := f.reviewAge(1)
	if v.Eligible != 38 || v.Bytes < 1 || v.Protected != 2 || v.ID == previous.ID {
		t.Fatal("incorrect preview", v)
	}
	before := f.storage()
	if before.Records != 40 || before.Hours != 0 {
		t.Fatal("preview changed storage")
	}
	f.call(w, storagePath+"/apply", previous.confirmation(), 409, nil)
	f.call("svc-another", storagePath+"/apply", v.confirmation(), 409, nil)
	wrong := v.confirmation()
	wrong["hours"] = 24
	f.call(w, storagePath+"/apply", wrong, 409, nil)
	no := v.confirmation()
	no["confirm"] = false
	f.call(w, storagePath+"/apply", no, 400, nil)
	var head int64
	var data string
	if err := f.s.DB.QueryRow("SELECT rowid,data FROM events WHERE w=? ORDER BY rowid LIMIT 1", w).Scan(&head, &data); err != nil {
		t.Fatal(err)
	}
	firstCursor := encodeLiveCursor(head, data)
	lastCursor, err := f.s.LiveCursor(t.Context(), w)
	if err != nil {
		t.Fatal(err)
	}
	after := f.expire(v)
	if after.Hours != 1 || after.Records != 2 || after.Expired != 38 || after.Bytes+v.Bytes != start.Bytes || after.LastSweep == "" || after.Eligible != 0 || after.WorkspaceExpired != 38 {
		t.Fatal(after)
	}
	f.call(w, storagePath+"/apply", v.confirmation(), 409, nil)
	var count int
	for _, table := range []string{"service_events", "events", "originals"} {
		for ws, want := range map[string]int{w: 2, "svc-another": 20} {
			if err := f.s.DB.QueryRow("SELECT count(*) FROM "+table+" WHERE w=?", ws).Scan(&count); err != nil || count != want {
				t.Fatal(ws, table, count, err)
			}
		}
	}
	if _, err = f.s.SubscribeLive(t.Context(), w, LiveOptions{After: firstCursor}, nil); !errors.Is(err, ErrLiveCursorReset) {
		t.Fatal("expired cursor", err)
	}
	if cur, err := f.s.LiveCursor(t.Context(), w); err != nil || cur != lastCursor {
		t.Fatal("tail lost", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sub, err := f.s.SubscribeLive(ctx, w, LiveOptions{After: lastCursor, PollInterval: 10 * time.Millisecond}, nil)
	if err != nil {
		t.Fatal(err)
	}
	replay := f.importSamples(w, "shop", rows, "nginx", "app")
	for _, result := range replay {
		if result.Accepted != 0 || result.Duplicates != 20 || result.Conflicts != 0 {
			t.Fatal("expired row reappeared", result)
		}
	}
	var changed ingest.Summary
	if rows[0].Format != "app" {
		t.Fatal("expected the application record first")
	}
	conflict := strings.Replace(string(rows[0].Row), `"latency_ms":18`, `"latency_ms":21`, 1)
	f.call(w, "services/shop/sources/app/import", obj{"data": conflict}, 200, &changed)
	if changed.Conflicts != 1 || changed.Accepted != 0 {
		t.Fatal(changed)
	}
	f.importSamples(w, "shop", samples.Control(time.Now().Add(-time.Minute))[:2], "app", "nginx")
	select {
	case e := <-sub.Events:
		if e.Cursor == lastCursor || e.Event.Workspace != w {
			t.Fatal("reused tail")
		}
	case <-time.After(time.Second):
		t.Fatal("SSE did not resume")
	}
	cancel()
	off := f.reviewAge(0)
	if off.Eligible != 0 || off.Cutoff != "" || f.expire(off).Hours != 0 {
		t.Fatal("failed to turn retention off")
	}
	if work, _, err := f.s.sweepServices(t.Context(), time.Now().Add(4*time.Hour)); err != nil || work || f.storage().Records != 4 {
		t.Fatal(work, err)
	}
	if err := f.s.DB.QueryRow("SELECT count(*) FROM service_expired WHERE w=? AND length(reference)=32 AND length(content)=32", w).Scan(&count); err != nil || count != 38 {
		t.Fatal(count, err)
	}
}

func TestServiceExpiryProtectsCaseHistoryExerciseAndTest(t *testing.T) {
	f := liveFixture(t, "nginx", "app")
	issue := f.incidentTraining()
	f.ageReceipts(time.Now().Add(-48 * time.Hour))
	const w = serviceTestSpace
	path := "services/shop/cases/" + issue.ID
	var guide regressionGuide
	f.call(w, path+"/regression", nil, 200, &guide)
	f.call(w, path+"/regression", obj{"snapshot": guide.Snapshot}, 200, nil)
	if code := inferenceRequest(t.Context(), f.h, w, http.MethodPatch, "cases/"+issue.ID, "", obj{"version": issue.Case.Version, "disposition": "closed", "note": "keep this synthetic note"}).Code; code != 200 {
		t.Fatal(code)
	}
	review := f.reviewAge(24)
	if review.Protected != 22 || review.Eligible != 38 {
		t.Fatal("pins", review.Protected, review.Eligible)
	}
	st := f.expire(review)
	if st.Expired != 38 || st.Records != 22 {
		t.Fatal(st)
	}
	var proof serviceAnalysis
	f.call(w, path+"/analysis", nil, 200, &proof)
	if proof.Status != "closed" || !slices.Equal(proof.Facts[0].EventIDs, issue.Case.EventIDs) {
		t.Fatal("lost evidence")
	}
	var closed serviceIncident
	f.call(w, path, nil, 200, &closed)
	if len(closed.Case.Notes) != 1 || closed.Case.Notes[0] != "keep this synthetic note" {
		t.Fatal("lost decision")
	}
	var replay struct{ Events []model.Event }
	f.call(w, "cases/"+issue.ID+"/replay", nil, 200, &replay)
	if len(replay.Events) != 18 {
		t.Fatal(len(replay.Events))
	}
	var guide2 regressionGuide
	f.call(w, path+"/regression", nil, 200, &guide2)
	if guide2.Snapshot != guide.Snapshot {
		t.Fatal("reviewed example changed")
	}
}

func TestServiceExpiryReviewAndFailureAreAtomic(t *testing.T) {
	const w = serviceTestSpace
	f := serviceFixture(t)
	f.setup(w, "app")
	f.importSamples(w, "shop", samples.Control(time.Now().Add(-2*time.Hour)), "app")
	f.ageReceipts(time.Now().Add(-2 * time.Hour))
	for _, bad := range []obj{{}, {"hours": -1}, {"hours": 48}, {"hours": 0, "extra": "x"}, {"hours": nil}, {"hours": true}} {
		f.call(w, storagePath+"/preview", bad, 400, nil)
	}
	f.call(w, storagePath+"?id=x", nil, 400, nil)
	v := f.reviewAge(1)
	if _, err := f.s.DB.Exec("UPDATE service_expiry_reviews SET expires='2000-01-01T00:00:00Z'"); err != nil {
		t.Fatal(err)
	}
	f.call(w, storagePath+"/apply", v.confirmation(), 409, nil)
	v = f.reviewAge(1)
	if _, err := f.s.DB.Exec(`CREATE TRIGGER test_interrupt BEFORE DELETE ON originals BEGIN SELECT RAISE(ABORT,'synthetic interruption'); END;`); err != nil {
		t.Fatal(err)
	}
	f.call(w, storagePath+"/apply", v.confirmation(), 400, nil)
	if st := f.storage(); st.Records != 20 || st.Hours != 0 || st.Expired != 0 || st.LastSweep != "" {
		t.Fatal("partial expiry", st)
	}
	if _, err := f.s.DB.Exec("DROP TRIGGER test_interrupt"); err != nil {
		t.Fatal(err)
	}
	// A new reference to an otherwise age-eligible row requires a new review.
	if _, err := f.s.DB.Exec(`INSERT INTO service_evidence SELECT w,sid,id FROM service_events WHERE w=? ORDER BY rowid LIMIT 1`, w); err != nil {
		t.Fatal(err)
	}
	f.call(w, storagePath+"/apply", v.confirmation(), 409, nil)
	if fresh := f.reviewAge(1); fresh.Protected != 2 || fresh.Eligible != 18 {
		t.Fatal(fresh)
	}
}

func TestServiceStorageApprovalScopeAndRevocation(t *testing.T) {
	const w = serviceTestSpace
	f := serviceFixture(t)
	f.setup(w, "app")
	past := time.Now().Add(-2 * time.Hour)
	f.importSamples(w, "shop", samples.Control(past), "app")
	policy := func(owners ...string) *access.Policy {
		var roles []obj
		for _, x := range owners {
			roles = append(roles, obj{"id": x, "role": "admin", "workspaces": []string{w}, "token_sha256": hash(hash(x))})
		}
		roles = append(roles, obj{"id": "readonly", "role": "viewer", "workspaces": []string{w}, "token_sha256": hash(hash("readonly"))})
		path := filepath.Join(t.TempDir(), "access.json")
		if err := os.WriteFile(path, []byte(encode(roles)), 0600); err != nil {
			t.Fatal(err)
		}
		p, err := access.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	f.s.serviceAuth = policy("owner-a", "owner-b")
	h := f.s.serviceAuth.Wrap(f.h)
	call := func(who, op string, params obj, want int) string {
		t.Helper()
		got := inferenceRequest(t.Context(), h, w, "POST", storagePath+"/"+op, hash(who), params)
		if got.Code != want {
			t.Fatal(op, got.Code, want)
		}
		return got.Body.String()
	}
	call("readonly", "preview", obj{"hours": 1}, 403)
	var review expiryPreview
	if decode(call("owner-a", "preview", obj{"hours": 1}, 200), &review) != nil {
		t.Fatal("bad preview")
	}
	call("owner-b", "apply", review.confirmation(), 409)
	call("owner-a", "apply", review.confirmation(), 200)
	f.s.serviceAuth = policy("owner-b")
	f.ageReceipts(past)
	if _, _, err := f.s.sweepServices(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if st := f.storage(); st.Records != 20 || st.Expired != 0 || st.Paused != "profile" {
		t.Fatal("old approval still running", st)
	}
	h = f.s.serviceAuth.Wrap(f.h)
	if decode(call("owner-b", "preview", obj{"hours": 0}, 200), &review) != nil {
		t.Fatal("bad pause")
	}
	call("owner-b", "apply", review.confirmation(), 200)
	if f.storage().Hours != 0 {
		t.Fatal("not disabled")
	}
}
func TestServiceStorageSummaryMatchesEvidenceAcrossSites(t *testing.T) {
	const w = serviceTestSpace
	f := serviceFixture(t)
	f.setup(w, "nginx", "app", "linux")
	at := time.Now().UTC().Add(-time.Minute)
	check := func(sid string, records, workspace int) serviceStorage {
		t.Helper()
		var st serviceStorage
		f.call(w, "services/"+sid+"/storage", nil, 200, &st)
		tx, err := f.s.DB.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		full, err := reviewExpiry(t.Context(), tx, w, sid, "", true)
		if err != nil || st.Records != records || st.WorkspaceRecords != workspace || st.Records != full.records ||
			st.Protected != full.protected || st.Bytes != full.size || st.Oldest != full.oldest || st.Eligible != 0 {
			t.Fatalf("status differs from scoped review: %+v, %+v, %v", st, full, err)
		}
		return st
	}
	check("shop", 0, 0)
	f.importSamples(w, "shop", samples.Scenario(at), "nginx", "app")
	f.ageReceipts(at.Add(-48 * time.Hour))
	f.call(w, "services/shop/sources/app/revoke", obj{}, 200, nil)
	before := check("shop", 20, 20)
	if before.Protected < 18 || before.Bytes == 0 || before.Oldest == "" {
		t.Fatal("case or receipts missing", before)
	}
	other := shopDefinition()
	other.ID, other.Domain = "second", "second.test"
	f.call(w, "services", other, 200, nil)
	check("second", 0, 20)
	f.call(w, "services/second/sources", sourceDefinition{ID: "app", Format: "app", Mode: "import", Resource: "second", TrustedRequestID: true}, 200, nil)
	f.importSamples(w, "second", samples.Control(at), "app")
	second := check("second", 20, 40)
	after := check("shop", 20, 40)
	if after.Protected != before.Protected || after.Bytes != before.Bytes || after.Oldest != before.Oldest ||
		second.Protected != 1 || second.Oldest == after.Oldest || second.Bytes+after.Bytes != after.WorkspaceBytes {
		t.Fatal("service totals mixed", after, second)
	}
}
