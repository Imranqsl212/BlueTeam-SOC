package app

import (
	"database/sql"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceexample"
	"bluesoc/internal/servicenotify"
	"bluesoc/internal/servicesignals"
)

func (f *serviceTest) readerState(id string) storedSource {
	f.t.Helper()
	var state storedSource
	err := f.s.transaction(f.t.Context(), func(tx *sql.Tx) error {
		var err error
		state, err = readSource(tx, serviceTestSpace, "shop", id)
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return state
}

func (f *serviceTest) readerIssues() []serviceIncident {
	f.t.Helper()
	var out serviceDetail
	f.call(serviceTestSpace, "services/shop", nil, 200, &out)
	return out.Cases
}

func TestServiceVisibilityGapRecoveryAndCheckpoint(t *testing.T) {
	f := liveFixture(t, "nginx")
	const w = serviceTestSpace
	b := f.s.services.Inputs[0]
	f.call(w, "services/shop/notifications/configure", obj{"receiver": "duty", "enabled": true, "min_severity": "medium"}, 200, nil)
	rows := serviceexample.Control(time.Now().UTC().Add(-time.Second))
	f.follow("nginx", rows, 20)
	before := f.readerState("nginx")
	if before.Status != "healthy" || before.Checked == "" || before.Gap != "" || before.Accepted != 20 {
		t.Fatal(before.sourceStats)
	}
	var old servicePage
	f.call(w, "services/shop/events?kind=http_request", nil, 200, &old)
	if len(old.Events) != 20 {
		t.Fatal("missing initial requests")
	}
	if err := os.Rename(b.Path, b.Path+".offline"); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		f.follow("nginx", nil, 0)
	}
	down := f.readerState("nginx")
	if down.Status != "offline" || down.Gap == "" || down.Reason != "reader_unavailable" || down.Checked != before.Checked ||
		down.Last != before.Last || down.checkpoint != before.checkpoint || down.Accepted != 20 {
		t.Fatal(down.sourceStats)
	}
	open := f.readerIssues()
	if len(open) != 1 || open[0].Rule != servicesignals.Lost || open[0].Subject != "nginx" || open[0].Status != "open" ||
		open[0].Case.Version != 1 || len(open[0].Case.EventIDs) != 1 {
		t.Fatal(open)
	}
	if err := os.Rename(b.Path+".offline", b.Path); err != nil {
		t.Fatal(err)
	}
	f.follow("nginx", nil, 0)
	f.follow("nginx", rows, 0)
	up := f.readerState("nginx")
	if up.Status != "healthy" || up.Gap != "" || up.Last != before.Last || up.Accepted != 20 || up.Duplicates != 20 || up.Checked == before.Checked {
		t.Fatal(up.sourceStats)
	}
	closed := f.readerIssues()
	if len(closed) != 1 || closed[0].ID != open[0].ID || closed[0].Status != "recovered" || closed[0].Case.Disposition != "open" || closed[0].Case.Version != 2 {
		t.Fatal(closed)
	}
	var markers, restored servicePage
	body := f.call(w, "services/shop/events?kind=reader_status", nil, 200, &markers)
	if len(markers.Events) != 2 || markers.Events[0].Attrs["state"] != "restored" || markers.Events[1].ID != open[0].Case.EventIDs[0] ||
		strings.Contains(body, b.Path) {
		t.Fatal("unexpected transition markers")
	}
	f.call(w, "services/shop/events?kind=http_request", nil, 200, &restored)
	if !slices.EqualFunc(old.Events, restored.Events, func(x, y model.Event) bool { return x.ID == y.ID && x.Hash == y.Hash }) {
		t.Fatal("changed receipt prefix")
	}
	var q servicenotify.Snapshot
	f.call(w, "services/shop/notifications", nil, 200, &q)
	if q.Pending != 2 || len(q.Deliveries) != 2 || q.Deliveries[0].Kind == q.Deliveries[1].Kind {
		t.Fatal(q)
	}
}

func linuxObservation(id, kind string, at time.Time) serviceexample.Sample {
	msg := obj{"id": id, "kind": kind, "ts": serviceStamp(at)}
	if kind == "process_observed" {
		msg["process"] = "local"
	}
	return serviceexample.Sample{Format: "linux", Row: []byte(encode(msg))}
}

func TestServiceVisibilityLinuxNeedsCurrentHeartbeat(t *testing.T) {
	f := liveFixture(t, "linux")
	at := time.Now().UTC().Add(-time.Second)
	f.follow("linux", []serviceexample.Sample{linuxObservation("early", "process_observed", at)}, 1)
	if got := f.readerState("linux"); got.Status != "waiting" || got.Heartbeat != "" || got.Gap != "" {
		t.Fatal(got.sourceStats)
	}
	past := linuxObservation("old", "heartbeat", at.Add(-2*time.Minute))
	f.follow("linux", []serviceexample.Sample{past}, 1)
	gap := f.readerState("linux")
	if gap.Status != "offline" || gap.Gap == "" || gap.Reason != "heartbeat_overdue" {
		t.Fatal(gap.sourceStats)
	}
	f.follow("linux", []serviceexample.Sample{past, linuxObservation("late", "process_observed", at)}, 1)
	state := f.readerState("linux")
	if state.Gap != gap.Gap || state.Heartbeat != gap.Heartbeat || state.Duplicates != 1 || state.Status != "offline" {
		t.Fatal(state.sourceStats)
	}
	f.follow("linux", []serviceexample.Sample{linuxObservation("fresh", "heartbeat", at)}, 1)
	ready := f.readerState("linux")
	if ready.Status != "healthy" || ready.Gap != "" || ready.Accepted != 4 || ready.Heartbeat == gap.Heartbeat {
		t.Fatal(ready.sourceStats)
	}
	f.follow("linux", []serviceexample.Sample{linuxObservation("stop", "shutdown", at.Add(time.Millisecond))}, 1)
	f.follow("linux", []serviceexample.Sample{linuxObservation("process", "process_observed", at.Add(2*time.Millisecond))}, 1)
	if got := f.readerState("linux"); got.Gap == "" || got.Status != "offline" {
		t.Fatal(got.sourceStats)
	}
	f.follow("linux", []serviceexample.Sample{linuxObservation("restart", "heartbeat", at.Add(3*time.Millisecond))}, 1)
	issues := f.readerIssues()
	if len(issues) != 2 || issues[0].Status != "recovered" || issues[1].Status != "recovered" || issues[0].ID == issues[1].ID {
		t.Fatal(issues)
	}
}

func TestServiceVisibilityLinuxHeartbeatClockBounds(t *testing.T) {
	at := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		offset time.Duration
		want   string
	}{
		{-30*time.Second - time.Nanosecond, "offline"},
		{-30 * time.Second, ""},
		{30 * time.Second, ""},
		{30*time.Second + time.Nanosecond, "offline"},
	} {
		src := serviceSource{
			sourceDefinition: sourceDefinition{Format: "linux", Mode: "live"},
			sourceStats:      sourceStats{Heartbeat: serviceStamp(at), HeartbeatTime: serviceStamp(at.Add(tc.offset))},
		}
		if got := src.heartbeatStatus(at); got != tc.want {
			t.Errorf("observation offset %v yielded %q, want %q", tc.offset, got, tc.want)
		}
		if tc.offset > 30*time.Second && src.heartbeatStatus(at.Add(time.Second)) != "offline" {
			t.Fatal("an unusable future observation became live as the clock advanced")
		}
		src.HeartbeatTime, src.Heartbeat = src.Heartbeat, src.HeartbeatTime
		if got := src.heartbeatStatus(at); got != tc.want {
			t.Errorf("receipt offset %v yielded %q, want %q", tc.offset, got, tc.want)
		}
	}
	late := serviceSource{
		sourceDefinition: sourceDefinition{Format: "linux", Mode: "live"},
		sourceStats: sourceStats{Heartbeat: serviceStamp(at.Add(20 * time.Second)),
			HeartbeatTime: serviceStamp(at.Add(-20 * time.Second))},
	}
	if late.heartbeatStatus(at) != "offline" {
		t.Fatal("clock rollback made a 40-second-old delivery appear live")
	}
	// A checkpoint produced by the earlier reader may already have the
	// unusable time in both watermarks. Keep the counts and repair the clocks.
	var state storedSource
	state.Format, state.Mode = "linux", "live"
	state.Last, state.Heartbeat = serviceStamp(at), serviceStamp(at)
	state.Latest, state.HeartbeatTime = serviceStamp(at.Add(time.Hour)), serviceStamp(at.Add(time.Hour))
	state.Accepted = 8
	next := at.Add(time.Second)
	state.received(model.Event{Kind: "heartbeat", Ingested: serviceStamp(next)}, at, next)
	if state.heartbeatStatus(next) != "" || state.HeartbeatTime != serviceStamp(at) || state.Latest != serviceStamp(at) ||
		state.Accepted != 9 || state.Lag != 1000 {
		t.Fatal(state.sourceStats)
	}
}

func TestServiceVisibilityLinuxFutureAndShutdown(t *testing.T) {
	f := liveFixture(t, "linux")
	at := time.Now().UTC().Add(-5 * time.Second)
	appendObservation := func(id, kind string, offset time.Duration) storedSource {
		t.Helper()
		f.follow("linux", []serviceexample.Sample{linuxObservation(id, kind, at.Add(offset))}, 1)
		return f.readerState("linux")
	}
	if got := appendObservation("future", "heartbeat", time.Hour); got.Status != "offline" || got.Gap == "" {
		t.Fatal(got.sourceStats)
	}
	if got := appendObservation("fresh", "heartbeat", 0); got.Status != "healthy" || got.Gap != "" || got.Latest != serviceStamp(at) {
		t.Fatal(got.sourceStats)
	}
	ended := appendObservation("stop", "shutdown", 2*time.Second)
	if ended.Status != "offline" || ended.Gap == "" {
		t.Fatal(ended.sourceStats)
	}
	for _, event := range []struct {
		id     string
		offset time.Duration
	}{{"late", time.Second}, {"same", 2 * time.Second}, {"future-again", time.Hour}} {
		got := appendObservation(event.id, "heartbeat", event.offset)
		if got.Status != "offline" || got.Gap != ended.Gap || got.Shutdown != ended.Shutdown {
			t.Fatal("an earlier, simultaneous or future heartbeat cleared a known shutdown")
		}
	}
	got := appendObservation("restart", "heartbeat", 3*time.Second)
	if got.Status != "healthy" || got.Gap != "" || got.Accepted != 7 || got.HeartbeatTime != serviceStamp(at.Add(3*time.Second)) {
		t.Fatal(got.sourceStats)
	}
}

func TestServiceVisibilityOperatorPauseDoesNotRaiseIncident(t *testing.T) {
	f := liveFixture(t, "app")
	const route = "services/shop/sources/app/"
	f.follow("app", serviceexample.Control(time.Now().UTC().Add(-time.Second)), 20)
	b := f.s.services.Inputs[0]
	before := f.readerState("app")
	f.call(serviceTestSpace, route+"pause", obj{}, 200, nil)
	if err := f.s.readerFailure(t.Context(), b, before.generation, "reader_unavailable"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(b.Path, b.Path+".offline"); err != nil {
		t.Fatal(err)
	}
	f.follow("app", nil, 0)
	if st := f.readerState("app"); st.Status != "paused" || st.Accepted != 20 || st.Gap != "" || len(f.readerIssues()) != 0 {
		t.Fatal(st.sourceStats)
	}
	f.call(serviceTestSpace, route+"resume", obj{}, 200, nil)
	f.follow("app", nil, 0)
	if len(f.readerIssues()) != 1 {
		t.Fatal("missing outage")
	}
	f.call(serviceTestSpace, route+"revoke", obj{}, 200, nil)
	if err := os.Rename(b.Path+".offline", b.Path); err != nil {
		t.Fatal(err)
	}
	f.follow("app", nil, 0)
	if got := f.readerState("app"); got.Status != "revoked" || got.Gap == "" || f.readerIssues()[0].Status != "open" {
		t.Fatal(got.sourceStats)
	}
}

func TestServiceVisibilitySustainedBacklog(t *testing.T) {
	f := liveFixture(t, "app")
	at := time.Now().UTC().Add(-time.Second)
	f.follow("app", serviceexample.Control(at.Add(-2*time.Minute)), 20)
	first := f.readerState("app")
	if first.DelayedSince == "" || first.Gap != "" || len(f.readerIssues()) != 0 {
		t.Fatal(first.sourceStats)
	}
	if err := f.s.transaction(t.Context(), func(tx *sql.Tx) error {
		first.DelayedSince = serviceStamp(at.Add(-16 * time.Second))
		return first.update(tx, serviceTestSpace, "shop")
	}); err != nil {
		t.Fatal(err)
	}
	f.follow("app", serviceexample.Control(at.Add(-90*time.Second)), 20)
	if got := f.readerState("app"); got.Gap == "" || got.Status != "offline" || got.Reason != "source_lag" {
		t.Fatal(got.sourceStats)
	}
	f.follow("app", serviceexample.Control(at), 20)
	f.follow("app", serviceexample.Control(at.Add(-time.Hour)), 20)
	last := f.readerState("app")
	if last.Status != "healthy" || last.Gap != "" || last.DelayedSince != "" || last.Lag > 60000 || last.Accepted != 80 || f.readerIssues()[0].Status != "recovered" {
		t.Fatal(last.sourceStats)
	}
}
