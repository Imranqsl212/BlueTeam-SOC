package app

import (
	"bluesoc/internal/servicenotify"
	"net/http"
	"testing"
)

func TestServiceDeliveryRetryUsesCurrentCaseAndReceipt(t *testing.T) {
	f := liveFixture(t, "app", "nginx")
	const w = serviceTestSpace
	const path = "services/shop/notifications"
	f.call(w, path+"/configure", obj{"receiver": "duty", "enabled": true, "min_severity": "medium"}, 200, nil)
	c := f.incidentTraining()
	var snap servicenotify.Snapshot
	read := func() servicenotify.Delivery {
		t.Helper()
		f.call(w, path, nil, 200, &snap)
		if len(snap.Deliveries) != 1 {
			t.Fatal(snap)
		}
		return snap.Deliveries[0]
	}
	initial := read()
	if initial.Retryable || initial.Status != "queued" {
		t.Fatal(initial)
	}
	fail := func(attempts int) {
		t.Helper()
		if _, err := f.s.DB.Exec(`UPDATE service_notify_outbox SET status='failed',attempts=?,reason='receiver_unavailable'
            WHERE w=? AND sid='shop' AND id=?`, attempts, w, initial.ID); err != nil {
			t.Fatal(err)
		}
	}
	fail(12)
	d := read()
	if !d.Retryable || d.RetryCount != 0 || d.CaseID != c.ID {
		t.Fatal(d)
	}
	f.call(w, path+"/retry", obj{"id": d.ID}, 400, nil)
	f.call(w, path+"/retry", obj{"id": d.ID, "attempts": 11}, 409, nil)
	f.call(w, path+"/retry", obj{"id": d.ID, "attempts": 12, "receiver": "other"}, 400, nil)
	f.setup("svc-separate")
	f.call("svc-separate", path+"/retry", obj{"id": d.ID, "attempts": 12}, 409, nil)
	f.call(w, path+"/retry", obj{"id": d.ID, "attempts": 12}, 200, &snap)
	repeated := read()
	if repeated.Retryable || repeated.RetryCount != 1 || repeated.Attempts != d.Attempts || repeated.ID != initial.ID || repeated.Status != "queued" ||
		repeated.CreatedAt != initial.CreatedAt || snap.Pending != 1 {
		t.Fatal(repeated)
	}
	f.call(w, path+"/retry", obj{"id": d.ID, "attempts": 12}, 409, nil)
	fail(24)
	if !read().Retryable {
		t.Fatal("next manual cycle not available")
	}
	updated := inferenceRequest(t.Context(), f.h, w, http.MethodPatch, "cases/"+c.ID, "", obj{"version": c.Case.Version, "disposition": "closed"})
	if updated.Code != 200 || read().Retryable {
		t.Fatal("closed case was still eligible", updated.Code)
	}
	f.call(w, path+"/retry", obj{"id": d.ID, "attempts": 24}, 409, nil)
	var n int
	if err := f.s.DB.QueryRow("SELECT count(*) FROM audit WHERE w=? AND action=?", w, "services/notifications/retry/shop/"+d.ID+"/12").Scan(&n); err != nil || n != 1 {
		t.Fatal("missing audit record", n, err)
	}
}
