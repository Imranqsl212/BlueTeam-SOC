package servicenotify

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestReportReceiptsFilterBeforePageAndOmitPrivateFields(t *testing.T) {
	db := fresh(t)
	targets := fixture(15001)
	first := incident(1)
	enable(t, db, targets, first)
	base := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	end := base.Add(time.Minute)
	transaction(t, db, func(tx *sql.Tx) {
		// Include an acceptance and a separate human acknowledgement.
		_, err := tx.Exec(`UPDATE service_notify_outbox SET created_ns=?,status='accepted',attempts=2,
           accepted_ns=?,ack_ns=?,ack_by='duty-reader' WHERE w=? AND sid=? AND case_id=?`,
			base.UnixNano(), base.Add(time.Second).UnixNano(), base.Add(2*time.Second).UnixNano(), ws, sid, first.CaseID)
		must(t, err)
		for _, other := range targets[1:] {
			must(t, Configure(tx, targets, other.Workspace, other.Service, other.ID, "high", true))
			must(t, Enqueue(tx, targets, other.Workspace, other.Service, first))
		}
		back := first
		back.Kind, back.Severity, back.Key = "recovery", "low", fmt.Sprintf("%064x", 503)
		must(t, Enqueue(tx, targets, ws, sid, back))
		for i := 2; i <= 106; i++ {
			must(t, Enqueue(tx, targets, ws, sid, incident(i)))
		}
		if _, err = Test(tx, targets, ws, sid, receiverID); err != nil {
			t.Fatal(err)
		}
		_, err = tx.Exec(`UPDATE service_notify_outbox SET created_ns=? WHERE status='queued'`, end.UnixNano())
		must(t, err)

		read := func(id string, from, until time.Time, n int) []ReportReceipt {
			t.Helper()
			list, count, err := Report(t.Context(), tx, ws, sid, id, from, until)
			must(t, err)
			if count != n || list == nil || len(list) != min(n, deliveryPageSize) {
				t.Fatalf("report total %d, rows %d, expected %d", count, len(list), n)
			}
			return list
		}
		row := read("", base, end, 1)[0]
		if row.CaseID != first.CaseID || row.Kind != "incident" || row.Status != "accepted" || row.Attempts != 2 ||
			row.Actor != "duty-reader" || row.Accepted != stamp(base.Add(time.Second).UnixNano()) || row.Acknowledged != stamp(base.Add(2*time.Second).UnixNano()) {
			t.Fatal("missing receiver acceptance or acknowledgement")
		}
		read("", base.Add(time.Nanosecond), end, 0)
		older := read(first.CaseID, end, end.Add(time.Nanosecond), 2)
		if older[1] != row || older[0].Kind != "recovery" || older[0].Acknowledged != "" {
			t.Fatal("incomplete or unscoped case history")
		}
		page := read("", base, end.Add(time.Nanosecond), 107)
		if page[0].CaseID != incident(106).CaseID || page[99].CaseID != incident(7).CaseID {
			t.Fatal("newest retained incident sequence is wrong")
		}
		raw, err := json.Marshal(older)
		must(t, err)
		for _, field := range []string{receiverID, "15001", first.Key, "receiver", "binding", "retry", "next_at", "lease", "payload", "/api/login"} {
			if strings.Contains(string(raw), field) {
				t.Fatalf("report disclosed %s", field)
			}
		}
		for _, v := range []struct {
			w, s, c string
			start   time.Time
		}{
			{"demo", sid, "", base}, {ws, "invalid!", "", base}, {ws, sid, "case-unknown", base}, {ws, sid, "", end},
		} {
			if _, _, err := Report(t.Context(), tx, v.w, v.s, v.c, v.start, end); !errors.Is(err, ErrInvalid) {
				t.Fatal("invalid scope or period accepted")
			}
		}
	})
}
