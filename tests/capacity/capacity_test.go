package main

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/app"
	"bluesoc/internal/detect"
	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
)

// These tests never execute a load profile, including under the capacity tag.
func TestTargetVersionAndDrift(t *testing.T) {
	c, err := parseTargets(targets)
	want := map[string]profile{
		"smoke":             {4, 40, 10, 10, 10, 120},
		"team":              {20, 1000, 100, 500, 100, 600},
		"population_100k":   {2000, 100000, 5000, 10000, 1000, 3600},
		"fleet_100k":        {2000, 100000, 5000, 100000, 10000, 3600},
		"simultaneous_100k": {2000, 100000, 100000, 10000, 1000, 3600},
	}
	if err != nil || !maps.Equal(c.Profiles, want) {
		t.Fatalf("unapproved target set %v %v", c, err)
	}
	for _, mutant := range []string{
		"version: 1\n" + string(targets), string(targets) + "---\nversion: 2\n",
		string(targets) + "destination: arbitrary\n",
		strings.Replace(string(targets), "disabled", "enabled", 1),
		strings.Replace(string(targets), "live_subscriber_percent: 60", "live_subscriber_percent: 99", 1),
		strings.Replace(string(targets), "steady_seconds: 120", "steady_seconds: 10", 1),
		strings.Replace(string(targets), "100000", "-1", 1),
		strings.Replace(string(targets), "search: 35", "unknown: 35", 1),
	} {
		if _, err := parseTargets([]byte(mutant)); err == nil {
			t.Fatal("accepted configuration drift")
		}
	}
}

func TestLockedTargetsAndEstimates(t *testing.T) {
	ctx := t.Context()
	t.Setenv("BLUE_SOC_CAPACITY_ALLOW", reduced)
	c, _ := parseTargets(targets)
	out, code := command(ctx, nil)
	if code != 0 || out["status"] != "DRY_RUN" || out["plan"].(plan).Name != "smoke" || out["estimate"].(object)["events"] != int64(1200) {
		t.Fatal(out)
	}
	for name := range c.Profiles {
		args := []string{"-profile=" + name}
		p, err := options(c, args)
		if err != nil || p.Execute {
			t.Fatal(err)
		}
		if name == "fleet_100k" && (p.events() != 36000000 || p.heartbeatCount() != 6000000 || p.estimate() <= int64(1<<32)) {
			t.Fatal(p.forecast())
		}
		out, code := command(ctx, append(args, "-execute"))
		if code != 2 || out["status"] != "BLOCKED" || out["observations"] != nil {
			t.Fatal(name, out)
		}
	}
	for _, args := range [][]string{
		{"-url=http://example.invalid"}, {"-path=customer.sqlite"}, {"-profile=smoke", "-profile=" + reduced},
		{"-profile=reduced_smoke", "-seconds=120"}, {"-profile="}, {"-profile=unknown"}, {"-execute", "-execute"},
	} {
		if _, err := options(c, args); err == nil {
			t.Fatal("accepted unknown or ambiguous options", args)
		}
	}
}

func TestReducedExecutionGates(t *testing.T) {
	c, _ := parseTargets(targets)
	p, err := options(c, []string{"-profile=" + reduced, "-execute"})
	if err != nil {
		t.Fatal(err)
	}
	free := diskReserve + p.estimate()
	if p.permit(true, reduced, free) != nil || p.permit(false, reduced, free) == nil ||
		p.permit(true, "", free) == nil || p.permit(true, "*", free) == nil || p.permit(true, reduced, free-1) == nil {
		t.Fatal("execution gate mismatch")
	}
	for _, mutate := range []func(*plan){
		func(p *plan) { p.Execute = false }, func(p *plan) { p.Name = "smoke" }, func(p *plan) { p.Profile.EPS++ },
		func(p *plan) { p.PeriodMS = 1 }, func(p *plan) { p.Work.Subscribers = 100 }, func(p *plan) { p.Work.Heartbeat = 0 },
	} {
		unsafe := p
		mutate(&unsafe)
		if unsafe.permit(true, reduced, 1<<40) == nil {
			t.Fatalf("unsafe plan %+v", unsafe)
		}
	}
}

func TestFixtureDistribution(t *testing.T) {
	f := generateReduced()
	if got := f.fingerprint(); got != "16800f18650c0772a5201cb2fe11ef27c2e783be28362d36fe0beaab0349de82" || got != generateReduced().fingerprint() {
		t.Fatal(got)
	}
	cfg, _ := parseTargets(targets)
	mix := map[string]int{}
	for _, op := range f.Actions {
		mix[op] += 5
	}
	if !maps.Equal(mix, cfg.Workload.Mix) {
		t.Fatal(mix)
	}
	rule, err := detect.Parse(rule)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Events) != 50 || len(f.Heartbeats) != 5 || len(expectedRows(f)) != 59 {
		t.Fatal("fixture cardinality")
	}
	var payload, hot, retries, matches int
	for _, r := range f.Events {
		payload += len(r.Raw)
		if r.Tenant == 0 {
			hot++
		}
		if r.Retry {
			retries++
		}
	}
	for _, r := range expectedRows(f) {
		settings := ingest.Settings{Workspace: workspace(r.Tenant), Source: source(r.Tenant), Product: "windows", User: "synthetic"}
		sum, err := ingest.Read(strings.NewReader(r.Raw), settings, time.Unix(0, 0), func(e model.Event, raw []byte) (string, error) {
			if !r.matches(e) || string(raw) != r.Raw || rule.Eval(e).Match != r.Match {
				t.Fatal(e.ID)
			}
			if r.Match {
				matches++
			}
			return "accepted", nil
		})
		if err != nil || sum.Accepted != 1 {
			t.Fatal(r.ID, sum, err)
		}
	}
	if payload != 51200 || hot != 20 || retries != 5 || matches != 9 {
		t.Fatal(payload, hot, retries, matches)
	}
}

func TestDurabilityAndLiveGuards(t *testing.T) {
	r := generateReduced().Events[0]
	event := model.Event{Workspace: workspace(0), Source: source(0), Host: r.Host, ID: r.ID, Hash: digest([]byte(r.Raw)), Ingested: "2026-01-01T00:00:00Z"}
	m := newMetrics()
	m.submit(r)
	frame := app.LiveEvent{Event: event, Cursor: "cursor", Alerts: []model.Alert{{EventID: r.ID}}}
	if m.deliver(1, frame) == nil || m.deliver(0, frame) != nil || m.deliver(0, frame) == nil || m.backlog() != 0 {
		t.Fatal("SSE scope or duplicate check")
	}
	expected := map[string]row{r.key(): r}
	if consume(expected, workspace(1), r.ID, event, r.Raw) == nil || consume(expected, workspace(0), r.ID, event, r.Raw+" ") == nil ||
		consume(expected, workspace(0), r.ID, event, r.Raw) != nil || consume(expected, workspace(0), r.ID, event, r.Raw) == nil {
		t.Fatal("changed or replayed evidence accepted")
	}
}

func TestStatsAndAbort(t *testing.T) {
	var v []time.Duration
	for i := 100; i > 0; i-- {
		v = append(v, time.Duration(i)*time.Millisecond)
	}
	if percentiles(v) != (latency{100, 50, 95, 99}) || percentiles(nil).N != 0 {
		t.Fatal("rank")
	}
	m := newMetrics()
	m.start()
	m.finish("deny", 1, time.Millisecond, nil, 0, 10)
	m.start()
	m.finish("search", 1, time.Second, nil, 0, 20)
	if m.denied != 1 || m.active != 0 || len(m.samples["deny"]) != 0 || len(m.report()["missed_measured_objectives"].([]string)) != 1 {
		t.Fatal(m.report())
	}
	var reply boundedReply
	if _, err := reply.Write(bytes.Repeat([]byte("x"), replyLimit+1)); err == nil || !reply.overflow || reply.buf.Len() != 0 {
		t.Fatal("unbounded reply")
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if !errors.Is(waitUntil(ctx, time.Now().Add(time.Hour)), context.Canceled) {
		t.Fatal("abort ignored")
	}
}

func TestSmokeExecutionGuardsAndFanout(t *testing.T) {
	c, err := parseTargets(targets)
	if err != nil {
		t.Fatal(err)
	}
	p, err := options(c, []string{"-profile=smoke", "-execute"})
	if err != nil || p.permit(true, "smoke", 1<<30) != nil || p.permit(false, "smoke", 1<<30) == nil || p.permit(true, reduced, 1<<30) == nil || p.permit(true, "smoke", 0) == nil {
		t.Fatal("wrong smoke preflight", err)
	}
	for _, name := range []string{"team", "population_100k", "fleet_100k", "simultaneous_100k"} {
		other, _ := options(c, []string{"-profile=" + name, "-execute"})
		if other.permit(true, name, 1<<50) == nil {
			t.Fatal("unexpected tier", name)
		}
	}
	f := synthetic(true)
	if len(expectedRows(f)) != 1224 || len(f.Actions) != 40 || len(f.Heartbeats) != 20 || len(f.Events) != 1200 || p.live() != 6 || f.fingerprint() != synthetic(true).fingerprint() {
		t.Fatal("smoke dataset mismatch")
	}
	mix := map[string]int{}
	for _, op := range f.Actions {
		mix[op]++
	}
	for op, pc := range p.Work.Mix {
		if mix[op]*100 != len(f.Actions)*pc {
			t.Fatal(op)
		}
	}
	m := newMetrics()
	m.subscribers = p.live()
	r := f.Events[0]
	m.submit(r)
	frame := app.LiveEvent{Event: model.Event{Workspace: workspace(0), Source: source(0), Host: r.Host, ID: r.ID, Hash: digest([]byte(r.Raw))}, Cursor: "cursor", Alerts: []model.Alert{{EventID: r.ID}}}
	if m.backlog() != 2 || m.deliver(0, frame) != nil || m.deliver(0, frame) == nil || m.backlog() != 1 || m.deliver(4, frame) != nil || m.backlog() != 0 {
		t.Fatal("subscriber reconciliation")
	}
}
