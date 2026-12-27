package serviceinput_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceinput"
)

const (
	edgeTime = "2026-03-10T11:00:00.000000001Z"
	edgeRay  = "0123456789abcdef"
)

func TestPrepareCloudflareLogpush(t *testing.T) {
	input := rows(t, "cloudflare")
	raw := strings.Join(input, "\n") + "\n"
	review, preparedRows := prepared(t, "cloudflare", []byte(raw), nil)
	zipped, other := prepared(t, "cloudflare", compressed(t, raw), nil)
	if review.Envelope || review.Gzip || !zipped.Gzip || zipped.ReviewSHA256 == review.ReviewSHA256 ||
		review.Rows != 3 || review.Repeated != 0 || review.Kinds["edge_decision"] != 3 ||
		review.EdgeActions["block"] != 2 || review.EdgeActions["log"] != 1 || !slices.Equal(preparedRows, other) {
		t.Fatal("unexpected compressed or plain Cloudflare review")
	}
	summary, _ := json.Marshal(review)
	b := binding("cloudflare")
	var events []model.Event
	ids := map[string]bool{}
	digest := regexp.MustCompile("^[0-9a-f]{64}$")
	for i, line := range preparedRows {
		var item map[string]any
		if json.Unmarshal([]byte(line), &item) != nil || len(item) != 6 {
			t.Fatal("prepared fields changed")
		}
		id, ok := item["id"].(string)
		if !ok || !digest.MatchString(id) || ids[id] {
			t.Fatal("invalid or repeated prepared ID")
		}
		ids[id] = true
		if rawEvent, err := serviceinput.Normalize(b, []byte(input[i])); err == nil || rawEvent != nil {
			t.Fatal("a raw firewall row was accepted directly")
		}
		e := event(t, b, line)
		events = append(events, e)
		original := cleaned(t, b, line)
		for _, private := range []string{edgeRay, "OMIT", "omit.invalid", "192.0.2.17", "Client", "ZoneName", "RayID", "Metadata"} {
			if strings.Contains(line, private) || bytes.Contains(summary, []byte(private)) || bytes.Contains(original, []byte(private)) {
				t.Fatal("an unapproved field or value left the source")
			}
		}
		ts, source, action, index := edgeTime, "waf", "block", "0"
		if i == 1 {
			ts = "2026-03-10T11:00:00.000000002Z"
		}
		if i == 2 {
			source, action, index = "ratelimit", "log", "1"
		}
		if e.Kind != "edge_decision" || e.TS != ts || e.OriginalTS != ts || len(e.Attrs) != 8 ||
			e.Attrs["edge_source"] != source || e.Attrs["action"] != action ||
			e.Attrs["match_index"] != json.Number(index) || bytes.Contains(original, []byte(id)) {
			t.Fatal("unexpected edge observation or unscoped identity")
		}
		if !serviceinput.Match(e, serviceinput.Filter{Kind: "edge_decision", Action: action, EdgeSource: source}) ||
			serviceinput.Match(e, serviceinput.Filter{EdgeSource: "firewallcustom"}) ||
			serviceinput.Match(e, serviceinput.Filter{Decision: "REJECTED"}) ||
			serviceinput.Match(e, serviceinput.Filter{RequestID: edgeRay}) {
			t.Fatal("edge filters crossed into another category")
		}
	}
	if len(serviceinput.Correlate(events)) != 0 {
		t.Fatal("firewall records became HTTP traffic")
	}
	var requests []model.Event
	for _, format := range []string{"nginx", "app"} {
		requests = append(requests, event(t, binding(format), rows(t, format)[0]))
	}
	pair := serviceinput.Correlate(requests)
	if len(pair) != 1 || pair[0].Confidence != "paired" || !slices.Equal(pair, serviceinput.Correlate(append(events, requests...))) {
		t.Fatal("an edge decision changed an existing request")
	}
	otherScope := b
	otherScope.Service = "other"
	if event(t, otherScope, preparedRows[0]).ID == events[0].ID {
		t.Fatal("identity crossed the service boundary")
	}
	b.TrustedRequestID = true
	if b.Validate() == nil {
		t.Fatal("the edge source accepted trusted request IDs")
	}
	t.Logf("one provider RayID, three separate decisions, %d input bytes, %d prepared bytes, unchanged HTTP count", len(raw), review.Bytes)
}

func TestPrepareCloudflareIdentity(t *testing.T) {
	first := rows(t, "cloudflare")[0]
	normalized := strings.NewReplacer("1773140400000000001", `"2026-03-10T12:00:00.000000001+01:00"`,
		edgeRay, strings.ToUpper(edgeRay), "omit.invalid", "OMIT.INVALID.", "192.0.2.17", "192.0.2.18").Replace(first)
	next := strings.ReplaceAll(first, `"MatchIndex":0`, `"MatchIndex":1`)
	source := strings.ReplaceAll(first, `"waf"`, `"firewallmanaged"`)
	later := strings.ReplaceAll(first, edgeRay, "cccccccccccccccc")
	r, lines := prepared(t, "cloudflare", []byte(strings.Join([]string{first, normalized, next, source, later}, "\r\n")), nil)
	if r.Rows != 5 || r.Repeated != 1 || r.EdgeActions["block"] != 5 || lines[0] != lines[1] {
		t.Fatal("the selected origin, timestamp or chain did not retain replay identity")
	}
	before, a := prepared(t, "cloudflare", []byte(first), nil)
	after, b := prepared(t, "cloudflare", []byte(normalized), nil)
	if !slices.Equal(a, b) || before.ReviewSHA256 == after.ReviewSHA256 {
		t.Fatal("approval was not bound to the original bytes")
	}
	var equivalent []string
	for _, v := range []string{"1773140400", "1773140400000000000", `"2026-03-10T11:00:00Z"`, `"2026-03-10T11:00:00.000Z"`} {
		equivalent = append(equivalent, strings.ReplaceAll(first, "1773140400000000001", v))
	}
	r, lines = prepared(t, "cloudflare", []byte(strings.Join(equivalent, "\n")), nil)
	if r.Repeated != 3 || !strings.Contains(lines[0], `"2026-03-10T11:00:00Z"`) {
		t.Fatal("equivalent provider time formats diverged")
	}
}

func TestPrepareCloudflareRejectsWholeSelection(t *testing.T) {
	f := rows(t, "cloudflare")[0]
	refuse := func(data, refs []byte) {
		t.Helper()
		r, out, err := serviceinput.PrepareExport("cloudflare", data, refs)
		if err == nil || r.Rows != 0 || out != nil || strings.Contains(err.Error(), "OMIT") || strings.Contains(err.Error(), edgeRay) ||
			strings.Contains(err.Error(), "omit.invalid") || strings.Contains(err.Error(), "192.0.2.17") {
			t.Fatal("invalid export produced output or disclosed a source value")
		}
	}
	for _, change := range [][2]string{
		{`"firewall"`, `"http_requests"`}, {`"Kind"`, `"kind"`},
		{`"waf"`, `"unknown"`}, {`"block"`, `"hidden-OMIT"`},
		{`"block"`, `"log"`}, // a conflict with the first decision
		{edgeRay, "1234"}, {edgeRay, edgeRay + "-OMIT"},
		{`"RayID"`, `"RayID":"OMIT","Ra\u0079ID"`},
		{`"MatchIndex":0`, `"MatchIndex":-1`}, {`"MatchIndex":0`, `"MatchIndex":65536`},
		{`"MatchIndex":0`, `"MatchIndex":"0"`}, {`"MatchIndex":0`, `"MatchIndex":0e0`},
		{`"ZoneName":"omit.invalid"`, `"ZoneName":"other.invalid"`},
		{`"ClientRequestHost":"omit.invalid"`, `"ClientRequestHost":"other.invalid"`},
		{`"ClientRequestHost":"omit.invalid"`, `"ClientRequestHost":{"x":1}`},
	} {
		bad := strings.ReplaceAll(f, change[0], change[1])
		if f == bad {
			t.Fatal("fixture no longer tests its negative case")
		}
		refuse([]byte(f+"\n"+bad), nil)
	}
	for _, v := range []string{"0", "1773140400000", "-1738400000", "1773140400.0", "9223372036854775808", "null",
		`"1773140400"`, `"2026-02-29T01:00:00Z"`, `"2026-03-10T11:00:00.0000000001Z"`} {
		refuse([]byte(strings.ReplaceAll(f, "1773140400000000001", v)), nil)
	}
	refuse([]byte(f), []byte(reviewRefs))
	refuse(compressed(t, f+"\n{"), nil)
	refuse(append(compressed(t, f), compressed(t, f)...), nil)
	refuse([]byte(strings.Repeat(f+"\n", 501)), nil)
	refuse([]byte(strings.Repeat(" ", serviceinput.MaxRowBytes)+f), nil)
}

func TestCloudflarePreparedFieldsOnly(t *testing.T) {
	_, lines := prepared(t, "cloudflare", []byte(rows(t, "cloudflare")[0]), nil)
	line := lines[0]
	b := binding("cloudflare")
	if event(t, b, strings.ReplaceAll(line, edgeTime, "0001-01-01T00:00:00.000Z")).TS != "0001-01-01T00:00:00Z" {
		t.Fatal("the first accepted year did not retain UTC time")
	}
	for _, change := range [][2]string{
		{"{", `{"ClientIP":"OMIT",`}, {"{", `{"workspace":"svc-other",`},
		{"{", `{"request_id":"0123456789abcdef0123456789abcdef",`},
		{"{", `{"\u0069d":"OMIT",`}, {"{", `{"ACTION":"allow",`},
		{`"kind":"edge_decision"`, `"kind":"http_request"`},
		{`"id":"`, `"id":"X`}, {`"waf"`, `"unknown"`}, {`"block"`, `"REJECTED"`},
		{edgeTime, "2026-03-10T11:00:00+00:00"}, {`"` + edgeTime + `"`, "1773140400"},
		{edgeTime, "0000-12-31T23:59:59.999Z"}, {edgeTime, "2026-02-29T00:00:00Z"},
		{`"match_index":0`, `"match_index":-0`}, {`"match_index":0`, `"match_index":0.0`},
		{`"match_index":0`, `"match_index":0e0`}, {`"match_index":0`, `"match_index":65536`},
	} {
		bad := strings.ReplaceAll(line, change[0], change[1])
		out, err := serviceinput.Normalize(b, []byte(bad))
		if bad == line || out != nil || err == nil || strings.Contains(err.Error(), "OMIT") {
			t.Fatal("a malformed prepared row passed or leaked a value")
		}
	}
}

func TestCloudflarePreparedSize(t *testing.T) {
	// Exercise 500 different rows with the longest accepted names,
	// nine fractional digits and the largest supported match index.
	var data strings.Builder
	for i := range 500 {
		fmt.Fprintf(&data, `{"Kind":"firewall","RayID":"%016x","Datetime":1773140400000000001,"Source":"apishieldsequencemitigation","Action":"precursorinterstitialpageissuancewithheld","MatchIndex":65535}`+"\n", i+1)
	}
	r, _ := prepared(t, "cloudflare", []byte(data.String()), nil)
	if r.Repeated != 0 || r.Rows != 500 || r.Bytes != 126000 {
		t.Fatalf("unexpected size profile %d records, %d bytes", r.Rows, r.Bytes)
	}
	t.Logf("500 records, longest supported labels, %d prepared bytes", r.Bytes)
}
