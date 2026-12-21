package access_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bluesoc/internal/access"
)

// Each repeated character stands in for a synthetic test identity. No random,
// deployed or externally supplied credentials participate in these tests.
func account(role, letter, workspaces string) string {
	digest := sha256.Sum256([]byte(strings.Repeat(letter, 64)))
	return fmt.Sprintf(`{"id":"test-%s","role":"%s","token_sha256":"%x","workspaces":%s}`, letter, role, digest, workspaces)
}

func file(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func policy(t *testing.T) *access.Policy {
	t.Helper()
	entries := []string{
		account("viewer", "a", `["training"]`),
		account("analyst", "b", `["training","second"]`),
		account("approver", "c", `["training"]`),
		account("admin", "d", `["training"]`),
		account("admin", "e", `["*"]`),
	}
	p, err := access.Load(file(t, "["+strings.Join(entries, ",")+"]"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadRejectsAmbiguousOrPublicConfiguration(t *testing.T) {
	a := account("viewer", "a", `["training"]`)
	b := account("analyst", "b", `["training"]`)
	bad := []string{
		"", "null", "[]", "[null]", "[" + a + "][]", "[" + a + "," + a + "]",
		"[" + a + "," + strings.Replace(b, "test-b", "test-a", 1) + "]",
		"[" + a + "," + strings.Replace(a, "test-a", "test-2", 1) + "]",
		"[" + strings.Replace(a, `"id":`, `"id":"first","id":`, 1) + "]",
		"[" + strings.Replace(a, `"id"`, `"ID"`, 1) + "]",
		"[" + strings.Replace(a, `"token_sha256"`, `"extra":"CANARY","token_sha256"`, 1) + "]",
		"[" + strings.Replace(a, `"token_sha256":"`, `"token_sha256":"?`, 1) + "]",
		"[" + strings.Replace(a, "test-a", "", 1) + "]",
		"[" + account("analyst", "a", `["*"]`) + "]",
		"[" + account("admin", "a", `["*","training"]`) + "]",
		"[" + account("viewer", "a", `[]`) + "]",
		"[" + account("viewer", "a", `["one","one"]`) + "]",
		"[" + account("viewer", "a", `["one two"]`) + "]",
		"[" + account("administrator", "a", `["one"]`) + "]",
		strings.Repeat(" ", 1<<20) + "[" + a + "]",
	}
	for i, s := range bad {
		p, err := access.Load(file(t, s))
		if err == nil || p != nil || strings.Contains(err.Error(), "CANARY") {
			t.Fatalf("invalid policy case %d", i)
		}
	}
	path := file(t, "["+a+"]")
	if err := os.Symlink(path, path+".link"); err != nil {
		t.Fatal(err)
	}
	if _, err := access.Load(path + ".link"); err == nil {
		t.Fatal("accepted symlink")
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := access.Load(path); err == nil {
		t.Fatal("accepted group or world access")
	}
	if err := os.Chmod(path, 0400); err != nil {
		t.Fatal(err)
	}
	if _, err := access.Load(path); err != nil {
		t.Fatal(err)
	}
}

func request(letter, workspace, route, body string) *http.Request {
	method, path, _ := strings.Cut(route, " ")
	r := httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body))
	if letter != "" {
		r.Header.Set("Authorization", "Bearer "+strings.Repeat(letter, 64))
	}
	r.Header.Set("X-Workspace", workspace)
	return r
}

func check(t *testing.T, p *access.Policy, r *http.Request, status int, wantBody string) access.Identity {
	t.Helper()
	var seen access.Identity
	called := false
	target := http.HandlerFunc(func(out http.ResponseWriter, q *http.Request) {
		called = true
		var ok bool
		seen, ok = access.From(q.Context())
		if !ok || !seen.Allows(q.Header.Get("X-Workspace")) {
			t.Fatal("missing authorized identity")
		}
		if q.Header.Get("Authorization") != "" || q.Header.Get("Cookie") != "" {
			t.Fatal("forwarded credential")
		}
		data, err := io.ReadAll(q.Body)
		if err != nil || string(data) != wantBody {
			t.Fatal("authorized request body changed")
		}
		out.WriteHeader(204)
	})
	out := httptest.NewRecorder()
	p.Wrap(target).ServeHTTP(out, r)
	if out.Code != status || called != (status == 204) {
		t.Fatalf("%s %s got %d expected %d", r.Method, r.URL.Path, out.Code, status)
	}
	if status != 204 && (!json.Valid(out.Body.Bytes()) || strings.Contains(out.Body.String(), "CANARY") || out.Header().Get("Cache-Control") != "no-store") {
		t.Fatal("unexpected denial response")
	}
	return seen
}

func TestCredentialsAndScope(t *testing.T) {
	p := policy(t)
	if _, ok := access.From(context.Background()); ok {
		t.Fatal("implicit identity")
	}
	for _, auth := range []string{"", "Bearer CANARY", "Bearer " + strings.Repeat("x", 64), "Bearer " + strings.Repeat("A", 64), "Bearer " + strings.Repeat("a", 65)} {
		r := request("", "training", "GET state", "")
		r.Header.Set("Authorization", auth)
		r.Header.Set("Cookie", "token=CANARY")
		check(t, p, r, 401, "")
	}
	r := request("a", "training", "GET state", "")
	r.Header.Add("Authorization", r.Header.Get("Authorization"))
	check(t, p, r, 401, "")
	r = request("a", "training", "GET state", "")
	r.Header.Add("X-Workspace", "training")
	check(t, p, r, 403, "")
	for _, w := range []string{"", "second", "*", "training,second", "training "} {
		check(t, p, request("a", w, "GET state", ""), 403, "")
	}
	check(t, p, request("d", "second", "GET state", ""), 403, "")
	check(t, p, request("e", "second", "GET state", ""), 204, "")
	check(t, p, request("e", "", "GET state", ""), 403, "")
	r = request("b", "training", "GET state", "")
	r.Header.Set("Cookie", "ignore=CANARY")
	id := check(t, p, r, 204, "")
	if id.ID != "test-b" || id.Role != "analyst" || !id.Allows("second") || id.Allows("third") {
		t.Fatal("identity does not match policy")
	}
	if _, ok := access.From(r.Context()); ok {
		t.Fatal("mutated caller context")
	}
	for _, path := range []string{"/", "/health"} {
		out := httptest.NewRecorder()
		p.Wrap(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
			if _, ok := access.From(q.Context()); ok {
				t.Fatal("public request got identity")
			}
			w.WriteHeader(204)
		})).ServeHTTP(out, httptest.NewRequest("GET", path, nil))
		if out.Code != 204 {
			t.Fatal("public path blocked")
		}
	}
}

func TestRouteMatrix(t *testing.T) {
	p := policy(t)
	for _, set := range []struct {
		roles  string
		routes []string
	}{
		{"abcde", []string{"GET state", "GET health", "GET ingestion/health", "GET live", "GET library", "GET academy", "GET events?kind=login", "GET events/detail?id=one", "GET cases/example/replay"}},
		{"bde", []string{"PATCH cases/example", "POST tests", "POST preview", "POST tests/example/run", "POST library", "POST academy"}},
		{"bcde", []string{"POST questions"}},
		{"abcde", []string{"GET coverage"}},
		{"de", []string{"GET automation", "POST automation"}},
		{"de", []string{"GET cases/example/handoff", "POST imports", "POST bundles/open", "POST bundles/inspect", "POST bundles/preview", "GET revisions", "POST revisions", "GET cases//replay", "GET cases/example/replay/other", "GET new-route", "POST events", "DELETE cases/example"}},
	} {
		for _, route := range set.routes {
			for _, letter := range []string{"a", "b", "c", "d", "e"} {
				want := 403
				if strings.Contains(set.roles, letter) {
					want = 204
				}
				check(t, p, request(letter, "training", route, ""), want, "")
			}
		}
	}
}

func TestSimulationRoles(t *testing.T) {
	p := policy(t)
	for _, test := range []struct{ roles, body string }{
		{"bc", `{"op":"inspect","case_id":"case-1","version":1}`},
		{"bc", `{"op":"cancel"}`},
		{"b", `{"op":"prepare"}`},
		{"c", `{"op":"approve"}`},
		{"c", `{"op":"reject"}`},
		{"c", `{"op":"simulate"}`},
		{"", `{"op":"unexpected"}`},
		{"", `{"op":"prepare","op":"approve"}`},
		{"", `{"op":"inspect","Op":"simulate"}`},
		{"", `{"op":"inspect"}{}`},
		{"", strings.Repeat(" ", 8192) + `{"op":"inspect"}`},
	} {
		for _, letter := range []string{"a", "b", "c"} {
			want := 403
			if strings.Contains(test.roles, letter) {
				want = 204
			}
			check(t, p, request(letter, "training", "POST assist", test.body), want, test.body)
		}
	}
}

func TestWorkspaceCreationCapability(t *testing.T) {
	if !access.MayCreate(context.Background()) {
		t.Fatal("ungated Lite must remain usable")
	}
	if (access.Identity{Role: "admin"}).CanCreate() {
		t.Fatal("unscoped identity granted creation")
	}
	p := policy(t)
	for _, letter := range []string{"a", "b", "c", "d", "e"} {
		invoked := false
		target := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			invoked = true
			id, ok := access.From(r.Context())
			if !ok || id.CanCreate() != (letter == "e") || access.MayCreate(r.Context()) != id.CanCreate() {
				t.Fatalf("incorrect workspace creation capability for %s", id.ID)
			}
		})
		p.Wrap(target).ServeHTTP(httptest.NewRecorder(), request(letter, "training", "GET state", ""))
		if !invoked {
			t.Fatal("expected scoped request")
		}
	}
}
