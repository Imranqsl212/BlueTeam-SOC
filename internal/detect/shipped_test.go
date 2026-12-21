package detect

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"strings"
	"testing"

	"bluesoc/internal/model"
)

// Exercise the actual files that users can load. Never recreate a rule as
// an inline string or run the named programs to make test observations.
func TestShippedSigmaControls(t *testing.T) {
	for _, tc := range []struct {
		name, path, id string
		positive       model.Event
	}{
		{"training-A", "../../testdata/third-export/rule-a.yml", "b68a5056-8d28-4fef-91cf-8ae515478f9c", proc("training", "LedgerExport.exe", "Scheduler.exe")},
		{"training-B", "../../testdata/third-export/rule-b.yml", "b68a5056-8d28-4fef-91cf-8ae515478f9c", proc("training", "LedgerExport.exe", "SheetViewer.exe")},
		{"print-preview", "../../docs/contributing/testdata/print-preview/rule.yml", "b064ee4a-cd47-4a14-88c3-f389877b1a7d", proc("print", "InvoicePrint.exe", "ReportEditor.exe")},
		{"isolated-fleet", "../../tests/fleetlab/benign.yml", "lab-controlled-sleep", syntheticEvent(1, 1, "process_start", map[string]any{"name": "sleep"})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := os.ReadFile(tc.path)
			if err != nil {
				t.Fatal(err)
			}
			rule := parsed(t, string(raw))
			good := rule.Eval(tc.positive)
			if rule.ID != tc.id || rule.Digest != fmt.Sprintf("%x", sha256.Sum256(raw)) || !good.Match || len(good.Predicates) == 0 {
				t.Fatal("shipped positive or digest changed", good)
			}
			for i, p := range good.Predicates {
				t.Run(p.Field, func(t *testing.T) {
					negative := tc.positive
					negative.Attrs = maps.Clone(negative.Attrs)
					negative.Attrs[p.Field] = p.Actual + ".archive"
					fail := rule.Eval(negative)
					if fail.Match || fail.Predicates[i].State != "fail" || !strings.Contains(fail.Reason, p.Field) {
						t.Fatalf("close negative slipped through: %+v", fail)
					}
					delete(negative.Attrs, p.Field)
					missing := rule.Eval(negative)
					if missing.Match || missing.Predicates[i].State != "missing" || !strings.Contains(missing.Reason, "Missing telemetry for "+p.Field) {
						t.Fatalf("absent evidence was not reported: %+v", missing)
					}
				})
			}
			observed := tc.positive
			observed.Kind = "process_observed"
			if tr := rule.Eval(observed); tr.Match || len(tr.Predicates) != 0 || !strings.HasPrefix(tr.Reason, "Source mismatch") {
				t.Fatal("a baseline observation is not a new start", tr)
			}
			t.Logf("revision %s: %d predicates covered", rule.Digest, len(good.Predicates))
		})
	}
}
