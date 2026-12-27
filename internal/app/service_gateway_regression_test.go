package app

import (
	"slices"
	"strings"
	"testing"
)

func TestServiceGatewayRegressionUsesPairedStatuses(t *testing.T) {
	f, _, path, _ := apiTestCase(t, 8, 3)
	const w = serviceTestSpace
	path = strings.TrimSuffix(path, "analysis") + "regression"
	var guide regressionGuide
	f.call(w, path, nil, 200, &guide)
	if !guide.Available || guide.Positive != 3 || guide.Negative < 13 || guide.Wrong == guide.Rule {
		t.Fatal(guide)
	}
	var out struct {
		Test   Test
		Passed bool
	}
	f.call(w, path, obj{"snapshot": guide.Snapshot}, 200, &out)
	if !out.Passed || out.Test.Rule != guide.Rule || out.Test.ID == "" {
		t.Fatal(out)
	}
	var wrong Result
	f.call(w, "tests/"+out.Test.ID+"/run", obj{"rule": guide.Wrong}, 200, &wrong)
	if wrong.Pass || !slices.Equal(wrong.Missed, out.Test.Positive) || len(wrong.Unexpected) != 0 {
		t.Fatal(wrong)
	}
}
