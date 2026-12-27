package app

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/detect"
	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
	"bluesoc/internal/ruleci"
	"bluesoc/internal/ruleimpact"
	"bluesoc/internal/serviceinput"
	"go.yaml.in/yaml/v3"
)

func impactGatewayCase(t *testing.T) (*serviceTest, time.Time, Test) {
	t.Helper()
	// Keep both minutes and the deployment in one portable UTC bucket.
	end := time.Now().UTC().Truncate(5 * time.Minute).Add(-time.Minute + 123*time.Millisecond)
	return impactGatewayCaseAt(t, end)
}

func impactGatewayCaseAt(t *testing.T, end time.Time) (*serviceTest, time.Time, Test) {
	t.Helper()
	f, end, _, summary := apiTestCaseAt(t, 8, 3, end)
	path := "services/shop/cases/" + summary.CaseID + "/regression"
	var guide regressionGuide
	f.call(serviceTestSpace, path, nil, 200, &guide)
	if !guide.Available || guide.Rule != serviceAPIFilter("/api/orders") || guide.Positive != 3 {
		t.Fatal("expected three required gateway failures")
	}
	var out struct {
		Test   Test
		Passed bool
	}
	f.call(serviceTestSpace, path, obj{"snapshot": guide.Snapshot}, 200, &out)
	if !out.Passed || out.Test.CaseID != summary.CaseID || len(out.Test.Positive) != 3 {
		t.Fatal("invalid saved test")
	}
	return f, end, out.Test
}

// TestRuleImpactReviewedSuite makes a second, private CI input directly from
// the reviewed synthetic case. Only synthetic time, reader, route and status
// survive the projection. The event IDs are local aliases in evidence order.
func TestRuleImpactReviewedSuite(t *testing.T) {
	f, _, saved := impactGatewayCase(t)
	var events []model.Event
	if err := f.s.transaction(t.Context(), func(tx *sql.Tx) error {
		_, ev, err := frozen(tx, serviceTestSpace, saved.ID)
		events = ev
		return err
	}); err != nil || hash(encode(events)) != saved.Snapshot {
		t.Fatal("saved snapshot changed", err)
	}
	var data strings.Builder
	var positive, negative []string
	at := time.Date(2026, 4, 10, 15, 0, 0, 0, time.UTC)
	for _, e := range events {
		if e.Kind != "http_request" {
			continue
		}
		id := fmt.Sprintf("review-%03d", len(positive)+len(negative))
		if slices.Contains(saved.Positive, e.ID) {
			positive = append(positive, id)
		} else if slices.Contains(saved.Negative, e.ID) {
			negative = append(negative, id)
		} else {
			t.Fatal("unreviewed event in sample")
		}
		data.WriteString(encode(obj{"id": id, "ts": serviceStamp(at), "kind": e.Kind, "reader": e.Attrs["reader"], "route": e.Attrs["route"], "status": e.Attrs["status"]}) + "\n")
		at = at.Add(time.Second)
	}
	if len(positive) != 3 || len(negative) != 29 {
		t.Fatal("unexpected de-identified sample")
	}
	manifest := obj{"schema": "blue-soc-rules/1", "name": "gateway", "disclosure": "reviewed", "coverage": "complete",
		"workspace": "svc-reviewed", "source": "synthetic", "host": "sample", "product": serviceinput.Product,
		"from": "2026-04-10T15:00:00Z", "to": "2026-04-10T15:00:31Z", "rows": 32,
		"events_sha256": hash(data.String()), "events": data.String(), "positive": positive, "negative": negative,
		"base": serviceAPIRuleA, "candidate": saved.Rule, "broken": strings.Replace(saved.Rule, "5xx", "4xx", 1)}
	raw, err := yaml.Marshal(manifest)
	if err != nil || bytes.Contains(raw, []byte("request_id")) || bytes.Contains(raw, []byte("resource")) {
		t.Fatal("invalid reviewed input", err)
	}
	name := filepath.Join(t.TempDir(), "reviewed.yaml")
	if err := os.WriteFile(name, raw, 0600); err != nil {
		t.Fatal(err)
	}
	var normalized []model.Event
	settings := ingest.Settings{Workspace: "svc-reviewed", Source: "synthetic", Host: "sample", Product: serviceinput.Product}
	sum, err := ingest.Read(strings.NewReader(data.String()), settings, time.Unix(0, 0), func(e model.Event, _ []byte) (string, error) {
		normalized = append(normalized, e)
		return "accepted", nil
	})
	if err != nil || sum.Accepted != 32 {
		t.Fatal("normalization failed", err)
	}
	var original string
	for j, variant := range []string{"candidate", "broken", "candidate"} {
		rule, err := detect.Parse(manifest[variant].(string))
		if err != nil {
			t.Fatal(err)
		}
		baseline := evaluate(rule, normalized)
		var stdout, stderr bytes.Buffer
		code := ruleci.Run(t.Context(), []string{"test", "--suite", name, "--format", "json", "--variant", variant}, &stdout, &stderr)
		var out struct {
			Status string
			Suites []ruleimpact.Report
		}
		if code != j%2 || stderr.Len() != 0 || json.Unmarshal(stdout.Bytes(), &out) != nil || len(out.Suites) != 1 {
			t.Fatalf("CLI %s returned %d", variant, code)
		}
		r := out.Suites[0]
		if r.Total != 32 || r.BaseMatches != 16 || r.Snapshot != baseline.Snapshot || r.Mapping != baseline.Mapping || r.Engine != baseline.Engine ||
			r.CandidateDigest != baseline.Digest || r.Status != out.Status || !slices.Equal(r.Retained, baseline.Matches) ||
			len(r.Added)+len(r.Limitations)+len(r.Unexpected) != 0 ||
			(code == 0 && (r.Status != ruleimpact.Pass || !slices.Equal(r.Retained, positive))) ||
			(code == 1 && (r.Status != ruleimpact.Regression || !slices.Equal(r.Missed, positive))) {
			t.Fatal("server and CLI comparison differ")
		}
		for _, id := range r.Missed {
			i := slices.IndexFunc(r.Changes, func(item ruleimpact.Change) bool { return item.ID == id })
			if i < 0 || r.Changes[i].Reason != baseline.Traces[id].Reason || !strings.Contains(r.Changes[i].Reason, "http_status_class") {
				t.Fatal("CLI did not explain the missing gateway failure")
			}
		}
		if j == 0 {
			original = stdout.String()
		} else if j == 2 && stdout.String() != original {
			t.Fatal("restoring the original suite produced a different report")
		}
	}
}
