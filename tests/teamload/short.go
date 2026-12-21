package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"bluesoc/internal/app"
	"bluesoc/internal/fleet"
	"bluesoc/internal/model"
	"bluesoc/internal/team"
)

type partition struct {
	lab
	devices       [devicesPerSpace]fleet.Identity
	expected      map[string]string
	orderedIDs    []string
	route         routePlan
	streamsOpen   []*stream
	events        int
	editConflicts atomic.Int32
	sse           *sseProgress
	workspaceIdx  int
}
type delivery struct {
	node   *partition
	device int
	row    json.RawMessage
}

// Keep the first device for the one rule hit in each workspace. The other
// senders are synthetic connection checks. Whitespace inside the JSON object
// provides the planned 1 KiB payload without inventing extra collector fields.
func (w *partition) event() delivery {
	index := w.events
	w.events++
	device, seq := 0, 2
	var row json.RawMessage
	if index == 0 {
		row = packet(w.devices[0].Device, 0)[1]
	} else {
		device = 1 + (index-1)%(devicesPerSpace-1)
		seq += (index - 1) / (devicesPerSpace - 1)
		d := w.devices[device].Device
		row, _ = json.Marshal(object{"device_id": d.ID, "host_alias": d.Alias, "kind": "connection_test", "schema": 1, "sequence": seq, "observed_unix_ms": 1769947201000 + index*10})
	}
	row = append(row[:len(row)-1], bytes.Repeat([]byte(" "), 1024-len(row))...)
	row = append(row, '}')
	w.expected[w.devices[device].Device.ID+":"+strconv.Itoa(seq)] = hash(row)
	return delivery{w, device, row}
}

func (d delivery) send(ctx context.Context) error {
	got, err := fleet.Send(ctx, d.node.sensor.URL, d.node.ca, d.node.devices[d.device], []json.RawMessage{d.row}, "1.0.0")
	if err != nil || got != (fleet.Receipt{Accepted: 1}) {
		return errors.New("expected a fresh short-profile receipt")
	}
	return nil
}
func (w *partition) interact(ctx context.Context, actor, action string, network bool) error {
	first := w.devices[0].Device.ID + ":1"
	evidence := w.devices[0].Device.ID + ":2"
	searchKind, count := "endpoint_health", devicesPerSpace
	if network {
		// Heartbeats are staggered over the minute. The first event of each
		// workspace is already a scoped rule match when analysts start.
		searchKind, count, evidence = "process_start", 1, first
	}
	switch action {
	case "search":
		var found struct{ Events []model.Event }
		if err := w.api(ctx, actor, "GET", "events?kind="+searchKind, nil, 200, &found); err != nil {
			return err
		}
		if len(found.Events) != count {
			return errors.New("search count mismatch")
		}
		for _, e := range found.Events {
			if e.Workspace != w.scope || e.Kind != searchKind || w.expected[e.ID] == "" {
				return errors.New("unexpected search result")
			}
		}
	case "dashboard":
		var health app.IngestionHealth
		if err := w.api(ctx, actor, "GET", "ingestion/health", nil, 200, &health); err != nil {
			return err
		}
		if health.Workspace != w.scope || health.EventCount < count {
			return errors.New("dashboard mismatch")
		}
	case "open_evidence":
		var detail struct {
			Event model.Event
			Raw   string
		}
		if err := w.api(ctx, actor, "GET", "events/detail?id="+url.QueryEscape(first), nil, 200, &detail); err != nil {
			return err
		}
		if detail.Event.Workspace != w.scope || detail.Event.ID != first || hash([]byte(detail.Raw)) != detail.Event.Hash {
			return errors.New("evidence mismatch")
		}
	case "list_cases", "edit_case":
		var state struct {
			Workspace string
			Cases     []model.Case
		}
		if err := w.api(ctx, actor, "GET", "state", nil, 200, &state); err != nil {
			return err
		}
		if state.Workspace != w.scope || len(state.Cases) != 1 || len(state.Cases[0].Alerts) != 1 || state.Cases[0].Alerts[0].EventID != evidence {
			return errors.New("expected one isolated case")
		}
		if action == "edit_case" {
			c := state.Cases[0]
			var revised model.Case
			route := "cases/" + url.PathEscape(c.ID)
			err := w.api(ctx, actor, "PATCH", route, object{"version": c.Version, "note": "Synthetic team review"}, 200, &revised)
			if network {
				var conflict *unexpectedStatus
				if errors.As(err, &conflict) && conflict.actual == http.StatusConflict {
					w.editConflicts.Add(1)
					var latest struct {
						Workspace string
						Cases     []model.Case
					}
					if refreshErr := w.api(ctx, actor, "GET", "state", nil, 200, &latest); refreshErr != nil {
						return refreshErr
					}
					if latest.Workspace != w.scope || len(latest.Cases) != 1 || latest.Cases[0].ID != c.ID ||
						latest.Cases[0].Version <= c.Version || len(latest.Cases[0].Alerts) != 1 || latest.Cases[0].Alerts[0].EventID != evidence {
						return errors.New("case changed outside the expected evidence scope")
					}
					c = latest.Cases[0]
					err = w.api(ctx, actor, "PATCH", route, object{"version": c.Version, "note": "Synthetic team review"}, 200, &revised)
				}
			}
			if err != nil {
				return err
			}
			if revised.ID != c.ID || revised.Version != c.Version+1 || len(revised.Notes) != len(c.Notes)+1 {
				return errors.New("case edit mismatch")
			}
		}
	default:
		return errors.New("unknown interaction")
	}
	return nil
}

// The 100 logical sessions are scheduled over a single interaction period.
// Only the 60 authenticated SSE consumers hold persistent stream connections.
func shortPass(parent context.Context, nodes []*partition, events []delivery, out object) error {
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	var group sync.WaitGroup
	var interactions [spaces * sessionsPerSpace]time.Duration
	start := time.Now()
	for i := range interactions {
		group.Add(1)
		go func() {
			defer group.Done()
			// Leave time for a rule match in each workspace before opening cases.
			deadline := start.Add(2*time.Second + time.Duration(i)*280*time.Millisecond)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Until(deadline)):
			}
			then := time.Now()
			if err := nodes[i%spaces].interact(ctx, actorName(i/spaces+1), interaction(i), false); err != nil {
				cancel(err)
				return
			}
			interactions[i] = time.Since(then)
		}()
	}
	timings := make([]time.Duration, len(events))
	err := paced(ctx, len(events), func(ctx context.Context, i int) error {
		then := time.Now()
		if err := events[i].send(ctx); err != nil {
			return err
		}
		timings[i] = time.Since(then)
		return nil
	})
	elapsed := time.Since(start)
	if err != nil {
		cancel(err)
	}
	group.Wait()
	done := 0
	var samples []time.Duration
	for _, d := range timings {
		if d > 0 {
			done++
			samples = append(samples, d)
		}
	}
	out["delivery_ms"] = milliseconds(elapsed)
	out["accepted_events"] = done
	out["accepted_events_per_delivery_second"] = math.Round(1000*float64(done)/elapsed.Seconds()) / 1000
	out["delivery_target_met"] = done == len(events) && elapsed <= shortSeconds*time.Second
	out["payload_kind"] = "One controlled process_start per workspace and synthetic connection_test rows. JSON whitespace fills each event to 1024 bytes. Health rows are separate."
	out["mtls_receipt"] = distribution(samples)
	byAction := map[string][]time.Duration{}
	for i, latency := range interactions {
		if latency > 0 {
			action := interaction(i)
			byAction[action] = append(byAction[action], latency)
		}
	}
	results := object{}
	for name, values := range byAction {
		results[name] = distribution(values)
	}
	out["interactions"] = results
	return context.Cause(ctx)
}

func (peer *lab) checkIsolation(ctx context.Context, id string, out object) error {
	out["cross_workspace_attempted"] = true
	if err := peer.api(ctx, "one", "GET", "events/detail?id="+url.QueryEscape(id), nil, 404, nil); err != nil {
		var status *unexpectedStatus
		if errors.As(err, &status) {
			out["cross_workspace_status"] = status.actual
		}
		return err
	}
	out["cross_workspace_status"] = 404
	return nil
}

func runTeam(parent context.Context, root string, pg *sql.DB, p stage, out object) error {
	started := time.Now()
	out["phase"] = "team_workspace_setup"
	nodes := make([]*partition, spaces)
	var grants []team.Grant
	for i := range nodes {
		node := &partition{lab: lab{scope: spaceName(i), accounts: usersPerSpace, streams: streamsPerSpace, dir: filepath.Join(root, spaceName(i)), pg: pg}, expected: map[string]string{}}
		nodes[i] = node
		if os.Mkdir(node.dir, 0700) != nil {
			return errors.New("cannot create isolated workspace")
		}
		for j := range usersPerSpace {
			grants = append(grants, node.grant(j))
		}
	}
	// Seed once for this new database. Subsequent app startup checks the
	// scoped local policy against these exact PostgreSQL grants.
	if team.Migrate(parent, pg) != nil || team.Seed(parent, pg, grants) != nil {
		return errors.New("initial Team grants failed")
	}
	for _, n := range nodes {
		defer n.close()
		if err := n.start(parent, p); err != nil {
			return err
		}
	}
	out["phase"] = "verify_accounts"
	if err := paced(parent, len(grants), func(ctx context.Context, i int) error {
		var session struct{ Actor, Workspace string }
		if err := nodes[i/usersPerSpace].api(ctx, actorName(i%usersPerSpace), "GET", "session", nil, 200, &session); err != nil {
			return err
		}
		if session.Actor != grants[i].Actor || session.Workspace != grants[i].Workspace {
			return errors.New("account isolation mismatch")
		}
		return nil
	}); err != nil {
		return err
	}
	out["accounts_verified"] = len(grants)
	out["phase"] = "team_enroll"
	health := make([]delivery, p.Devices)
	if err := paced(parent, p.Devices, func(ctx context.Context, i int) error {
		n, j := nodes[i%spaces], i/spaces
		device, err := n.enroll(ctx, j)
		if err != nil {
			return err
		}
		n.devices[j] = device
		health[i] = delivery{n, j, packet(device.Device, j)[0]}
		return nil
	}); err != nil {
		return err
	}
	out["enrolled_devices"] = len(health)
	var events []delivery
	var batches []batch
	seconds := p.networkSeconds()
	expected, edits := len(health)+shortSeconds*rate, 5
	if seconds > 0 {
		expected, edits = seconds*rate+seconds/60*p.Devices, 5*(seconds/30)
		batches = networkSchedule(seconds)
		if err := prepareRows(nodes, batches, expected); err != nil {
			return err
		}
		progress := &sseProgress{}
		for index, n := range nodes {
			n.sse, n.workspaceIdx = progress, index
			route, err := planSubscription(n, seconds, index)
			if err != nil {
				out["plan_failure_workspace_index"] = index
				return err
			}
			n.route = route
		}
		out["subscription_plan"] = "Independent event quotas, per-device sequences and periodic health offsets checked before delivery. SHA-256 over ordered ID, LF, original SHA-256 hex, LF per row."
	} else {
		for _, d := range health {
			d.node.expected[d.node.devices[d.device].Device.ID+":1"] = hash(d.row)
		}
		events = make([]delivery, shortSeconds*rate)
		for i := range events {
			events[i] = nodes[target(i)].event()
		}
	}
	out["phase"] = "team_streams"
	ctx, stop := context.WithCancelCause(parent)
	var readers sync.WaitGroup
	var feeds []*stream
	defer func() {
		cause := context.Cause(ctx)
		stop(nil)
		readers.Wait()
		out["streams"] = streamReport(feeds, streamsPerSpace*expected)
		if seconds > 0 {
			out["subscription_check_interrupted"] = errors.Is(cause, context.Canceled) || errors.Is(cause, context.DeadlineExceeded)
			out["subscriptions_verified"] = subscriptionsMatch(nodes, seconds)
			// Even a failed dispatch may have durable receipts. Stop issuers
			// and readers before the scan, preserve the original trial error
			// and never extend the wall deadline or ignore a resource alarm.
			if out["delivery_queues"] != nil && out["restart"] == nil {
				checkStoppedReceipts(parent, nodes, out)
				if report, ok := out["receipt_prefix"].(object); ok && report["status"] == "PASS" && parent.Err() == nil {
					_ = restartPartialTeam(parent, p, nodes, batches, out)
				}
			}
		}
	}()
	for _, n := range nodes {
		for j := range streamsPerSpace {
			response, err := n.request(ctx, actorName(j+1), "GET", "live", nil, 200)
			if err != nil {
				return err
			}
			f := &stream{scope: n.scope, subscriber: j + 1, order: n.orderedIDs, route: n.route}
			if seconds > 0 {
				f.onValidated = func(position int) { n.sse.validated(n.workspaceIdx, j, position) }
			}
			feeds = append(feeds, f)
			n.streamsOpen = append(n.streamsOpen, f)
			readers.Add(1)
			go func() {
				defer readers.Done()
				defer response.Body.Close()
				if failure := f.read(response.Body, n.scope, n.expected); failure != nil {
					captureSSEAtFailure(nodes)
					stop(failure)
				}
			}()
		}
	}
	if seconds > 0 {
		out["phase"] = "network_delivery"
		walStart, err := walPosition(ctx, pg)
		if err != nil {
			return err
		}
		out["warmup_ms"] = milliseconds(time.Since(started))
		finishPools := sampleDeliveryPools(pg, nodes)
		err = networkPass(ctx, seconds, nodes, batches, out)
		out["postgres_pool"], out["sqlite_pool"] = finishPools()
		if err != nil {
			// The senders have joined. Keep the original readers only until
			// the last acknowledged ID on each route or the drain bound.
			if queues, ok := out["delivery_queues"].([spaces]deliveryQueue); ok {
				out["sse_drain"] = nodes[0].sse.drain(ctx, queues, queueDrain)
			}
			return err
		}
		if err := journalGrowth(ctx, pg, walStart, out); err != nil {
			return err
		}
	} else {
		out["phase"] = "health_setup"
		if err := paced(ctx, len(health), func(ctx context.Context, i int) error { return health[i].send(ctx) }); err != nil {
			return err
		}
		out["accepted_health_records"] = len(health)
		out["phase"] = "team_short_delivery"
		if err := shortPass(ctx, nodes, events, out); err != nil {
			return err
		}
	}
	// A valid analyst in the second workspace must not see the first one's event.
	peer := nodes[1]
	if err := peer.checkIsolation(parent, nodes[0].devices[0].Device.ID+":1", out); err != nil {
		return err
	}
	out["phase"] = "team_drain"
	start := time.Now()
	timeout := time.AfterFunc(queueDrain, func() { stop(errors.New("stream drain timeout")) })
	readers.Wait()
	timeout.Stop()
	out["drain_ms"] = milliseconds(time.Since(start))
	if err := context.Cause(ctx); err != nil {
		return err
	}
	if seconds > 0 && !subscriptionsMatch(nodes, seconds) {
		return errors.New("SSE subscribers do not match independent plan")
	}
	if seconds > 0 {
		out["phase"] = "receipt_prefix"
		if err := checkReceiptPrefixes(ctx, nodes, out); err != nil {
			return err
		}
	}
	out["phase"] = "team_reconcile"
	reconciliation := time.Now()
	samples := commitSamples{}
	verified := 0
	totals := map[string]int{}
	kinds := map[string]int{}
	var progress []object
	var firstFailure error
	defer func() {
		if out["reconciliation_ms"] == nil {
			out["reconciliation_ms"] = milliseconds(time.Since(reconciliation))
		}
		out["reconciliation"] = progress
		out["reconciliation_totals"] = totals
		out["verified_by_kind"] = kinds
		if seconds > 0 {
			out["journal_to_commit"] = samples.result()
			out["event_commit_samples"] = len(samples.events)
			out["health_commit_samples"] = len(samples.health)
		}
	}()
	for index, n := range nodes {
		if seconds > 0 {
			n.timing = &samples
		}
		entry := object{"workspace_index": index, "prior_verified_records": verified}
		if seconds > 0 {
			entry["planned_sequence_sha256"] = n.route.digest
		}
		err := n.reconcile(ctx, n.expected, n.streamsOpen, entry)
		progress = append(progress, entry)
		for _, key := range []string{"postgres_rows", "sqlite_rows", "sqlite_originals", "original_hashes_verified", "verified_prefix_lower_bound"} {
			value, _ := entry[key].(int)
			totals[key] += value
		}
		for kind, count := range entry["event_kinds_verified"].(map[string]int) {
			kinds[kind] += count
		}
		if entry["ordered_records_verified"] == len(n.expected) {
			verified += len(n.expected)
		}
		if err != nil {
			if firstFailure == nil {
				firstFailure = err
			}
			recordFailure(out, entry)
			// A missing commit clock does not prevent a byte comparison in the
			// remaining workspaces. A failing cursor stops the scan.
			if entry["failure_kind"] != "commit_clock" {
				return err
			}
		}
	}
	out["ordered_records_verified"] = verified
	if firstFailure != nil {
		return firstFailure
	}
	var decisions, edited, notes int
	if err := pg.QueryRowContext(ctx, "SELECT count(*),sum(version-1),sum(jsonb_array_length(notes)) FROM bluesoc_team.decisions").Scan(&decisions, &edited, &notes); err != nil || decisions != spaces || edited != edits || notes != edits {
		return errors.New("shared decisions mismatch")
	}
	if verified != expected {
		return errors.New("reconciliation count mismatch")
	}
	if seconds > 0 {
		if len(samples.events) != seconds*rate || len(samples.health) != seconds/60*p.Devices {
			return errors.New("commit sample count mismatch")
		}
	}
	out["decisions_verified"] = decisions
	out["edits_verified"] = edited
	if seconds > 0 {
		out["reconciliation_ms"] = milliseconds(time.Since(reconciliation))
		out["phase"] = "team_restart"
		if err := restartTeam(ctx, p, nodes, batches, out); err != nil {
			return err
		}
	}
	out["phase"] = "complete"
	return nil
}

func minDeadline(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
