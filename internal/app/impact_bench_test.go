//go:build impactbench && (darwin || linux)

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/ruleimpact"
	"bluesoc/internal/serviceinput"
)

// These opt-in exercises use the production SQLite limits, HTTP handlers,
// evidence projection and file reader. They neither start workers nor inspect
// any host logs. Run each scale in its own process when measuring peak RSS.
type impactTrial struct {
	fixture                              *serviceTest
	Workspace, CaseID, Draft             string
	Total, BaseMatches, CandidateMatches int
}

func impactLite(t *testing.T, wide bool) impactTrial {
	t.Helper()
	f := serviceFixture(t)
	var rows strings.Builder
	at := time.Date(2026, 3, 10, 10, 0, 0, 0, time.UTC)
	for i := 0; i < maxRows-8; i++ {
		note := ""
		if wide && i == 0 {
			note = `,"note":"` + strings.Repeat("x", 220<<10) + `"`
		}
		fmt.Fprintf(&rows, `{"id":"preview-%05d","ts":"%s","kind":"process_start","Image":"C:\\Practice\\ReportReader.exe","ParentImage":"C:\\Practice\\Desk.exe"%s}`+"\n", i, serviceStamp(at.Add(time.Duration(i)*time.Second)), note)
	}
	automationImport(t, f.s, Demo, rows.String())
	var state struct {
		Count int
		Cases []model.Case
	}
	f.call(Demo, "state", nil, 200, &state)
	if state.Count != maxRows || len(state.Cases) != 1 {
		t.Fatal("expected the full Lite workspace and one case")
	}
	issue := state.Cases[0]
	var p Preview
	f.call(Demo, "preview", obj{"case_id": issue.ID, "rule": f.s.Seed.B}, 200, &p)
	f.call(Demo, "tests", Test{CaseID: issue.ID, Rule: f.s.Seed.B, Snapshot: p.Candidate.Snapshot, Positive: []string{"e06"}, Negative: []string{"e03", "e04"}}, 200, nil)
	return impactTrial{f, Demo, issue.ID, f.s.Seed.B, maxRows, 3, 1}
}

func impactServices(t *testing.T) impactTrial {
	t.Helper()
	f, end, saved := impactGatewayCase(t)
	// The spike fixture contains 16 gateway observations, 16 application
	// observations and one deploy. Add 1,000 more paired healthy requests,
	// then healthy application-only traffic, earlier than the incident.
	const gateways = 1000
	initial := f.storage()
	if initial.Records != 33 {
		t.Fatalf("expected 33 spike records, got %d", initial.Records)
	}
	application := serviceRowLimit - 33 - gateways
	for start := 0; start < application; start += serviceImportRows {
		n := min(serviceImportRows, application-start)
		minute := start / serviceImportRows
		page := apiMinuteRows(end.Add(time.Duration(-300+minute)*time.Minute), n, 0, false, 1_000_000+start)
		formats := []string{"app"}
		if start < gateways {
			formats = append(formats, "nginx")
		}
		receipts := f.importSamples(serviceTestSpace, "shop", page, formats...)
		for _, format := range formats {
			got := receipts[format]
			if got.Accepted != n || got.Invalid+got.Conflicts+got.Duplicates != 0 {
				t.Fatal("invalid import receipt", start, format, got)
			}
		}
	}
	final := f.storage()
	if final.WorkspaceRecords != serviceRowLimit || final.Records != serviceRowLimit || final.Expired != 0 || final.Bytes > serviceByteLimit {
		t.Fatalf("unexpected service limits %+v", final)
	}
	return impactTrial{f, serviceTestSpace, saved.CaseID, saved.Rule, serviceRowLimit, 16 + gateways, 3}
}

type impactReply struct {
	ID            string            `json:"id"`
	Tests         []Result          `json:"tests"`
	Report        ruleimpact.Report `json:"report"`
	code          int
	start, finish time.Time
}

func (trial impactTrial) analyze(ctx context.Context, ready chan<- struct{}) impactReply {
	payload := obj{"case_id": trial.CaseID, "scope": "history", "rule": trial.Draft}
	v := impactReply{start: time.Now()}
	if ready != nil {
		close(ready)
	}
	response := inferenceRequest(ctx, trial.fixture.h, trial.Workspace, http.MethodPost, "rule-impact", "", payload)
	v.finish = time.Now()
	v.code = response.Code
	if response.Code == 200 && json.Unmarshal(response.Body.Bytes(), &v) != nil {
		v.code = -1
	}
	return v
}

func (trial impactTrial) confirm(t *testing.T, v impactReply, prior string) string {
	t.Helper()
	r := v.Report
	if v.code != 200 || len(v.Tests) != 1 || !v.Tests[0].Pass || r.Status != ruleimpact.Pass || len(r.Limitations) != 0 || len(r.Snapshot) != 64 || r.Total != trial.Total ||
		r.BaseMatches != trial.BaseMatches || r.CandidateMatches != trial.CandidateMatches || len(r.Retained) != r.CandidateMatches ||
		len(r.Removed) != r.BaseMatches-r.CandidateMatches || len(r.Added)+len(r.Missed)+len(r.Unexpected) != 0 ||
		r.CandidateDigest != hash(trial.Draft) {
		t.Fatalf("impact HTTP %d, status %q, limitations %q, tests %d, total %d, matches %d to %d", v.code, r.Status, r.Limitations, len(v.Tests), r.Total, r.BaseMatches, r.CandidateMatches)
	}
	digest := hash(encode(r))
	if prior != "" && prior != digest {
		t.Fatal("identical evidence and expectations returned a different comparison")
	}
	return digest
}

func elapsedMS(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

type impactWorkerInput struct {
	Trial   impactTrial
	Seed    Seed
	Analyze bool
}

type impactWorkerOutput struct {
	ID, Digest string
	Times      []float64
}

// Child processes start in the test's private database directory. Both
// open the same seeded store, initialize the handler and check the row count.
// Only the measured child posts three historical comparisons, decodes the
// replies and checks identical reports. No fixture loading enters child RSS.
func impactWorker(t *testing.T) bool {
	t.Helper()
	if os.Getenv("BLUE_SOC_IMPACT_WORKER") != "1" {
		return false
	}
	var input impactWorkerInput
	if err := json.NewDecoder(io.LimitReader(os.Stdin, 128<<10)).Decode(&input); err != nil {
		t.Fatal(err)
	}
	trial := input.Trial
	info, err := os.Lstat("modes.db")
	if err != nil || !info.Mode().IsRegular() || (trial.Workspace != Demo && trial.Workspace != serviceTestSpace) {
		t.Fatal("missing disposable test database")
	}
	s, err := Open("modes.db", input.Seed, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.DB.Close() })
	trial.fixture = &serviceTest{t, s, s.Handler("127.0.0.1", http.NotFoundHandler())}
	var output impactWorkerOutput
	if input.Analyze {
		for range 3 {
			reply := trial.analyze(t.Context(), nil)
			output.Digest = trial.confirm(t, reply, output.Digest)
			output.ID = reply.ID
			output.Times = append(output.Times, elapsedMS(reply.finish.Sub(reply.start)))
		}
	}
	var rows int
	if err := trial.fixture.s.DB.QueryRow("SELECT count(*) FROM events WHERE w=?", trial.Workspace).Scan(&rows); err != nil || rows != trial.Total {
		t.Fatal("evidence count changed", rows, err)
	}
	t.Logf("impact_worker %s", encode(output))
	return true
}

func measureImpact(t *testing.T, trial impactTrial, setup time.Duration) (string, obj) {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	result := obj{"rows": trial.Total, "setup_ms": elapsedMS(setup), "base_matches": trial.BaseMatches, "candidate_matches": trial.CandidateMatches}
	var output impactWorkerOutput
	for _, mode := range []string{"control", "analysis"} {
		cmd := exec.CommandContext(t.Context(), binary, "-test.v", "-test.run=^"+t.Name()+"$", "-test.timeout=3m")
		cmd.Dir = trial.fixture.s.serviceDir
		cmd.Env = append(os.Environ(), "BLUE_SOC_IMPACT_WORKER=1")
		cmd.Stdin = strings.NewReader(encode(impactWorkerInput{trial, trial.fixture.s.Seed, mode == "analysis"}))
		started := time.Now()
		raw, err := cmd.CombinedOutput()
		elapsed := time.Since(started)
		_, record, ok := bytes.Cut(raw, []byte("impact_worker "))
		value, _, _ := bytes.Cut(record, []byte{'\n'})
		if err != nil || !ok || json.Unmarshal(value, &output) != nil {
			t.Fatalf("invalid %s process result: %v\n%s", mode, err, raw)
		}
		rss := int64(cmd.ProcessState.SysUsage().(*syscall.Rusage).Maxrss)
		if runtime.GOOS == "linux" {
			rss *= 1024
		}
		result[mode+"_peak_rss_bytes"] = rss
		result[mode+"_process_ms"] = elapsedMS(elapsed)
	}
	var stored impactReply
	trial.fixture.call(trial.Workspace, "rule-impact/"+output.ID, nil, 200, &stored)
	if len(output.Times) != 3 || stored.ID != output.ID || hash(encode(stored.Report)) != output.Digest {
		t.Fatal("persisted report mismatch on reopening the comparison")
	}
	first, err := time.Parse(time.RFC3339Nano, stored.Report.From)
	last, endErr := time.Parse(time.RFC3339Nano, stored.Report.To)
	if err != nil || endErr != nil || !first.Before(last) {
		t.Fatal("missing event-time range")
	}
	result["event_span_ms"] = elapsedMS(last.Sub(first))
	// Check the per-record allowance, including a separator. Otherwise
	// the adaptive reader could lower its page size during this run.
	budget := impactPageBudget(trial.Workspace == serviceTestSpace)
	var maxSize, totalSize int
	err = trial.fixture.s.DB.QueryRow("SELECT max(length(CAST(data AS BLOB))),sum(length(CAST(data AS BLOB))) FROM events WHERE w=?", trial.Workspace).Scan(&maxSize, &totalSize)
	if err != nil || (maxSize+1)*impactPageRows > budget {
		t.Fatal("history may hit a byte limit before the row limit", err)
	}
	result["estimated_pages"] = (trial.Total + impactPageRows - 1) / impactPageRows
	result["page_byte_limit"] = budget
	result["event_bytes"] = totalSize
	result["largest_event_bytes"] = maxSize
	result["analysis_ms"] = output.Times
	return output.Digest, result
}

func TestRuleImpactLite10K(t *testing.T) {
	if impactWorker(t) {
		return
	}
	start := time.Now()
	trial := impactLite(t, false)
	_, result := measureImpact(t, trial, time.Since(start))
	t.Logf("impact_measurement %s", encode(result))
}

// Run separately from the RSS profiles. Count the actual data-bearing
// pages and time the complete HTTP check in the same process for six runs.
func TestRuleImpactUnevenLite10K(t *testing.T) {
	trial := impactLite(t, true)
	s := trial.fixture.s
	check := impactCheck{impactSummary: impactSummary{Workspace: trial.Workspace}}
	var ceiling int64
	projectionCheck(t, s.DB.QueryRow("SELECT max(rowid) FROM events WHERE w=?", trial.Workspace).Scan(&ceiling))
	var digest string
	for repeat := range 6 {
		rows, pages := 0, 0
		start := time.Now()
		err := s.readImpactPages(t.Context(), check, ceiling, "", "~", func(p impactPage) error {
			if p.count > impactPageRows || len(p.data) > impactPageBytes {
				t.Fatal("the data page exceeded its row or byte limit")
			}
			rows += p.count
			pages++
			return nil
		})
		read := time.Since(start)
		if err != nil || rows != trial.Total {
			t.Fatal("incomplete history", rows, err)
		}
		reply := trial.analyze(t.Context(), nil)
		digest = trial.confirm(t, reply, digest)
		if !slices.Equal(reply.Report.Retained, []string{"e06"}) ||
			!slices.Equal(reply.Report.Removed, []string{"e03", "e04"}) {
			t.Fatal("the wide event changed the regression")
		}
		t.Logf("impact_uneven %s", encode(obj{
			"iteration": repeat + 1, "total": rows, "pages": pages,
			"read_ms": elapsedMS(read), "analysis_ms": elapsedMS(reply.finish.Sub(reply.start)),
		}))
	}
}

// The service storage quota applies to a workspace. The extra writer uses
// a second service in a second workspace on the same SQLite connection pool.
type impactFeed struct {
	f        *serviceTest
	binding  fileBinding
	source   serviceinput.Binding
	accepted map[string]bool
}

func newImpactFeed(t *testing.T, f *serviceTest) *impactFeed {
	t.Helper()
	dir := t.TempDir()
	item := shopDefinition()
	item.ID, item.Domain = "second", "second.test"
	b := fileBinding{Workspace: "svc-arrivals", Service: item.ID, Environment: item.Environment, Source: "proxy", Format: "nginx", Resource: "synthetic", Path: filepath.Join(dir, "proxy.jsonl")}
	if err := os.WriteFile(b.Path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	cfg := serviceConfig{Workspaces: []string{serviceTestSpace, b.Workspace}, Inputs: []fileBinding{b}}
	name := filepath.Join(dir, "inputs.json")
	if err := os.WriteFile(name, []byte(encode(cfg)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.s.ConfigureServices(t.Context(), name, "lite", false, nil); err != nil {
		t.Fatal(err)
	}
	f.call(b.Workspace, "services", item, 200, nil)
	source := sourceDefinition{ID: b.Source, Mode: "live", Format: b.Format, Resource: b.Resource}
	f.call(b.Workspace, "services/"+b.Service+"/sources", source, 200, nil)
	return &impactFeed{f, b, item.bind(b.Workspace, source), map[string]bool{}}
}

type impactDelivery struct{ start, finish time.Time }

func (p *impactFeed) write(t *testing.T) impactDelivery {
	t.Helper()
	row := []byte(encode(obj{"id": fmt.Sprintf("arrival-%05d", len(p.accepted)), "ts": now(), "method": "GET", "route": "/api/orders", "status": 200, "request_time": 0.025}))
	expected, err := serviceinput.Normalize(p.source, row)
	var event struct{ ID string }
	if err != nil || json.Unmarshal(expected, &event) != nil || event.ID == "" || p.accepted[event.ID] {
		t.Fatal("bad live fixture")
	}
	start := time.Now()
	out, err := os.OpenFile(p.binding.Path, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = out.Write(append(row, '\n'))
	if e := out.Close(); err != nil || e != nil {
		t.Fatal(err, e)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	n, err := p.f.s.pollService(ctx, p.binding)
	cancel()
	finish := time.Now()
	if err != nil || n != 1 {
		t.Fatalf("expected one accepted live observation, got %d and %v", n, err)
	}
	p.accepted[event.ID] = true
	return impactDelivery{start, finish}
}

func (p *impactFeed) verify(t *testing.T) {
	t.Helper()
	rows, err := p.f.s.DB.Query("SELECT id FROM service_events WHERE w=? AND sid=?", p.binding.Workspace, p.binding.Service)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if rows.Scan(&id) != nil || !p.accepted[id] {
			t.Fatal("unknown or duplicate delivery")
		}
		delete(p.accepted, id)
	}
	if err := rows.Err(); err != nil || len(p.accepted) != 0 {
		t.Fatal("live observation missing", err)
	}
}

func impactLatency(times []impactDelivery) obj {
	sorted := make([]time.Duration, len(times))
	for i, delivery := range times {
		sorted[i] = delivery.finish.Sub(delivery.start)
	}
	slices.Sort(sorted)
	percentile := func(p int) float64 { return elapsedMS(sorted[(p*len(sorted)+99)/100-1]) }
	return obj{"count": len(times), "p50_ms": percentile(50), "p95_ms": percentile(95), "max_ms": percentile(100)}
}

// Include any delivery that starts during the measured request, even if a
// delayed commit finishes after it. Excluding those would hide lock waits.
func (trial impactTrial) concurrent(t *testing.T, writer *impactFeed, want int, digest string) ([]impactDelivery, int, float64) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	ready := make(chan struct{})
	done := make(chan impactReply, 1)
	go func() {
		defer close(done)
		done <- trial.analyze(ctx, ready)
	}()
	defer func() {
		cancel()
		<-done
	}()
	<-ready
	var times []impactDelivery
	for len(times) < want && len(done) == 0 {
		times = append(times, writer.write(t))
	}
	reply := <-done
	trial.confirm(t, reply, digest)
	started, finished := 0, 0
	for _, delivery := range times {
		if delivery.start.Before(reply.finish) {
			started++
			if !delivery.finish.After(reply.finish) {
				finished++
			}
		}
	}
	return times[:started], finished, elapsedMS(reply.finish.Sub(reply.start))
}

func TestRuleImpactServices100K(t *testing.T) {
	if impactWorker(t) {
		return
	}
	start := time.Now()
	trial := impactServices(t)
	digest, result := measureImpact(t, trial, time.Since(start))
	writer := newImpactFeed(t, trial.fixture)
	for range 5 {
		writer.write(t)
	}
	streamStart := time.Now()
	var baseline, concurrent []impactDelivery
	// Take half the baseline on each side of the simultaneous deliveries.
	// This bounds ordering effects as the second service's history grows.
	for range 50 {
		baseline = append(baseline, writer.write(t))
	}
	var runs []float64
	finished := 0
	for len(concurrent) < 100 && len(runs) < 5 {
		times, n, duration := trial.concurrent(t, writer, 100-len(concurrent), digest)
		concurrent = append(concurrent, times...)
		finished += n
		runs = append(runs, duration)
	}
	for range 50 {
		baseline = append(baseline, writer.write(t))
	}
	result["live_elapsed_ms"] = elapsedMS(time.Since(streamStart))
	result["live_total"] = len(writer.accepted)
	writer.verify(t)
	if len(concurrent) != 100 {
		t.Fatalf("only %d live deliveries started during %d comparisons", len(concurrent), len(runs))
	}
	result["concurrent_analysis_ms"] = runs
	result["baseline"] = impactLatency(baseline)
	result["with_analysis"] = impactLatency(concurrent)
	result["fully_overlapping"] = finished
	t.Logf("impact_measurement %s", encode(result))
	if finished == 0 {
		t.Fatal("no live delivery was confirmed while history was under analysis")
	}
}
