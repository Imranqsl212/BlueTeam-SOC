package app

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/bundle"
	"bluesoc/internal/serviceinput"
)

func TestServiceHTTPFrozenCaseRoundTrip(t *testing.T) {
	f, issue, guide, saved := prepareTestExample(t)
	const w = serviceTestSpace
	var preview struct{ Data string }
	f.call(w, "bundles/preview", obj{"id": saved.ID}, 200, &preview)
	if !strings.Contains(preview.Data, `"version":2`) {
		t.Fatal("expected v2")
	}
	for _, secret := range []string{issue.ID, issue.Route, "shop", "production", "svc-lab", "/api/orders", "fixture", "service-journal", saved.ID, guide.Snapshot, issue.Case.EventIDs[0]} {
		if strings.Contains(preview.Data, secret) {
			t.Fatal("bundle contains original identity")
		}
	}
	b, err := bundle.Open([]byte(preview.Data))
	if err != nil {
		t.Fatal(err)
	}
	pairs := serviceinput.Correlate(b.Events)
	refused := 0
	for _, p := range pairs {
		if p.Confidence != "paired" || !p.Counted || !p.Training || p.ProxyID == "" || p.AppID == "" || p.LatencyMS != 21 || p.Decision != "PASSED" {
			t.Fatal("pair changed", p)
		}
		if p.Auth == "denied" && p.Status == 401 {
			if !slices.Contains(b.Positive, p.AppID) || !slices.Contains(b.Negative, p.ProxyID) {
				t.Fatal("mislabeled pair")
			}
			refused++
		}
	}
	if len(pairs) != 9 || refused != 6 || len(b.Positive) != 6 || len(b.Negative) != 12 {
		t.Fatal(len(pairs), refused)
	}
	var inspect struct {
		Count              int
		Positive, Negative []string
	}
	f.call(w, "bundles/inspect", obj{"data": preview.Data}, 200, &inspect)
	if inspect.Count != 18 || !slices.Equal(inspect.Positive, b.Positive) || !slices.Equal(inspect.Negative, b.Negative) {
		t.Fatal("different inspection")
	}
	var open struct {
		Workspace string
		Test      Test
		Matches   []string
	}
	f.call(w, "bundles/open", obj{"data": preview.Data}, 200, &open)
	if !strings.HasPrefix(open.Workspace, "review-") || open.Test.CaseID == issue.ID || !slices.Equal(open.Test.Positive, b.Positive) ||
		!slices.Equal(open.Test.Negative, b.Negative) || !slices.Equal(open.Matches, b.Positive) {
		t.Fatal("new workspace missing test facts")
	}
	var run Result
	route := "tests/" + open.Test.ID + "/run"
	f.call(open.Workspace, route, obj{"rule": guide.Wrong}, 200, &run)
	if run.Pass || !slices.Equal(run.Missed, b.Positive) {
		t.Fatal("incorrect draft did not miss the saved outcomes")
	}
	f.call(open.Workspace, route, obj{}, 200, &run)
	if !run.Pass || !slices.Equal(run.Matches, b.Positive) {
		t.Fatal("saved revision did not pass again")
	}
	var again struct{ Data string }
	f.call(open.Workspace, "bundles/preview", obj{"id": open.Test.ID}, 200, &again)
	if !bytes.Equal([]byte(preview.Data), []byte(again.Data)) {
		t.Fatal("canonical representation changed")
	}
	var d serviceDetail
	f.call(w, "services/shop", nil, 200, &d)
	if len(d.Cases) != 1 || d.Cases[0].ID != issue.ID || d.Cases[0].Case.Version != issue.Case.Version {
		t.Fatal("transfer mutated original service")
	}
	t.Logf("v2 preserved %d records, %d pairs, %d positives and %d exclusions through HTTP, SQLite and canonical re-export", len(b.Events), len(pairs), len(b.Positive), len(b.Negative))
}
