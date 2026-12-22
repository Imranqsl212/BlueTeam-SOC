//go:build capacity

package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/privatefs"
	"bluesoc/internal/readers"
	"bluesoc/internal/team"
	"github.com/lib/pq"
)

const (
	queueReplayStart = 30 * 60
	hotReplayStart   = 54 * 60
	replaySpan       = 60
)

// The queue diagnostic starts on the original minute-30 boundary. Check
// that the window includes the initial heartbeat and continues each device's
// sequence from the journal rather than restarting the workload.
func TestQueueReplaySchedule(t *testing.T) {
	batches := networkSchedule(queueReplayStart + replaySpan)
	const first = 63600
	if len(batches) != 65720 {
		t.Fatalf("unexpected batch count %d", len(batches))
	}
	start := queueReplayStart * time.Second
	if batches[first-1].at >= start ||
		batches[first] != (batch{at: start, device: 0, rows: 5, first: 2911}) ||
		batches[first+1] != (batch{at: start, device: 1, rows: 1, first: 2911, health: true}) {
		t.Fatalf("unexpected minute-30 boundary: %+v", batches[first-1:first+2])
	}
	for _, window := range []struct {
		batches             []batch
		events, health, hot int
	}{
		{batches[:first], 180000, 15000, 72750},
		{batches[first:], 6000, 500, 2425},
	} {
		var events, health, hot int
		for _, b := range window.batches {
			if b.health {
				health += b.rows
			} else {
				events += b.rows
			}
			if b.space == 0 {
				hot += b.rows
			}
		}
		if events != window.events || health != window.health || hot != window.hot {
			t.Errorf("from %v: events=%d health=%d hot=%d", window.batches[0].at, events, health, hot)
		}
	}
}

// Keep the half-open planning window distinct from the later worker join.
// A planned start says nothing about whether a sender received a receipt.
func TestHotReplaySchedule(t *testing.T) {
	batches := networkSchedule(hotReplayStart + replaySpan)
	for _, test := range []struct {
		end                          time.Duration
		events, health, hot, pending int
	}{
		{hotReplayStart * time.Second, 324000, 27000, 130950, 114480},
		{3257875 * time.Millisecond, 325789, 27149, 131673, 115112},
		{3263 * time.Second, 326300, 27192, 131880, 115293},
		{3263*time.Second + 2005*time.Microsecond, 326305, 27192, 131885, 115294},
		{(hotReplayStart + replaySpan) * time.Second, 330000, 27500, 133375, len(batches)},
	} {
		var events, health, hot, pending int
		for _, b := range batches {
			if b.at >= test.end {
				break
			}
			pending++
			if b.health {
				health += b.rows
			} else {
				events += b.rows
			}
			if b.space == 0 {
				hot += b.rows
			}
		}
		if events != test.events || health != test.health || hot != test.hot || pending != test.pending {
			t.Errorf("before %v: events=%d health=%d hot=%d next=%d", test.end, events, health, hot, pending)
		}
	}
	for i, at := range map[int]time.Duration{115112: 3257875 * time.Millisecond, 115116: 3258 * time.Second} {
		b := batches[i]
		if b.at != at || b.space != 0 || b.rows != 5 || b.health {
			t.Errorf("unexpected batch %d: %+v", i, b)
		}
	}
}

func TestHotReplay(t *testing.T) {
	if os.Getenv("BLUE_SOC_TEAMLOAD_HOT_REPLAY") != "1" {
		t.Skip("set BLUE_SOC_TEAMLOAD_HOT_REPLAY=1 for a private minute-54 diagnostic")
	}
	replayWindow(t, hotReplayStart, 130950, replaySpan)
}

func TestQueueReplay(t *testing.T) {
	if os.Getenv("BLUE_SOC_TEAMLOAD_QUEUE_REPLAY") != "1" {
		t.Skip("set BLUE_SOC_TEAMLOAD_QUEUE_REPLAY=1 for a private minute-30 diagnostic")
	}
	replayWindow(t, queueReplayStart, 72750, replaySpan)
}

// The last minute of the 35:04 stop straddled a heartbeat boundary.
// Include both sides with the same three senders and all 60 subscribers.
func TestAdmissionReplay(t *testing.T) {
	if os.Getenv("BLUE_SOC_TEAMLOAD_ADMISSION_REPLAY") != "1" {
		t.Skip("set BLUE_SOC_TEAMLOAD_ADMISSION_REPLAY=1 for a private minute 34–36 diagnostic")
	}
	replayWindow(t, 34*60, 82450, 2*replaySpan)
}

// Measure a contiguous window of the real schedule on a populated disposable store.
// The preloaded prefix is a fixture, never timed delivery or a substitute
// for the full network and soak profiles.
func replayWindow(t *testing.T, replayStart, hotPrefix, seconds int) {
	offset := time.Duration(replayStart) * time.Second
	p := soakTeam()
	if preflight() != nil || available() < p.Disk+diskReserve {
		t.Fatal("resource preflight failed")
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(2))
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(p.heapLimit()))
	started := time.Now()
	out := object{"scope": "Diagnostic only. Seeded journal with production projection catch-up, then paced mTLS and HTTP with resumed SSE. No prior network timing, load history, or full-profile credit.",
		"window_start_s": replayStart, "window_end_s": replayStart + seconds, "build": build()}
	if path := os.Getenv("BLUE_SOC_TEAMLOAD_HOT_REPORT"); path != "" {
		if !filepath.IsAbs(path) || privatefs.CheckDir(filepath.Dir(path)) != nil {
			t.Fatal("report requires an absolute path in a private directory")
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		if err != nil {
			t.Fatal("cannot create a new private report")
		}
		defer func() {
			out["test_failed"] = t.Failed()
			err := json.NewEncoder(f).Encode(out)
			if f.Close() != nil || err != nil {
				t.Error("failed to write private diagnostic")
			}
		}()
	}
	root, err := os.MkdirTemp("/tmp", "bluesoc-replay-")
	if err != nil {
		t.Fatal("private temporary directory required")
	}
	c := cluster{root: root}
	defer func() {
		out["temporary_data_removed"] = c.stop() == nil && os.RemoveAll(root) == nil
		if out["temporary_data_removed"] != true {
			t.Error("private cluster shutdown or cleanup failed")
		}
	}()
	timer, release := context.WithTimeout(t.Context(), 8*time.Minute)
	defer release()
	ctx, cancel := context.WithCancelCause(timer)
	defer cancel(nil)
	if err = c.start(ctx, out); err != nil {
		t.Fatal(err)
	}
	var limits budget
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(500 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-c.done:
				cancel(sql.ErrConnDone)
				return
			case <-tick.C:
				if err := limits.sample(root, p); err != nil {
					cancel(err)
					return
				}
			}
		}
	}()
	defer func() {
		cancel(nil)
		<-done
		out["peak_sampled_directory_bytes"] = limits.maxDir
		out["peak_sampled_projection_bytes"] = limits.maxProjection
	}()
	nodes := make([]*partition, spaces)
	var grants []team.Grant
	for i := range nodes {
		n := &partition{lab: lab{dir: filepath.Join(root, spaceName(i)), scope: spaceName(i),
			pg: c.db, accounts: usersPerSpace, streams: streamsPerSpace}, expected: map[string]string{}}
		if os.Mkdir(n.dir, 0700) != nil {
			t.Fatal("cannot create receiver root")
		}
		nodes[i] = n
		defer n.close()
		for j := range n.accounts {
			grants = append(grants, n.grant(j))
		}
	}
	if team.Migrate(ctx, c.db) != nil || team.Seed(ctx, c.db, grants) != nil {
		t.Fatal("cannot seed the test identities")
	}
	for _, n := range nodes {
		if err := n.start(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := paced(ctx, p.Devices, func(ctx context.Context, i int) error {
		n, j := nodes[i%spaces], i/spaces
		id, err := n.enroll(ctx, j)
		n.devices[j] = id
		return err
	}); err != nil {
		t.Fatal(err)
	}

	batches := networkSchedule(replayStart + seconds)
	preload := replayStart*rate + replayStart/60*spaces*devicesPerSpace
	measured := seconds*rate + seconds/60*spaces*devicesPerSpace
	if err := prepareRows(nodes, batches, preload+measured); err != nil {
		t.Fatal(err)
	}
	boundary := 0
	for batches[boundary].at < offset {
		boundary++
	}
	counts := preloadReplayJournal(t, ctx, c.db, nodes, batches[:boundary])
	out["fixture_rows_by_workspace"] = counts
	// Plan the startup scans against the populated fixture too. There is
	// no natural warm-up period for automatic statistics after bulk load.
	if _, err := c.db.ExecContext(ctx, "ANALYZE bluesoc_live.events"); err != nil {
		t.Fatal("cannot analyze synthetic journal")
	}
	// Assign local group numbers to the physical relations. No OID or
	// relation name is recorded, and this runs outside measured delivery.
	var groups [spaces]int
	if err := func() error {
		rows, err := c.db.QueryContext(ctx, `SELECT workspace,dense_rank() OVER (ORDER BY tableoid)
			FROM bluesoc_live.events WHERE position=1 ORDER BY workspace`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for i := range groups {
			var w string
			if !rows.Next() || rows.Scan(&w, &groups[i]) != nil || w != spaceName(i) {
				return sql.ErrNoRows
			}
		}
		return rows.Err()
	}(); err != nil {
		t.Fatal("cannot classify journal partitions")
	}
	out["journal_groups_by_workspace"] = groups
	total := 0
	for i, n := range nodes {
		total += counts[i]
		if counts[i] != eventQuota(replayStart, i)+replayStart/60*devicesPerSpace {
			t.Fatal("unexpected preload count", i)
		}
		if _, err := planSubscription(n, replayStart+seconds, i); err != nil {
			t.Fatal(err)
		}
		// Exercise the normal startup path against an unprojected journal.
		n.close()
		n.lab = lab{dir: n.dir, scope: n.scope, accounts: n.accounts, streams: n.streams, pg: n.pg, tokens: n.tokens}
		policy, err := access.Load(filepath.Join(n.dir, "access.json"))
		if err != nil {
			t.Fatal("cannot reload synthetic policy", i)
		}
		if err = n.startWithPolicy(ctx, p, policy); err != nil {
			t.Fatal("cannot project synthetic prefix", i, err, context.Cause(ctx))
		}
		state, err := n.readRestartState(ctx, counts[i])
		if err != nil || state.Count != counts[i] {
			t.Fatal("incorrect projected count or case", i)
		}
	}
	if total != preload || counts[0] != hotPrefix {
		t.Fatal("unexpected prefix size")
	}
	// Rebuild the shared decision history through the real analyst route.
	// Earlier read-only interactions are not replayed.
	for cycle := range replayStart / 30 {
		for slot := range spaces * sessionsPerSpace {
			if assignment(slot, cycle) == "edit_case" {
				if err := nodes[slot%spaces].interact(ctx, actorName(slot/spaces+1), "edit_case", true); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	out["diagnostic_reads"] = []object{
		replayHealthReads(t, ctx, nodes[0], 0, counts[0]),
		replayHealthReads(t, ctx, nodes[1], 1, counts[1]),
	}
	feeds, finish := resumeReplayStreams(t, ctx, nodes, counts, cancel)
	defer finish(false)
	out["setup_ms"] = milliseconds(time.Since(started))
	t.Logf("diagnostic setup rows=%d hot=%d preload_batches=%d setup_ms=%v", total, counts[0], boundary, out["setup_ms"])
	finishPools := sampleDeliveryPools(c.db, nodes)
	err = networkWindow(ctx, seconds, nodes, batches, out, offset)
	out["postgres_pool"], out["sqlite_pool"] = finishPools()
	if err != nil {
		if queues, ok := out["delivery_queues"].([spaces]deliveryQueue); ok {
			out["sse_drain"] = nodes[0].sse.drain(ctx, queues, queueDrain)
		}
	}
	finish(err == nil)
	out["streams"] = streamReport(feeds, measured*streamsPerSpace)
	t.Logf("paced window [%d,%d) events=%v health=%v actions=%v receipt=%v interactions=%v", replayStart, replayStart+seconds,
		out["accepted_events"], out["accepted_health_records"], out["completed_interactions"], out["mtls_batch_receipt"], out["interactions"])
	if err != nil {
		out["reason"] = err.Error()
		t.Fatal(err)
	}
	if out["delivery_target_met"] != true || len(feeds) != spaces*streamsPerSpace {
		t.Fatal("incomplete timed window")
	}
	for _, feed := range feeds {
		if !feed.complete() {
			t.Fatal("incomplete resumed stream")
		}
	}
	if ctx.Err() != nil {
		t.Fatal(context.Cause(ctx))
	}
	for _, n := range nodes {
		head, err := team.LiveHead(ctx, c.db, n.scope)
		state, readErr := n.readRestartState(ctx, len(n.orderedIDs))
		if err != nil || readErr != nil || head != int64(state.Count) || state.Count != len(n.orderedIDs) {
			t.Fatal("unexpected final diagnostic count")
		}
	}
}

// The first HTTP read follows projection catch-up and case setup. It may
// benefit from filesystem caching. No host or database caches are flushed.
func replayHealthReads(t *testing.T, ctx context.Context, n *partition, index, count int) object {
	t.Helper()
	plan := func(query string, args ...any) []string {
		rows, err := n.store.DB.QueryContext(ctx, "EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			t.Fatal("cannot inspect a synthetic projection query")
		}
		defer rows.Close()
		var details []string
		for rows.Next() {
			var id, parent, other int
			var detail string
			if rows.Scan(&id, &parent, &other, &detail) != nil {
				t.Fatal("cannot read the projection query plan")
			}
			details = append(details, detail)
		}
		if rows.Err() != nil || len(details) == 0 {
			t.Fatal("missing projection query plan")
		}
		return details
	}
	latest := plan("SELECT rowid,data FROM events WHERE w=? ORDER BY rowid DESC LIMIT 1", n.scope)
	live := plan("SELECT rowid,data FROM events WHERE w=? AND rowid>? ORDER BY rowid LIMIT ?", n.scope, count-10, 100)
	var samples []float64
	for range 4 {
		start := time.Now()
		if err := n.interact(ctx, "two", "dashboard", true); err != nil {
			t.Fatal(err)
		}
		samples = append(samples, milliseconds(time.Since(start)))
	}
	t.Logf("workspace=%d rows=%d latest=%v live=%v dashboard_ms=%v", index, count, latest, live, samples)
	return object{"workspace_index": index, "rows": count, "latest_plan": latest, "live_plan": live,
		"first_dashboard_ms": samples[0], "repeat_dashboard_ms": samples[1:]}
}

// Install the exact source sequence for every workspace. Each page inserts
// converted endpoint rows and moves its journal heads atomically. No creation
// of SQLite evidence, application counters or synthetic receipts here.
func preloadReplayJournal(t *testing.T, ctx context.Context, db *sql.DB, nodes []*partition, batches []batch) [spaces]int {
	t.Helper()
	var counts [spaces]int
	for page := range slices.Chunk(batches, 512) {
		var scopes, devices, ids []string
		var positions []int64
		var payloads pq.ByteaArray
		for _, b := range page {
			n := nodes[b.space]
			device := n.devices[b.device].Device
			for _, row := range b.payload(device) {
				raw, err := readers.Convert("endpoint", string(row))
				if err != nil {
					t.Fatal("invalid preload row")
				}
				scopes, devices = append(scopes, n.scope), append(devices, device.ID)
				ids = append(ids, n.orderedIDs[counts[b.space]])
				counts[b.space]++
				positions = append(positions, int64(counts[b.space]))
				payloads = append(payloads, []byte(strings.TrimSuffix(raw, "\n")))
			}
		}
		var inserted int
		err := db.QueryRowContext(ctx, `WITH rows AS (
			INSERT INTO bluesoc_live.events(workspace,position,device,event_id,raw,digest)
			SELECT w,pos,d,id,p,sha256(p)
			FROM unnest($1::text[], $2::bigint[], $3::text[], $4::text[], $5::bytea[]) AS entry(w,pos,d,id,p)
			RETURNING workspace,position
		), heads AS (
			UPDATE bluesoc_live.workspaces SET head=latest
			FROM (SELECT workspace AS w,max(position) AS latest FROM rows GROUP BY workspace) AS current_heads
			WHERE workspace=w
		) SELECT count(*) FROM rows`, pq.Array(scopes), pq.Array(positions), pq.Array(devices), pq.Array(ids), payloads).Scan(&inserted)
		if err != nil || inserted != len(ids) {
			t.Fatal(readError("seed private journal", counts[0], err))
		}
	}
	return counts
}

func resumeReplayStreams(t *testing.T, parent context.Context, nodes []*partition, counts [spaces]int, fail context.CancelCauseFunc) ([]*stream, func(bool)) {
	t.Helper()
	ctx, stop := context.WithCancel(parent)
	var group sync.WaitGroup
	finish := func(waitForAll bool) {
		if !waitForAll {
			stop()
		}
		timer := time.AfterFunc(queueDrain, stop)
		group.Wait()
		timer.Stop()
		stop()
	}
	var feeds []*stream
	meter := &sseProgress{}
	for i, n := range nodes {
		n.sse, n.workspaceIdx = meter, i
		cursor, err := n.store.LiveCursor(ctx, n.scope)
		if err != nil || cursor == "" || cursor == "0" {
			finish(false)
			t.Fatal("missing preloaded resume cursor")
		}
		order := n.orderedIDs[counts[i]:]
		expected := make(map[string]string, len(order))
		digest := sha256.New()
		for _, id := range order {
			expected[id] = n.expected[id]
			appendSource(digest, id, expected[id])
		}
		route := routePlan{records: len(order), digest: hex.EncodeToString(digest.Sum(nil))}
		for j := range streamsPerSpace {
			resp, err := n.request(ctx, actorName(j+1), "GET", "live?after="+url.QueryEscape(cursor), nil, 200)
			if err != nil {
				finish(false)
				t.Fatal(err)
			}
			feed := &stream{scope: n.scope, subscriber: j + 1, order: order, route: route}
			feed.onValidated = func(position int) { meter.validated(i, j, position) }
			feeds = append(feeds, feed)
			group.Add(1)
			go func() {
				defer group.Done()
				defer resp.Body.Close()
				if err := feed.read(resp.Body, n.scope, expected); err != nil {
					meter.capture()
					fail(err)
				}
			}()
		}
	}
	return feeds, finish
}
