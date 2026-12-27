package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/team"
	samples "bluesoc/tests/serviceinput"
)

// Observe real HTTP flush boundaries. Only the handler goroutine touches the
// recorder. The reader sees a snapshot of each frame, including terminal events.
type accessFrames struct {
	*httptest.ResponseRecorder
	frames chan string
}

func (f *accessFrames) Flush() {
	f.ResponseRecorder.Flush()
	f.frames <- f.Body.String()
	f.Body.Reset()
}

func openAccessFrames(ctx context.Context, h http.Handler, w, actor, route string, body obj) <-chan string {
	method := "GET"
	if body != nil {
		method = "POST"
	}
	req := httptest.NewRequestWithContext(ctx, method, "http://127.0.0.1/api/v1/"+route, strings.NewReader(encode(body)))
	req.Header.Set("Authorization", "Bearer "+hash(actor))
	req.Header.Set("X-Workspace", w)
	req.Header.Set("Origin", "http://127.0.0.1")
	req.Header.Set("Content-Type", "application/json")
	f := &accessFrames{httptest.NewRecorder(), make(chan string, 32)}
	go func() {
		defer close(f.frames)
		h.ServeHTTP(f, req)
		if f.Body.Len() != 0 {
			f.frames <- f.Body.String()
		}
	}()
	return f.frames
}

func nextAccessFrame(t *testing.T, frames <-chan string, want string) {
	t.Helper()
	select {
	case raw, ok := <-frames:
		if ok != (want != "") || !strings.Contains(raw, want) {
			t.Fatalf("unexpected stream boundary, wanted %q (open=%t)", want, ok)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("missing stream boundary %q", want)
	}
}

func TestWorkspaceTraceReceiptFollowsActor(t *testing.T) {
	f := serviceFixture(t)
	const w = serviceTestSpace
	const trace = "services/shop/trace"
	f.setup(w, "app")
	f.importSamples(w, "shop", samples.Control(time.Now().UTC().Add(-time.Hour)), "app")
	var page servicePage
	f.call(w, "services/shop/events", nil, 200, &page)
	if len(page.Events) == 0 {
		t.Fatal("missing trace fixture")
	}
	id := url.QueryEscape(page.Events[0].ID)
	f.s.serviceAuth = matrixPolicy(t, []obj{
		matrixAccount("reader", "viewer", []string{w}, time.Time{}),
		matrixAccount("peer", "viewer", []string{w}, time.Time{}),
		matrixAccount("owner", "admin", []string{w}, time.Time{}),
	})
	h := f.s.serviceAuth.Wrap(f.h)
	call := func(actor, path string, data obj) string {
		t.Helper()
		method := "GET"
		if data != nil {
			method = "POST"
		}
		out := inferenceRequest(t.Context(), h, w, method, path, hash(actor), data)
		if out.Code != 200 || out.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected trace response for %s (%d)", actor, out.Code)
		}
		return out.Body.String()
	}
	read := func(actor string) eventPath {
		t.Helper()
		var result eventPath
		projectionCheck(t, decode(call(actor, trace+"?id="+id, nil), &result))
		return result
	}
	frame := call("reader", "live?service=shop&event="+id, nil)
	line, _, _ := strings.Cut(frame, "\n")
	cursor, ok := strings.CutPrefix(line, "id: ")
	if !ok || cursor == "" || read("reader").Replay.Sent == "" {
		t.Fatal("missing replay frame")
	}
	confirm := func(actor string, replay bool, want int) {
		t.Helper()
		var result struct{ Confirmed int }
		data := obj{"cursors": []string{cursor}, "replay": replay}
		projectionCheck(t, decode(call(actor, trace+"/read", data), &result))
		if result.Confirmed != want {
			t.Fatalf("unexpected confirmation for %s in replay=%v", actor, replay)
		}
	}
	confirm("reader", false, 0)
	for _, actor := range []string{"peer", "owner"} {
		confirm(actor, true, 0)
		if other := read(actor); other.Replay != (streamReceipt{}) || other.Live != (streamReceipt{}) {
			t.Fatal("frame status appeared in another account")
		}
	}
	if read("reader").Replay.Read != "" {
		t.Fatal("another account or delivery mode marked this frame read")
	}
	confirm("reader", true, 1)
	if first := read("reader"); first.Replay.Read == "" || first.Live != (streamReceipt{}) ||
		read("peer").Replay != (streamReceipt{}) || read("owner").Replay != (streamReceipt{}) {
		t.Fatal("confirmation must apply only to the recipient and replay mode")
	}
}

func TestTeamWorkspaceAccessContinuity(t *testing.T) {
	p := newProjectionLab(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const east, west = "svc-east", "svc-west"
	spaces := []string{east, west}
	roles := strings.Fields("viewer analyst approver admin")
	users := []obj{matrixAccount("owner", "admin", spaces, time.Time{})}
	for _, role := range roles {
		users = append(users, matrixAccount(role, role, spaces, time.Time{}))
	}
	policy := matrixPolicy(t, users)
	pg := p.pool(t)
	config := filepath.Join(p.dir, "sites.json")
	projectionCheck(t, os.WriteFile(config, []byte(encode(serviceConfig{Workspaces: spaces})), 0600))
	start := func() (*Store, http.Handler) {
		t.Helper()
		s, err := Open(filepath.Join(p.dir, "access.db"), Seed{}, false)
		projectionCheck(t, err)
		t.Cleanup(func() { s.DB.Close() })
		projectionCheck(t, s.ConfigureServices(ctx, config, "team", false, policy))
		projectionCheck(t, s.EnableTeam(ctx, pg, policy))
		return s, policy.Wrap(s.Handler("127.0.0.1", http.NotFoundHandler()))
	}
	s, h := start()
	call := func(w, actor, path string, body any, want int) string {
		t.Helper()
		method := "GET"
		if body != nil {
			method = "POST"
		}
		out := inferenceRequest(ctx, h, w, method, path, hash(actor), body)
		if out.Code != want || out.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s %s: got %d, want %d with no-store", w, actor, path, out.Code, want)
		}
		return out.Body.String()
	}
	add := func(w, id string) {
		t.Helper()
		line := obj{"id": id, "kind": "service_failed", "ts": serviceStamp(time.Now().Add(-time.Second)), "unit": w + "-" + id + ".service"}
		var receipt struct{ Accepted int }
		projectionCheck(t, decode(call(w, "owner", "services/shop/sources/linux/import", obj{"data": encode(line) + "\n"}, 200), &receipt))
		if receipt.Accepted != 1 {
			t.Fatal("missing service receipt")
		}
	}
	cases := map[string]string{}
	events := map[string]string{}
	for _, w := range spaces {
		call(w, "owner", "services", shopDefinition(), 200)
		call(w, "owner", "services/shop/sources", sourceDefinition{ID: "linux", Format: "linux", Resource: "worker", Mode: "import"}, 200)
		add(w, "before")
		var page casePage
		projectionCheck(t, decode(call(w, "viewer", "services/shop/cases", nil, 200), &page))
		if len(page.Cases) != 1 {
			t.Fatal("expected one initial case")
		}
		cases[w] = page.Cases[0].ID
		var issue serviceIncident
		projectionCheck(t, decode(call(w, "viewer", "services/shop/cases/"+cases[w], nil, 200), &issue))
		if issue.Case == nil || len(issue.Case.EventIDs) != 1 {
			t.Fatal("expected one initial event")
		}
		events[w] = issue.Case.EventIDs[0]
	}
	if cases[east] == cases[west] {
		t.Fatal("fixtures should have distinct cases")
	}
	routes := admissionMatrix(t)
	read := func(w, other, role string) {
		t.Helper()
		for _, c := range routes {
			if c.method != "GET" || !strings.HasPrefix(c.path, "services") {
				continue
			}
			want := 200
			if strings.HasSuffix(c.path, "/regression") && role != "analyst" {
				want = 403
			}
			if c.path == "services/{service}/trace" {
				c.path += "?id=" + url.QueryEscape(events[w])
			}
			out := c.send(ctx, h, w, role, cases[w])
			raw := out.Body.String()
			if out.Code != want || out.Header().Get("Cache-Control") != "no-store" ||
				strings.Contains(raw, cases[other]) || strings.Contains(raw, other+"-before.service") {
				t.Fatalf("%s %s %s: expected a scoped %d response, got %d", w, role, c.path, want, out.Code)
			}
		}
		for _, path := range []string{"state", "cases/" + cases[w] + "/history", shopReport + "?case=" + cases[w]} {
			if strings.Contains(call(w, role, path, nil, 200), cases[other]) {
				t.Fatal("other workspace in case response")
			}
		}
		call(w, role, "services/shop/cases/"+cases[other], nil, 404)
		call(w, role, "services/shop/trace?id="+url.QueryEscape(events[other]), nil, 404)
		// The graph and original record share the evidence selected in this
		// workspace. A scoped handoff must refer to the same event.
		for _, path := range []string{"events?q=before.service", "events/detail?id=" + events[w], "cases/" + cases[w] + "/replay"} {
			raw := call(w, role, path, nil, 200)
			if !strings.Contains(raw, w+"-before.service") || strings.Contains(raw, other+"-before.service") || strings.Contains(raw, cases[other]) {
				t.Fatal("event scope mismatch", path)
			}
		}
		handoff := "cases/" + cases[w] + "/handoff"
		if role == "admin" {
			raw := call(w, role, handoff, nil, 200)
			if !strings.Contains(raw, events[w]) || strings.Contains(raw, cases[other]) {
				t.Fatal("handoff scope mismatch")
			}
			call(w, role, "cases/"+cases[other]+"/handoff", nil, 404)
		} else {
			call(w, role, handoff, nil, 403)
		}
	}
	for _, role := range roles {
		read(east, west, role)
		read(west, east, role)
	}

	// The same viewer has two active subscriptions and an open revision poll.
	streams, stopStreams := context.WithCancel(ctx)
	defer stopStreams()
	frames := map[string]<-chan string{}
	for _, w := range spaces {
		frames[w] = openAccessFrames(streams, h, w, "viewer", "live", nil)
		nextAccessFrame(t, frames[w], "retry:")
		nextAccessFrame(t, frames[w], w+"-before.service")
	}
	const changes = "services/shop/changes"
	var prior serviceChange
	projectionCheck(t, decode(call(east, "viewer", changes, nil, 200), &prior))
	poll := make(chan *httptest.ResponseRecorder, 1)
	go func(current http.Handler) {
		poll <- inferenceRequest(ctx, current, east, "GET", changes+"?since="+prior.Revision, hash("viewer"), nil)
	}(h)
	until := time.Now().Add(3 * time.Second)
	for s.serviceWatches.active.Load() != 1 {
		if time.Now().After(until) {
			t.Fatal("change request did not start")
		}
		time.Sleep(time.Millisecond)
	}
	revision := map[string]string{}
	var members []team.Member
	projectionCheck(t, decode(call(east, "owner", "team/grants", nil, 200), &members))
	for _, member := range members {
		revision[member.Actor] = member.Revision
	}
	change := func(actor, role string) {
		t.Helper()
		r := revision[actor]
		if r == "" {
			t.Fatal("missing current grant revision")
		}
		var member team.Member
		body := team.AccessChange{Actor: actor, Role: role, Revision: r, Reason: "Synthetic shift change"}
		projectionCheck(t, decode(call(east, "owner", "team/grants", body, 200), &member))
		if member.Revision == "" || member.Revision == r {
			t.Fatal("missing grant transition")
		}
		revision[actor] = member.Revision
	}
	change("viewer", "revoked")
	add(east, "after")
	add(west, "after")
	select {
	case out := <-poll:
		if out.Code != 403 || strings.Contains(out.Body.String(), "revision") {
			t.Fatal("withdrawn poll returned a revision")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("waiting change request did not finish")
	}
	nextAccessFrame(t, frames[east], "event: access-revoked")
	nextAccessFrame(t, frames[east], "")
	nextAccessFrame(t, frames[west], west+"-after.service")
	stopStreams()
	nextAccessFrame(t, frames[west], "")
	for _, role := range roles {
		if role != "viewer" {
			change(role, "revoked")
		}
		for _, c := range routes {
			out := c.send(ctx, h, east, role, cases[east])
			if out.Code != 403 || out.Header().Get("Cache-Control") != "no-store" || strings.Contains(out.Body.String(), cases[east]) {
				t.Fatalf("%s retained %s %s after withdrawal (%d)", role, c.method, c.path, out.Code)
			}
		}
		if strings.Contains(call(west, role, "state", nil, 200), east) {
			t.Fatal("withdrawn workspace in remaining state")
		}
	}
	projectionCheck(t, s.DB.Close())
	s, h = start()
	for _, role := range roles {
		call(east, role, "state", nil, 403)
		call(west, role, "session", nil, 200)
		change(role, role)
		read(east, west, role)
	}
	t.Logf("Both feeds delivered the first event. After withdrawal the east feed closed and its poll was denied. The west feed delivered the next event. %d operations denied per role. Restart and regrant verified.", len(routes))
}

// A scheduled retention policy, an open SSE connection and a personal model
// trial share one real credential deadline. The second account remains active.
func TestWorkspaceExpiryDuringBackgroundWork(t *testing.T) {
	const w = serviceTestSpace
	f := serviceFixture(t)
	f.setup(w, "app")
	past := time.Now().UTC().Add(-3 * time.Hour)
	f.importSamples(w, "shop", samples.Control(past), "app")
	ctx, cancel := context.WithCancel(t.Context())
	model := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		var input obj
		if json.NewDecoder(r.Body).Decode(&input) != nil || input["stream"] != true {
			t.Error("expected synthetic trial")
			return
		}
		out.Header().Set("Content-Type", "application/x-ndjson")
		json.NewEncoder(out).Encode(obj{"model": labModel, "response": "synthetic", "done": false})
		out.(http.Flusher).Flush()
		select {
		case <-ctx.Done():
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			t.Error("model request outlived credential")
		}
	}))
	defer model.Close()
	defer cancel()
	projectionCheck(t, f.s.configureServices(ctx, providerConfig{Workspace: w, Actor: "operator", Tokens: 48, Providers: []providerSpec{
		{ID: "local", Kind: "ollama", Base: model.URL, Models: []string{labModel}},
	}}))
	until := time.Now().Add(1500 * time.Millisecond)
	f.s.serviceAuth = matrixPolicy(t, []obj{
		matrixAccount("operator", "admin", []string{w}, until),
		matrixAccount("supervisor", "admin", []string{w}, time.Time{}),
	})
	h := f.s.serviceAuth.Wrap(f.h)
	var review expiryPreview
	preview := inferenceRequest(ctx, h, w, "POST", storagePath+"/preview", hash("operator"), obj{"hours": 1})
	if preview.Code != 200 {
		t.Fatal("storage preview unavailable")
	}
	projectionCheck(t, decode(preview.Body.String(), &review))
	apply := inferenceRequest(ctx, h, w, "POST", storagePath+"/apply", hash("operator"), review.confirmation())
	if apply.Code != 200 || f.storage().Hours != 1 {
		t.Fatal("no confirmed worker policy")
	}
	f.ageReceipts(past)
	if st := f.storage(); st.Paused != "" || st.Eligible != 19 {
		t.Fatal("expected eligible records before deadline")
	}
	cursor, err := f.s.LiveCursor(ctx, w)
	projectionCheck(t, err)
	feed := openAccessFrames(ctx, h, w, "operator", "live?after="+cursor, nil)
	nextAccessFrame(t, feed, "retry:")
	trial := openAccessFrames(ctx, h, w, "operator", "providers/stream", obj{"choice": choice{"local", labModel}})
	nextAccessFrame(t, trial, `"chunks":1`)
	if !time.Now().Before(until) {
		t.Fatal("streams did not open before expiry")
	}
	nextAccessFrame(t, trial, "")
	nextAccessFrame(t, feed, "")
	if time.Now().Before(until) {
		t.Fatal("streams closed before expiry")
	}
	for _, c := range admissionMatrix(t) {
		if out := c.send(ctx, h, w, "operator", "incident"); out.Code != 401 {
			t.Fatalf("expired credential admitted to %s %s", c.method, c.path)
		}
	}
	enabled, _, err := f.s.sweepServices(ctx, time.Now())
	projectionCheck(t, err)
	var st serviceStorage
	current := inferenceRequest(ctx, h, w, "GET", storagePath, hash("supervisor"), nil)
	projectionCheck(t, decode(current.Body.String(), &st))
	if !enabled || current.Code != 200 || st.Records != 20 || st.Expired != 0 || st.Paused != "profile" {
		t.Fatal("worker did not pause at owner expiry")
	}
	var count int
	projectionCheck(t, f.s.DB.QueryRow("SELECT count(*) FROM audit WHERE actor='operator' AND action='providers/stream'").Scan(&count))
	if count != 0 {
		t.Fatal("interrupted trial recorded as complete")
	}
}
