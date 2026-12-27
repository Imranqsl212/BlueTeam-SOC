package ruleimpact

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/detect"
	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
	"bluesoc/internal/serviceid"
	"bluesoc/internal/serviceinput"
)

func demo(t testing.TB) Input {
	t.Helper()
	read := func(filename string) string {
		data, err := os.ReadFile("../../testdata/third-export/" + filename)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	settings := ingest.Settings{Workspace: "test-impact", Source: "test-export", Host: "LAB-01", Product: "windows", User: "demo-analyst"}
	in := Input{Workspace: settings.Workspace, Source: settings.Source, Base: read("rule-a.yml"), Candidate: read("rule-b.yml"), Positive: []string{"e06"}, Negative: []string{"e04", "e03"}}
	result, err := ingest.Read(strings.NewReader(read("events.jsonl")), settings, time.Time{}, func(e model.Event, _ []byte) (string, error) {
		in.Events = append(in.Events, e)
		return "accepted", nil
	})
	if err != nil || result.Accepted != 8 {
		t.Fatal(result, err)
	}
	return in
}

func compare(t testing.TB, in Input) Report {
	t.Helper()
	r, err := Compare(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestFrozenComparisonAndFailedDraft(t *testing.T) {
	in := demo(t)
	r := compare(t, in)
	if r.Status != Pass || r.Total != 8 || r.BaseMatches != 3 || r.CandidateMatches != 1 ||
		!slices.Equal(r.Removed, []string{"e03", "e04"}) || !slices.Equal(r.Retained, []string{"e06"}) || len(r.Added) != 0 ||
		len(r.Changes) != 2 || r.Changes[0].After[1].Field != "ParentImage" || r.Changes[0].After[1].State != "fail" || r.Changes[0].Before[0].State != "pass" {
		t.Fatalf("unexpected comparison %+v", r)
	}
	if in.Events[4].ID != "e06" {
		t.Fatal("comparison reordered caller data")
	}
	in.Events[4], in.Events[5] = in.Events[5], in.Events[4]
	ordered, err := json.Marshal(in.Events)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(ordered)) != r.Snapshot {
		t.Fatal("snapshot does not match saved preview")
	}
	if !reflect.DeepEqual(r, compare(t, in)) {
		t.Fatal("changed arrival order changed report")
	}
	in.Candidate = strings.Replace(in.Candidate, "SheetViewer", "GridReader", 1)
	bad := compare(t, in)
	if bad.Status != Regression || !slices.Equal(bad.Missed, []string{"e06"}) || bad.Snapshot != r.Snapshot || bad.CandidateDigest == r.CandidateDigest ||
		bad.CandidateMatches != 0 || len(bad.Changes) != 3 || !strings.Contains(bad.Changes[2].Reason, "ParentImage") {
		t.Fatalf("bad draft did not explain loss: %+v", bad)
	}
	output, _ := json.Marshal(bad)
	if bytes.Contains(output, []byte("SheetViewer")) || bytes.Contains(output, []byte("Scheduler.exe")) {
		t.Fatal("actual event value in report")
	}
	in.Base, in.Candidate = demo(t).Candidate, in.Base
	in.Negative = []string{"e03"}
	wide := compare(t, in)
	if !slices.Equal(wide.Added, []string{"e03", "e04"}) || !slices.Equal(wide.Unexpected, []string{"e03"}) || !strings.Contains(wide.Changes[1].Reason, "ParentImage") {
		t.Fatal("unlabeled addition was treated as a negative or no failed predicate", wide)
	}
}

func TestUnchangedWrongExamplesAreStillExplained(t *testing.T) {
	in := demo(t)
	in.Candidate = in.Base
	in.Positive = []string{"e01"}
	in.Negative = []string{"e06"}
	r := compare(t, in)
	if r.Status != Regression || len(r.Changes) != 2 || r.Changes[0].Kind != "missed" || r.Changes[1].Kind != "unexpected" ||
		len(r.Removed)+len(r.Added) != 0 || len(r.Retained) != 3 {
		t.Fatalf("%+v", r)
	}
}

func TestPagedAndSliceComparisonAreEquivalent(t *testing.T) {
	in := demo(t)
	in.From = "2026-03-10T10:00:10+01:00"
	in.To = "2026-03-10T09:00:40Z"
	want := compare(t, in)
	if want.Status != Pass || want.Total != 4 || want.From != "2026-03-10T09:00:10Z" {
		t.Fatal("bounds must be inclusive", want)
	}
	events := in.Events
	events[4], events[5] = events[5], events[4]
	in.Events = nil
	for page := 1; page <= len(events); page++ {
		c, err := New(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		for entries := range slices.Chunk(events, page) {
			if err := c.Add(entries); err != nil {
				t.Fatal(err)
			}
		}
		got, err := c.Finish()
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("page %d: %+v %v", page, got, err)
		}
		if c.Add(nil) == nil {
			t.Fatal("add accepted after finish")
		}
		if _, err := c.Finish(); err == nil {
			t.Fatal("finish accepted twice")
		}
	}
}

func TestPartialCoverageCannotPass(t *testing.T) {
	for _, tc := range []struct {
		reason string
		change func(*Input)
	}{
		{"expectations_outside_range", func(in *Input) { in.To = "2026-03-10T09:00:39.999999999Z" }},
		{"no_events", func(in *Input) { in.Events = nil }},
		{"retention_gap", func(in *Input) { in.Limitations = []string{"retention_gap"} }},
		{"candidate_source_missing", func(in *Input) { in.Candidate = strings.Replace(in.Candidate, "windows", "other", 1) }},
		{"candidate_field_missing", func(in *Input) { in.Candidate = strings.Replace(in.Candidate, "ParentImage", "OldField", 1) }},
		{"base_field_not_string", func(in *Input) { in.Events[1].Attrs["Image"] = 123 }},
		{"event_limit", func(in *Input) { in.Events = make([]model.Event, MaxEvents+1) }},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			in := demo(t)
			tc.change(&in)
			r := compare(t, in)
			if r.Status != InsufficientData || !slices.Contains(r.Limitations, tc.reason) {
				t.Fatalf("%+v", r)
			}
		})
	}
}

func TestInvalidInputsAndInterruptedPages(t *testing.T) {
	for i, change := range []func(*Input){
		func(in *Input) { in.Workspace = "other" },
		func(in *Input) { in.Source = "other" },
		func(in *Input) { in.Events[1].ID = "e01" },
		func(in *Input) { in.Negative = []string{"e06"} },
		func(in *Input) { in.Candidate = strings.Replace(in.Candidate, "id: ", "id: new.", 1) },
		func(in *Input) { in.From = "2026-03-11T09:00:00Z"; in.To = "2026-03-10T09:00:00Z" },
		func(in *Input) { in.To = "2026-03-11T09:00:00.1234567899Z" },
		func(in *Input) { in.Events[0].TS = "2026-03-11T09:00:00+24:00" },
	} {
		in := demo(t)
		change(&in)
		if got, err := Compare(context.Background(), in); err == nil || got.Status != "" {
			t.Fatalf("invalid case %d succeeded", i)
		}
	}
	in := demo(t)
	in.Candidate = strings.Replace(in.Candidate, "|endswith", "|regex", 1)
	if _, err := Compare(context.Background(), in); !errors.Is(err, detect.ErrUnsupportedModifier) {
		t.Fatal(err)
	}
	in = demo(t)
	rows := in.Events
	in.Events = nil
	for _, cancelled := range []bool{true, false} {
		ctx, cancel := context.WithCancel(context.Background())
		c, err := New(ctx, in)
		if err != nil || c.Add(rows[:5]) != nil {
			cancel()
			t.Fatal(err)
		}
		if cancelled {
			cancel()
		}
		err = c.Add(rows[5:])
		if err == nil || cancelled && !errors.Is(err, context.Canceled) {
			cancel()
			t.Fatal("late or canceled page accepted")
		}
		got, err := c.Finish()
		cancel()
		if err == nil || got.Status != "" || got.Total != 0 {
			t.Fatal("partial result escaped on error")
		}
	}
}

const webBase = `title: Storefront route
id: synthetic-http
logsource:
  product: bluesoc-service
  category: http_request
detection:
  route_check:
    route|startswith: '/cart'
  condition: route_check
`

func TestHTTPObservationsByServiceAndHour(t *testing.T) {
	in := Input{Workspace: "svc-test", Source: serviceid.Source, Base: webBase, Candidate: strings.Replace(webBase, "  condition:", "    method: POST\n  condition:", 1)}
	for i, service := range []string{"store", "store", "ledger", "store"} {
		b := serviceinput.Binding{Workspace: in.Workspace, Service: service, Environment: "practice", Source: "web", Host: "local", Format: "nginx", Routes: []string{"/cart"}}
		method := []string{"POST", "GET", "GET", "GET"}[i]
		hour := []int{12, 12, 12, 13}[i]
		raw, err := serviceinput.Normalize(b, []byte(fmt.Sprintf(`{"id":"order-%d","ts":"2026-04-05T%02d:00:00Z","method":"%s","route":"/cart","status":503,"request_time":0.017}`, i, hour, method)))
		if err != nil {
			t.Fatal(err)
		}
		result, err := ingest.Read(bytes.NewReader(raw), ingest.Settings{Workspace: in.Workspace, Source: in.Source}, time.Time{}, func(e model.Event, _ []byte) (string, error) {
			in.Events = append(in.Events, e)
			return "accepted", nil
		})
		if err != nil || result.Accepted != 1 {
			t.Fatal(err, result)
		}
	}
	in.Positive = []string{in.Events[0].ID}
	r := compare(t, in)
	if r.Status != Pass || r.Total != 4 || len(r.Buckets) != 3 || !slices.Contains(r.Buckets, Bucket{"store", "2026-04-05T12:00:00Z", 2, 1}) || len(r.Removed) != 3 {
		t.Fatalf("%+v", r)
	}
	slices.Reverse(in.Events)
	if !reflect.DeepEqual(compare(t, in), r) {
		t.Fatal("time tie changed result")
	}
	in.Candidate = strings.Replace(in.Candidate, "method: POST", "http_status_class: '5xx'", 1)
	if got := compare(t, in); got.Status != Pass || got.CandidateMatches != 4 {
		t.Fatal("virtual source field treated as missing", got)
	}
	in.Candidate = strings.Replace(in.Candidate, "http_status_class: '5xx'", "status: '503'", 1)
	if got := compare(t, in); got.Status != InsufficientData || !slices.Contains(got.Limitations, "candidate_field_not_string") {
		t.Fatal(got)
	}
}

func TestHTTPReaderCoverageIsIndependentForEachRevision(t *testing.T) {
	const when = "2026-01-02T03:04:05Z"
	web := func(reader string) model.Event {
		return model.Event{
			Workspace: "svc-test", Source: serviceid.Source, Product: "bluesoc-service",
			TS: when, ID: reader, Kind: "http_request",
			Attrs: map[string]any{"reader": reader + "/1", "status": 200, "method": "GET", "route": "/cart"},
		}
	}
	rule := func(criterion string) string {
		return strings.Replace(webBase, "route|startswith: '/cart'", criterion+"\n    http_status_class: 5xx", 1)
	}
	edge, backend := web("nginx"), web("app")
	in := Input{Workspace: edge.Workspace, Base: rule("reader: nginx/1"), Candidate: rule("reader: app/1"), Events: []model.Event{edge}}
	if r := compare(t, in); r.Status != InsufficientData || !slices.Equal(r.Limitations, []string{"candidate_reader_missing"}) {
		t.Fatal("an absent draft reader looked like zero matches", r)
	}
	in.Events = []model.Event{backend}
	if r := compare(t, in); r.Status != InsufficientData || !slices.Equal(r.Limitations, []string{"base_reader_missing"}) {
		t.Fatal("the application supplied coverage for the proxy", r)
	}
	in.Candidate = rule("reader|startswith: [other, ngin]")
	in.Events = []model.Event{edge}
	if r := compare(t, in); r.Status != Pass || r.BaseMatches != 0 || r.CandidateMatches != 0 || r.Total != 1 {
		t.Fatal("an observed reader with no 5xx responses is sufficient", r)
	}
	in.Events = append(in.Events, backend)
	delete(edge.Attrs, "status")
	if r := compare(t, in); r.Status != InsufficientData || !slices.Equal(r.Limitations, []string{"base_field_missing", "candidate_field_missing"}) {
		t.Fatal("status from a different reader filled a gap in the selected reader", r)
	}
	// On ordinary non-service events reader is a normal attribute.
	in.Base = strings.Replace(in.Base, "bluesoc-service", "sample", 1)
	in.Candidate = strings.Replace(in.Candidate, "bluesoc-service", "sample", 1)
	for i := range in.Events {
		in.Events[i].Product = "sample"
		in.Events[i].Attrs["reader"] = "different/1"
		in.Events[i].Attrs["http_status_class"] = "5xx"
	}
	if r := compare(t, in); r.Status != Pass || r.BaseMatches != 0 || r.CandidateMatches != 0 {
		t.Fatal("reader has no special meaning outside normalized service HTTP", r)
	}
}

func TestHTTPSourceIDCoverage(t *testing.T) {
	web := func(id, reader string) model.Event {
		return model.Event{
			Workspace: "svc-test", Source: serviceid.Source, Product: "bluesoc-service",
			TS: "2026-01-02T03:04:05Z", ID: id, Kind: "http_request",
			Attrs: map[string]any{"reader": reader, "source_id": id, "status": 200},
		}
	}
	rule := func(selector string) string {
		return strings.Replace(webBase, "route|startswith: '/cart'", selector+"\n    http_status_class: 5xx", 1)
	}
	edge, app := web("edge-east", "nginx/1"), web("worker-west", "app/1")
	in := Input{
		Workspace: edge.Workspace, Events: []model.Event{edge, app},
		Base: rule("source_id: edge-east"), Candidate: rule("reader: nginx/1\n    source_id: worker-west"),
	}
	if r := compare(t, in); r.Status != InsufficientData || !slices.Equal(r.Limitations, []string{"candidate_source_id_missing"}) {
		t.Fatal("separate records satisfied the draft reader and source ID", r)
	}
	in.Base = rule("source_id: edge-west")
	in.Candidate = rule("source_id|endswith: [other, EAST]\n    reader|startswith: [other, ngin]")
	if r := compare(t, in); r.Status != InsufficientData || !slices.Equal(r.Limitations, []string{"base_source_id_missing"}) {
		t.Fatal("an unobserved source without a reader restriction looked covered", r)
	}
	in.Base = rule("source_id: worker-west")
	if r := compare(t, in); r.Status != Pass || r.Total != 2 || r.BaseMatches != 0 || r.CandidateMatches != 0 {
		t.Fatal("one observed alternative per selector should prove a zero-match result", r)
	}
	delete(edge.Attrs, "status")
	in.Candidate = rule("source_id: edge-east")
	if r := compare(t, in); r.Status != InsufficientData || !slices.Equal(r.Limitations, []string{"candidate_field_missing"}) {
		t.Fatal("another source supplied the selected source's status", r)
	}
	for i := range in.Events {
		in.Events[i].Product = "sample"
		in.Events[i].Attrs["http_status_class"] = "5xx"
	}
	in.Base = strings.Replace(rule("source_id: absent"), "bluesoc-service", "sample", 1)
	in.Candidate = in.Base
	if r := compare(t, in); r.Status != Pass || r.BaseMatches != 0 || r.CandidateMatches != 0 {
		t.Fatal("source_id has no special meaning outside normalized service HTTP", r)
	}
}

func TestBoundedReport(t *testing.T) {
	in := demo(t)
	rows := in.Events
	in.Events = nil
	c, err := New(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	c.remaining = len(`"e06"`) + 1
	if err := c.Add(rows[4:5]); err != nil {
		t.Fatal(err)
	}
	next := rows[4]
	next.ID = "e07"
	if err := c.Add([]model.Event{next}); err != nil {
		t.Fatal(err)
	}
	r, err := c.Finish()
	if err != nil || r.Status != InsufficientData || !slices.Contains(r.Limitations, "detail_limit") || r.CandidateMatches != 2 || len(r.Retained) != 1 {
		t.Fatal(r, err)
	}
}

// Exercise both scales without persisting records or bypassing any storage
// limit. This benchmarks only the comparison, not ingestion or UI latency.
func BenchmarkComparison(b *testing.B) {
	for _, size := range []int{10_000, 100_000} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			in := demo(b)
			rows := make([]model.Event, 256)
			for i := range rows {
				rows[i] = in.Events[1]
				if i == 0 {
					rows[i] = in.Events[4]
				}
			}
			in.Events, in.Positive, in.Negative = nil, nil, nil
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				c, err := New(context.Background(), in)
				if err != nil {
					b.Fatal(err)
				}
				for start := 0; start < size; start += len(rows) {
					page := rows[:min(len(rows), size-start)]
					for j := range page {
						page[j].ID = strconv.Itoa(1_000_000 + start + j)
						page[j].TS = "2026-05-02T12:00:00Z"
					}
					if err := c.Add(page); err != nil {
						b.Fatal(err)
					}
				}
				report, err := c.Finish()
				if err != nil || report.Status != Pass || report.Total != size || report.CandidateMatches != (size+255)/256 {
					b.Fatalf("comparison incomplete at %d: %v", size, err)
				}
			}
		})
	}
}
