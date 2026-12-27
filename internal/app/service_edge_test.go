package app

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/ingest"
	"bluesoc/internal/serviceinput"
	samples "bluesoc/tests/serviceinput"
)

const decisionSource = "services/shop/sources/cloudflare"

func decisionPage(t *testing.T, at time.Time) (string, string) {
	t.Helper()
	row := func(delta int64, idx int, product, action string) string {
		return fmt.Sprintf(`{"Kind":"firewall","Datetime":%d,"Source":%q,"Action":%q,"MatchIndex":%d,"RayID":"0123456789abcdef","ClientIP":"192.0.2.17","ClientRequestHost":"omit.invalid","Metadata":{"sample":"OMIT"}}`, at.UnixNano()+delta, product, action, idx)
	}
	raw := row(0, 0, "waf", "block") + "\n" + row(1, 0, "waf", "block") + "\n" + row(0, 1, "ratelimit", "log") + "\n"
	review, page, err := serviceinput.PrepareExport("cloudflare", []byte(raw), nil)
	if err != nil || review.Rows != 3 {
		t.Fatal("cannot prepare synthetic decisions", review, err)
	}
	return raw, string(page)
}

func TestServiceEdgeDecisionsRemainSeparate(t *testing.T) {
	const w = serviceTestSpace
	f := serviceFixture(t)
	f.setup(w, "cloudflare", "app", "nginx")
	f.setup("svc-other", "cloudflare")
	f.setup("svc-without", "app")
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Second + time.Nanosecond)
	raw, page := decisionPage(t, at)
	var responses strings.Builder
	put := func(data string, accepted, duplicate, conflict, invalid int) {
		t.Helper()
		var summary ingest.Summary
		responses.WriteString(f.call(w, decisionSource+"/import", obj{"data": data}, 200, &summary))
		if summary.Accepted != accepted || summary.Duplicates != duplicate || summary.Conflicts != conflict || summary.Invalid != invalid {
			t.Fatalf("import totals %+v", summary)
		}
	}
	put(raw, 0, 0, 0, 3)
	put(strings.Replace(strings.Split(page, "\n")[0], "}", `,"ClientIP":"192.0.2.17"}`, 1), 0, 0, 0, 1)
	put(page, 3, 0, 0, 0)
	put(page, 0, 3, 0, 0)
	put(strings.Replace(page, `"block"`, `"allow"`, 1), 0, 2, 1, 0)
	rows, err := f.s.DB.Query("SELECT e.data, o.raw FROM events e JOIN originals o USING(w,id) WHERE w=?", w)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var data, original string
		if err := rows.Scan(&data, &original); err != nil {
			t.Fatal(err)
		}
		responses.WriteString(data + original)
		count++
	}
	if err := rows.Err(); err != nil || count != 3 {
		t.Fatal("stored decisions", count, err)
	}
	testPage := func(space, q string, n int) {
		t.Helper()
		var got servicePage
		responses.WriteString(f.call(space, "services/shop/events?"+q, nil, 200, &got))
		if len(got.Events) != n || got.Next != "" {
			t.Fatal(q, len(got.Events))
		}
		for _, e := range got.Events {
			if e.Kind != "edge_decision" || e.Attrs["request_id"] != nil || e.Attrs["reader"] != "cloudflare/1" {
				t.Fatal("unexpected event type or correlation")
			}
		}
	}
	testPage(w, "kind=edge_decision&action=block", 2)
	testPage(w, "edge_source=waf", 2)
	testPage(w, "edge_source=ratelimit&action=log", 1)
	testPage(w, "source_id=cloudflare&action=allow", 0)
	testPage(w, "edge_source=waf&to="+serviceStamp(at), 1)
	testPage(w, "kind=edge_decision&from="+serviceStamp(at)+"&to="+serviceStamp(at), 2)
	testPage(w, "kind=edge_decision&from="+serviceStamp(at.Add(time.Nanosecond)), 1)
	testPage("svc-other", "edge_source=waf", 0)
	f.call(w, "services/shop/events?edge_source=unsupported", nil, 400, nil)
	for _, marker := range []string{"0123456789abcdef", "192.0.2.17", "omit.invalid", "OMIT", "Metadata", "ClientIP", "RayID"} {
		if strings.Contains(responses.String(), marker) {
			t.Fatal("raw export data was retained or echoed")
		}
	}
	var summary serviceDetail
	f.call(w, "services/shop", nil, 200, &summary)
	if summary.Traffic.Requests != 0 || len(summary.Cases) != 0 || summary.Edge == nil || summary.Edge.Decisions != 3 ||
		summary.Edge.BySource["ratelimit"] != 1 || summary.Edge.ByAction["block"] != 2 {
		t.Fatal("provider decisions affected service results", summary.Edge)
	}
	f.importSamples(w, "shop", samples.Control(at), "app", "nginx")
	f.call(w, decisionSource+"/revoke", obj{}, 200, nil)
	f.call(w, decisionSource+"/import", obj{"data": page}, 400, nil)
	var report serviceReport
	contents := f.call(w, shopReport, nil, 200, &report)
	if report.Traffic.Requests != 20 || report.Traffic.Paired != 20 || report.OpenCases != 0 || report.Operation != nil ||
		report.Edge == nil || report.Edge.Decisions != 3 || report.Edge.BySource["waf"] != 2 || report.Edge.ByAction["log"] != 1 ||
		!slices.Contains(report.Codes, "edge_import") || strings.Contains(contents, "0123456789abcdef") {
		t.Fatal("incorrect retained provider coverage", report.Edge, report.Traffic, report.Codes)
	}
	var other, without serviceReport
	f.call("svc-other", shopReport, nil, 200, &other)
	f.call("svc-without", shopReport, nil, 200, &without)
	if other.Edge == nil || other.Edge.Decisions != 0 || without.Edge != nil || slices.Contains(without.Codes, "edge_import") {
		t.Fatal("service coverage scope")
	}
	tx, err := f.s.DB.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, tc := range []struct {
		until time.Time
		want  int
	}{{at, 0}, {at.Add(1), 2}, {at.Add(2), 3}, {at.Add(time.Minute + 1), 1}, {at.Add(time.Minute + 2), 0}} {
		detail, err := f.s.serviceDetail(t.Context(), tx, w, "shop", 1, tc.until)
		if err != nil || detail.Edge == nil || detail.Edge.Decisions != tc.want {
			t.Fatal(tc, err, detail.Edge)
		}
	}
}

func TestServiceEdgeImportOnly(t *testing.T) {
	f := serviceFixture(t)
	const w = serviceTestSpace
	f.setup(w)
	binding := fileBinding{Workspace: w, Service: "shop", Environment: "production", Source: "firewall", Resource: "cdn", Format: "cloudflare", Path: filepath.Join(t.TempDir(), "file.jsonl")}
	cfg := serviceConfig{Workspaces: []string{w}, Inputs: []fileBinding{binding}}
	if cfg.validate(false) == nil {
		t.Fatal("unexpected live provider binding")
	}
	def := sourceDefinition{ID: "firewall", Resource: "cdn", Format: "cloudflare", Mode: "live"}
	for _, mode := range []string{"live", "", "pull", "import"} {
		def.Mode = mode
		def.TrustedRequestID = mode == "import"
		f.call(w, "services/shop/sources", def, 400, nil)
	}
	def.TrustedRequestID = false
	f.call(w, "services/shop/sources", def, 200, nil)
}

func TestServiceEdgeTeamImportAndWithdrawal(t *testing.T) {
	env := serviceReviewFixture(t)
	_, page := decisionPage(t, time.Now().Add(-time.Second))
	body := obj{"data": page}
	def := sourceDefinition{ID: "cloudflare", Format: "cloudflare", Mode: "import", Resource: "cdn"}
	env.request("viewer", "services/shop/sources", def, 403)
	env.request("operator", "services/shop/sources", def, 200)
	env.request("viewer", decisionSource+"/import", body, 403)
	for i := range 2 {
		var sum ingest.Summary
		projectionCheck(t, json.Unmarshal(env.request("operator", decisionSource+"/import", body, 200), &sum))
		if sum.Accepted != 3*(1-i) || sum.Duplicates != 3*i {
			t.Fatal(sum)
		}
	}
	env.grant("revoked")
	env.request("operator", decisionSource+"/import", body, 403)
	env.request("owner", decisionSource+"/revoke", obj{}, 200)
	env.request("owner", decisionSource+"/import", body, 400)
	var report serviceReport
	projectionCheck(t, json.Unmarshal(env.request("viewer", shopReport, nil, 200), &report))
	if report.Edge == nil || report.Edge.Decisions != 3 || report.Traffic.Requests != 0 || report.Operation != nil {
		t.Fatal("retained provider scope", report.Edge)
	}
}
func TestServiceEdgeIndexUpgradeKeepsServiceAndSourceBounds(t *testing.T) {
	const w = serviceTestSpace
	f := serviceFixture(t)
	f.setup(w, "cloudflare")
	f.setup("svc-peer", "cloudflare")
	def := shopDefinition()
	def.ID, def.Domain = "other", "other.test"
	f.call(w, "services", def, 200, nil)
	f.call(w, "services/other/sources", sourceDefinition{ID: "cloudflare", Format: "cloudflare", Mode: "import", Resource: "peer"}, 200, nil)
	f.call(w, "services/shop/sources", sourceDefinition{ID: "second", Format: "cloudflare", Mode: "import", Resource: "peer"}, 200, nil)
	// Exercise registration on a pre-index database with retained history.
	if _, err := f.s.DB.Exec("DROP INDEX service_edge_counts"); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	_, page := decisionPage(t, at)
	for _, p := range []struct{ workspace, service, reader string }{
		{w, "shop", "cloudflare"}, {w, "shop", "second"}, {w, "other", "cloudflare"}, {"svc-peer", "shop", "cloudflare"},
	} {
		var sum ingest.Summary
		f.call(p.workspace, "services/"+p.service+"/sources/"+p.reader+"/import", obj{"data": page}, 200, &sum)
		if sum.Accepted != 3 {
			t.Fatal(p, sum)
		}
	}
	f.call(w, decisionSource+"/revoke", obj{}, 200, nil)
	for range 2 {
		if err := f.s.ConfigureServices(t.Context(), "", "lite", false, nil); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := f.s.DB.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	item, err := f.s.serviceItemBase(t.Context(), tx, w, "shop")
	if err != nil || len(item.Sources) != 2 {
		t.Fatal("service sources", err)
	}
	for _, tc := range []struct {
		n    int
		end  time.Time
		want int
	}{{2, at, 4}, {2, at.Add(1), 6}, {1, at.Add(1), 3}, {1, at, 2}} {
		scoped := item
		scoped.Sources = item.Sources[:tc.n]
		summary, err := serviceEdgeWindow(t.Context(), tx, w, scoped, serviceStamp(at), serviceStamp(tc.end))
		if err != nil || summary == nil || summary.Decisions != tc.want {
			t.Fatal(tc, summary, err)
		}
	}
	rows, err := tx.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+serviceEdgeCounts, w, "shop", encode([]string{"cloudflare", "second"}), serviceStamp(at), serviceStamp(at.Add(1)))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var i, j, k int
		var step string
		if err = rows.Scan(&i, &j, &k, &step); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, step)
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(plan, func(s string) bool {
		return strings.Contains(s, "SEARCH events") && strings.Contains(s, "service_edge_counts") && strings.Contains(s, "ts>? AND ts<?")
	}) {
		t.Fatal("unbounded decision search", plan)
	}
	// EXPLAIN QUERY PLAN alone can still show an index search while
	// SQLite reads the JSON for every row to build the GROUP BY sorter.
	// Resolve the table cursor by its root page, not a fixed opcode number.
	var root int
	if err = tx.QueryRow("SELECT rootpage FROM sqlite_master WHERE name='events' AND type='table'").Scan(&root); err != nil {
		t.Fatal(err)
	}
	code, err := tx.QueryContext(t.Context(), "EXPLAIN "+serviceEdgeCounts, w, "shop", encode([]string{"cloudflare", "second"}), serviceStamp(at), serviceStamp(at.Add(1)))
	if err != nil {
		t.Fatal(err)
	}
	defer code.Close()
	table := map[int]bool{}
	for code.Next() {
		var address, cursor, argument, third, flags int
		var op string
		var extra, comment any
		if err = code.Scan(&address, &op, &cursor, &argument, &third, &extra, &flags, &comment); err != nil {
			t.Fatal(err)
		}
		switch op {
		case "OpenRead":
			table[cursor] = argument == root
		case "Column":
			if table[cursor] {
				t.Fatal("decision summary reads the event table", address, argument)
			}
		}
	}
	if err = code.Err(); err != nil {
		t.Fatal(err)
	}
}

// A previous development journal can already contain retained decisions.
// An interrupted setup must not discard their lookup index. Starting twice
// must not rebuild it again.
func TestServiceEdgeOrderedIndexIsAtomic(t *testing.T) {
	f := serviceFixture(t)
	const w = serviceTestSpace
	f.setup(w, "cloudflare")
	_, page := decisionPage(t, time.Now().UTC().Add(-time.Minute))
	f.call(w, decisionSource+"/import", obj{"data": page}, 200, nil)
	const query = "services/shop/events?edge_source=waf"
	var before servicePage
	f.call(w, query, nil, 200, &before)
	if len(before.Events) != 2 {
		t.Fatal("missing initial decisions")
	}
	db := f.s.DB
	const older = `DROP INDEX service_edge_counts;
	CREATE INDEX service_edge_counts ON events(
	 w,json_extract(data,'$.host'),json_extract(data,'$.attrs.source_id'),ts,
	 json_extract(data,'$.kind'),json_extract(data,'$.attrs.edge_source'),json_extract(data,'$.attrs.action'))
	 WHERE w GLOB 'svc-*' AND json_extract(data,'$.attrs.reader')='cloudflare/1'`
	if _, err := db.Exec(older); err != nil {
		t.Fatal(err)
	}
	const ordered = `SELECT EXISTS(SELECT 1 FROM pragma_index_info('service_edge_counts') WHERE seqno=4 AND name='id')`
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = installServiceTables(tx); err != nil {
		t.Fatal(err)
	}
	var hasID bool
	if err = tx.QueryRow(ordered).Scan(&hasID); err != nil || !hasID {
		t.Fatal("missing tie-breaker during upgrade", err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var oldSQL string
	if err = db.QueryRow("SELECT sql FROM sqlite_schema WHERE name='service_edge_counts'").Scan(&oldSQL); err != nil || !strings.Contains(older, oldSQL) {
		t.Fatal("previous index not restored", err)
	}
	var version int
	for i := range 2 {
		if err = f.s.ConfigureServices(t.Context(), "", "lite", false, nil); err != nil {
			t.Fatal(err)
		}
		if err = db.QueryRow(ordered).Scan(&hasID); err != nil || !hasID {
			t.Fatal("ordered index missing", err)
		}
		var current int
		if err = db.QueryRow("PRAGMA schema_version").Scan(&current); err != nil || i > 0 && current != version {
			t.Fatal("unnecessary schema change", current, version, err)
		}
		version = current
		var after servicePage
		f.call(w, query, nil, 200, &after)
		if encode(after) != encode(before) {
			t.Fatal("changed decision history")
		}
	}
}
