package contributing_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"bluesoc/internal/detect"
	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
)

// Each directory contributes one exercise. Expected results are never part
// of telemetry. Contributors should decide them before running the detector.
func TestContributedCases(t *testing.T) {
	dirs, err := os.ReadDir("testdata")
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, dir := range dirs {
		if !dir.IsDir() {
			continue
		}
		count++
		t.Run(dir.Name(), func(t *testing.T) {
			read := func(name string) []byte {
				t.Helper()
				data, err := os.ReadFile(filepath.Join("testdata", dir.Name(), name))
				if err != nil {
					t.Fatal(err)
				}
				return data
			}
			rule, err := detect.Parse(string(read("rule.yml")))
			if err != nil {
				t.Fatal(err)
			}
			var want struct{ Positive, Negative []string }
			if err = json.Unmarshal(read("expected.json"), &want); err != nil {
				t.Fatal(err)
			}
			if len(want.Positive) == 0 || len(want.Negative) == 0 {
				t.Fatal("include both positive and negative examples")
			}
			cfg := ingest.Settings{Workspace: "lesson", Source: "fixture", Host: "ART-01", User: "reader", Product: "windows"}
			matches := map[string]bool{}
			sum, err := ingest.Read(bytes.NewReader(read("events.jsonl")), cfg, time.Unix(0, 0), func(e model.Event, _ []byte) (string, error) {
				if _, ok := matches[e.ID]; ok {
					t.Fatalf("expected a unique event ID for %q", e.ID)
				}
				matches[e.ID] = rule.Eval(e).Match
				return "accepted", nil
			})
			if err != nil || sum.Invalid != 0 {
				t.Fatalf("intake %v, %v", sum, err)
			}
			check := func(ids []string, expected bool) {
				for _, id := range ids {
					actual, ok := matches[id]
					if !ok {
						t.Errorf("%q is missing or listed twice", id)
					} else if actual != expected {
						t.Errorf("%q matched=%t, want %t", id, actual, expected)
					}
					delete(matches, id)
				}
			}
			check(want.Positive, true)
			check(want.Negative, false)
			for id := range matches {
				t.Errorf("missing expectation for %q", id)
			}
		})
	}
	if count == 0 {
		t.Fatal("no contributed cases")
	}
}
