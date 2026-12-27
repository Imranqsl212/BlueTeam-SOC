//go:build servicevolume

package app

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/ingest"
	samples "bluesoc/tests/serviceinput"
)

// Mix one real pair of synthetic application and Nginx imports with enough
// prepared decisions to fill a private workspace. No traffic generator,
// external target or change to the ordinary ingest limits is involved.
func TestServiceEdgeVolumeAtRowLimit(t *testing.T) {
	const w = serviceTestSpace
	f := serviceFixture(t)
	f.setup(w, "nginx", "app", "cloudflare")
	at := time.Now().UTC().Truncate(time.Second).Add(-5 * time.Minute)
	pair := samples.Scenario(at)
	count := serviceRowLimit - len(pair)
	if count != 99980 {
		t.Fatal("check sample size", len(pair))
	}
	started := time.Now()
	for base := 0; base < count; base += serviceImportRows {
		var page strings.Builder
		n := min(serviceImportRows, count-base)
		for j := range n {
			i := base + j
			action := "log"
			if i%2 == 0 {
				action = "block"
			}
			fmt.Fprintf(&page, `{"kind":"edge_decision","id":"%064x","ts":"%s","edge_source":"waf","action":"%s","match_index":0}`+"\n", i+1, serviceStamp(at.Add(time.Duration(i+1)*time.Nanosecond)), action)
		}
		var summary ingest.Summary
		f.call(w, decisionSource+"/import", obj{"data": page.String()}, 200, &summary)
		if summary.Accepted != n || summary.Duplicates+summary.Conflicts+summary.Invalid != 0 {
			t.Fatal("incomplete decision page", base, summary)
		}
	}
	t.Logf("retained %d decisions in %s", count, time.Since(started))
	started = time.Now()
	for _, s := range f.importSamples(w, "shop", pair, "nginx", "app") {
		if s.Accepted != 10 {
			t.Fatal(s)
		}
	}
	t.Logf("paired imports, including case evaluation, in %s", time.Since(started))
	started = time.Now()
	if f.storage().Records != serviceRowLimit {
		t.Fatal("workspace record count")
	}
	t.Logf("storage status at capacity in %s", time.Since(started))
	check := func(edge *serviceEdge) {
		t.Helper()
		if edge == nil || edge.Decisions != count || edge.BySource["waf"] != count ||
			edge.ByAction["block"] != count/2 || edge.ByAction["log"] != count/2 {
			t.Fatal("incorrect totals", edge)
		}
	}
	measured := map[string][]time.Duration{}
	for i := range 20 {
		started = time.Now()
		var detail serviceDetail
		f.call(w, "services/shop?minutes=1440", nil, 200, &detail)
		measured["detail"] = append(measured["detail"], time.Since(started))
		check(detail.Edge)
		if detail.Truncated || detail.Traffic.Paired != 10 || detail.Traffic.Requests != 10 || detail.Traffic.Denied != 6 ||
			len(detail.Cases) != 1 || detail.Cases[0].Case == nil || detail.Cases[0].Count != 8 || detail.Cases[0].Truncated ||
			len(detail.Cases[0].Case.EventIDs) != 18 || detail.Cases[0].EvidenceAt != serviceStamp(at.Add(-time.Second)) {
			if len(detail.Cases) == 1 && detail.Cases[0].Case != nil {
				t.Logf("case count=%d truncated=%v rows=%d end=%s reference=%s", detail.Cases[0].Count, detail.Cases[0].Truncated, len(detail.Cases[0].Case.EventIDs), detail.Cases[0].EvidenceAt, serviceStamp(at))
			}
			t.Fatal("edge rows displaced HTTP evidence", detail.Truncated, detail.Traffic, len(detail.Cases))
		}
		if i == 0 {
			// Eight logins plus the earlier order are inside the case.
			// Check all twenty observations. The last order is one second
			// later and both of its records must stay outside the case.
			var page servicePage
			f.call(w, "services/shop/events?kind=http_request", nil, 200, &page)
			if len(page.Events) != len(pair) {
				t.Fatal("HTTP history")
			}
			for _, e := range page.Events {
				ts, err := time.Parse(time.RFC3339Nano, e.TS)
				if err != nil {
					t.Fatal(err)
				}
				later := ts.After(at.Add(-time.Second))
				if later && e.Attrs["route"] != "/api/orders" || slices.Contains(detail.Cases[0].Case.EventIDs, e.ID) == later {
					t.Fatal("unexpected evidence membership", e.TS, e.Attrs["route"])
				}
			}
		}
		if i < 5 {
			func() {
				// Read each part on the same snapshot for attribution. These
				// are independent wall times, never differences of service clocks.
				tx, err := f.s.DB.BeginTx(t.Context(), nil)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				started = time.Now()
				got, err := serviceEdgeWindow(t.Context(), tx, w, detail.Service, detail.From, detail.To)
				measured["decisions"] = append(measured["decisions"], time.Since(started))
				if err != nil {
					t.Fatal(err)
				}
				check(got)
				started = time.Now()
				window, cut, err := serviceWindow(t.Context(), tx, w, "shop", at.Add(-12*time.Hour), at.Add(12*time.Hour))
				measured["traffic"] = append(measured["traffic"], time.Since(started))
				if err != nil || cut || len(window) != 10 {
					t.Fatal("paired traffic", len(window), cut, err)
				}
			}()
		}
		started = time.Now()
		var report serviceReport
		f.call(w, shopReport+"?minutes=1440", nil, 200, &report)
		measured["report"] = append(measured["report"], time.Since(started))
		check(report.Edge)
		if report.OpenCases != 1 || report.Traffic.Paired != 10 || report.Traffic.Requests != 10 {
			t.Fatal("report divergence")
		}
		started = time.Now()
		var logs servicePage
		query := "services/shop/events?edge_source=waf&action=block"
		if i%2 == 0 {
			query += "&to=" + serviceStamp(at.Add(50))
		}
		f.call(w, query, nil, 200, &logs)
		measured["filter"] = append(measured["filter"], time.Since(started))
		if i%2 == 0 && (len(logs.Events) != 25 || logs.Next != "") || i%2 != 0 && (len(logs.Events) != 50 || logs.Next == "") {
			t.Fatal("decision filter page", len(logs.Events))
		}
		started = time.Now()
		var missing servicePage
		f.call(w, "services/shop/events?edge_source=waf&action=allow", nil, 200, &missing)
		measured["absent"] = append(measured["absent"], time.Since(started))
		if len(missing.Events) != 0 || missing.Next != "" {
			t.Fatal("unexpected allow record")
		}
	}
	var bytes int64
	if err := f.s.DB.QueryRow(`SELECT page_count*page_size FROM pragma_page_count,pragma_page_size`).Scan(&bytes); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"detail", "report", "filter", "absent", "decisions", "traffic"} {
		values := measured[q]
		slices.Sort(values)
		p := func(n int) float64 { return float64(values[(len(values)*n+99)/100-1].Microseconds()) / 1000 }
		t.Logf("edge %s n=%d p50/p95/p99 ms %.3f/%.3f/%.3f db=%d", q, len(values), p(50), p(95), p(99), bytes)
	}
}
