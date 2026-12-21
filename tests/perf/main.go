// Command perf exercises the real Lite handler and SQLite store without
// opening a listener or touching an analyst database.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"bluesoc/internal/app"
	"bluesoc/internal/detect"
	"bluesoc/internal/ingest"
	"bluesoc/internal/model"

	"github.com/mattn/go-sqlite3"
)

const (
	host       = "127.0.0.1:8123"
	seed       = 42027
	batchLimit = 10000
	samples    = 100
)

type result struct {
	Events, Workspaces, Accepted, Duplicates, AlertsA, MatchesB int
	StartupMS, ImportMS, RowsPerSecond, RetryMS, EvalBMS        float64
	Queries                                                     int
	P50MS, P95MS                                                float64
	DatabaseBytes, ProcessPeakRSSBytes                          int64
	Failure                                                     string
}

type batch struct {
	workspace    string
	first, count int
}

var base = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func timestamp(i int) string {
	return base.Add(time.Duration(i) * time.Millisecond).Format(time.RFC3339Nano)
}
func generate(first, count int) string {
	rng := rand.New(rand.NewPCG(seed, uint64(first)))
	var buf strings.Builder
	for i := first; i < first+count; i++ {
		image, parent := "Updater.exe", "Scheduler.exe"
		if i%10 == 0 {
			image = "LedgerExport.exe"
		}
		if i%20 == 0 {
			parent = "SheetViewer.exe"
		}
		fmt.Fprintf(&buf, `{"id":"item-%d","ts":"%s","kind":"process_start","proc":"run-%d","Image":"C:\\Bench\\%s","ParentImage":"C:\\Bench\\%s","bytes":%d}`, i, timestamp(i), i, image, parent, rng.Uint32())
		buf.WriteByte('\n')
	}
	return buf.String()
}

func call(h http.Handler, w, path string, body any, dest any) error {
	var buf bytes.Buffer
	method := "GET"
	if body != nil {
		method = "POST"
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			return err
		}
	}
	req := httptest.NewRequest(method, "http://"+host+path, &buf)
	req.Header.Set("X-Workspace", w)
	req.Header.Set("Origin", "http://"+host)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		return fmt.Errorf("%s %d: %.200s", path, rec.Code, rec.Body.String())
	}
	return json.Unmarshal(rec.Body.Bytes(), dest)
}

func ingestBatch(h http.Handler, b *batch, r *result, rule *detect.Rule) error {
	data := generate(b.first, b.count)
	payload := map[string]any{"source": "test-source", "host": "test-host", "product": "windows", "user": "test-user", "data": data}
	var response struct {
		Workspace string
		Summary   ingest.Summary
	}
	start := time.Now()
	if err := call(h, app.Demo, "/api/v1/imports", payload, &response); err != nil {
		return err
	}
	r.ImportMS += elapsedMS(start)
	b.workspace = response.Workspace
	s := response.Summary
	if s.Accepted != b.count || s.Conflicts+s.Duplicates+s.Invalid != 0 || !strings.HasPrefix(b.workspace, "local-") {
		return fmt.Errorf("unexpected import result %+v", response)
	}
	r.Workspaces++
	r.Accepted += s.Accepted
	payload["append"] = true
	response.Summary = ingest.Summary{}
	start = time.Now()
	if err := call(h, b.workspace, "/api/v1/imports", payload, &response); err != nil {
		return err
	}
	r.RetryMS += elapsedMS(start)
	s = response.Summary
	if s.Duplicates != b.count || s.Accepted+s.Conflicts+s.Invalid != 0 || response.Workspace != b.workspace {
		return fmt.Errorf("unexpected retry result %+v", response)
	}
	r.Duplicates += s.Duplicates
	var state struct {
		Count int
		Cases []model.Case
	}
	if err := call(h, b.workspace, "/api/v1/state", nil, &state); err != nil {
		return err
	}
	if state.Count != b.count || len(state.Cases) != 1 || len(state.Cases[0].Alerts) != (b.count+9)/10 {
		return fmt.Errorf("unexpected incident or alert count after retry for %d rows", b.count)
	}
	r.AlertsA += len(state.Cases[0].Alerts)

	// Isolate B's predicate evaluation from parsing, JSON and database I/O.
	cfg := ingest.Settings{Workspace: b.workspace, Source: "test-source", Host: "test-host", Product: "windows", User: "test-user"}
	events := make([]model.Event, 0, b.count)
	_, err := ingest.Read(strings.NewReader(data), cfg, base, func(e model.Event, _ []byte) (string, error) {
		events = append(events, e)
		return "accepted", nil
	})
	if err != nil {
		return err
	}
	matches := 0
	start = time.Now()
	for _, e := range events {
		if rule.Eval(e).Match {
			matches++
		}
	}
	r.EvalBMS += elapsedMS(start)
	if len(events) != b.count || matches != (b.count+19)/20 {
		return fmt.Errorf("B matched %d of %d in batch", matches, len(events))
	}
	r.MatchesB += matches
	return nil
}

func elapsedMS(t time.Time) float64 { return float64(time.Since(t)) / 1e6 }

func measureSearch(h http.Handler, batches []batch, r *result) error {
	rng := rand.New(rand.NewPCG(seed, 1))
	times := make([]float64, 0, samples)
	// Every workspace gets one warm-up, followed by 100 measured pages.
	for i := -len(batches); i < samples; i++ {
		b := batches[(i+len(batches))%len(batches)]
		offset := rng.IntN(b.count)
		first := b.first + offset
		var page struct{ Events []model.Event }
		path := "/api/v1/events?host=test-host&from=" + timestamp(first)
		started := time.Now()
		if err := call(h, b.workspace, path, nil, &page); err != nil {
			return err
		}
		ms := elapsedMS(started)
		if len(page.Events) != min(100, b.count-offset) || page.Events[0].ID != fmt.Sprintf("item-%d", first) ||
			page.Events[0].Workspace != b.workspace {
			return fmt.Errorf("unexpected first event or page size for %s", path)
		}
		if i >= 0 {
			times = append(times, ms)
		}
	}
	slices.Sort(times)
	r.Queries = len(times)
	r.P50MS, r.P95MS = times[49], times[94]
	return nil
}

func measure(r *result, input app.Seed) error {
	dir, err := os.MkdirTemp("", "bluesoc-perf-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	filename := filepath.Join(dir, "perf.db")
	started := time.Now()
	store, err := app.Open(filename, input, false)
	if err != nil {
		return err
	}
	defer store.DB.Close()
	if err = store.Bootstrap(context.Background()); err != nil {
		return err
	}
	h := store.Handler(host, http.NotFoundHandler())
	var health struct{ Status string }
	if err = call(h, app.Demo, "/health", nil, &health); err != nil {
		return err
	}
	var demo struct {
		Count int
		Cases []model.Case
	}
	if err = call(h, app.Demo, "/api/v1/state", nil, &demo); err != nil {
		return err
	}
	if health.Status != "ready" || demo.Count != 8 || len(demo.Cases) != 1 {
		return fmt.Errorf("unusable demo")
	}
	r.StartupMS = elapsedMS(started)
	rule, err := detect.Parse(input.B)
	if err != nil {
		return err
	}
	var batches []batch
	for i := 0; i < r.Events; i += batchLimit {
		b := batch{first: i, count: min(batchLimit, r.Events-i)}
		if err = ingestBatch(h, &b, r, rule); err != nil {
			return fmt.Errorf("batch at %d: %w", i, err)
		}
		batches = append(batches, b)
	}
	r.RowsPerSecond = float64(r.Accepted) * 1000 / r.ImportMS
	if err = measureSearch(h, batches, r); err != nil {
		return err
	}
	stat, err := os.Stat(filename)
	if err != nil {
		return err
	}
	r.DatabaseBytes = stat.Size()
	r.ProcessPeakRSSBytes = peakRSS()
	return nil
}

func main() {
	n := flag.Int("events", 0, "single scale (1 to 250000), default runs 10000 then 100000")
	flag.Parse()
	if *n < 0 || *n > 250000 || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	scales := []int{10000, 100000}
	if *n > 0 {
		scales = []int{*n}
	}
	var input app.Seed
	for name, out := range map[string]*string{"events.jsonl": &input.Data, "rule-a.yml": &input.A, "rule-b.yml": &input.B} {
		data, err := os.ReadFile(filepath.Join("testdata", "third-export", name))
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		*out = string(data)
	}
	cpu, ram := hardware()
	buildMode := "unknown"
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "-buildmode" {
				buildMode = setting.Value
			}
		}
	}
	sqlite, _, _ := sqlite3.Version()
	fmt.Printf("Lite %s/%s %s cpu=%q logical_cpus=%d gomaxprocs=%d ram_bytes=%d\n", runtime.GOOS, runtime.GOARCH, runtime.Version(), cpu, runtime.NumCPU(), runtime.GOMAXPROCS(0), ram)
	fmt.Printf("buildmode=%s sqlite=%s engine=%s mapping=%s\n", buildMode, sqlite, detect.EngineVersion, detect.MappingVersion)
	fmt.Printf("seed=%d runs=1 per scale, serial, in-process HTTP, fresh SQLite per scale, <=%d rows per workspace, one warm-up query per workspace, RSS is process high-water, -1 means unavailable\n", seed, batchLimit)
	failed := false
	for _, scale := range scales {
		r := result{Events: scale}
		if err := measure(&r, input); err != nil {
			r.Failure = err.Error()
			failed = true
		}
		if err := json.NewEncoder(os.Stdout).Encode(r); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	if failed {
		os.Exit(1)
	}
}
