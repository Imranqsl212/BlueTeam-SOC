package app

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/model"
	samples "bluesoc/tests/serviceinput"
)

func TestServiceLookupAddsIndexOnUpgradeAndKeepsScopes(t *testing.T) {
	f := serviceFixture(t)
	const w = serviceTestSpace
	f.setup(w, "nginx", "app")
	f.setup("svc-another", "app")
	other := shopDefinition()
	other.ID, other.Domain = "other", "other.test"
	f.call(w, "services", other, 200, nil)
	f.call(w, "services/other/sources", sourceDefinition{ID: "app", Format: "app", Mode: "import", Resource: "peer", TrustedRequestID: true}, 200, nil)
	anchor := time.Now().UTC().Truncate(time.Second)
	rows := samples.Control(anchor)
	var ref struct {
		ID string `json:"request_id"`
	}
	if err := json.Unmarshal(rows[0].Row, &ref); err != nil || len(ref.ID) != 32 {
		t.Fatal("bad synthetic request ID", err)
	}
	if _, err := f.s.DB.Exec("DROP INDEX service_request"); err != nil {
		t.Fatal(err)
	}
	f.importSamples(w, "shop", rows, "app", "nginx")
	f.importSamples("svc-another", "shop", rows, "app")
	f.importSamples(w, "other", rows, "app")
	if err := f.s.ConfigureServices(t.Context(), "", "lite", false, nil); err != nil {
		t.Fatal(err)
	}
	var plan []string
	query, err := f.s.DB.Query("EXPLAIN QUERY PLAN "+serviceRequestSelect+" AND json_extract(e.data,'$.attrs.request_id')=? ORDER BY i.ts DESC,i.id DESC LIMIT ?", w, "shop", ref.ID, servicePageSize+1)
	if err != nil {
		t.Fatal(err)
	}
	for query.Next() {
		var i, j, k int
		var step string
		if err = query.Scan(&i, &j, &k, &step); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, step)
	}
	if err = query.Err(); err != nil {
		t.Fatal(err)
	}
	if err = query.Close(); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(plan, func(p string) bool {
		return strings.Contains(p, "SEARCH e") && strings.Contains(p, "service_request") && strings.Contains(p, "<expr>=?")
	}) {
		t.Fatalf("unindexed request lookup: %v", plan)
	}
	prefix := "request_id=" + ref.ID
	for _, tc := range []struct {
		workspace, service, filter string
		want                       int
	}{
		{w, "shop", "", 2}, {w, "other", "", 1}, {"svc-another", "shop", "", 1},
		{w, "shop", "&status=200&source_id=nginx", 1}, {w, "shop", "&status=401", 0},
		{w, "shop", "&from=" + url.QueryEscape(anchor.Format(time.RFC3339Nano)), 0},
	} {
		var result servicePage
		f.call(tc.workspace, "services/"+tc.service+"/events?"+prefix+tc.filter, nil, 200, &result)
		if len(result.Events) != tc.want {
			t.Fatalf("%s %s returned %d", tc.workspace, tc.service, len(result.Events))
		}
		for _, e := range result.Events {
			if e.Workspace != tc.workspace || e.Host != tc.service || e.Attrs["request_id"] != ref.ID {
				t.Fatal("wrong scope")
			}
		}
	}
}

func TestServiceLookupRepeatedKeyStablePagination(t *testing.T) {
	f := serviceFixture(t)
	const w = serviceTestSpace
	f.setup(w, "app")
	var rows []samples.Sample
	request := strings.Repeat("a", 32)
	at := time.Now().UTC().Add(-time.Second).Format(time.RFC3339Nano)
	for i := range 103 {
		raw := obj{"ts": at, "id": fmt.Sprintf("example-%03d", i), "method": "GET", "route": "/api/orders", "status": 200, "request_id": request, "latency_ms": 7}
		rows = append(rows, samples.Sample{Format: "app", Row: json.RawMessage(encode(raw))})
	}
	if f.importSamples(w, "shop", rows, "app")["app"].Accepted != 103 {
		t.Fatal("incomplete synthetic data")
	}
	path := "services/shop/events?request_id=" + request
	get := func(suffix string) servicePage {
		var page servicePage
		f.call(w, path+suffix, nil, 200, &page)
		return page
	}
	page := get("")
	if page.Next == "" {
		t.Fatal("missing page")
	}
	f.call(w, path+"&status=200&cursor="+url.QueryEscape(page.Next), nil, 400, nil)
	var all []model.Event
	for {
		all = append(all, page.Events...)
		if page.Next == "" {
			break
		}
		if len(all) >= 103 {
			t.Fatal("cursor did not advance")
		}
		page = get("&cursor=" + url.QueryEscape(page.Next))
	}
	if len(all) != 103 {
		t.Fatal(len(all))
	}
	for i, e := range all {
		if e.Attrs["request_id"] != request || i > 0 && all[i-1].ID <= e.ID {
			t.Fatal("ties lost order or duplicated an ID")
		}
	}
}
