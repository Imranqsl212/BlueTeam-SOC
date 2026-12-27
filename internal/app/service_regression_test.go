package app

import (
	"net/http"
	"slices"
	"testing"
)

func prepareTestExample(t *testing.T) (*serviceTest, serviceIncident, regressionGuide, Test) {
	t.Helper()
	f := liveFixture(t, "nginx", "app")
	issue := f.incidentTraining()
	const w = serviceTestSpace
	path := "services/shop/cases/" + issue.ID + "/regression"
	var guide regressionGuide
	f.call(w, path, nil, 200, &guide)
	if !guide.Available || guide.Positive != 6 || guide.Negative != 12 || len(guide.Snapshot) != 64 || guide.Wrong == guide.Rule {
		t.Fatal(guide)
	}
	f.call(w, path, obj{}, 400, nil)
	f.call(w, path, obj{"snapshot": hash("other")}, 409, nil)
	f.call(w, path, obj{"snapshot": guide.Snapshot, "rule": guide.Wrong}, 400, nil)
	var out struct {
		Test   Test
		Passed bool
	}
	f.call(w, path, obj{"snapshot": guide.Snapshot}, 200, &out)
	if !out.Passed || out.Test.CaseID != issue.ID || out.Test.Snapshot != guide.Snapshot || out.Test.Rule != guide.Rule || len(out.Test.Positive) != 6 || len(out.Test.Negative) != 12 {
		t.Fatal(out)
	}
	return f, issue, guide, out.Test
}

func TestServiceRegressionMissAndRecovery(t *testing.T) {
	f, issue, guide, saved := prepareTestExample(t)
	const w = serviceTestSpace
	path := "services/shop/cases/" + issue.ID + "/regression"
	var again struct{ Test Test }
	f.call(w, path, obj{"snapshot": guide.Snapshot}, 200, &again)
	if saved.ID != again.Test.ID || !slices.Contains(saved.Positive, issue.Case.Alerts[0].EventID) {
		t.Fatal("test or trigger changed")
	}
	var count int
	if err := f.s.DB.QueryRow("SELECT count(*) FROM service_history WHERE w=? AND case_id=? AND action='test_saved'", w, issue.ID).Scan(&count); err != nil || count != 1 {
		t.Fatal("duplicated history", err, count)
	}
	testPath := "tests/" + saved.ID + "/run"
	var result Result
	f.call(w, testPath, obj{"rule": guide.Wrong}, 200, &result)
	if result.Pass || len(result.Unexpected) != 0 || !slices.Equal(saved.Positive, result.Missed) {
		t.Fatal(result)
	}
	f.call(w, testPath, obj{"rule": serviceRuleA}, 200, &result)
	if result.Pass || len(result.Unexpected) != 3 || len(result.Missed) != 0 {
		t.Fatal(result)
	}
	for _, disposition := range []string{"closed", "open"} {
		current := f.readerIssues()[0]
		patch := inferenceRequest(t.Context(), f.h, w, http.MethodPatch, "cases/"+issue.ID, "", obj{"version": current.Case.Version, "disposition": disposition})
		if patch.Code != 200 {
			t.Fatal(patch.Code)
		}
		f.call(w, testPath, obj{}, 200, &result)
		if !result.Pass || !slices.Equal(result.Matches, saved.Positive) || len(result.Unexpected)+len(result.Missed) != 0 {
			t.Fatal(result)
		}
	}
	f.setup("svc-separate")
	f.call("svc-separate", testPath, obj{}, 404, nil)
	f.call("svc-separate", path, nil, 404, nil)
	f.call("svc-separate", path, obj{"snapshot": guide.Snapshot}, 404, nil)
	t.Logf("%d required refusals and %d excluded observations, wrong draft missed %d, restored %t", len(saved.Positive), len(saved.Negative), len(saved.Positive), result.Pass)
}

func TestServiceRegressionRejectsUnrelatedEvidence(t *testing.T) {
	f, issue, guide, _ := prepareTestExample(t)
	other := shopDefinition()
	other.Domain, other.ID = "second.test", "second"
	f.call(serviceTestSpace, "services", other, 200, nil)
	path := "services/second/cases/" + issue.ID + "/regression"
	f.call(serviceTestSpace, path, nil, 404, nil)
	f.call(serviceTestSpace, path, obj{"snapshot": guide.Snapshot}, 404, nil)
	issue.Truncated = true
	if candidate, _, err := prepareServiceTest(nil, issue); err != nil || candidate.Available {
		t.Fatal("truncated assessment became valid")
	}
	issue.Truncated = false
	issue.Case.Superseded = true
	if candidate, _, err := prepareServiceTest(nil, issue); err != nil || candidate.Available {
		t.Fatal("superseded case became valid")
	}
}
