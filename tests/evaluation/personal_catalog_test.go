package evaluation_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/app"
	"bluesoc/internal/providers/adapters"
)

// Two personal dynamic catalogs use the same route ID in the same workspace.
// Pause one refresh while the other actor discovers and uses a model. The
// local peers are synthetic. Neither a real model nor PostgreSQL is required.
func TestPersonalCatalogIsolation(t *testing.T) {
	dir := t.TempDir()
	db, err := app.Open(filepath.Join(dir, "catalog.db"), app.Seed{
		A: rule, B: rule, Data: `{"id":"primer","ts":"2026-11-11T10:40:00Z","kind":"login"}`,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	if err := db.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}

	type account struct {
		id, tag, session string
		output           int
		lists, runs      atomic.Int32
	}
	a := &account{id: "ochre", tag: "clay:umber", output: 5}
	b := &account{id: "cobalt", tag: "clay:azure", output: 8}
	paused, release := make(chan struct{}), make(chan struct{})
	type obj = map[string]any
	var policy, profiles []obj
	for _, p := range []*account{a, b} {
		p.session = fmt.Sprintf("%x", sha256.Sum256([]byte(rand.Text())))
		policy = append(policy, obj{"id": p.id, "role": "analyst", "token_sha256": fmt.Sprintf("%x", sha256.Sum256([]byte(p.session))), "workspaces": []string{app.Demo}})
		peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "" {
				t.Error("session forwarded to fake model")
			}
			w.Header().Set("Content-Type", "application/json")
			switch r.Method + " " + r.URL.Path {
			case "GET /api/tags":
				if p.lists.Add(1) > 1 {
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
					return
				}
				if p == a {
					close(paused)
					select {
					case <-release:
					case <-ctx.Done():
						return
					}
				}
				json.NewEncoder(w).Encode(obj{"models": []obj{{"model": p.tag}}})
			case "POST /api/generate":
				var in struct{ Model, Prompt string }
				if p.runs.Add(1) != 1 || json.NewDecoder(r.Body).Decode(&in) != nil || in.Model != p.tag || !strings.Contains(in.Prompt, "synthetic case") {
					t.Error("cross-account or repeated dispatch")
					w.WriteHeader(400)
					return
				}
				json.NewEncoder(w).Encode(obj{"model": p.tag, "done": true, "done_reason": "stop", "response": `{"transfer_established":false}`, "prompt_eval_count": 19, "eval_count": p.output})
			default:
				t.Error("unexpected endpoint")
				w.WriteHeader(404)
			}
		}))
		t.Cleanup(peer.Close)
		profiles = append(profiles, obj{"workspace": app.Demo, "actor": p.id, "output_tokens": 48, "providers": []obj{{"id": "bench", "kind": "ollama", "base_url": peer.URL}}})
	}
	private := func(name string, v any) string {
		t.Helper()
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, name)
		if err = os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	auth, err := access.Load(private("users.json", policy))
	if err != nil {
		t.Fatal(err)
	}
	if err = db.EnableProviders(ctx, private("profiles.json", obj{"local_only": true, "profiles": profiles})); err != nil {
		t.Fatal(err)
	}
	handler := auth.Wrap(db.Handler("127.0.0.1", nil))
	call := func(p *account, path, body string) *httptest.ResponseRecorder {
		method := http.MethodPost
		if body == "" {
			method = http.MethodGet
		}
		r := httptest.NewRequestWithContext(ctx, method, "http://127.0.0.1/api/v1/providers"+path, strings.NewReader(body))
		r.Header.Set("Origin", "http://127.0.0.1")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Workspace", app.Demo)
		r.Header.Set("Authorization", "Bearer "+p.session)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec
	}
	inspect := func(p *account, cached, used bool) {
		t.Helper()
		resp := call(p, "", "")
		var settings struct {
			Personal bool
			Profiles []struct {
				ID      string
				Catalog *adapters.Catalog
			}
			Tokens adapters.Usage
		}
		if resp.Code != 200 || resp.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(resp.Body.Bytes(), &settings) != nil ||
			!settings.Personal || len(settings.Profiles) != 1 || settings.Profiles[0].ID != "bench" || strings.Contains(resp.Body.String(), "127.0.0.1") {
			t.Fatal("unexpected personal provider settings")
		}
		cat := settings.Profiles[0].Catalog
		if cached != (cat != nil) || cached && (cat.Total != 1 || len(cat.Models) != 1 || cat.Models[0].ID != p.tag) {
			t.Fatal("model catalog escaped its owner")
		}
		expected := adapters.Usage{OutputLimit: 48}
		if used {
			expected.InputTokens = 19
			expected.OutputTokens = uint64(p.output)
			expected.OutputDebited = uint64(p.output)
		}
		if settings.Tokens != expected {
			t.Fatal("usage escaped its owner")
		}
	}
	compare := func(p, target *account) {
		t.Helper()
		resp := call(p, "/compare", fmt.Sprintf(`{"choices":[{"id":"bench","model":%q}]}`, target.tag))
		if p != target {
			if resp.Code != 400 {
				t.Fatal("other account's catalog authorized a dispatch")
			}
			return
		}
		var trials []adapters.Trial
		if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &trials) != nil || len(trials) != 1 || !trials[0].Verified || trials[0].Model != p.tag {
			t.Fatal("personal simulator trial failed")
		}
	}

	const refresh = `{"id":"bench"}`
	ready := make(chan *httptest.ResponseRecorder, 1)
	go func() { ready <- call(a, "/test", refresh) }()
	select {
	case <-paused:
	case <-ready:
		t.Fatal("first catalog returned before reaching simulator")
	case <-ctx.Done():
		t.Fatal("first catalog never started")
	}
	if call(b, "/test", refresh).Code != 200 {
		t.Fatal("competing personal discovery failed")
	}
	inspect(a, false, false)
	inspect(b, true, false)
	compare(a, b)
	compare(b, b)
	inspect(a, false, false)
	inspect(b, true, true)
	close(release)
	select {
	case result := <-ready:
		if result.Code != 200 {
			t.Fatal("first discovery failed")
		}
	case <-ctx.Done():
		t.Fatal("first discovery stalled")
	}
	compare(b, a)
	compare(a, a)
	if call(a, "/test", refresh).Code != 400 {
		t.Fatal("failed refresh appeared successful")
	}
	for _, p := range []*account{a, b} {
		inspect(p, true, true)
		for _, action := range []string{"providers/test", "providers/compare"} {
			var count int
			if err := db.DB.QueryRowContext(ctx, "SELECT count(*) FROM audit WHERE w=? AND actor=? AND action=?", app.Demo, p.id, action).Scan(&count); err != nil || count != 1 {
				t.Fatal("audit included a failed operation or omitted a committed one", action, err)
			}
		}
	}
	if a.lists.Load() != 2 || b.lists.Load() != 1 || a.runs.Load() != 1 || b.runs.Load() != 1 {
		t.Fatal("unexpected catalog or generation requests")
	}
	t.Log("private_catalogs=2 one_shared_route_id=true catalog_requests=3 failed_refreshes=1 simulated_generations=2 real_generations=0 audit_successes=4 output_debits=5,8")
}
