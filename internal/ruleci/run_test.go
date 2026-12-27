package ruleci

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const (
	examples   = "../../tests/rules"
	exportCase = examples + "/third-export.yaml"
)

func read(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func write(t *testing.T, path, data string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func command(t *testing.T, ctx context.Context, code int, path string, more ...string) (output, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	args := append([]string{"test", "--format", "json", "--suite", path}, more...)
	got := Run(ctx, args, &stdout, &stderr)
	if got != code || stderr.Len() != 0 {
		t.Fatalf("exit %d want %d: %s %s", got, code, stdout.String(), stderr.String())
	}
	var report output
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || report.Schema != schema || report.Suites == nil {
		t.Fatalf("invalid output: %s (%v)", stdout.String(), err)
	}
	for _, secret := range []string{"GridReader", "SheetViewer", "LedgerExport", "Scheduler.exe", "/catalog", "/checkout", "private-marker", `"expected"`, `"actual"`, `"attrs"`} {
		if strings.Contains(stdout.String(), secret) {
			t.Fatal("CLI disclosed input data")
		}
	}
	return report, stdout.String()
}

func TestReviewedSuitesAndDeterminism(t *testing.T) {
	s, err := parse([]byte(read(t, exportCase)))
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]string{"rule-a.yml": s.input.Base, "rule-b.yml": s.input.Candidate, "events.jsonl": s.events} {
		if want := read(t, "../../testdata/third-export/"+name); got != want {
			t.Fatalf("fixture drift: %s", name)
		}
	}
	r, first := command(t, t.Context(), 0, examples)
	_, second := command(t, t.Context(), 0, examples)
	if first != second || r.Status != "pass" || len(r.Suites) != 2 {
		t.Fatal("unstable or incomplete report", first)
	}
	web, demo := r.Suites[0], r.Suites[1]
	if web.Name != "checkout" || web.Total != 4 || len(web.Buckets) != 2 || web.BaseMatches != 3 || web.CandidateMatches != 1 ||
		!slices.Equal(web.Retained, []string{"cart-57"}) || !slices.Equal(web.Removed, []string{"catalog-31", "pack-86"}) ||
		web.Buckets[0].Base != 1 || web.Buckets[1].Base != 2 || web.Buckets[1].Candidate != 1 {
		t.Fatal(web)
	}
	if demo.Name != "third-export" || demo.Total != 8 || demo.BaseMatches != 3 || demo.CandidateMatches != 1 ||
		!slices.Equal(demo.Retained, []string{"e06"}) || !slices.Equal(demo.Removed, []string{"e03", "e04"}) ||
		len(demo.Changes) != 2 || len(demo.Snapshot) != 64 || demo.Mapping != "event-attrs/2" ||
		len(demo.Changes[0].After) != 2 || demo.Changes[0].After[1] != (predicate{"ParentImage", "endswith", "fail"}) {
		t.Fatal(demo)
	}
	bad, _ := command(t, t.Context(), 1, exportCase, "--variant", "broken")
	fail := bad.Suites[0]
	if bad.Status != "regression" || fail.Status != "regression" || !slices.Equal(fail.Missed, []string{"e06"}) ||
		len(fail.Changes) != 3 || fail.Changes[2].ID != "e06" || !strings.Contains(fail.Changes[2].Reason, "ParentImage") ||
		fail.Snapshot != demo.Snapshot || fail.BaseDigest != demo.BaseDigest || fail.CandidateDigest == demo.CandidateDigest {
		t.Fatal(fail)
	}
	repaired, _ := command(t, t.Context(), 0, exportCase, "--rule", "../../testdata/third-export/rule-b.yml")
	if repaired.Suites[0].CandidateDigest != demo.CandidateDigest {
		t.Fatal("external draft differs from B")
	}
	wide, _ := command(t, t.Context(), 1, exportCase, "--rule", "../../testdata/third-export/rule-a.yml")
	if !slices.Equal(wide.Suites[0].Unexpected, []string{"e03", "e04"}) {
		t.Fatal(wide)
	}
}

func TestMalformedOrPartialSuitesNeverPass(t *testing.T) {
	source := read(t, exportCase)
	for i, tc := range []struct{ before, after, want string }{
		{"coverage: complete", "coverage: partial", "partial_history"},
		{"rows: 8", "rows: 9", "row_count_mismatch"},
		{"positive: [e06]", "positive: [other]", "expectations_outside_range"},
		{"product: windows\n      category", "product: missing\n      category", "base_source_missing"},
		{"to: '2026-03-10T09:00:50Z'", "to: '2026-03-10T09:00:39Z'", "expectations_outside_range"},
		{"demo-analyst", "private-marker\nunknown: private-marker", "error"},
		{"coverage: complete", "coverage: complete\ncoverage: complete", "error"},
		{"coverage: complete", "coverage: &name complete", "error"},
		{"disclosure: reviewed", "disclosure: unreviewed", "error"},
		{"rows: 8", "rows: 10001", "error"},
		{"negative: [e03, e04]", "negative: [e06]", "error"},
		{"positive: [e06]", "positive: []", "error"},
		{"positive: [e06]", "positive: [6]", "error"},
		{"Image|endswith", "Image|regex", "error"},
		{"category: process_creation", "category: private-marker", "error"},
		{"kind\":\"login", "kind\":\"private-marker", "error"},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			modified := strings.Replace(source, tc.before, tc.after, 1)
			if modified == source {
				t.Fatal("no mutation")
			}
			path := write(t, filepath.Join(t.TempDir(), "test.yaml"), modified)
			r, _ := command(t, t.Context(), 2, path)
			if tc.want == "error" {
				if r.Status != "error" || len(r.Suites) != 0 || r.Error == "" {
					t.Fatal(r)
				}
			} else if r.Status != "insufficient_data" || len(r.Suites) != 1 || !slices.Contains(r.Suites[0].Limitations, tc.want) {
				t.Fatal(r)
			}
		})
	}
}

func TestUnavailableReaderIsAnIncompleteCheck(t *testing.T) {
	const suite = examples + "/checkout.yaml"
	s := read(t, suite)
	// Every record has a reader and status, but no source_id. The missed
	// label remains visible even though missing evidence takes precedence.
	for _, tc := range []struct{ name, selector, limitation string }{
		{"reader", "reader: other/1", "candidate_reader_missing"},
		{"source", "source_id: west", "candidate_source_id_missing"},
		{"both", "reader: nginx/1\n          source_id: west", "candidate_source_id_missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := strings.Replace(s, "reader: nginx/1", tc.selector, 1)
			path := write(t, filepath.Join(t.TempDir(), "check.yaml"), changed)
			r, _ := command(t, t.Context(), 2, path)
			if r.Status != "insufficient_data" || len(r.Suites) != 1 ||
				!slices.Equal(r.Suites[0].Limitations, []string{tc.limitation}) ||
				!slices.Equal(r.Suites[0].Missed, []string{"cart-57"}) {
				t.Fatal(r)
			}
		})
	}
}

func TestExecutionFailureOverridesRegression(t *testing.T) {
	dir := t.TempDir()
	source := read(t, exportCase)
	write(t, filepath.Join(dir, "a.yaml"), source)
	second := filepath.Join(dir, "b.yaml")
	write(t, second, strings.Replace(strings.Replace(source, "name: third-export", "name: other", 1), "coverage: complete", "coverage: partial", 1))
	r, _ := command(t, t.Context(), 2, dir, "--variant", "broken")
	if r.Status != "insufficient_data" || r.Suites[0].Status != "regression" {
		t.Fatal(r)
	}
	for _, invalid := range []string{source, source + "---\nnull\n", "private-marker"} {
		write(t, second, invalid)
		r, _ = command(t, t.Context(), 2, dir, "--variant", "broken")
		if r.Status != "error" || len(r.Suites) != 0 {
			t.Fatal(r)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r, _ = command(t, ctx, 2, exportCase)
	if r.Status != "error" || !strings.Contains(r.Error, "interrupted") {
		t.Fatal(r)
	}
	command(t, t.Context(), 2, examples, "--rule", exportCase)
	command(t, t.Context(), 2, exportCase, "--variant", "broken", "--rule", exportCase)
	command(t, t.Context(), 2, exportCase, "--variant", "typo")
	command(t, t.Context(), 2, exportCase, "--rule=")
	command(t, t.Context(), 2, exportCase, "--unknown")
	command(t, t.Context(), 2, t.TempDir())
	command(t, t.Context(), 2, filepath.Join(dir, "missing"))
	if runtime.GOOS != "windows" {
		link := filepath.Join(dir, "link.yaml")
		if err := os.Symlink(second, link); err != nil {
			t.Fatal(err)
		}
		command(t, t.Context(), 2, link)
	}
}

func TestMalformedTelemetryWithCurrentChecksum(t *testing.T) {
	source := read(t, exportCase)
	s, err := parse([]byte(source))
	if err != nil {
		t.Fatal(err)
	}
	s.events += "private-marker\n"
	s.hash = fmt.Sprintf("%x", sha256.Sum256([]byte(s.events)))
	if _, err := s.run(t.Context(), "candidate", ""); err == nil || strings.Contains(err.Error(), "private-marker") {
		t.Fatal(err)
	}
}

func TestHumanReadableRequiredMatches(t *testing.T) {
	packet, _ := reviewedFixture(t)
	dir := t.TempDir()
	source := read(t, exportCase)
	partial := write(t, filepath.Join(dir, "partial.yaml"), strings.Replace(source, "coverage: complete", "coverage: partial", 1))
	unlabeled := write(t, filepath.Join(dir, "private-marker.yaml"), strings.Replace(source, "negative: [e03, e04]", "negative: []", 1))
	const base = "../../testdata/third-export/rule-a.yml"
	const one = "  Both rules matched 1 required event (\"e06\").\n"
	for _, tc := range []struct {
		name string
		args []string
		code int
		want string
	}{
		{"directory", []string{"--suite", examples, "--format", "text"}, 0,
			"  Both rules matched 1 required event (\"cart-57\").\n" + one},
		{"reviewed case", []string{"--bundle", packet, "--reviewed"}, 0, one},
		{"negative regression", []string{"--bundle", packet, "--reviewed", "--rule", base}, 1, one},
		{"unlabeled retained", []string{"--suite", unlabeled, "--rule", base}, 0, one},
		{"lost required", []string{"--suite", exportCase, "--variant", "broken"}, 1, ""},
		{"incomplete", []string{"--suite", partial}, 2, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			got := Run(t.Context(), append([]string{"test"}, tc.args...), &stdout, &stderr)
			if got != tc.code || stderr.Len() != 0 {
				t.Fatalf("exit %d want %d, stderr %s", got, tc.code, stderr.String())
			}
			var lines string
			for _, line := range strings.Split(stdout.String(), "\n") {
				if strings.Contains(line, "Both rules matched") {
					lines += line + "\n"
				}
			}
			if lines != tc.want {
				t.Fatalf("got %q, want %q", lines, tc.want)
			}
			if slices.Contains(tc.args, unlabeled) && (strings.Contains(stdout.String(), "e03") || strings.Contains(stdout.String(), "e04")) {
				t.Fatal("text exposed unlabeled retained IDs")
			}
			for _, secret := range []string{"private-marker", "LedgerExport", "GridReader", "demo-analyst", "/checkout", "rule-a.yml"} {
				if strings.Contains(stdout.String(), secret) {
					t.Fatal("CLI disclosed input data")
				}
			}
		})
	}
	r, raw := command(t, t.Context(), 0, unlabeled, "--rule", base)
	if !slices.Equal(r.Suites[0].Retained, []string{"e03", "e04", "e06"}) || strings.Contains(raw, "Both rules matched") {
		t.Fatal("text filtering changed the machine report")
	}
}

func TestRequiredMatchDisplayLimits(t *testing.T) {
	long := strings.Repeat("x", 95)
	exact := strings.Repeat("é", 47) // 96 UTF-8 bytes with quotes.
	escaped := "ab\"\n\x1b\\"
	for _, tc := range []struct {
		retained []string
		want     string
	}{
		{[]string{"a", "b", "c", "d", "e", "f", "g"}, "7 required events (\"a\", \"b\", \"c\", \"d\", \"e\", +2 more)"},
		{[]string{escaped}, "1 required event (\"ab\\\"\\n\\x1b\\\\\")"},
		{[]string{"a", long, "b"}, "3 required events (\"a\", +2 more)"},
		{[]string{exact, "b"}, "2 required events (\"" + exact + "\", +1 more)"},
		{[]string{strings.Repeat(`"`, 48)}, "1 required event (ID omitted for length)"},
		{[]string{long}, "1 required event (ID omitted for length)"},
		{[]string{long, "b"}, "2 required events (IDs omitted for length)"},
	} {
		var stdout bytes.Buffer
		positive := slices.Clone(tc.retained)
		slices.Reverse(positive)
		printRequired(&stdout, tc.retained, positive)
		if got, want := stdout.String(), "  Both rules matched "+tc.want+".\n"; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestHumanReadableFailure(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Run(t.Context(), []string{"test", "--suite", exportCase, "--variant", "broken"}, &stdout, &stderr); code != 1 ||
		!strings.Contains(stdout.String(), `Missed required event "e06": Failed predicate on ParentImage.`) || stderr.Len() != 0 {
		t.Fatal(code, stdout.String(), stderr.String())
	}
	if Run(t.Context(), []string{"test", "--help"}, &stdout, &stderr) != 0 || !strings.Contains(stdout.String(), "--suite") {
		t.Fatal("help unavailable")
	}
	if Run(t.Context(), []string{"test"}, &stdout, &stderr) != 2 || stderr.Len() == 0 {
		t.Fatal("missing suite not rejected")
	}
}
