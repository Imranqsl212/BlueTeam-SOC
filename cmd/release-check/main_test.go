package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func register(t *testing.T, missing string, unresolved string) []byte {
	t.Helper()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	gates := make([]map[string]any, 0, 25)
	for number := 1; number <= 25; number++ {
		id := fmt.Sprintf("G%02d", number)
		if id == missing {
			continue
		}
		status := "PASS"
		limitation := "None in synthetic CLI test."
		var sourceRevision any = "revision"
		var candidateDigest any = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		var environment any = "synthetic"
		var command any = "go test"
		var observed any = "passed"
		var evidence any = []string{"evidence/" + id}
		var checked any = now.Format(time.RFC3339)
		if id == unresolved {
			status = "NOT_RUN"
			limitation = "Awaiting execution."
			sourceRevision, candidateDigest, environment, command, observed, checked = nil, nil, nil, nil, nil, nil
			evidence = []string{}
		}
		gates = append(gates, map[string]any{
			"gate_id":          id,
			"target":           "Target " + id,
			"status":           status,
			"source_revision":  sourceRevision,
			"candidate_digest": candidateDigest,
			"environment":      environment,
			"command":          command,
			"observed":         observed,
			"evidence_paths":   evidence,
			"checked_at_utc":   checked,
			"limitation":       limitation,
		})
	}
	data, err := json.Marshal(gates)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeRegister(t *testing.T, data []byte) string {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "gates.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	var gates []struct {
		EvidencePaths []string `json:"evidence_paths"`
	}
	if err := json.Unmarshal(data, &gates); err != nil {
		t.Fatal(err)
	}
	for _, gate := range gates {
		for _, relative := range gate.EvidencePaths {
			evidencePath := filepath.Join(root, filepath.FromSlash(relative))
			if err := os.MkdirAll(filepath.Dir(evidencePath), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(evidencePath, []byte("synthetic evidence\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return path
}

func TestRunExitCodes(t *testing.T) {
	now := func() time.Time { return time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC) }
	tests := []struct {
		name       string
		data       []byte
		wantCode   int
		wantOutput string
		wantError  string
	}{
		{"ready", register(t, "", "G16"), 0, `"ready": true`, ""},
		{"core unresolved", register(t, "", "G04"), 1, `"core_unresolved"`, ""},
		{"missing gate", register(t, "G25", ""), 2, "", "missing gates: G25"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			path := writeRegister(t, test.data)
			code := run([]string{"-file", path, "-root", filepath.Dir(path), "-source-revision", "revision"}, &stdout, &stderr, now)
			if code != test.wantCode || !strings.Contains(stdout.String(), test.wantOutput) || !strings.Contains(stderr.String(), test.wantError) {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
		})
	}
}

func TestRunRejectsStaleAndBadArguments(t *testing.T) {
	now := func() time.Time { return time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC) }
	var stdout, stderr bytes.Buffer
	path := writeRegister(t, register(t, "", ""))
	code := run([]string{"-file", path, "-root", filepath.Dir(path), "-source-revision", "revision", "-max-age", "24h"}, &stdout, &stderr, now)
	if code != 1 || !strings.Contains(stdout.String(), `"stale"`) {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := run(nil, &stdout, &stderr, now); code != 2 || !strings.Contains(stderr.String(), "provide -file") {
		t.Fatalf("code=%d stderr=%q", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"-h"}, &stdout, &stderr, now); code != 0 {
		t.Fatalf("help code=%d stderr=%q", code, stderr.String())
	}
}
