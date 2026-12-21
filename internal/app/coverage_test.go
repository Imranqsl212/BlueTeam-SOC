package app

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/detect"
	"bluesoc/internal/ingest"
)

func coverageDB(t *testing.T) *Store {
	t.Helper()
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join("../../testdata/third-export", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	s, err := Open(filepath.Join(t.TempDir(), "scope.db"), Seed{Data: read("events.jsonl"), A: read("rule-a.yml"), B: read("rule-b.yml")}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.DB.Close() })
	if err := s.Bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

func readCoverage(t *testing.T, s *Store, workspace string, status int) coverageReport {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/coverage", nil)
	r.Header.Set("X-Workspace", workspace)
	rec := httptest.NewRecorder()
	s.Handler("127.0.0.1", http.NotFoundHandler()).ServeHTTP(rec, r)
	if rec.Code != status {
		t.Fatalf("coverage for %s: %d %s", workspace, rec.Code, rec.Body.String())
	}
	var report coverageReport
	if status == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"attack_references", "verified_techniques"} {
			if !strings.Contains(rec.Body.String(), `"`+field+`":0`) {
				t.Fatalf("missing explicit zero for %s", field)
			}
		}
		if report.Workspace != workspace || report.Engine != detect.EngineVersion || report.Mapping != detect.MappingVersion || report.AttackReferences != 0 || report.VerifiedTechniques != 0 {
			t.Fatal(report)
		}
		for _, stamp := range []string{report.AsOf, report.ActiveRecorded} {
			if _, err := time.Parse(time.RFC3339Nano, stamp); err != nil || !strings.HasSuffix(stamp, "Z") {
				t.Fatalf("invalid UTC stamp %q", stamp)
			}
		}
		for _, private := range []string{"LAB-01", "demo-analyst", "LedgerExport.exe", "private-value", "reports.example.invalid"} {
			if strings.Contains(rec.Body.String(), private) {
				t.Fatalf("unexpected evidence in coverage response: %s", private)
			}
		}
	}
	return report
}

func TestCoverageInventoryAndSavedTests(t *testing.T) {
	s := coverageDB(t)
	report := readCoverage(t, s, Demo, 200)
	if report.Source != "demo-win-01" || report.Product != "windows" || report.Category != "process_creation" ||
		report.Events != 8 || report.Sources != 1 || report.Kinds != 4 || report.FirstEvent != "2026-03-10T09:00:00Z" || report.LastEvent != "2026-03-10T09:00:50Z" ||
		report.Eligible != 5 || report.Matches != 3 || !slices.Equal(report.Fields, []coverageField{{Name: "Image", Text: 5}}) ||
		report.ExecutableRevisions != 2 || report.RuleIDs != 1 || report.ActiveDigest != hash(s.Seed.A) || report.Tests != 0 {
		t.Fatal(report)
	}
	if err := s.transaction(t.Context(), func(tx *sql.Tx) error {
		cs, err := cases(tx, Demo)
		if err != nil {
			return err
		}
		if len(cs) != 1 {
			t.Fatal(cs)
		}
		for _, text := range []string{s.Seed.A, s.Seed.B} {
			p, _, err := preview(tx, Demo, cs[0].ID, text)
			if err != nil {
				return err
			}
			if _, err = saveTest(tx, Demo, Test{CaseID: cs[0].ID, Rule: text, Positive: []string{"e06"}, Snapshot: p.Candidate.Snapshot}); err != nil {
				return err
			}
		}
		// Different rule ID, same predicates. Neither a malformed revision
		// nor a digest mismatch may inflate the executable count.
		other := strings.Replace(s.Seed.A, report.ActiveID, "other-rule", 1)
		if _, err = recordRule(tx, Demo, other); err != nil {
			return err
		}
		_, err = tx.Exec("INSERT INTO revisions VALUES(?,?,?,?),(?,?,?,?)", Demo, hash("broken"), now(), "broken", Demo, "wrong", now(), s.Seed.B)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// A single connection backs this temporary store. SQLite counts all
	// writes on it, including any accidental creation of an evaluation.
	changes := func() int {
		t.Helper()
		var count int
		if err := s.DB.QueryRow("SELECT total_changes()").Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	before := changes()
	report = readCoverage(t, s, Demo, 200)
	if report.ExecutableRevisions != 3 || report.RuleIDs != 2 || report.SkippedRevisions != 2 || report.Tests != 2 || report.ActiveTests != 1 || report.Matches != 3 || before != changes() {
		t.Fatal(report)
	}
	readCoverage(t, s, "missing", 404)
}

func TestCoverageScopeAndAttributeTypes(t *testing.T) {
	s := coverageDB(t)
	const rule = `title: Sample
id: alpha
logsource:
    product: sample
    category: process_creation
detection:
    selection:
        Test.Key: text
        Test.Key|endswith: ext
        More: present
    condition: selection
`
	const samples = `{"ts":"2026-01-03T02:00:00.000000001Z","kind":"process_start","Test.Key":"text","More":"present"}
{"ts":"2026-01-03T03:00:00+01:00","kind":"process_start","product":"SaMpLe","Test.Key":null,"More":4}
{"ts":"2026-01-03T02:00:00Z","kind":"process_start","Test":{"Key":"private-value"}}
{"ts":"2026-01-03T02:00:00Z","kind":"process_start","Test.Key":false,"More":""}
{"ts":"2026-01-03T02:00:00Z","kind":"process_start","product":"other"}
{"ts":"2026-01-03T02:00:00Z","kind":"file_create"}`
	if err := s.transaction(t.Context(), func(tx *sql.Tx) error {
		for w, data := range map[string]string{"custom": samples, "empty": "invalid", "unrelated": `{"ts":"2026-01-03T02:00:00Z","kind":"login"}`} {
			cfg := ingest.Settings{Workspace: w, Source: "same-source", Product: "sample", Host: "machine"}
			if _, err := load(tx, cfg, strings.NewReader(data), rule, rule); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	report := readCoverage(t, s, "custom", 200)
	if report.Events != 6 || report.Kinds != 2 || report.Sources != 1 || report.Eligible != 4 || report.Matches != 1 ||
		report.FirstEvent != "2026-01-03T02:00:00Z" || report.LastEvent != "2026-01-03T02:00:00.000000001Z" ||
		report.ExecutableRevisions != 1 || report.RuleIDs != 1 || report.ActiveID != "alpha" || report.Tests != 0 ||
		!slices.Equal(report.Fields, []coverageField{{Name: "Test.Key", Text: 1, Missing: 2, OtherType: 1}, {Name: "More", Text: 2, Missing: 1, OtherType: 1}}) {
		t.Fatal(report)
	}
	empty := readCoverage(t, s, "empty", 200)
	if empty.Events != 0 || empty.Sources != 0 || empty.Kinds != 0 || empty.FirstEvent != "" || empty.LastEvent != "" || empty.Eligible != 0 || len(empty.Fields) != 2 {
		t.Fatal(empty)
	}
	unrelated := readCoverage(t, s, "unrelated", 200)
	if unrelated.Events != 1 || unrelated.Eligible != 0 || unrelated.Fields[0].Missing != 0 || unrelated.Matches != 0 {
		t.Fatal(unrelated)
	}
	if _, err := s.DB.Exec("UPDATE events SET data=json_set(data,'$.workspace',?) WHERE w=?", Demo, "custom"); err != nil {
		t.Fatal(err)
	}
	readCoverage(t, s, "custom", 400)
}

func TestCoverageTechniqueReferences(t *testing.T) {
	s := coverageDB(t)
	text := "tags: [attack.t1059.001, attack.t1110, attack.t9999, attack.T1110]\n" + s.Seed.A
	if _, err := s.DB.Exec("UPDATE spaces SET a=? WHERE w=?", text, Demo); err != nil {
		t.Fatal(err)
	}
	err := s.transaction(t.Context(), func(tx *sql.Tx) error {
		v, err := coverage(tx, Demo)
		if err != nil {
			return err
		}
		report := v.(coverageReport)
		want := []techniqueRef{{"T1059.001", "PowerShell"}, {"T1110", "Brute Force"}, {"T9999", ""}}
		if report.AttackReferences != 3 || report.VerifiedTechniques != 2 || !slices.Equal(report.Techniques, want) || report.Matches != 3 {
			t.Errorf("unexpected coverage %+v", report)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
