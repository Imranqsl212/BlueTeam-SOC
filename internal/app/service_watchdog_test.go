package app

import (
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"bluesoc/internal/serviceexample"
	gw "bluesoc/internal/servicegateway"
	"bluesoc/internal/servicesignals"
)

func (f *serviceTest) recordedAction() *actionRecord {
	f.t.Helper()
	var a *actionRecord
	err := f.s.transaction(f.t.Context(), func(tx *sql.Tx) error {
		var err error
		a, err = readAction(tx, serviceTestSpace, "shop", "", "")
		return err
	})
	if err != nil || a == nil {
		f.t.Fatal("missing action", err)
	}
	return a
}

func TestProtectionObserverNeverDispatches(t *testing.T) {
	f, g, c := controlFixture(t)
	const w = serviceTestSpace
	check := func(status string) {
		t.Helper()
		if err := f.s.observeGatewayState(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := f.recordedAction().Proposal.Status; got != status {
			t.Fatalf("got %s, want %s", got, status)
		}
	}
	p := f.proposeProtection(c.ID)
	n, _, _ := g.counts()
	check("pending")
	if q, _, _ := g.counts(); q != n {
		t.Fatal("unapproved operation reached the executor")
	}
	f.call(w, shopProtection+"/approve", confirmService(p), 200, nil)
	g.change(func(g *serviceControlFixture) { g.offline = true })
	check("unconfirmed")
	check("unconfirmed")
	g.change(func(g *serviceControlFixture) { g.offline = false })
	check("active")

	// Simulate a verified restoration in the independent executor while
	// the panel was not running. The panel must only observe the outcome.
	g.change(func(g *serviceControlFixture) {
		g.state.Mode = gw.Observe
		g.state.Version = hash("external-restore")
		g.state.EndReason = "manual"
		g.state.EndedAt = time.Now().UTC()
		g.state.Controls.Login = 200
		g.state.Controls.Decision = "REJECTED_DRY_RUN"
	})
	check("rolled_back")
	n, _, _ = g.counts()
	check("rolled_back")
	if q, a, b := g.counts(); q != n || a != 1 || b != 0 {
		t.Fatal(q, n, a, b)
	}
	var entries int
	if err := f.s.DB.QueryRow("SELECT count(*) FROM service_history WHERE w=? AND action='unconfirmed'", w).Scan(&entries); err != nil || entries != 1 {
		t.Fatal(err, entries)
	}
}

func TestProtectionObserverKeepsBindingAndSecondRevision(t *testing.T) {
	for _, kind := range []string{"second", "binding", "deadline", "start"} {
		t.Run(kind, func(t *testing.T) {
			f, g, c := controlFixture(t)
			p := f.proposeProtection(c.ID)
			f.call(serviceTestSpace, shopProtection+"/approve", confirmService(p), 200, nil)
			n, _, _ := g.counts()
			want := "conflict"
			g.change(func(g *serviceControlFixture) {
				switch kind {
				case "second":
					g.state.Controls.SecondVersion = hash("unrelated")
				case "binding":
					f.s.services.Lab.ShopPort++
					want = "unconfirmed"
				case "deadline":
					g.state.ExpiresAt = g.state.ExpiresAt.Add(time.Second)
					want = "unconfirmed"
				case "start":
					g.state.StartedAt = g.state.StartedAt.Add(time.Second)
				}
			})
			if err := f.s.observeGatewayState(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := f.recordedAction().Proposal.Status; got != want {
				t.Fatal(got, want)
			}
			if q, a, b := g.counts(); kind == "binding" && q != n || a != 1 || b != 0 {
				t.Fatal(q, n, a, b)
			}
		})
	}
}

func proxySample(id, route, decision string, status int, at time.Time) serviceexample.Sample {
	body := obj{"ts": serviceStamp(at), "id": id, "request_id": id, "method": "GET", "route": route, "status": status, "request_time": 0.023, "decision": decision}
	return serviceexample.Sample{Format: "nginx", Row: json.RawMessage(encode(body))}
}

func TestProtectionEqualWindowsOrderFractionGapsAndLateCheckpoint(t *testing.T) {
	const w = serviceTestSpace
	f := liveFixture(t, "nginx", "app")
	at := time.Now().UTC().Truncate(time.Millisecond)
	start := at.Add(-12 * time.Second)
	end := start.Add(5 * time.Second)
	samples := []serviceexample.Sample{
		proxySample("00000000000000000000000000000001", gw.Route, "REJECTED_DRY_RUN", 200, start.Add(-5*time.Second)),
		proxySample("00000000000000000000000000000002", "/api/orders", "PASSED", 200, start.Add(-3*time.Second)),
		proxySample("00000000000000000000000000000003", gw.Route, "REJECTED", 429, start),
		proxySample("00000000000000000000000000000004", gw.Route, "PASSED", 200, start.Add(time.Second)),
		proxySample("00000000000000000000000000000005", "/api/orders", "PASSED", 200, start.Add(2*time.Second)),
		proxySample("00000000000000000000000000000006", "/api/orders", "PASSED", 503, start.Add(3*time.Second)),
		proxySample("00000000000000000000000000000007", gw.Route, "REJECTED_DRY_RUN", 200, end),
	}
	f.follow("nginx", samples, len(samples))
	a := &actionRecord{Proposal: actionProposal{Status: "rolled_back", Started: serviceStamp(start), Ended: serviceStamp(end.Add(time.Second)), Duration: 600}, StopRequested: serviceStamp(end), Binding: f.s.labSignature(w, "shop")}
	measure := func() serviceEffect {
		t.Helper()
		var result serviceEffect
		if err := f.s.transaction(t.Context(), func(tx *sql.Tx) error {
			var err error
			result, err = f.s.reportedEffect(t.Context(), tx, w, a, at)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return result
	}
	got := measure()
	if !got.Comparable || got.Before.From != serviceStamp(start.Add(-5*time.Second)) || got.After.To != serviceStamp(end) ||
		got.Before.Passed != 1 || got.Before.Limited != 0 || got.Before.Orders != 1 || got.Before.OrderSuccess != 1 ||
		got.After.Requests != 2 || got.After.Passed != 1 || got.After.Limited != 1 || got.After.Orders != 2 || got.After.OrderSuccess != 1 {
		t.Fatal(got)
	}
	a.Effect = got
	a.Proposal.Status = "unconfirmed"
	if measure().Comparable {
		t.Fatal("intermediate result reused")
	}
	a.Proposal.Status = "rolled_back"
	f.follow("nginx", []serviceexample.Sample{proxySample("00000000000000000000000000000008", gw.Route, "REJECTED_DRY_RUN", 200, start.Add(time.Second))}, 1)
	if again := measure(); again != got {
		t.Fatal("confirmed observation rewritten", again)
	}
	a.Effect = serviceEffect{}
	if v := measure(); v.Comparable || v.Reason != "mixed_modes" {
		t.Fatal(v)
	}
	binding, _ := f.s.services.binding(w, "shop", "nginx")
	if err := f.s.readerFailure(t.Context(), binding, 0, "reader_unavailable"); err != nil {
		t.Fatal(err)
	}
	f.follow("nginx", nil, 0)
	if err := f.s.transaction(t.Context(), func(tx *sql.Tx) error {
		// The gap spans both measurement windows. Neither edge lies inside.
		_, err := tx.Exec("UPDATE service_cases SET info=json_set(info, '$.started_at', ?, '$.updated_at', ?) WHERE w=? AND sid='shop' AND rule=?", serviceStamp(start.Add(-time.Minute)), serviceStamp(end.Add(time.Minute)), w, servicesignals.Lost)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if v := measure(); v.Comparable || v.Reason != "source_gap" {
		t.Fatal(v)
	}
}
func TestProtectionObserverCapturesDelayedRowsOnce(t *testing.T) {
	f, g, c := controlFixture(t)
	const w = serviceTestSpace
	p := f.proposeProtection(c.ID)
	f.call(w, shopProtection+"/approve", confirmService(p), 200, nil)
	f.call(w, shopProtection+"/rollback", confirmService(p), 200, nil)
	at := time.Now().UTC()
	start := at.Add(-35 * time.Second).Truncate(time.Millisecond)
	end := start.Add(4 * time.Second)
	a := f.recordedAction()
	a.Proposal.Started = serviceStamp(start)
	a.Proposal.Ended = serviceStamp(end)
	a.StopRequested = serviceStamp(end)
	a.Effect = serviceEffect{}
	if err := f.s.transaction(t.Context(), func(tx *sql.Tx) error {
		return a.save(tx, w, "gateway", "test_boundary", "Simulated closed interval")
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.observeGatewayState(t.Context()); err != nil {
		t.Fatal(err)
	}
	if f.recordedAction().Effect.Comparable {
		t.Fatal("missing evidence")
	}
	f.follow("nginx", []serviceexample.Sample{
		proxySample("00000000000000000000000000000011", gw.Route, "REJECTED_DRY_RUN", 200, start.Add(-time.Second)),
		proxySample("00000000000000000000000000000012", gw.Route, "REJECTED", 429, start.Add(time.Second)),
	}, 2)
	for range 2 {
		if err := f.s.observeGatewayState(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	got := f.recordedAction()
	if !got.Effect.Comparable || got.Effect.Before.Passed != 1 || got.Effect.After.Limited != 1 {
		t.Fatal(got.Effect)
	}
	var captures int
	if err := f.s.DB.QueryRow("SELECT count(*) FROM service_history WHERE w=? AND action='effect_confirmed'", w).Scan(&captures); err != nil || captures != 1 {
		t.Fatal(err, captures)
	}
	if _, applies, rollbacks := g.counts(); applies != 1 || rollbacks != 1 {
		t.Fatal(applies, rollbacks)
	}
}
