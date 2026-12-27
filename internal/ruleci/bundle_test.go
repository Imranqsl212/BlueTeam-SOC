package ruleci

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/bundle"
	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
)

func reviewedFixture(t *testing.T) (string, suite) {
	t.Helper()
	s, err := parse([]byte(read(t, exportCase)))
	if err != nil {
		t.Fatal(err)
	}
	c := bundle.Case{A: s.input.Base, B: s.input.Candidate, Positive: s.input.Positive, Negative: s.input.Negative}
	sum, err := ingest.Read(strings.NewReader(s.events), s.settings, time.Unix(0, 0), func(e model.Event, _ []byte) (string, error) {
		c.Events = append(c.Events, e)
		return "accepted", nil
	})
	if err != nil || sum.Accepted != 8 {
		t.Fatal("could not prepare synthetic case")
	}
	slices.Reverse(c.Events)
	data, err := bundle.Export(c)
	if err != nil {
		t.Fatal("could not export reviewed case")
	}
	return write(t, filepath.Join(t.TempDir(), "private-marker.json"), string(data)), s
}

func caseCommand(t *testing.T, want int, args ...string) (output, string) {
	t.Helper()
	var report output
	var machine string
	for _, format := range []string{"text", "json"} {
		var stdout, stderr bytes.Buffer
		code := Run(t.Context(), append([]string{"test", "--format", format}, args...), &stdout, &stderr)
		if code != want {
			t.Fatalf("%s returned %d, want %d", format, code, want)
		}
		for _, secret := range []string{"private-marker", "private_value", "private_selection", "private_column", "private_product", "LAB-01", "SheetViewer", "LedgerExport", "GridReader", "Scheduler.exe", "demo-analyst", `"expected"`, `"actual"`, `"attrs"`} {
			if strings.Contains(stdout.String(), secret) || strings.Contains(stderr.String(), secret) {
				t.Fatal("case details in command output")
			}
		}
		if format == "json" {
			machine = stdout.String()
			if stderr.Len() != 0 || json.Unmarshal(stdout.Bytes(), &report) != nil || report.Schema != schema || report.Suites == nil {
				t.Fatal("invalid case output")
			}
		}
	}
	return report, machine
}

func TestReviewedCaseAndDraft(t *testing.T) {
	path, s := reviewedFixture(t)
	raw := read(t, path)
	args := []string{"--bundle", path, "--reviewed"}
	first, initial := caseCommand(t, 0, args...)
	if first.Status != "pass" || len(first.Suites) != 1 {
		t.Fatal("case failed")
	}
	result := first.Suites[0]
	if result.Name != "reviewed-case" || result.Total != 8 || result.From != s.input.From || result.To != s.input.To || !slices.Equal(result.Retained, s.input.Positive) || !slices.Equal(result.Removed, s.input.Negative) {
		t.Fatal("portable events, bounds or labels changed")
	}
	dir := t.TempDir()
	draft := write(t, filepath.Join(dir, "private-marker.yml"), strings.Replace(s.broken, "GridReader", "private_value", 1))
	override := append(args, "--rule", draft)
	bad, _ := caseCommand(t, 1, override...)
	if bad.Status != "regression" || len(bad.Suites) != 1 || bad.Suites[0].Snapshot != result.Snapshot ||
		!slices.Equal(bad.Suites[0].Missed, []string{"e06"}) || len(bad.Suites[0].Changes) != 3 || bad.Suites[0].Changes[2].Reason != "Failed predicate on ParentImage." {
		t.Fatal("wrong draft did not explain the required loss")
	}
	write(t, draft, strings.ReplaceAll(s.input.Base, "selection", "private_selection"))
	wide, _ := caseCommand(t, 1, override...)
	if !slices.Equal(wide.Suites[0].Unexpected, s.input.Negative) {
		t.Fatal("negative examples missing")
	}
	for _, wrong := range []string{
		strings.Replace(s.input.Candidate, "ParentImage", "private_column", 1),
		strings.Replace(s.input.Candidate, "product: windows", "product: private_product", 1),
	} {
		write(t, draft, wrong)
		out, _ := caseCommand(t, 2, override...)
		if out.Status != "insufficient_data" {
			t.Fatal("unavailable data passed")
		}
	}
	for _, invalid := range []string{"private-marker", strings.Replace(s.input.Candidate, "id: ", "id: other.", 1), strings.Replace(s.input.Candidate, "endswith", "private_value", 1)} {
		write(t, draft, invalid)
		out, _ := caseCommand(t, 2, override...)
		if out.Status != "error" || len(out.Suites) != 0 {
			t.Fatal("invalid draft passed")
		}
	}
	_, again := caseCommand(t, 0, args...)
	if initial != again || read(t, path) != raw {
		t.Fatal("recovery changed the input or the result")
	}
	old := write(t, filepath.Join(dir, "old.json"), strings.Replace(raw, "event-attrs/2", "event-attrs/1", 1))
	if _, got := caseCommand(t, 0, "--bundle", old, "--reviewed"); got != initial {
		t.Fatal("old mapping changed comparison")
	}
}

func TestBundleSelectionRequiresOneReviewedFile(t *testing.T) {
	path, _ := reviewedFixture(t)
	for _, args := range [][]string{
		{"--reviewed"},
		{"--bundle", path},
		{"--bundle", path, "--reviewed=false"},
		{"--bundle", path, "--bundle", path, "--reviewed"},
		{"--bundle", path, "--reviewed", "--reviewed"},
		{"--bundle", path, "--reviewed", "--suite", exportCase},
		{"--bundle", path, "--reviewed", "--variant", "candidate"},
		{"--bundle", path, "--reviewed", "--variant", "broken"},
		{"--suite", exportCase, "--reviewed"},
		{"--suite", exportCase, "--reviewed=false"},
		{"--suite", path},
		{"--bundle", exportCase, "--reviewed"},
		{"--bundle", t.TempDir(), "--reviewed"},
		{"--bundle", path, "--reviewed", "--rule="},
	} {
		out, _ := caseCommand(t, 2, args...)
		if out.Status != "error" || len(out.Suites) != 0 {
			t.Fatal("unreviewed or ambiguous input escaped")
		}
	}
	dir := t.TempDir()
	raw := read(t, path)
	invalid := filepath.Join(dir, "private-marker.json")
	for _, data := range []string{
		"private-marker",
		strings.Replace(raw, `"version":2`, `"version":1`, 1),
		strings.Replace(raw, "SheetViewer", "private_value", 1),
		strings.Replace(raw, `"schema":1`, `"schema":1,"schema":1`, 1),
		strings.Repeat("a", bundle.MaxBytes+1),
	} {
		write(t, invalid, data)
		out, _ := caseCommand(t, 2, "--bundle", invalid, "--reviewed")
		if out.Status != "error" || len(out.Suites) != 0 {
			t.Fatal("malformed case returned a verdict")
		}
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(dir, "link.json")
		if err := os.Symlink(path, link); err != nil {
			t.Fatal(err)
		}
		caseCommand(t, 2, "--bundle", link, "--reviewed")
	}
}
