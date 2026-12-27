package app

import (
	"database/sql"
	"strings"
	"testing"

	"bluesoc/internal/servicenotify"
)

func TestServiceDeliveryPageFiltersAndOlderRetry(t *testing.T) {
	f := liveFixture(t, "app", "nginx")
	const w = serviceTestSpace
	const path = "services/shop/notifications"
	f.call(w, path+"/configure", obj{"receiver": "duty", "enabled": true, "min_severity": "medium"}, 200, nil)
	c := f.incidentTraining()
	if err := f.s.transaction(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE service_notify_outbox SET status='failed',attempts=12,reason='receiver_storage_unavailable' WHERE w=? AND case_id=?`, w, c.ID); err != nil {
			return err
		}
		for range 105 {
			if _, err := servicenotify.Test(tx, f.s.services.Receivers, w, "shop", "duty"); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var first, last, failed servicenotify.Snapshot
	f.call(w, path, nil, 200, &first)
	if first.Total != 106 || first.Matching != 106 || first.Visible != 100 || first.NextBefore == "" || first.Failed != 1 || first.Pending != 105 || first.OldestPendingAt == "" {
		t.Fatal("first page summary")
	}
	f.call(w, path+"?state=all&before="+first.NextBefore, nil, 200, &last)
	if last.Visible != 6 || last.NextBefore != "" {
		t.Fatal("last page summary")
	}
	f.call(w, path+"?state=failed", nil, 200, &failed)
	if failed.Matching != 1 || failed.Visible != 1 || failed.Total != 106 || failed.Deliveries[0].CaseID != c.ID || !failed.Deliveries[0].Retryable {
		t.Fatal(failed)
	}
	// Newer channel tests can occupy every row of the first unfiltered
	// page. The receipt is still retained and belongs in both reports.
	for _, q := range []string{"?case=" + c.ID, "?minutes=15"} {
		var report serviceReport
		contents := f.call(w, shopReport+q, nil, 200, &report)
		if len(report.Deliveries) != 1 || report.Deliveries[0].CaseID != c.ID ||
			report.Deliveries[0].Status != "failed" || report.Deliveries[0].Attempts != 12 {
			t.Fatalf("retained incident hidden by newer tests on %s: %d of 1", q[:5], len(report.Deliveries))
		}
		if strings.Contains(contents, "duty") || strings.Contains(contents, failed.Deliveries[0].ID) {
			t.Fatal("report disclosed a receiver or retry reference")
		}
	}
	id := failed.Deliveries[0].ID
	f.setup("svc-unrelated")
	f.call("svc-unrelated", path+"?before="+id, nil, 409, nil)
	for _, q := range []string{"?before=", "?before=invalid", "?state=", "?state=unknown", "?state=all&state=failed", "?service=shop", "?before=" + strings.Repeat("z", 64)} {
		f.call(w, path+q, nil, 400, nil)
	}
	retry := obj{"id": id, "attempts": 12}
	f.call(w, path+"/retry?state=failed", retry, 400, nil)
	f.call(w, path+"/retry", retry, 200, nil)
	f.call(w, path+"/retry", retry, 409, nil)
	var now servicenotify.Snapshot
	f.call(w, path+"?state=failed", nil, 200, &now)
	if now.Matching != 0 || now.Failed != 0 || now.Pending != 106 {
		t.Fatal("retry did not affect global counters")
	}
}
