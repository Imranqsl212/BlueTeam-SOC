package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"bluesoc/internal/model"
)

func TestGroupingIntervalInCopy(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join("../../testdata/third-export", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	seed := Seed{A: read("rule-a.yml"), B: read("rule-b.yml"), Data: `{"id":"after","ts":"2026-03-10T09:01:00Z","kind":"process_start","Image":"C:\\Lab\\LedgerExport.exe","ParentImage":"C:\\Lab\\SheetViewer.exe"}
{"id":"before","ts":"2026-03-10T11:00:59.999999999+02:00","kind":"process_start","Image":"C:\\Lab\\LedgerExport.exe","ParentImage":"C:\\Lab\\SheetViewer.exe"}
{"id":"context","ts":"2026-03-10T09:00:40Z","kind":"login"}`}
	file := filepath.Join(t.TempDir(), "grouping.db")
	store, err := Open(file, seed, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if store != nil {
			store.DB.Close()
		}
	})
	if err = store.Bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	const host = "127.0.0.1:8124"
	call := func(w, path string, input obj, digest string, status int, result any) {
		t.Helper()
		method := "GET"
		var b bytes.Buffer
		if input != nil {
			method = "POST"
			if err := json.NewEncoder(&b).Encode(input); err != nil {
				t.Fatal(err)
			}
		}
		r := httptest.NewRequest(method, "http://"+host+"/api/v1/"+path, &b)
		r.Header.Set("X-Workspace", w)
		r.Header.Set("Origin", "http://"+host)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("If-Match", digest)
		rec := httptest.NewRecorder()
		store.Handler(host, http.NotFoundHandler()).ServeHTTP(rec, r)
		if rec.Code != status {
			t.Fatalf("%s wanted %d got %d: %s", path, status, rec.Code, rec.Body.String())
		}
		if result != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), result); err != nil {
				t.Fatal(err)
			}
		}
	}
	check := func(w string, minutes, count int) []model.Case {
		t.Helper()
		var s struct {
			Minutes int
			Cases   []model.Case
		}
		call(w, "state", nil, "", 200, &s)
		if s.Minutes != minutes || len(s.Cases) != count {
			t.Fatal(s)
		}
		return s.Cases
	}
	check(Demo, 5, 1)
	for _, m := range []int{-1, 0, 2, 10} {
		call(Demo, "revisions", obj{"rule": seed.A, "minutes": m}, "", 400, nil)
	}
	var preview struct{ Snapshot, Digest string }
	call(Demo, "revisions", obj{"rule": seed.A, "minutes": 1}, "", 200, &preview)
	change := obj{"rule": seed.A, "minutes": 1, "snapshot": preview.Snapshot, "activate": true}
	var copy struct{ Workspace string }
	call(Demo, "revisions", change, preview.Digest, 200, &copy)
	w := copy.Workspace
	if w == "" || w == Demo {
		t.Fatal("interval change must create a new workspace")
	}
	check(Demo, 5, 1)
	cs := check(w, 1, 2)
	if !slices.Equal(cs[0].EventIDs, []string{"after"}) || !slices.Equal(cs[1].EventIDs, []string{"context", "before"}) ||
		cs[0].Start != "2026-03-10T09:01:00Z" || cs[1].End != cs[0].Start || cs[0].End != "2026-03-10T09:02:00Z" {
		t.Fatal(cs)
	}
	call(w, "assist", obj{"case_id": cs[0].ID, "version": cs[0].Version, "op": "inspect"}, "", 200, nil)
	if err = store.DB.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(file, seed, false)
	if err != nil {
		t.Fatal(err)
	}
	call(w, "imports", obj{"source": "demo-win-01", "host": "LAB-01", "user": "demo-analyst", "product": "windows", "append": true, "data": `{"id":"later","ts":"2026-03-10T09:02:00Z","kind":"process_start","Image":"C:\\Lab\\LedgerExport.exe"}`}, "", 200, nil)
	check(w, 1, 3)
	// Omission inherits the prior interval. Changing it after preview is stale.
	call(w, "revisions", obj{"rule": seed.B}, "", 200, &preview)
	change = obj{"rule": seed.B, "snapshot": preview.Snapshot, "activate": true, "minutes": 5}
	call(w, "revisions", change, preview.Digest, 409, nil)
	delete(change, "minutes")
	call(w, "revisions", change, preview.Digest, 200, &copy)
	check(copy.Workspace, 1, 2)
	check(w, 1, 3)
}
