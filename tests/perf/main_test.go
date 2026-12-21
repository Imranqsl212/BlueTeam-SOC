package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bluesoc/internal/app"
)

func TestGenerator(t *testing.T) {
	a := generate(0, 42)
	b := generate(batchLimit, 42)
	if a != generate(0, 42) || a == b || strings.Count(a, "\n") != 42 || strings.Count(a, "LedgerExport.exe") != 5 || strings.Count(a, "SheetViewer.exe") != 3 {
		t.Fatal("unexpected generator output")
	}
}

func TestSmoke(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join("../../testdata/third-export", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	r := result{Events: 41}
	if err := measure(&r, app.Seed{Data: read("events.jsonl"), A: read("rule-a.yml"), B: read("rule-b.yml")}); err != nil {
		t.Fatal(err)
	}
	if r.Accepted != 41 || r.Duplicates != 41 || r.AlertsA != 5 || r.MatchesB != 3 || r.Queries != samples || r.Workspaces != 1 || r.DatabaseBytes <= 0 {
		t.Fatalf("unexpected result %+v", r)
	}
}
