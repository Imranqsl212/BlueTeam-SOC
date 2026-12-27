package app

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/bundle"
	"bluesoc/internal/serviceinput"
)

func TestGatewayImpactExportV2(t *testing.T) {
	f, _, saved := impactGatewayCase(t)
	const w = serviceTestSpace
	post := func(workspace, path string, input, output any) {
		t.Helper()
		response := inferenceRequest(t.Context(), f.h, workspace, http.MethodPost, path, "", input)
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), output) != nil {
			t.Fatalf("portable gateway request failed with status %d", response.Code)
		}
	}
	var preview struct{ Data string }
	post(w, "bundles/preview", obj{"id": saved.ID}, &preview)
	if !strings.Contains(preview.Data, `"version":2`) {
		t.Fatal("expected case v2")
	}
	for _, identity := range slices.Concat([]string{
		saved.CaseID, saved.ID, saved.Snapshot, w, "shop", "production", "test-app",
		"/api/orders", "service-journal", "PRIVATE-DESCRIPTION", "19bd6caa-9c55-48b6-9485-e5f929a18912",
	}, saved.Positive, saved.Negative) {
		if strings.Contains(preview.Data, identity) {
			t.Fatal("original reference in portable case")
		}
	}
	b, err := bundle.Open([]byte(preview.Data))
	if err != nil || len(b.Positive) != 3 || len(b.Negative) != 30 {
		t.Fatal("portable gateway labels changed")
	}
	pairs := serviceinput.Correlate(b.Events)
	if len(pairs) != 16 {
		t.Fatal("request count changed")
	}
	for _, pair := range pairs {
		if pair.Confidence != "paired" || !pair.Counted || pair.Training || !strings.HasPrefix(pair.Route, "/route-") ||
			!strings.Contains(b.B, "'"+pair.Route+"'") || !slices.Contains(b.Negative, pair.AppID) ||
			slices.Contains(b.Positive, pair.ProxyID) != (pair.Status == 502) {
			t.Fatal("request identity, pairing or label changed")
		}
	}
	var inspect struct {
		Count              int
		Positive, Negative []string
	}
	payload := obj{"data": preview.Data}
	post(w, "bundles/inspect", payload, &inspect)
	if inspect.Count != 33 || !slices.Equal(inspect.Positive, b.Positive) || !slices.Equal(inspect.Negative, b.Negative) {
		t.Fatal("inspection changed labels")
	}
	var opened struct {
		Workspace string
		Test      Test
		Matches   []string
	}
	post(w, "bundles/open", payload, &opened)
	if !strings.HasPrefix(opened.Workspace, "review-") || opened.Test.CaseID == saved.CaseID || opened.Test.Rule != b.B ||
		!slices.Equal(opened.Test.Positive, b.Positive) || !slices.Equal(opened.Test.Negative, b.Negative) || !slices.Equal(opened.Matches, b.Positive) {
		t.Fatal("reopened case did not preserve the reviewed filter")
	}
	run := "tests/" + opened.Test.ID + "/run"
	var broken, restored Result
	post(opened.Workspace, run, obj{"rule": strings.Replace(b.B, "5xx", "4xx", 1)}, &broken)
	if broken.Pass || !slices.Equal(broken.Missed, b.Positive) || len(broken.Unexpected) != 0 {
		t.Fatal("wrong status class did not lose exactly the three gateway failures")
	}
	post(opened.Workspace, run, obj{}, &restored)
	if !restored.Pass || !slices.Equal(restored.Matches, b.Positive) {
		t.Fatal("stored gateway rule did not recover")
	}
	var again struct{ Data string }
	post(opened.Workspace, "bundles/preview", obj{"id": opened.Test.ID}, &again)
	if again.Data != preview.Data {
		t.Fatal("canonical re-export changed")
	}
	post(w, "bundles/preview", obj{"id": saved.ID}, &again)
	if again.Data != preview.Data {
		t.Fatal("original evidence changed during transfer")
	}
}

func TestGatewayImpactExportRequiresOneUTCBucket(t *testing.T) {
	// A 70-second case can still span two distinct UTC five-minute buckets.
	end := time.Now().UTC().Truncate(5 * time.Minute).Add(-5*time.Minute + 30*time.Second)
	f, _, saved := impactGatewayCaseAt(t, end)
	bad := inferenceRequest(t.Context(), f.h, serviceTestSpace, http.MethodPost, "bundles/preview", "", obj{"id": saved.ID})
	if bad.Code != 400 || !strings.Contains(bad.Body.String(), "one five-minute UTC bucket") || strings.Contains(bad.Body.String(), "/api/orders") {
		t.Fatal("cross-bucket case must stay local with a clear reason")
	}
	var local Result
	f.call(serviceTestSpace, "tests/"+saved.ID+"/run", obj{}, 200, &local)
	if !local.Pass || !slices.Equal(local.Matches, saved.Positive) {
		t.Fatal("local regression changed after refused export")
	}
}
