package detect

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
	"bluesoc/internal/readers"
)

const listRule = `id: training-observer
title: Training observer
tags:
  - attack.t1059.001
  - ATTACK.T1059
  - attack.T1059.001
logsource: {product: windows, category: process_creation}
detection:
  watched:
    Image|startswith: ['Z:\Lab\', 'C:\\Lab\\']
    Image|contains: ['[a]+.x', 'Kite', 'ite']
    Image|endswith:
      - '.exe'
      - '.bin'
    ParentImage: ['C:\Lab\Loader.exe', 'C:\Lab\Scheduler.exe']
  condition: watched
`

func TestListRuleTrace(t *testing.T) {
	r := parsed(t, listRule)
	if !slices.Equal(r.Techniques, []string{"T1059.001", "T1059"}) ||
		!slices.Equal(r.Fields(), []string{"Image", "ParentImage"}) {
		t.Fatalf("unexpected references %v or fields %v", r.Techniques, r.Fields())
	}
	e := proc("event", "KITE.bin", "loader.EXE")
	trace := r.Eval(e)
	if !trace.Match || len(trace.Predicates) != 4 {
		t.Fatalf("expected a match for all four predicates, got %+v", trace)
	}
	for i, index := range []int{1, 1, 1, 0} {
		p := trace.Predicates[i]
		var choices []string
		if err := json.Unmarshal([]byte(p.Expected), &choices); err != nil || p.MatchedIndex == nil ||
			*p.MatchedIndex != index || p.State != "pass" || p.Actual != e.Attrs[p.Field] ||
			choices[index] != []string{`C:\Lab\`, "Kite", ".bin", `C:\Lab\Loader.exe`}[i] {
			t.Fatalf("predicate %d cannot be replayed: %+v", i, p)
		}
	}
	*trace.Predicates[0].MatchedIndex = 99
	if next := r.Eval(e); *next.Predicates[0].MatchedIndex != 1 {
		t.Fatal("a caller changed a later trace")
	}
	// Even when the first predicate fails, evaluate the remaining criteria.
	e.Attrs = map[string]any{"Image": `D:\C:\Lab\aaaaXx.bin`}
	trace = r.Eval(e)
	if trace.Match || !strings.Contains(trace.Reason, "ParentImage") || !strings.Contains(trace.Reason, "Image") {
		t.Fatalf("partial match was accepted or unexplained: %+v", trace)
	}
	for i, state := range []string{"fail", "fail", "pass", "missing"} {
		p := trace.Predicates[i]
		if p.State != state || (state != "pass" && *p.MatchedIndex != -1) {
			t.Fatalf("incorrect list trace %d: %+v", i, p)
		}
	}
	e.Attrs["ParentImage"] = []string{"loader.exe"}
	if tr := r.Eval(e); tr.Match || tr.Predicates[3].State != "fail" || !strings.Contains(tr.Reason, "expected string") {
		t.Fatal("a non-string field was treated as a list of choices")
	}
	if !r.Eval(proc("event", "Run[A]+.X.exe", "loader.exe")).Match {
		t.Fatal("contains must treat regex metacharacters as literal text")
	}
}

func TestScalarModifiersAndLegacyTrace(t *testing.T) {
	r := parsed(t, strings.Replace(revA, `Image|endswith: '\LedgerExport.exe'`, `Image|startswith: 'k'
        Image|contains: 'a.b'`, 1))
	e := model.Event{Kind: "process_start", Product: "windows"}
	for _, tc := range []struct {
		value string
		match bool
	}{{"Ka.B!", true}, {"prefix-Ka.b", false}, {"Kaxb", false}, {"", false}} {
		e.Attrs = map[string]any{"Image": tc.value}
		if tr := r.Eval(e); tr.Match != tc.match {
			t.Errorf("unexpected scalar match for %q: %+v", tc.value, tr)
		}
	}
	old := parsed(t, revA)
	trace := old.Eval(proc("event", "LedgerExport.exe", ""))
	b, err := json.Marshal(trace.Predicates[0])
	if err != nil || len(old.Techniques) != 0 || string(b) != `{"field":"Image","op":"endswith","expected":"\\LedgerExport.exe","actual":"C:\\Lab\\LedgerExport.exe","state":"pass"}` {
		t.Fatalf("legacy trace changed: %s, %v", b, err)
	}
}

func TestRuleExtensionRejections(t *testing.T) {
	selection := func(v string) string { return strings.Replace(revA, `'\LedgerExport.exe'`, v, 1) }
	for _, tc := range []struct {
		text  string
		cause error
	}{
		{strings.Replace(revA, "process_creation", "unmapped", 1), ErrUnsupportedCategory},
		{strings.Replace(revA, "endswith", "contains|all", 1), ErrUnsupportedModifier},
		{strings.Replace(revA, "endswith", "regex", 1), ErrUnsupportedModifier},
		{strings.Replace(revA, "condition: export_job", "condition: 1 of them", 1), ErrUnsupportedCondition},
		{selection("[valid, 'inv?lid']"), ErrInvalidValue},
		{selection("[]"), ErrInvalidValue},
		{selection("[empty, '  ']"), ErrInvalidValue},
		{selection("[word, true]"), ErrInvalidValue},
		{selection("[word, null]"), ErrInvalidValue},
		{selection("[word, [nested]]"), ErrInvalidValue},
		{selection("[word, {a: b}]"), ErrInvalidValue},
		{selection("&a [word]"), ErrInvalidValue},
		{selection("!!seq [word]"), ErrInvalidValue},
		{selection("[&x one, *x]"), ErrInvalidValue},
		{selection("[" + strings.Repeat("one,", maxListItems) + "two]"), ErrInvalidValue},
		{selection("[one," + strings.Repeat("x", 1025) + "]"), ErrInvalidValue},
	} {
		if r, err := Parse(tc.text); r != nil || !errors.Is(err, tc.cause) {
			t.Errorf("expected %v, got %v for %.190q", tc.cause, err, tc.text)
		}
	}
	for _, tags := range []string{
		"attack.t1059", "[]", "[attack.t1059, attack.execution]", "[attack.t059]", "[attack.t1059.1]",
		"[attack.t1059.001.002]", "[notattack.t1059]", "[attack.t1059, 7]", "[!!str attack.t1059]",
		"&ids [attack.t1059]", "[" + strings.Repeat("attack.t1059,", maxListItems) + "attack.t1059.001]",
	} {
		if r, err := Parse(revA + "tags: " + tags + "\n"); r != nil || !errors.Is(err, ErrUnsupportedTag) {
			t.Errorf("expected an unsupported tag error for %.80q, got %v", tags, err)
		}
	}
	parsed(t, selection("["+strings.Repeat("one,", maxListItems-1)+"two]"))
}

func TestNormalizedCategories(t *testing.T) {
	for _, tc := range []struct{ category, kind string }{
		{"process_creation", "process_start"}, {"process_termination", "process_exit"},
		{"process_observed", "process_observed"}, {"network_connection", "network_connection"},
		{"network_alert", "network_alert"}, {"dns_query", "dns_query"},
		{"authentication", "login"}, {"login", "login"}, {"cloud_management", "cloud_management"},
		{"file_event", "file_create"}, {"file_create", "file_create"},
		{"file_integrity_change", "file_integrity_change"}, {"file_integrity_error", "file_integrity_error"},
		{"file_integrity_observation", "file_integrity_observation"}, {"service_change", "service_change"},
		{"security_event", "security_event"},
	} {
		r := parsed(t, strings.Replace(revA, "process_creation", tc.category, 1))
		e := proc("sample", "LedgerExport.exe", "")
		e.Kind = tc.kind
		if r.EventKind() != tc.kind || !r.Eval(e).Match {
			t.Errorf("category %s did not select %s", tc.category, tc.kind)
		}
		for _, wrong := range []model.Event{
			{Kind: tc.kind, Product: "other", Attrs: e.Attrs},
			{Kind: "other", Product: e.Product, Attrs: e.Attrs},
		} {
			if tr := r.Eval(wrong); tr.Match || len(tr.Predicates) != 0 || !strings.Contains(tr.Reason, "Source mismatch") {
				t.Errorf("category %s leaked across sources: %+v", tc.category, tr)
			}
		}
	}
}

func normalizedRows(t *testing.T, format, rows string, count int) []model.Event {
	t.Helper()
	batch, err := readers.Convert(format, rows)
	if err != nil {
		t.Fatal(err)
	}
	var events []model.Event
	summary, err := ingest.Read(strings.NewReader(batch), ingest.Settings{Workspace: "training", Source: "lab"}, time.Unix(0, 0), func(e model.Event, _ []byte) (string, error) {
		events = append(events, e)
		return "accepted", nil
	})
	if err != nil || summary.Accepted != count {
		t.Fatalf("normalization failed: %+v, %v", summary, err)
	}
	return events
}

func TestRuleReaderMappings(t *testing.T) {
	for _, tc := range []struct{ format, product, category, predicate, record string }{
		{"zeek", "zeek", "network_connection", "dst_ip|startswith: '198.51.100.'",
			`{"ts":1773133240.1,"uid":"CExample","proto":"tcp","conn_state":"SF","id.orig_h":"192.0.2.2","id.resp_h":"198.51.100.8","id.orig_p":12555,"id.resp_p":443}`},
		{"suricata", "suricata", "network_alert", "signature|contains: ['example', 'training']",
			`{"timestamp":"2026-01-01T00:00:00Z","event_type":"alert","flow_id":22,"proto":"tcp","src_ip":"192.0.2.2","dest_ip":"198.51.100.8","src_port":12555,"dest_port":443,"alert":{"signature_id":42,"signature":"Training signature","severity":1,"action":"allowed"}}`},
		{"cloudtrail", "aws", "cloud_management", "event_name: [GetTrainingReport, ListTrainingReports]",
			`{"eventID":"01bb4231-2cee-4183-98a7-e1bbe5ea5eda","eventTime":"2026-01-01T00:00:00Z","eventCategory":"Management","eventSource":"reports.invalid","eventName":"ListTrainingReports","awsRegion":"training-west","userIdentity":{"type":"Role"}}`},
	} {
		t.Run(tc.format, func(t *testing.T) {
			t.Parallel()
			e := normalizedRows(t, tc.format, tc.record, 1)[0]
			r := parsed(t, fmt.Sprintf("title: Reader sample\nid: example\nlogsource: {product: %s, category: %s}\ndetection:\n  sample:\n    %s\n  condition: sample\n", tc.product, tc.category, tc.predicate))
			if trace := r.Eval(e); !trace.Match {
				t.Fatalf("rule missed a normalized %s event: %+v", tc.format, trace)
			}
		})
	}
}

func TestConvertedEndpointRuleCorrelation(t *testing.T) {
	// Synthetic schema-1 records go through the same readers as a Fleet batch.
	var rows strings.Builder
	for i, result := range []string{"failure", "success", "failure"} {
		fmt.Fprintf(&rows, `{"schema":1,"sequence":%d,"device_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","host_alias":"training-unit","observed_unix_ms":%d,"kind":"login","service":"sshd","result":%q,"src_ip":"192.0.2.43"}`+"\n", i+1, 1773133240000+i*1000, result)
	}
	events := normalizedRows(t, "endpoint", rows.String(), 3)
	r := parsed(t, `title: Failed training logins
id: example-auth
tags: [attack.t1110]
logsource: {product: bluesoc-endpoint, category: authentication}
detection:
  lab:
    src_ip|startswith: ['192.0.2.', '198.51.100.']
    service|contains: 'ssh'
    result: [failure]
  condition: lab
`)
	evaluator, err := NewIncrementalEvaluator(r, IncrementalConfig{Correlation: &WindowCorrelation{
		Threshold: 2, Window: time.Minute, GroupBy: []string{"host"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	r.Techniques[0] = "changed"
	if evaluator.rule.Techniques[0] != "T1110" {
		t.Fatal("incremental evaluator failed to snapshot declared references")
	}
	first := evaluateIncremental(t, evaluator, events[0])
	good := evaluateIncremental(t, evaluator, events[1])
	last := evaluateIncremental(t, evaluator, events[2])
	if !first.Trace.Match || first.Alert != nil || good.Trace.Match || good.Alert != nil ||
		last.Alert == nil || !slices.Equal(last.Alert.EvidenceIDs, []string{events[0].ID, events[2].ID}) {
		t.Fatalf("unexpected normalized correlation: %+v, %+v, %+v", first, good, last)
	}
	if duplicate := evaluateIncremental(t, evaluator, events[2]); !duplicate.Duplicate || duplicate.Alert != nil {
		t.Fatal("replaying a matched record emitted another alert")
	}
}
