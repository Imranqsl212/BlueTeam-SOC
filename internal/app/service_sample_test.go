package app

import (
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
)

// Spread ties across every reader slot and a cursor boundary. A limit on
// the wrong side of either the filter or the merge loses eligible records.
func TestServiceSampleRetainsScopeOrderAndCursorAtSourceLimit(t *testing.T) {
	const w = serviceTestSpace
	f := serviceFixture(t)
	f.setup(w, "cloudflare")
	f.setup("svc-peer", "app")
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	_, decisions := decisionPage(t, at)
	f.call(w, decisionSource+"/import", obj{"data": decisions}, 200, nil)
	var page strings.Builder
	for j := range 4 {
		stamp := serviceStamp(at.Add(time.Duration(j / 2)))
		fmt.Fprintf(&page, `{"ts":"%s","id":"order-%d","method":"GET","route":"/api/orders","status":200,"latency_ms":7}`+"\n", stamp, j)
	}
	f.call("svc-peer", "services/shop/sources/app/import", obj{"data": page.String()}, 200, nil)
	for i := range 31 {
		id := fmt.Sprintf("store-%02d", i)
		src := sourceDefinition{ID: id, Format: "app", Resource: "shop", Mode: "import"}
		f.call(w, "services/shop/sources", src, 200, nil)
		var summary ingest.Summary
		f.call(w, "services/shop/sources/"+id+"/import", obj{"data": page.String()}, 200, &summary)
		if summary.Accepted != 4 {
			t.Fatal(i, summary)
		}
	}
	f.call(w, "services/shop/sources/store-00/revoke", obj{}, 200, nil)
	path := "services/shop/events?kind=http_request&method=GET&status=200&from=" + url.QueryEscape(serviceStamp(at.Add(1)))
	var first, second, revoked servicePage
	f.call(w, path, nil, 200, &first)
	if first.Next == "" || len(first.Events) != 50 {
		t.Fatal("first page", len(first.Events))
	}
	f.call(w, path+"&cursor="+url.QueryEscape(first.Next), nil, 200, &second)
	if second.Next != "" || len(second.Events) != 12 {
		t.Fatal("second page", len(second.Events))
	}
	f.call(w, path+"&source_id=store-00", nil, 200, &revoked)
	if len(revoked.Events) != 2 {
		t.Fatal("revoked source history", len(revoked.Events))
	}
	f.call(w, path+"&to="+url.QueryEscape(serviceStamp(at.Add(1)))+"&cursor="+url.QueryEscape(first.Next), nil, 400, nil)
	tx, err := f.s.DB.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	// Compare wire values for every field against the service-wide reference.
	// HTTP decoding uses float64 while the store preserves json.Number.
	want, err := readRowsContext[model.Event](t.Context(), tx, serviceSelect+` AND json_extract(e.data,'$.kind')='http_request' AND i.ts>=? ORDER BY i.ts DESC,i.id DESC`, w, "shop", serviceStamp(at.Add(1)))
	if err != nil || encode(append(first.Events, second.Events...)) != encode(want) {
		t.Fatal("merged page differs from reference", len(want), err)
	}
	got, err := readServiceSample(t.Context(), tx, w, "shop", httpServiceInput, 17, " AND i.ts>=? AND i.ts<?", serviceStamp(at.Add(1)), serviceStamp(at.Add(2)))
	if err != nil || !reflect.DeepEqual(got, want[:17]) {
		t.Fatal("wrong global limit", len(got), err)
	}
}

// An export action such as "log" is shared by several readers. Compare the
// actual response with the full scoped journal, including cross-reader ties,
// retained events from a revoked reader and a second workspace with the
// same service and input IDs.
func TestServiceLogFiltersMergeActionsAcrossReaders(t *testing.T) {
	const w = serviceTestSpace
	f := serviceFixture(t)
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	stamp := serviceStamp(at)
	var decisions strings.Builder
	for j := range 60 {
		fmt.Fprintf(&decisions, `{"kind":"edge_decision","id":"%064x","ts":"%s","edge_source":"waf","action":"log","match_index":0}`+"\n", j+1, stamp)
	}
	for _, space := range []string{w, "svc-peer"} {
		f.setup(space, "docker", "app", "cloudflare")
		f.call(space, "services/shop/sources", sourceDefinition{ID: "firewall", Format: "cloudflare", Resource: "edge", Mode: "import"}, 200, nil)
		for _, id := range []string{"cloudflare", "firewall"} {
			var receipt ingest.Summary
			f.call(space, "services/shop/sources/"+id+"/import", obj{"data": decisions.String()}, 200, &receipt)
			if receipt.Accepted != 60 {
				t.Fatal("decision count", receipt)
			}
		}
		log := obj{"time": stamp, "stream": "stdout", "log": "Synthetic event"}
		var receipt ingest.Summary
		f.call(space, "services/shop/sources/docker/import", obj{"data": encode(log)}, 200, &receipt)
		if receipt.Accepted != 1 {
			t.Fatal("docker log", receipt)
		}
	}
	f.call(w, decisionSource+"/revoke", obj{}, 200, nil)

	for _, tc := range []struct {
		filter, predicate string
		count             int
	}{
		{"action=log", `json_extract(e.data,'$.attrs.action')='log'`, 121},
		{"kind=edge_decision&action=log", `json_extract(e.data,'$.kind')='edge_decision'`, 120},
		{"edge_source=waf", `json_extract(e.data,'$.attrs.edge_source')='waf'`, 120},
		{"edge_source=waf&source_id=cloudflare", `i.iid='cloudflare'`, 60},
		{"source_id=docker&action=log", `i.iid='docker'`, 1},
		{"action=block&edge_source=waf", "0", 0},
	} {
		t.Run(tc.filter, func(t *testing.T) {
			path := "services/shop/events?" + tc.filter + "&from=" + url.QueryEscape(stamp) + "&to=" + url.QueryEscape(stamp)
			var all []model.Event
			suffix := ""
			for {
				var page servicePage
				f.call(w, path+suffix, nil, 200, &page)
				all = append(all, page.Events...)
				if len(all) > tc.count {
					t.Fatal("extra observations", len(all))
				}
				if page.Next == "" {
					break
				}
				if len(page.Events) != servicePageSize || len(all) == tc.count {
					t.Fatal("unexpected continuation")
				}
				suffix = "&cursor=" + url.QueryEscape(page.Next)
			}
			tx, err := f.s.DB.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			want, err := readRowsContext[model.Event](t.Context(), tx, serviceSelect+" AND "+tc.predicate+" ORDER BY i.ts DESC,i.id DESC", w, "shop")
			if err != nil || len(want) != tc.count || len(all) != tc.count || len(want) > 0 && encode(want) != encode(all) {
				t.Fatal("scoped journal mismatch", len(want), len(all), err)
			}
		})
	}
}
