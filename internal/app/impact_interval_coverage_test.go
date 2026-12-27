package app

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/ruleimpact"
)

func TestImpactTwoGatewayCoverage(t *testing.T) {
	const w = serviceTestSpace
	f := serviceFixture(t)
	f.setup(w, "nginx", "app")
	f.call(w, "services/shop/sources", sourceDefinition{
		ID: "west", Format: "nginx", Mode: "import", Resource: "edge-west", TrustedRequestID: true,
	}, 200, nil)
	// Both gateways use nginx/1. Only the older pair came through west.
	end := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	older := apiMinuteRows(end.Add(-time.Hour), 1, 0, false, 8000)
	f.call(w, "services/shop/sources/west/import", obj{"data": string(older[0].Row) + "\n"}, 200, nil)
	f.importSamples(w, "shop", older, "app")
	f.importSamples(w, "shop", apiMinuteRows(end, 8, 3, false, 8100), "nginx", "app")
	var view serviceDetail
	f.call(w, "services/shop", nil, 200, &view)
	if len(view.Cases) != 1 || len(view.Service.Sources) != 3 {
		t.Fatal("fixture needs one incident and three sources")
	}
	for _, source := range view.Service.Sources {
		if source.Accepted < 1 || source.Invalid > 0 {
			t.Fatal("fixture source unavailable")
		}
	}
	draft := strings.Replace(serviceAPIFilter("/api/orders"), "reader: nginx/1", "reader: nginx/1\n        source_id: west", 1)
	in := impactRequest{CaseID: view.Cases[0].ID, Scope: "history", Rule: draft}
	full := runImpact(t, f.s, w, in)
	if full.Status != ruleimpact.Pass || full.Report.Total != 18 || full.Report.CandidateMatches != 0 {
		t.Fatalf("full snapshot control: %s, %d rows, %v", full.Status, full.Report.Total, full.Report.Limitations)
	}
	in.From = serviceStamp(end.Add(-time.Second))
	first := runImpact(t, f.s, w, in)
	f.s = reopenImpactStore(t, f.s)
	retry := runImpact(t, f.s, w, in)
	if !reflect.DeepEqual(first.Report, retry.Report) {
		t.Fatal("source coverage changed after reopening the store")
	}
	r := first.Report
	if r.Total != 16 || r.BaseMatches != 8 || r.CandidateMatches != 0 ||
		!slices.Equal(r.Limitations, []string{"candidate_source_id_missing"}) {
		t.Fatalf("west absent: base=%d draft=%d total=%d limits=%v", r.BaseMatches, r.CandidateMatches, r.Total, r.Limitations)
	}
	for _, check := range []impactCheck{first, retry} {
		if check.Status != ruleimpact.InsufficientData || check.Action != "inspect" || check.Token != "" {
			t.Fatalf("west absent: status=%s action=%s", check.Status, check.Action)
		}
	}
}

func TestImpactGatewayIntervalCoverage(t *testing.T) {
	const w = serviceTestSpace
	f := serviceFixture(t)
	f.setup(w, "nginx", "app")

	// Keep all eight trusted pairs intact. Separate their clocks just enough
	// to select either reader alone within the history of the same incident.
	end := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	appEnd := end.Add(-time.Second)
	app := f.importSamples(w, "shop", apiMinuteRows(appEnd, 8, 3, false, 2000), "app")
	edge := f.importSamples(w, "shop", apiMinuteRows(end, 8, 3, false, 2000), "nginx")
	var view serviceDetail
	f.call(w, "services/shop", nil, 200, &view)
	if app["app"].Accepted != 8 || edge["nginx"].Accepted != 8 || view.Traffic.Paired != 8 || len(view.Cases) != 1 {
		t.Fatal("expected one incident from eight accepted pairs")
	}
	id := view.Cases[0].ID
	path := "services/shop/cases/" + id + "/regression"
	var guide regressionGuide
	f.call(w, path, nil, 200, &guide)
	if !guide.Available || guide.Rule != serviceAPIFilter("/api/orders") || guide.Positive != 3 || guide.Negative != 13 {
		t.Fatal("expected three required gateway failures and thirteen exclusions")
	}

	const span = 700 * time.Millisecond
	for _, phase := range []string{"unmarked", "saved"} {
		if phase == "saved" {
			f.call(w, path, obj{"snapshot": guide.Snapshot}, 200, nil)
		}
		for _, tc := range []struct {
			name               string
			from, to           time.Time
			total, base, draft int
		}{
			{"app-only", appEnd.Add(-span), appEnd, 8, 0, 0},
			{"nginx-only", end.Add(-span), end, 8, 8, 3},
			{"mixed", appEnd.Add(-span), end, 16, 8, 3},
		} {
			t.Run(phase+"/"+tc.name, func(t *testing.T) {
				check := runImpact(t, f.s, w, impactRequest{
					CaseID: id, Scope: "history", Rule: guide.Rule,
					From: serviceStamp(tc.from), To: serviceStamp(tc.to),
				})
				r := check.Report
				if r.Total != tc.total || r.BaseMatches != tc.base || r.CandidateMatches != tc.draft {
					t.Fatalf("window contains %d rows, baseline %d, draft %d", r.Total, r.BaseMatches, r.CandidateMatches)
				}
				saved := phase == "saved"
				if saved {
					if len(check.Tests) != 1 || !check.Tests[0].Pass || check.Tests[0].Snapshot != guide.Snapshot {
						t.Fatal("window selection changed the independent frozen test")
					}
				} else if len(check.Tests) != 0 {
					t.Fatal("unexpected saved test")
				}
				// Both rules target only Nginx. Once saved, the same incident
				// also requires its excluded application examples in the window.
				outside := saved && tc.name != "mixed"
				if tc.name == "app-only" && (!slices.Contains(r.Limitations, "base_reader_missing") ||
					!slices.Contains(r.Limitations, "candidate_reader_missing")) {
					t.Fatalf("both versions require a proxy record inside the interval: %v", r.Limitations)
				}
				if tc.name == "app-only" || outside {
					if check.Status != ruleimpact.InsufficientData || len(r.Limitations) == 0 ||
						outside && !slices.Contains(r.Limitations, "expectations_outside_range") {
						t.Fatalf("incomplete gateway evidence yielded %s with limitations %v", check.Status, r.Limitations)
					}
				} else if check.Status != ruleimpact.Pass || len(r.Limitations) != 0 {
					t.Fatalf("complete gateway evidence yielded %s with limitations %v", check.Status, r.Limitations)
				}
				if saved && tc.name == "mixed" {
					if check.Action != "monitor" || check.Token == "" {
						t.Fatal("complete labeled interval should allow confirmation")
					}
				} else if check.Action != "inspect" || check.Token != "" {
					t.Fatal("unmarked or incomplete interval allowed activation")
				}
			})
		}
	}
}
