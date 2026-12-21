//go:build darwin || linux

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"bluesoc/internal/app"
	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
)

var clock = time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
var fixture = metrics{OS: "darwin", Arch: "arm64", CPUs: 4, Goroutines: 1, Heap: 4096}

func call(t *testing.T, path string, which []string, sensor func() (time.Time, metrics)) report {
	t.Helper()
	var output bytes.Buffer
	if err := run(append([]string{"-queue", path}, which...), &output, io.Discard, sensor); err != nil {
		t.Fatal(err)
	}
	var result report
	if err := json.Unmarshal(output.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestNoImplicitCollection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "health.jsonl")
	sensor := func() (time.Time, metrics) { t.Fatal("unexpected sample"); return time.Time{}, metrics{} }
	for _, args := range [][]string{nil, {"-collect"}, {"-queue", path}, {"-collect", "-queue", path}, {"-queue", path, "-collect", "-host-alias", "a b"}, {"-queue", path, "-collect", "-status"}} {
		if err := run(args, io.Discard, io.Discard, sensor); err == nil {
			t.Fatal("accepted invalid options", args)
		}
	}
	if s := call(t, path, []string{"-status"}, sensor); s.Records != 0 || s.Appended {
		t.Fatal(s)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("queue created by status")
	}
}

func TestOfflineRestartAndIngest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "local", "health.jsonl")
	args := []string{"-collect", "-host-alias", "station-9"}
	sampleA := func() (time.Time, metrics) { return clock, fixture }
	sampleB := func() (time.Time, metrics) { m := fixture; m.OS = "linux"; return clock.Add(time.Minute), m }
	if s := call(t, path, args, sampleA); !s.Appended || s.Records != 1 {
		t.Fatal(s)
	}
	if s := call(t, path, args, sampleA); s.Appended || !s.Duplicate || s.Records != 1 {
		t.Fatal(s)
	}
	if s := call(t, path, args, sampleB); !s.Appended || s.Records != 2 {
		t.Fatal(s)
	}
	if s := call(t, path, []string{"-status"}, nil); s.Records != 2 || s.Last != "2026-01-01T09:01:00Z" {
		t.Fatal(s)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0600 {
		t.Fatal("expected private queue", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for i := range 2 {
		result, err := ingest.Read(bytes.NewReader(data), ingest.Settings{Workspace: "sandbox", Source: "health"}, clock, func(e model.Event, raw []byte) (string, error) {
			if e.Host != "station-9" || e.Product != "soc-observe" || e.Kind != "collector_health" || e.User != "" || !strings.HasPrefix(e.ID, "observe-") || len(e.Attrs) != 5 {
				t.Fatal("wrong event shape", e)
			}
			if first, ok := seen[e.ID]; ok {
				if first != string(raw) {
					t.Fatal("changed retry")
				}
				return "duplicate", nil
			}
			seen[e.ID] = string(raw)
			return "accepted", nil
		})
		if err != nil || result.Invalid != 0 || result.Accepted != 2-i*2 || result.Duplicates != i*2 {
			t.Fatal(result, err)
		}
	}
}

func TestBoundsCorruptionAndLocking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "health.jsonl")
	var body bytes.Buffer
	for i := range maxRows {
		row, err := line("station", clock.Add(time.Duration(i)*time.Minute), fixture)
		if err != nil {
			t.Fatal(err)
		}
		body.Write(row)
	}
	sample := func() (time.Time, metrics) { return clock.Add(24 * time.Hour), fixture }
	for _, contents := range []string{body.String(), body.String()[:body.Len()-1], strings.Repeat("x", maxBytes+1), strings.Replace(body.String(), "station", "changed", 1), "unrelated\n"} {
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := enqueue(path, "station", sample); err == nil {
			t.Fatal("accepted full or corrupt queue")
		}
		current, err := os.ReadFile(path)
		if err != nil || string(current) != contents {
			t.Fatal("lost queue contents", err)
		}
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	lock, err := os.OpenFile(path+".lock", os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if _, err = enqueue(path, "station", sample); err == nil {
		t.Fatal("expected busy")
	}
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = enqueue(path, "station", sample); err != nil {
		t.Fatal(err)
	}
}

func TestManualImportAndSearch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.jsonl")
	call(t, path, []string{"-collect", "-host-alias", "station"}, func() (time.Time, metrics) { return clock, fixture })
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	const dir = "../../testdata/third-export/"
	store, err := app.Open(filepath.Join(t.TempDir(), "app.db"), app.Seed{Data: read(dir + "events.jsonl"), A: read(dir + "rule-a.yml"), B: read(dir + "rule-b.yml")}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err = store.Bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	const host = "127.0.0.1:8123"
	h := store.Handler(host, http.NotFoundHandler())
	w := app.Demo
	for i := range 2 {
		body, err := json.Marshal(map[string]any{"source": "health", "data": read(path), "append": i == 1, "product": "windows"})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "http://"+host+"/api/v1/imports", bytes.NewReader(body))
		req.Header.Set("X-Workspace", w)
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		var result struct {
			Workspace string
			Summary   ingest.Summary
		}
		if out.Code != 200 || json.Unmarshal(out.Body.Bytes(), &result) != nil || result.Summary.Accepted != 1-i || result.Summary.Duplicates != i {
			t.Fatal(out.Body.String())
		}
		w = result.Workspace
	}
	found, err := store.Search(t.Context(), w, "kind=collector_health&host=station")
	if err != nil {
		t.Fatal(err)
	}
	got := found.(map[string]any)["events"].([]model.Event)
	if len(got) != 1 || got[0].Attrs["os"] != "darwin" || got[0].Product != "soc-observe" {
		t.Fatal(got)
	}
}
