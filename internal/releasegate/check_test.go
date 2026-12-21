package releasegate

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func gateFixture(statuses map[string]Status, checked time.Time) []byte {
	gates := make([]map[string]any, 0, lastGate)
	for number := 1; number <= lastGate; number++ {
		id := expectedID(number)
		status := Pass
		if override, ok := statuses[id]; ok {
			status = override
		}
		item := map[string]any{
			"gate_id":          id,
			"target":           "Synthetic target " + id,
			"status":           status,
			"source_revision":  "revision-1",
			"candidate_digest": "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			"environment":      "isolated synthetic test",
			"command":          "go test ./...",
			"observed":         "Synthetic verification passed.",
			"evidence_paths":   []string{"testdata/evidence/" + id + ".json"},
			"checked_at_utc":   checked.Format(time.RFC3339Nano),
			"limitation":       "None in this synthetic fixture.",
		}
		if status != Pass {
			item["source_revision"] = nil
			item["candidate_digest"] = nil
			item["environment"] = nil
			item["command"] = nil
			item["observed"] = nil
			item["evidence_paths"] = []string{}
			item["checked_at_utc"] = nil
			item["limitation"] = "Awaiting independent execution."
		}
		gates = append(gates, item)
	}
	encoded, err := json.Marshal(map[string]any{"gates": gates})
	if err != nil {
		panic(err)
	}
	return encoded
}

func decodeFixture(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var envelope map[string]any
	if err := json.Unmarshal(data, &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope
}

func encodeFixture(t *testing.T, envelope map[string]any) []byte {
	t.Helper()
	encoded, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func TestCompleteCorePassAllowsUnresolvedScope(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	statuses := map[string]Status{}
	for number := 16; number <= lastGate; number++ {
		statuses[expectedID(number)] = NotRun
	}
	result, err := Check(bytes.NewReader(gateFixture(statuses, now)), Options{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Valid || !result.Ready || result.Passed != lastCore || len(result.ScopeUnresolved) != 10 {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestCoreUnresolvedIsValidButNotReady(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	result, err := Check(bytes.NewReader(gateFixture(map[string]Status{"G04": Fail}, now)), Options{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if result.Ready || len(result.CoreUnresolved) != 1 || result.CoreUnresolved[0] != "G04" {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestIntentionallyMissingGateFails(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	envelope := decodeFixture(t, gateFixture(nil, now))
	gates := envelope["gates"].([]any)
	envelope["gates"] = gates[:len(gates)-1]
	_, err := Check(bytes.NewReader(encodeFixture(t, envelope)), Options{Now: now})
	if err == nil || !strings.Contains(err.Error(), "missing gates: G25") {
		t.Fatalf("expected missing gate error, got %v", err)
	}
}

func TestDuplicateUnknownAndContradictoryGateIDsFail(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		edit func([]any)
		want string
	}{
		{
			name: "duplicate",
			edit: func(gates []any) { gates[1].(map[string]any)["gate_id"] = "G01" },
			want: "duplicate gate_id",
		},
		{
			name: "contradictory duplicate",
			edit: func(gates []any) {
				gates[1].(map[string]any)["gate_id"] = "G01"
				gates[1].(map[string]any)["status"] = "FAIL"
			},
			want: "duplicate gate_id",
		},
		{
			name: "unknown",
			edit: func(gates []any) { gates[0].(map[string]any)["gate_id"] = "G26" },
			want: "unknown gate_id",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			envelope := decodeFixture(t, gateFixture(nil, now))
			test.edit(envelope["gates"].([]any))
			_, err := Check(bytes.NewReader(encodeFixture(t, envelope)), Options{Now: now})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("expected %q, got %v", test.want, err)
			}
		})
	}
}

func TestMalformedAndIncompletePassFail(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		edit func(map[string]any)
		want string
	}{
		{
			name: "unknown field",
			edit: func(gate map[string]any) { gate["unexpected"] = true },
			want: "unknown field",
		},
		{
			name: "invalid status",
			edit: func(gate map[string]any) { gate["status"] = "SKIPPED" },
			want: "unsupported status",
		},
		{
			name: "missing mandatory field",
			edit: func(gate map[string]any) { delete(gate, "observed") },
			want: "missing field observed",
		},
		{
			name: "null evidence",
			edit: func(gate map[string]any) { gate["evidence_paths"] = nil },
			want: "evidence_paths must be an array",
		},
		{
			name: "pass missing evidence",
			edit: func(gate map[string]any) { gate["evidence_paths"] = []string{} },
			want: "PASS requires at least one evidence path",
		},
		{
			name: "pass null revision",
			edit: func(gate map[string]any) { gate["source_revision"] = nil },
			want: "PASS requires source_revision",
		},
		{
			name: "non UTC timestamp",
			edit: func(gate map[string]any) { gate["checked_at_utc"] = "2026-12-18T18:00:00+06:00" },
			want: "must use UTC",
		},
		{
			name: "unsafe evidence path",
			edit: func(gate map[string]any) { gate["evidence_paths"] = []string{"../private.log"} },
			want: "unsafe relative path",
		},
		{
			name: "missing limitation",
			edit: func(gate map[string]any) { gate["limitation"] = nil },
			want: "limitation is required",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			envelope := decodeFixture(t, gateFixture(nil, now))
			gate := envelope["gates"].([]any)[0].(map[string]any)
			test.edit(gate)
			_, err := Check(bytes.NewReader(encodeFixture(t, envelope)), Options{Now: now})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("expected %q, got %v", test.want, err)
			}
		})
	}
}

func TestDuplicateJSONKeysAndTrailingContentFail(t *testing.T) {
	for _, input := range []string{
		`{"gates":[],"gates":[]}`,
		`[] {}`,
	} {
		if _, err := Check(strings.NewReader(input), Options{}); err == nil {
			t.Fatalf("expected malformed JSON failure for %q", input)
		}
	}
}

func TestMaxAgeMarksPassEvidenceStale(t *testing.T) {
	checked := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	now := checked.Add(8 * 24 * time.Hour)
	result, err := Check(bytes.NewReader(gateFixture(nil, checked)), Options{Now: now, MaxAge: 7 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if result.Ready || len(result.Stale) != lastGate || result.Stale[0] != "G01" {
		t.Fatalf("unexpected stale result: %+v", result)
	}
}

func TestFuturePassEvidenceFails(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	_, err := Check(bytes.NewReader(gateFixture(nil, now.Add(6*time.Minute))), Options{Now: now})
	if err == nil || !strings.Contains(err.Error(), "checked_at_utc is in the future") {
		t.Fatalf("expected future evidence failure, got %v", err)
	}
}

func TestTopLevelArrayAndSizeLimit(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	envelope := decodeFixture(t, gateFixture(nil, now))
	array := encodeFixture(t, map[string]any{"gates": envelope["gates"]})
	var wrapper struct {
		Gates json.RawMessage `json:"gates"`
	}
	if err := json.Unmarshal(array, &wrapper); err != nil {
		t.Fatal(err)
	}
	if result, err := Check(bytes.NewReader(wrapper.Gates), Options{Now: now}); err != nil || !result.Ready {
		t.Fatalf("top-level array rejected: result=%+v err=%v", result, err)
	}
	oversized := bytes.Repeat([]byte(" "), MaxJSONBytes+1)
	if _, err := Check(bytes.NewReader(oversized), Options{}); err == nil {
		t.Fatal("expected size limit failure")
	}
}

func TestEvidenceFilesAndSourceRevisionAreVerified(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()
	evidence := filepath.Join(root, "testdata", "evidence")
	if err := os.MkdirAll(evidence, 0o700); err != nil {
		t.Fatal(err)
	}
	for number := 1; number <= lastGate; number++ {
		if err := os.WriteFile(filepath.Join(evidence, expectedID(number)+".json"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	options := Options{Now: now, EvidenceRoot: root, ExpectedSourceRevision: "revision-1"}
	if result, err := Check(bytes.NewReader(gateFixture(nil, now)), options); err != nil || !result.Ready {
		t.Fatalf("verified evidence rejected: result=%+v err=%v", result, err)
	}
	if err := os.Remove(filepath.Join(evidence, "G04.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := Check(bytes.NewReader(gateFixture(nil, now)), options); err == nil || !strings.Contains(err.Error(), "G04") || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("missing evidence was accepted: %v", err)
	}

	wrongRevision := decodeFixture(t, gateFixture(nil, now))
	wrongRevision["gates"].([]any)[4].(map[string]any)["source_revision"] = "revision-2"
	if _, err := Check(bytes.NewReader(encodeFixture(t, wrongRevision)), Options{Now: now}); err == nil || !strings.Contains(err.Error(), "contradicts") {
		t.Fatalf("contradictory revision was accepted: %v", err)
	}
}
