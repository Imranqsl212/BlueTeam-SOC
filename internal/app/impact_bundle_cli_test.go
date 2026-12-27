package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/bundle"
	"bluesoc/internal/detect"
	"bluesoc/internal/ruleci"
	"bluesoc/internal/ruleimpact"
)

func TestReviewedGatewayBundleCLI(t *testing.T) {
	f, _, saved := impactGatewayCase(t)
	rec := inferenceRequest(t.Context(), f.h, serviceTestSpace, http.MethodPost, "bundles/preview", "", obj{"id": saved.ID})
	var preview struct{ Data string }
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &preview) != nil {
		t.Fatal("no reviewed preview")
	}
	packet, err := bundle.Open([]byte(preview.Data))
	if err != nil || len(packet.Positive) != 3 || len(packet.Negative) != 30 {
		t.Fatal("invalid portable gateway evidence")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "private-marker.json")
	draft := filepath.Join(dir, "private-marker.yml")
	if os.WriteFile(path, []byte(preview.Data), 0600) != nil ||
		os.WriteFile(draft, []byte(strings.Replace(packet.B, "5xx", "4xx", 1)), 0600) != nil {
		t.Fatal("writing test fixtures")
	}
	base, err := detect.Parse(packet.B)
	if err != nil {
		t.Fatal("invalid approved candidate")
	}
	reference := evaluate(base, packet.Events)
	var initial string
	for _, broken := range []bool{false, true, false} {
		for _, format := range []string{"text", "json"} {
			args := []string{"test", "--bundle", path, "--reviewed", "--format", format}
			want := 0
			if broken {
				args = append(args, "--rule", draft)
				want = 1
			}
			var stdout, stderr bytes.Buffer
			if got := ruleci.Run(t.Context(), args, &stdout, &stderr); got != want || stderr.Len() != 0 {
				t.Fatalf("reviewed gateway case returned %d", got)
			}
			for _, value := range []string{"private-marker", "/api/orders", "/route-", "PRIVATE-DESCRIPTION", "nginx/1", "request_id", "test-app", "production", "shop", serviceTestSpace, saved.ID, saved.CaseID, saved.Snapshot} {
				if strings.Contains(stdout.String(), value) {
					t.Fatal("CLI disclosed case metadata")
				}
			}
			if format == "text" {
				if broken && strings.Count(stdout.String(), "Missed required event") != 3 {
					t.Fatal("incomplete explanation")
				}
				continue
			}
			var out struct {
				Schema, Status string
				Suites         []ruleimpact.Report
			}
			if json.Unmarshal(stdout.Bytes(), &out) != nil || out.Schema != "blue-soc-rules-result/1" || len(out.Suites) != 1 {
				t.Fatal("invalid CLI response")
			}
			r := out.Suites[0]
			if r.Snapshot != reference.Snapshot || r.Engine != reference.Engine || r.Mapping != reference.Mapping || r.Total != 33 || r.BaseMatches != 16 || r.Status != out.Status || len(r.Limitations)+len(r.Added)+len(r.Unexpected) != 0 {
				t.Fatal("case comparison changed")
			}
			if broken {
				if r.Status != ruleimpact.Regression || !slices.Equal(r.Missed, packet.Positive) || r.CandidateMatches != 0 {
					t.Fatal("required gateway failures missing")
				}
				for _, id := range packet.Positive {
					if !slices.ContainsFunc(r.Changes, func(item ruleimpact.Change) bool {
						return item.ID == id && item.Reason == "Failed predicate on http_status_class."
					}) {
						t.Fatal("wrong explanation")
					}
				}
			} else {
				if r.Status != ruleimpact.Pass || !slices.Equal(r.Retained, reference.Matches) || !slices.Equal(r.Retained, packet.Positive) || r.CandidateDigest != reference.Digest || initial != "" && initial != stdout.String() {
					t.Fatal("portable case changed after restoring candidate")
				}
				initial = stdout.String()
			}
		}
	}
}
