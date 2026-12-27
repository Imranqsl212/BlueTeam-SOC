package access_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bluesoc/internal/access"
	"bluesoc/internal/app"
	"bluesoc/internal/model"
)

func TestScopedHandlerAndAttribution(t *testing.T) {
	fixture := func(name string) string {
		b, err := os.ReadFile("../../testdata/third-export/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	s, err := app.Open(filepath.Join(t.TempDir(), "private.db"), app.Seed{
		Data: fixture("events.jsonl"), A: fixture("rule-a.yml"), B: fixture("rule-b.yml"),
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	if err = s.Bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	scope := `["demo-third-export"]`
	p, err := access.Load(file(t, "["+strings.Join([]string{
		account("viewer", "a", scope), account("analyst", "b", scope), account("admin", "d", `["*"]`),
	}, ",")+"]"))
	if err != nil {
		t.Fatal(err)
	}
	const host = "127.0.0.1:8123"
	h := p.Wrap(s.Handler(host, http.NotFoundHandler()))
	call := func(letter, w, route, text string, code int) []byte {
		t.Helper()
		r := request(letter, w, route, text)
		r.Host = host
		r.Header.Set("Origin", "http://"+host)
		r.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		h.ServeHTTP(out, r)
		if out.Code != code {
			t.Fatalf("%s expected %d, got %d", route, code, out.Code)
		}
		return out.Body.Bytes()
	}
	var imported struct{ Workspace string }
	raw, _ := json.Marshal(map[string]string{"source": "fixture", "host": "second", "product": "windows", "data": fixture("events.jsonl")})
	if err = json.Unmarshal(call("d", app.Demo, "POST imports", string(raw), 200), &imported); err != nil || imported.Workspace == "" {
		t.Fatal("expected second workspace")
	}
	call("a", imported.Workspace, "GET events", "", 403)
	var state struct {
		Workspaces []string
		Cases      []model.Case
		Role       string
	}
	if err = json.Unmarshal(call("a", app.Demo, "GET state", "", 200), &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Workspaces) != 1 || state.Workspaces[0] != app.Demo || state.Role != "viewer" || len(state.Cases) != 1 {
		t.Fatal("workspace list or identity crossed scopes")
	}
	route := "PATCH cases/" + state.Cases[0].ID
	body := `{"version":1,"note":"synthetic-private-note"}`
	call("a", app.Demo, route, body, 403)
	call("b", app.Demo, route, body, 200)
	entries, err := s.Audit(t.Context(), app.Demo)
	if err != nil {
		t.Fatal(err)
	}
	audit, _ := json.Marshal(entries)
	for _, secret := range []string{"synthetic-private-note", strings.Repeat("b", 64), fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Repeat("b", 64))))} {
		if strings.Contains(string(audit), secret) {
			t.Fatal("audit contained private fields")
		}
	}
	if !strings.Contains(string(audit), `"actor":"test-b"`) || strings.Contains(string(audit), `"actor":"test-a"`) {
		t.Fatal("expected attribution of committed mutation only")
	}
}

// Exercise the bound requests through the app to cover both branches of
// endpoints which also permit append and preview in the same workspace.
func TestCreationRequiresWildcardAdmin(t *testing.T) {
	fixture := func(name string) string {
		b, err := os.ReadFile("../../testdata/third-export/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	seed := app.Seed{Data: fixture("events.jsonl"), A: fixture("rule-a.yml"), B: fixture("rule-b.yml")}
	store, err := app.Open(filepath.Join(t.TempDir(), "scope.db"), seed, false)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err = store.Bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	const host = "127.0.0.1:8123"
	handler := store.Handler(host, http.NotFoundHandler())
	scopedTo := func(workspace string) http.Handler {
		t.Helper()
		entries := []string{account("admin", "d", fmt.Sprintf(`[%q]`, workspace)), account("admin", "e", `["*"]`)}
		p, err := access.Load(file(t, "["+strings.Join(entries, ",")+"]"))
		if err != nil {
			t.Fatal(err)
		}
		return p.Wrap(handler)
	}
	h := scopedTo(app.Demo)
	call := func(who, w, route string, input any, digest string, status int, result any) {
		t.Helper()
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		r := request(who, w, route, string(body))
		r.Host = host
		r.Header.Set("Origin", "http://"+host)
		r.Header.Set("Content-Type", "application/json")
		if digest != "" {
			r.Header.Set("If-Match", digest)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != status {
			t.Fatalf("%s expected %d, got %d", route, status, rec.Code)
		}
		if result != nil {
			if err = json.Unmarshal(rec.Body.Bytes(), result); err != nil {
				t.Fatal(err)
			}
		}
	}
	checkCount := func(n int) {
		t.Helper()
		var count int
		if err := store.DB.QueryRow("SELECT count(*) FROM spaces").Scan(&count); err != nil || count != n {
			t.Fatalf("expected %d workspaces, got %d (%v)", n, count, err)
		}
	}
	type obj = map[string]any
	var dest struct{ Workspace string }
	in := obj{"source": "fixture", "product": "windows", "host": "lab", "data": seed.Data}
	call("d", app.Demo, "POST imports", in, "", 403, nil)
	checkCount(1)
	call("e", app.Demo, "POST imports", in, "", 200, &dest)
	checkCount(2)
	w := dest.Workspace
	if w == "" || w == app.Demo {
		t.Fatal("expected independently scoped import")
	}
	call("d", w, "GET state", nil, "", 403, nil)
	h = scopedTo(w)
	in["append"] = true
	var retry struct {
		Workspace string
		Summary   struct{ Duplicates int }
	}
	call("d", w, "POST imports", in, "", 200, &retry)
	if retry.Workspace != w || retry.Summary.Duplicates != 8 {
		t.Fatal("allowed retry changed scope or lost events")
	}
	var state struct {
		Cases     []model.Case
		CanCreate *bool `json:"can_create"`
	}
	call("e", w, "GET state", nil, "", 200, &state)
	if state.CanCreate == nil || !*state.CanCreate {
		t.Fatal("global creation flag absent")
	}
	call("d", w, "GET state", nil, "", 200, &state)
	if state.CanCreate == nil || *state.CanCreate || len(state.Cases) != 1 {
		t.Fatal("expected one scoped incident without creation access")
	}
	id := state.Cases[0].ID
	var preview app.Preview
	call("d", w, "POST preview", obj{"case_id": id, "rule": seed.B}, "", 200, &preview)
	var test app.Test
	call("d", w, "POST tests", app.Test{CaseID: id, Rule: seed.B, Positive: []string{"e06"}, Negative: []string{"e03", "e04"}, Snapshot: preview.Candidate.Snapshot}, "", 200, &test)
	var bundle struct{ Data string }
	call("d", w, "POST bundles/preview", obj{"id": test.ID}, "", 200, &bundle)
	if bundle.Data == "" {
		t.Fatal("missing export")
	}
	call("d", w, "POST bundles/inspect", bundle, "", 200, nil)
	call("d", w, "POST bundles/open", bundle, "", 403, nil)
	call("d", w, "GET cases/"+id+"/handoff", nil, "", 200, nil)
	checkCount(2)
	call("e", w, "POST bundles/open", bundle, "", 200, &dest)
	if !strings.HasPrefix(dest.Workspace, "review-") {
		t.Fatal("expected new reviewed workspace")
	}
	checkCount(3)
	var rev struct{ Snapshot, Digest string }
	call("d", w, "POST revisions", obj{"rule": seed.B}, "", 200, &rev)
	if rev.Snapshot == "" || rev.Digest == "" {
		t.Fatal("scoped preview unavailable")
	}
	activate := obj{"rule": seed.B, "snapshot": rev.Snapshot, "activate": true}
	call("d", w, "POST revisions", activate, rev.Digest, 403, nil)
	checkCount(3)
	// A global administrator must review the same bytes personally. Neither
	// creation rights nor the digest allow replaying another actor's preview.
	call("e", w, "POST revisions", activate, rev.Digest, 409, nil)
	checkCount(3)
	scoped := rev
	call("e", w, "POST revisions", obj{"rule": seed.B}, "", 200, &rev)
	if rev.Snapshot == scoped.Snapshot || rev.Digest != scoped.Digest {
		t.Fatal("expected an actor-specific preview of the same revision")
	}
	activate["snapshot"] = rev.Snapshot
	call("e", w, "POST revisions", activate, rev.Digest, 200, &dest)
	if dest.Workspace == w || !strings.HasPrefix(dest.Workspace, "local-") {
		t.Fatal("expected new revision workspace")
	}
	checkCount(4)
}
