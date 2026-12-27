package app

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/serviceexample"
	"bluesoc/internal/servicesignals"
)

// An API spike with a fast last request. The trigger records the end of the
// evaluated window, which is different from the largest latency in it.
func apiMinuteRows(end time.Time, n, failures int, slow bool, offset int) []serviceexample.Sample {
	var rows []serviceexample.Sample
	for i := 1; i <= n; i++ {
		at := end.Add(time.Duration(i-n) * 100 * time.Millisecond)
		id := fmt.Sprintf("%032x", offset+i)
		status := 200
		if i <= failures {
			status = 502
		}
		latency := 40
		if slow && i <= (n+9)/10 {
			latency = 1650
		}
		for _, reader := range []string{"nginx", "app"} {
			fields := obj{"id": id, "request_id": id, "ts": serviceStamp(at), "method": "GET", "route": "/api/orders", "status": status}
			if reader == "nginx" {
				fields["request_time"] = float64(latency) / 1000
			} else {
				fields["latency_ms"] = latency - 5
			}
			rows = append(rows, serviceexample.Sample{Format: reader, Row: []byte(encode(fields))})
		}
	}
	return rows
}

func apiTestCase(t *testing.T, n, failures int) (*serviceTest, time.Time, string, serviceAnalysis) {
	t.Helper()
	end := time.Now().UTC().Truncate(time.Second).Add(-3*time.Minute + 123*time.Millisecond)
	return apiTestCaseAt(t, n, failures, end)
}

func apiTestCaseAt(t *testing.T, n, failures int, end time.Time) (*serviceTest, time.Time, string, serviceAnalysis) {
	t.Helper()
	const w = serviceTestSpace
	f := serviceFixture(t)
	f.setup(w, "nginx", "app")
	baseline := apiMinuteRows(end.Add(-time.Minute), n, 0, false, 1000)
	f.importSamples(w, "shop", baseline, "app", "nginx")
	current := apiMinuteRows(end, n, failures, true, 2000)
	current = append(current, serviceexample.Sample{Format: "app", Row: []byte(encode(obj{"id": "change-2", "kind": "deploy", "ts": serviceStamp(end.Add(-70 * time.Second)), "note": "PRIVATE-DESCRIPTION"}))})
	f.importSamples(w, "shop", current, "nginx", "app")
	var view serviceDetail
	f.call(w, "services/shop", nil, 200, &view)
	if len(view.Cases) != 1 || view.Cases[0].Rule != servicesignals.APIErrors {
		t.Fatalf("expected one API case, got %d", len(view.Cases))
	}
	id := view.Cases[0].ID
	path := "services/shop/cases/" + id + "/analysis"
	var summary serviceAnalysis
	body := f.call(w, path, nil, 200, &summary)
	if strings.Contains(body, "PRIVATE-DESCRIPTION") || strings.Contains(body, "request_id") || summary.API == nil || summary.API.Comparison == nil {
		t.Fatal("expected a minimized API review")
	}
	return f, end, path, summary
}

func TestServiceAPIReviewComparesMinutesAndPreservesOriginalAfterRecovery(t *testing.T) {
	const w = serviceTestSpace
	for _, tc := range []struct {
		name string
		late bool
		want string
	}{
		{"observed-recovery", false, "recovered"},
		{"late-counterevidence", true, "superseded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, end, path, summary := apiTestCase(t, 8, 0)
			api := summary.API
			m := api.Comparison
			if api.Partial || len(api.Requests) != 16 || len(api.Deployments) != 1 || api.Route != "/api/orders" ||
				!m.End.Equal(end) || m.ErrorsMet || !m.LatencyMet || m.Current.Requests != 8 || m.Current.P95MS != 1650 ||
				m.Previous == nil || m.Previous.Requests != 8 || m.Previous.P95MS != 40 {
				t.Fatalf("unexpected minute comparison %+v, retained %d requests and %d deployments, partial %t", m, len(api.Requests), len(api.Deployments), api.Partial)
			}
			events := summary.Facts[0].EventIDs
			if len(events) != 33 || summary.Facts[1].EventIDs[0] != api.Requests[15].ProxyID || api.Requests[15].LatencyMS != 40 || api.Requests[8].LatencyMS != 1650 ||
				!slices.Contains(events, api.Deployments[0].EventID) || !slices.Contains(summary.Unknowns, "deployment_cause") {
				t.Fatal("deployment or latency claimed without its own evidence")
			}
			seen := map[string]bool{}
			for i, request := range api.Requests {
				next, err := time.Parse(time.RFC3339Nano, request.TS)
				if err != nil || next.After(end) || i < 8 && next.After(end.Add(-time.Minute)) {
					t.Fatal("timestamp moved between minutes")
				}
				for _, id := range []string{request.ProxyID, request.AppID} {
					if seen[id] || !slices.Contains(events, id) {
						t.Fatal("missing or repeated case reference")
					}
					seen[id] = true
				}
			}
			until := end.Add(90 * time.Second)
			if tc.late {
				until = end.Add(-time.Second)
			}
			dilution := apiMinuteRows(until, 24, 0, false, 3000)
			f.importSamples(w, "shop", dilution, "nginx", "app")
			var resolved serviceAnalysis
			f.call(w, path, nil, 200, &resolved)
			if resolved.Status != tc.want || resolved.Snapshot == summary.Snapshot || resolved.Next != "review_history" || !reflect.DeepEqual(resolved.API, api) {
				t.Fatalf("expected %s with original evidence, got %s", tc.want, resolved.Status)
			}
		})
	}
}

func TestServiceAPIReviewDistinguishesClippedPointsFromTheDetectionPopulation(t *testing.T) {
	_, _, _, summary := apiTestCase(t, 85, 35)
	a := summary.API
	if !a.Partial || !slices.Contains(summary.Unknowns, "partial") || len(summary.Facts[0].EventIDs) != signalEvidence-1 ||
		!a.Comparison.ErrorsMet || !a.Comparison.LatencyMet || a.Comparison.Current.Errors != 35 ||
		a.Comparison.Current.Requests != 85 || a.Comparison.Previous.Requests != 85 || len(a.Requests) != 127 || len(a.Deployments) != 1 || summary.has("unlinked") {
		t.Fatal("the chart must distinguish retained points from the original comparison")
	}
}

func TestServiceAPIReviewLegacyAndInconsistentHistory(t *testing.T) {
	f, _, path, original := apiTestCase(t, 8, 0)
	const w = serviceTestSpace
	change := func(expr string) {
		t.Helper()
		if _, err := f.s.DB.Exec("UPDATE service_history SET details="+expr+" WHERE w=? AND case_id=? AND actor='service-rules'", w, original.CaseID); err != nil {
			t.Fatal(err)
		}
	}
	change(`json_set(details,'$.api.current.p95_ms',0)`)
	if w := inferenceRequest(t.Context(), f.h, w, http.MethodGet, path, "", nil); w.Code == http.StatusOK {
		t.Fatal("inconsistent positive classification was disclosed")
	}
	change(`json_remove(details,'$.api','$.sampled','$.api_digest')`)
	var older serviceAnalysis
	f.call(w, path, nil, 200, &older)
	if older.API == nil || older.API.Comparison != nil || !older.API.Partial || len(older.API.Requests) != 16 || older.Snapshot == original.Snapshot {
		t.Fatal("older cases must keep the links without a reconstructed baseline")
	}
}

func TestServiceAPIReviewRejectsPlausibleButChangedStatistics(t *testing.T) {
	f, _, path, _ := apiTestCase(t, 8, 0)
	ctx := t.Context()
	// This change preserves both threshold flags. A syntactically valid
	// number in a partial sample cannot replace the measured 1650 ms.
	for _, tc := range []struct{ name, expr string }{
		{"latency", "'$.api.current.p95_ms', 2250"},
		{"baseline", "'$.api.previous.requests', 9"},
		{"shifted boundary", "'$.api.end', '2025-05-16T01:23:45Z'"},
		{"sampling", "'$.sampled', json('true')"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var raw string
			// A second reader can refine the opening before the first GET.
			const where = " WHERE seq=(SELECT max(seq) FROM service_history WHERE actor='service-rules' AND action IN ('opened','updated'))"
			if err := f.s.DB.QueryRow("SELECT details FROM service_history" + where).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := f.s.DB.Exec("UPDATE service_history SET details=?"+where, raw); err != nil {
					t.Error(err)
				}
			})
			query := "UPDATE service_history SET details=json_set(details," + tc.expr + ")" + where
			result, err := f.s.DB.Exec(query)
			if err != nil {
				t.Fatal(err)
			}
			if n, err := result.RowsAffected(); err != nil || n != 1 {
				t.Fatal("empty or ambiguous fixture", err, n)
			}
			if reply := inferenceRequest(ctx, f.h, serviceTestSpace, http.MethodGet, path, "", nil); reply.Code == http.StatusOK {
				t.Error("unexpected success with changed API assessment")
			}
			dir := t.TempDir()
			if err := f.s.Backup(ctx, filepath.Join(dir, "review.db")); err == nil {
				t.Error("published a backup containing a different measured comparison")
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
				t.Error("unexpected staged or published files", err)
			}
		})
	}
	dir := t.TempDir()
	snapshot := filepath.Join(dir, "original.db")
	if err := f.s.Backup(ctx, snapshot); err != nil {
		t.Fatal(err)
	}
	next := filepath.Join(dir, "next.db")
	if err := Restore(ctx, snapshot, next); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(next); err != nil {
		t.Fatal(err)
	}
}
