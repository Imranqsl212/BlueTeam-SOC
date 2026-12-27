package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/ingest"
	"bluesoc/internal/serviceexample"
	"bluesoc/internal/team"
)

const (
	routePath = "services/shop/routes"
	newRoute  = "/api/products/:product"
)

func (f *serviceTest) reviewRoutes(add ...string) routeReview {
	f.t.Helper()
	var review routeReview
	raw := f.call(serviceTestSpace, routePath+"/preview", obj{"add": add}, 200, &review)
	if !slices.Equal(review.Add, add) || review.Readers == nil || len(review.ID) != 64 ||
		review.Service != "shop" || review.Environment != "production" || strings.Contains(raw, ".jsonl") {
		f.t.Fatal("unscoped review")
	}
	generated, err := time.Parse(time.RFC3339Nano, review.Created)
	projectionCheck(f.t, err)
	end, err := time.Parse(time.RFC3339Nano, review.Expires)
	projectionCheck(f.t, err)
	if end.Sub(generated) != 5*time.Minute {
		f.t.Fatal("unexpected validity")
	}
	return review
}
func (r routeReview) confirmation() obj {
	return obj{"add": r.Add, "confirm": true, "preview_id": r.ID}
}

func TestServiceRoutesExtendOnlyFutureObservations(t *testing.T) {
	f := serviceFixture(t)
	const w = serviceTestSpace
	f.setup(w, "app", "nginx", "linux")
	f.setup("svc-other", "app")
	f.importSamples(w, "shop", serviceexample.Scenario(time.Now().UTC().Add(-time.Minute)), "app", "nginx")
	get := func() serviceDetail {
		var d serviceDetail
		f.call(w, "services/shop", nil, 200, &d)
		return d
	}
	first := get()
	if len(first.Cases) != 1 {
		t.Fatal("missing reference case")
	}
	entry := func(w, route, id string) ingest.Summary {
		data := obj{"id": id, "request_id": id, "ts": serviceStamp(time.Now().Add(-time.Millisecond)),
			"method": "GET", "route": route, "status": 200, "latency_ms": 8}
		var sum ingest.Summary
		f.call(w, localSources+"/app/import", obj{"data": encode(data)}, 200, &sum)
		return sum
	}
	denied := strings.Repeat("b", 32)
	if v := entry(w, newRoute, denied); v.Accepted != 0 || v.Invalid != 1 {
		t.Fatal(v)
	}
	change := f.reviewRoutes(newRoute, "/api/returns")
	if !slices.Equal(change.Current, first.Service.Routes) || !slices.Equal(change.Readers, []routeReader{
		{"app", "app", "import", false}, {"nginx", "nginx", "import", false},
	}) {
		t.Fatal(change.Readers)
	}
	if v := entry(w, newRoute, denied); v.Accepted != 0 || v.Invalid != 1 {
		t.Fatal("preview applied changes", v)
	}
	if v := entry(w, "/api/orders", strings.Repeat("c", 32)); v.Accepted != 1 {
		t.Fatal("preview interrupted the old route", v)
	}
	// Ordinary incoming records do not invalidate the exact configuration review.
	previous := get()
	profile := f.compareRules(f.currentProfile(), 7, 5)
	var changed serviceItem
	f.call(w, routePath+"/apply", change.confirmation(), 200, &changed)
	if !slices.Equal(changed.Routes, slices.Concat(change.Current, change.Add)) || changed.ID != first.Service.ID ||
		changed.Environment != first.Service.Environment || changed.Created != first.Service.Created {
		t.Fatal("changed service identity")
	}
	f.call(w, routePath+"/apply", change.confirmation(), 409, nil)
	f.call(w, shopRules+"/apply", confirmMinimums(profile), 409, nil)
	after := get()
	if after.Revision == previous.Revision || encode(after.Events) != encode(previous.Events) ||
		encode(after.Cases) != encode(previous.Cases) || after.Traffic.Requests != previous.Traffic.Requests {
		t.Fatal("route change altered history")
	}
	if v := entry("svc-other", newRoute, strings.Repeat("d", 32)); v.Accepted != 0 || v.Invalid != 1 {
		t.Fatal("cross-workspace leak", v)
	}
	if v := entry(w, newRoute, strings.Repeat("e", 32)); v.Accepted != 1 {
		t.Fatal(v)
	}
	if v := entry(w, "/api/products/42", strings.Repeat("f", 32)); v.Accepted != 0 || v.Invalid != 1 {
		t.Fatal("interpreted a template as a wildcard")
	}
	var filtered servicePage
	f.call(w, "services/shop/events?route="+newRoute, nil, 200, &filtered)
	if len(filtered.Events) != 1 || filtered.Events[0].Attrs["request_id"] == denied {
		t.Fatal("replayed a previously rejected line")
	}
	var report serviceReport
	response := f.call(w, shopReport, nil, 200, &report)
	if !slices.ContainsFunc(report.History, func(entry actionEntry) bool {
		return entry.Actor == "local" && entry.Action == "routes_added" && len(entry.Version) == 64
	}) || strings.Contains(response, change.ID) {
		t.Fatal("audit omitted or leaked the review token")
	}
}

func TestServiceRoutesLiveReviewAndCheckpoint(t *testing.T) {
	f := serviceFixture(t)
	const w = serviceTestSpace
	b := fileBinding{Workspace: w, Service: "shop", Environment: "production", Format: "nginx", Resource: "proxy", Source: "nginx",
		Path: filepath.Join(t.TempDir(), "server.jsonl")}
	projectionCheck(t, os.WriteFile(b.Path, nil, 0600))
	projectionCheck(t, f.s.ConfigureServices(t.Context(), serviceFleetConfig(t, b), "lite", false, nil))
	f.call(w, "services", shopDefinition(), 200, nil)
	before := f.reviewRoutes(newRoute)
	if len(before.Readers) != 0 {
		t.Fatal(before.Readers)
	}
	f.call(w, localSources, sourceDefinition{ID: b.Source, Resource: b.Resource, Mode: "live", Format: b.Format, TrustedRequestID: true}, 200, nil)
	f.call(w, routePath+"/apply", before.confirmation(), 409, nil)
	f.follow("nginx", []serviceexample.Sample{proxySample(strings.Repeat("a", 32), newRoute, "PASSED", 200, time.Now())}, 0)
	old := f.readerState("nginx")
	if old.Invalid != 1 || old.checkpoint == "" {
		t.Fatal("did not consume the rejected line")
	}
	change := f.reviewRoutes(newRoute)
	f.call(w, localSources+"/nginx/pause", obj{}, 200, nil)
	paused := f.reviewRoutes(newRoute)
	if len(paused.Readers) != 1 || !paused.Readers[0].Paused {
		t.Fatal(paused.Readers)
	}
	f.call(w, localSources+"/nginx/resume", obj{}, 200, nil)
	f.call(w, routePath+"/apply", change.confirmation(), 409, nil)
	f.call(w, routePath+"/apply", paused.confirmation(), 409, nil)
	other := f.reviewRoutes(newRoute)
	f.s.services.Inputs[0].Path = filepath.Join(t.TempDir(), "alternate.jsonl")
	f.call(w, routePath+"/apply", other.confirmation(), 409, nil)
	f.s.services.Inputs[0] = b
	review := f.reviewRoutes(newRoute)
	f.call(w, routePath+"/apply", review.confirmation(), 200, nil)
	if current := f.readerState("nginx"); current.checkpoint != old.checkpoint || current.Invalid != old.Invalid {
		t.Fatal("changed reader checkpoint")
	}
	f.follow("nginx", nil, 0)
	f.follow("nginx", []serviceexample.Sample{proxySample(strings.Repeat("b", 32), newRoute, "PASSED", 200, time.Now())}, 1)
	if got := f.readerState("nginx"); got.Accepted != 1 || got.Invalid != 1 {
		t.Fatal(got.sourceStats)
	}
	gone := f.reviewRoutes("/future")
	f.call(w, localSources+"/nginx/revoke", obj{}, 200, nil)
	f.call(w, routePath+"/apply", gone.confirmation(), 409, nil)
	if now := f.reviewRoutes("/future"); len(now.Readers) != 0 {
		t.Fatal(now.Readers)
	}
}

func TestServiceRoutesStrictReviewScopeAndExpiry(t *testing.T) {
	f := serviceFixture(t)
	const w = serviceTestSpace
	f.setup(w)
	f.setup("svc-other")
	for _, bad := range []any{nil, []string{}, []string{""}, []string{"/"}, []string{"/a/../b"}, []string{"//a"},
		[]string{newRoute, newRoute}, []string{"/users?id=1"}, []string{"relative"}, []string{"/a/*"}, []any{nil}, 1} {
		f.call(w, routePath+"/preview", obj{"add": bad}, 400, nil)
	}
	add := []string{"/a", "/b"}
	f.call(w, routePath+"/preview", obj{"add": add, "replace": true}, 400, nil)
	f.call(w, routePath+"/preview?other=true", obj{"add": add}, 400, nil)
	f.call(w, routePath+"/delete", obj{"add": add}, 404, nil)
	initial := f.reviewRoutes(add...)
	fresh := f.reviewRoutes(add...)
	if fresh.ID == initial.ID {
		t.Fatal("review ID reused")
	}
	f.call(w, routePath+"/apply", initial.confirmation(), 409, nil)
	f.call("svc-other", routePath+"/apply", fresh.confirmation(), 409, nil)
	f.call(w, routePath+"/apply", obj{"add": add, "preview_id": fresh.ID}, 400, nil)
	for _, value := range [][]string{{"/b", "/a"}, {"/c"}, {"/a"}, {"/x", "/b"}} {
		f.call(w, routePath+"/apply", obj{"add": value, "preview_id": fresh.ID, "confirm": true}, 409, nil)
	}
	var stored string
	projectionCheck(t, f.s.DB.QueryRow("SELECT token_hash FROM service_route_reviews WHERE w=?", w).Scan(&stored))
	if stored != hash(fresh.ID) {
		t.Fatal("plain token persisted")
	}
	_, err := f.s.DB.Exec("UPDATE service_route_reviews SET expires=? WHERE w=?", serviceStamp(time.Now()), w)
	projectionCheck(t, err)
	f.call(w, routePath+"/apply", fresh.confirmation(), 409, nil)
	draft := f.reviewRoutes(add...)
	_, err = f.s.DB.Exec("UPDATE service_route_reviews SET created=? WHERE w=?", serviceStamp(time.Now().Add(time.Minute)), w)
	projectionCheck(t, err)
	f.call(w, routePath+"/apply", draft.confirmation(), 409, nil)
	var maximum []string
	for i := 0; i < 30; i++ {
		maximum = append(maximum, fmt.Sprintf("/route/%d", i))
	}
	f.call(w, routePath+"/preview", obj{"add": maximum}, 400, nil)
	f.call(w, routePath+"/apply", f.reviewRoutes(maximum[:29]...).confirmation(), 200, nil)
	f.call(w, routePath+"/preview", obj{"add": add}, 400, nil)
	lab := liveFixture(t, "nginx")
	lab.call(w, routePath+"/preview", obj{"add": add}, 403, nil)
}

func TestServiceRoutesTeamRegrantRequiresReview(t *testing.T) {
	env := serviceReviewFixture(t)
	ctx, pg, s, request := t.Context(), env.pg, env.store, env.request
	const w = serviceTestSpace
	request("owner", localSources, sourceDefinition{ID: "app", Format: "app", Resource: "site", Mode: "import", TrustedRequestID: true}, 200)
	var review routeReview
	proposal := obj{"add": []string{newRoute}}
	preview := func() {
		t.Helper()
		projectionCheck(t, json.Unmarshal(request("operator", routePath+"/preview", proposal, 200), &review))
		if len(review.Readers) != 1 || review.Readers[0].ID != "app" {
			t.Fatal("unexpected affected readers")
		}
	}
	preview()
	for _, role := range []string{"analyst", "viewer", "approver"} {
		request(role, routePath+"/preview", proposal, 403)
		request(role, routePath+"/apply", review.confirmation(), 403)
	}
	request("owner", routePath+"/apply", review.confirmation(), 409)
	for _, role := range []string{"revoked", "admin"} {
		env.grant(role)
		if role == "revoked" {
			request("operator", routePath+"/apply", review.confirmation(), 403)
		}
	}
	request("operator", routePath+"/apply", review.confirmation(), 409)
	preview()
	request("operator", routePath+"/apply", review.confirmation(), 200)
	request("operator", routePath+"/apply", review.confirmation(), 409)
	line := encode(obj{"id": strings.Repeat("f", 32), "request_id": strings.Repeat("e", 32), "ts": now(), "method": "GET", "route": newRoute, "status": 200, "latency_ms": 4})
	var sum ingest.Summary
	projectionCheck(t, json.Unmarshal(request("operator", localSources+"/app/import", obj{"data": line}, 200), &sum))
	if sum.Accepted != 1 {
		t.Fatal(sum)
	}
	page, err := team.LivePage(ctx, pg, w, 0, 32)
	projectionCheck(t, err)
	if len(page) != 1 || !bytes.Contains(page[0].Raw, []byte(newRoute)) {
		t.Fatal("no approved Team evidence")
	}
	var raw []byte
	projectionCheck(t, s.DB.QueryRow("SELECT raw FROM originals WHERE w=? AND id=?", w, page[0].ID).Scan(&raw))
	if !bytes.Equal(page[0].Raw, raw) {
		t.Fatal("journal and local evidence differ")
	}
}

func TestServiceRoutesOnEarlierCatalog(t *testing.T) {
	f := serviceFixture(t)
	f.setup(serviceTestSpace, "app")
	_, err := f.s.DB.Exec("DROP TABLE service_route_reviews")
	projectionCheck(t, err)
	projectionCheck(t, f.s.ConfigureServices(t.Context(), "", "lite", false, nil))
	review := f.reviewRoutes(newRoute)
	f.call(serviceTestSpace, routePath+"/apply", review.confirmation(), 200, nil)
	original := filepath.Join(t.TempDir(), "approved.db")
	projectionCheck(t, f.s.Backup(t.Context(), original))
	restored := filepath.Join(t.TempDir(), "new.db")
	projectionCheck(t, Restore(t.Context(), original, restored))
	next, err := Open(restored, Seed{}, false)
	projectionCheck(t, err)
	defer next.DB.Close()
	projectionCheck(t, next.ConfigureServices(t.Context(), "", "lite", false, nil))
	g := serviceTest{t, next, next.Handler("127.0.0.1", http.NotFoundHandler())}
	var after serviceDetail
	g.call(serviceTestSpace, "services/shop", nil, 200, &after)
	if !slices.Equal(after.Service.Routes, slices.Concat(review.Current, review.Add)) || len(after.Service.Sources) != 1 {
		t.Fatal("restored mapping changed")
	}
	g.call(serviceTestSpace, routePath+"/apply", review.confirmation(), 409, nil)
}
