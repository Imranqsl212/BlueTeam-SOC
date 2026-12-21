package detect

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/model"
)

const revA = `id: test-rule
title: Local job
logsource:
    product: windows
    category: process_creation
detection:
    export_job:
        Image|endswith: '\LedgerExport.exe'
    condition: export_job
`

var revB = strings.Replace(revA, "    condition:", "        ParentImage|endswith: '\\SheetViewer.exe'\n    condition:", 1)

func parsed(t *testing.T, text string) *Rule {
	t.Helper()
	r, err := Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func proc(id, image, parent string) model.Event {
	attrs := map[string]any{"Image": `C:\Lab\` + image}
	if parent != "" {
		attrs["ParentImage"] = `C:\Lab\` + parent
	}
	return model.Event{ID: id, Kind: "process_start", Product: "windows", Attrs: attrs}
}

func TestMatchSetsAndDebugger(t *testing.T) {
	events := []model.Event{
		{ID: "e01", Kind: "login", Product: "windows"},
		proc("e02", "Scheduler.exe", ""),
		proc("e03", "LedgerExport.exe", "Scheduler.exe"),
		proc("e04", "LedgerExport.exe", "Scheduler.exe"),
		proc("e06", "LedgerExport.exe", "SheetViewer.exe"),
		proc("e05", "SheetViewer.exe", ""),
		{ID: "e07", Kind: "file_create", Product: "windows"},
		{ID: "e08", Kind: "dns_query", Product: "windows"},
	}
	a, b := parsed(t, revA), parsed(t, revB)
	if a.ID != b.ID || len(a.Digest) != 64 || b.Digest == a.Digest || b.Digest != parsed(t, revB).Digest ||
		!slices.Equal(b.Fields(), []string{"Image", "ParentImage"}) {
		t.Fatal("incorrect rule identity, digest, or selection")
	}
	for _, test := range []struct {
		rule *Rule
		want []string
	}{
		{a, []string{"e03", "e04", "e06"}},
		{b, []string{"e06"}},
	} {
		var got []string
		for _, e := range events {
			if test.rule.Eval(e).Match {
				got = append(got, e.ID)
			}
		}
		if !slices.Equal(got, test.want) {
			t.Fatalf("matches %v, want %v", got, test.want)
		}
	}

	for _, tc := range []struct {
		e              model.Event
		match          bool
		parent, reason string
	}{
		{events[2], false, "fail", "Failed predicate"},
		{events[4], true, "pass", "passed"},
		{proc("new", "ledgerEXPORT.EXE", "SHEETviewer.ExE"), true, "pass", "passed"},
		{proc("new", "LedgerExport.exe", ""), false, "missing", "Missing telemetry"},
	} {
		tr := b.Eval(tc.e)
		if tr.Match != tc.match || !strings.Contains(tr.Reason, tc.reason) ||
			len(tr.Predicates) != 2 || tr.Predicates[0].State != "pass" || tr.Predicates[1].State != tc.parent ||
			tr.Predicates[0].Actual != tc.e.Attrs["Image"] || tr.Predicates[1].Expected != `\SheetViewer.exe` {
			t.Errorf("wrong trace for %s: %+v", tc.e.ID, tr)
		}
	}
}

func TestAttributesAndSource(t *testing.T) {
	rule := parsed(t, strings.Replace(revA, `Image|endswith: '\LedgerExport.exe'`, `Name: 'Kilo'
        Name|endswith: 'ilo'`, 1))
	e := model.Event{Kind: "process_start", Product: "Windows", Attrs: map[string]any{"Name": "kILO"}}
	if !rule.Eval(e).Match || !slices.Equal(rule.Fields(), []string{"Name"}) {
		t.Fatal("equality plus suffix failed")
	}
	for _, value := range []any{"longKilo", 100, nil, []string{"kilo"}} {
		e.Attrs["Name"] = value
		if rule.Eval(e).Match {
			t.Errorf("unexpected equality match for %v", value)
		}
	}
	e.Attrs = map[string]any{"name": "Kilo"}
	if tr := rule.Eval(e); tr.Match || tr.Predicates[0].State != "missing" {
		t.Fatalf("field case %v", tr)
	}
	e.Attrs = map[string]any{"Name": "Kilo"}
	for _, s := range [][2]string{{"other", "process_start"}, {"windows", "login"}} {
		e.Product, e.Kind = s[0], s[1]
		if tr := rule.Eval(e); tr.Match || !strings.Contains(tr.Reason, "Source mismatch") || len(tr.Predicates) != 0 {
			t.Fatalf("bad source trace: %v", tr)
		}
	}
	unicodeRule := parsed(t, strings.Replace(revA, `\LedgerExport.exe`, `Kilo`, 1))
	if !unicodeRule.Eval(proc("unicode", "Kilo", "")).Match {
		t.Fatal("Unicode case folding changed suffix boundary")
	}
	if tr := (*Rule)(nil).Eval(e); tr.Match || !strings.Contains(tr.Reason, "unavailable") {
		t.Fatalf("invalid rule trace: %v", tr)
	}
}

func TestRejectUnsupported(t *testing.T) {
	var fields strings.Builder
	for i := 0; i < 17; i++ {
		fmt.Fprintf(&fields, "        Field%d: string\n", i)
	}
	replace := func(before, after string) string { return strings.Replace(revA, before, after, 1) }
	for _, test := range [][2]string{
		{"", "YAML"},
		{"---", "YAML map"},
		{strings.Repeat("x", maxBytes+1), "at most"},
		{revA + "---\n" + revA, "one YAML"},
		{revA + "id: duplicate\n", "duplicate"},
		{revA + "extra: key\n", "unsupported"},
		{replace("test-rule", "null"), "id"},
		{replace("process_creation", "unknown"), "category"},
		{replace("windows", "windows\n    service: sysmon"), "unsupported"},
		{replace("windows", "'*'"), "product"},
		{replace("condition: export_job", "condition: wrong"), "condition"},
		{replace("condition: export_job", "condition: export_job or other"), "condition"},
		{replace("condition:", "other: {Name: value}\n    condition:"), "condition"},
		{replace("    condition:", "        Image|endswith: 'other'\n    condition:"), "duplicate"},
		{replace("    condition:", fields.String()+"    condition:"), "limit"},
		{replace("Image|endswith", "Image|re"), "unsupported modifier"},
		{replace("Image|endswith", "Image|endswith|all"), "unsupported modifier"},
		{replace("Image|endswith", "Image|"), "unsupported modifier"},
		{replace("Image|endswith", "Image*"), "attribute name"},
		{replace("LedgerExport", "Ledger*"), "wildcards"},
		{replace("LedgerExport", "Ledger?"), "wildcards"},
		{replace("LedgerExport", strings.Repeat("x", 1025)), "1024"},
		{replace(`'\LedgerExport.exe'`, "[one, 2]"), "string"},
		{replace(`'\LedgerExport.exe'`, "!!str hello"), "string"},
		{replace(`'\LedgerExport.exe'`, "7"), "string"},
		{replace(`'\LedgerExport.exe'`, "&ref text\n        Other: *ref"), "string"},
		{replace("export_job:", "export_job: &cycle"), "aliases"},
		{replace("export_job:", "export_job: !custom"), "tags"},
		{replace("Image|endswith", "<<"), "key"},
	} {
		rule, err := Parse(test[0])
		if err == nil || rule != nil || !strings.Contains(err.Error(), test[1]) {
			t.Errorf("expected %q, got %v for %.100q", test[1], err, test[0])
		}
	}
}
