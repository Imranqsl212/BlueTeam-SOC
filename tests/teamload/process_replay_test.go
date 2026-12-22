//go:build capacity

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"testing"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/fleet"
	"bluesoc/internal/model"
	"bluesoc/internal/team"
)

// Every identity has a long-lived parent and 127 short-lived children. The
// sixth launch explains a later novelty alert. Send it after launch 14.
// Hold a second pair until the end to force replay over a longer interval.
// No program named in this synthetic timeline is run.
func processTimeline(t *testing.T, d fleet.Device) []json.RawMessage {
	t.Helper()
	rows := make([]json.RawMessage, 256)
	for n := 1; n <= 128; n++ {
		ppid, parent, name := 101, d.ID+":101:1001", "pine"
		if n == 1 {
			ppid, parent = 1, ""
		}
		if n == 6 || n == 14 {
			name = "fern"
		}
		for i, kind := range []string{"process_start", "process_exit"} {
			seq := 2*n - 2 + i
			if n == 1 {
				seq = 1 + i*255 // the parent exits last
			}
			raw, err := json.Marshal(object{
				"schema": 1, "device_id": d.ID, "host_alias": d.Alias, "sequence": seq,
				"kind": kind, "observed_unix_ms": processTime(seq).UnixMilli(),
				"pid": 100 + n, "ppid": ppid, "name": name, "parent": parent,
				"proc":                fmt.Sprintf("%s:%d:%d", d.ID, 100+n, 1000+n),
				"process_start_clock": "boot_ticks", "process_start_marker": 1000 + n,
			})
			if err != nil {
				t.Fatal("cannot construct process row")
			}
			rows[seq-1] = raw
		}
	}
	return rows
}

func processTime(seq int) time.Time {
	return time.Date(2026, 4, 5, 10, 0, 0, 0, time.UTC).Add(time.Duration(seq) * 40 * time.Millisecond)
}

// Do not add process_exit to the reference profile's accepted event kinds.
// Compare this separate profile against its own ordered, byte-exact plan.
func checkProcessEvidence(t *testing.T, ctx context.Context, l *lab, ids []string, plan map[string]json.RawMessage, feeds []*stream) {
	t.Helper()
	var head, published, journal, position, count, originals int
	if err := l.pg.QueryRowContext(ctx, `SELECT head,published,(SELECT count(*) FROM bluesoc_live.events WHERE workspace=$1)
		FROM bluesoc_live.workspaces WHERE workspace=$1`, l.scope).Scan(&head, &published, &journal); err != nil {
		t.Fatal("journal counts unavailable")
	}
	if err := l.store.DB.QueryRowContext(ctx, `SELECT position,(SELECT count(*) FROM events WHERE w=?),
		(SELECT count(*) FROM originals WHERE w=?) FROM team_projection WHERE w=?`, l.scope, l.scope, l.scope).Scan(&position, &count, &originals); err != nil {
		t.Fatal("projection counts unavailable")
	}
	for _, got := range []int{head, published, journal, position, count, originals, len(plan)} {
		if got != len(ids) {
			t.Fatalf("profile count %d, expected %d", got, len(ids))
		}
	}
	for _, feed := range feeds {
		if len(feed.records) != len(ids) || feed.duplicates+feed.foreign+feed.invalid+feed.unexpected != 0 {
			t.Fatal("incomplete process subscription")
		}
	}
	local, err := l.store.DB.QueryContext(ctx, `SELECT e.data,o.raw FROM events e JOIN originals o USING(w,id)
		WHERE e.w=? ORDER BY e.rowid`, l.scope)
	if err != nil {
		t.Fatal("cannot open process cursor")
	}
	defer local.Close()
	for i := 0; i < len(ids); {
		page, err := team.LivePageThrough(ctx, l.pg, l.scope, int64(i), int64(head), 128)
		if err != nil || len(page) == 0 {
			t.Fatalf("missing journal page at %d", i)
		}
		for _, record := range page {
			var event model.Event
			var source struct {
				Proc, Parent, Kind string
				Device             string `json:"device_id"`
				Sequence           int
			}
			var data, raw []byte
			id := ids[i]
			if err := json.Unmarshal(plan[id], &source); err != nil || !local.Next() ||
				local.Scan(&data, &raw) != nil || json.Unmarshal(data, &event) != nil ||
				record.Position != int64(i+1) || record.ID != id || event.ID != id ||
				record.Device != source.Device || !bytes.Equal(raw, record.Raw) ||
				event.Ingested != record.Ingested || event.Workspace != l.scope ||
				event.Source != "authenticated-endpoint" || event.Kind != source.Kind ||
				event.Proc != source.Proc || event.Parent != source.Parent ||
				event.Hash != hash(raw) || event.Attrs["original"] != string(plan[id]) ||
				event.Attrs["original_sha256"] != hash(plan[id]) {
				t.Fatalf("process evidence mismatch at %d", i+1)
			}
			at, err := time.Parse(time.RFC3339Nano, event.TS)
			if err != nil || !at.Equal(processTime(source.Sequence)) {
				t.Fatalf("process observation changed at %d", i+1)
			}
			for _, feed := range feeds {
				if feed.records[i] != (reference{id, event.Hash}) {
					t.Fatalf("process subscription mismatch at %d", i+1)
				}
			}
			i++
		}
	}
	if local.Next() || local.Err() != nil {
		t.Fatal("unexpected end of process cursor")
	}
}

func checkProcessRisk(t *testing.T, ctx context.Context, l *lab, devices []fleet.Identity, rows, latest int, pending bool) {
	t.Helper()
	var result struct {
		Devices []struct {
			ID                   string
			Events, Alerts, Risk int
			Start                string `json:"last_process_start"`
		}
	}
	if err := l.api(ctx, "admin", "GET", "fleet", nil, 200, &result); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{}
	for _, d := range devices {
		want[d.Device.ID] = true
	}
	alerts, risk := 0, 0
	if pending {
		alerts, risk = 1, 10
	}
	for _, d := range result.Devices {
		start, err := time.Parse(time.RFC3339Nano, d.Start)
		if !want[d.ID] || err != nil || !start.Equal(processTime(latest)) ||
			d.Events != rows || d.Alerts != alerts || d.Risk != risk {
			t.Fatalf("expected %d records, %d alerts, risk %d; got %d/%d/%d", rows, alerts, risk, d.Events, d.Alerts, d.Risk)
		}
		delete(want, d.ID)
	}
	if len(want) != 0 {
		t.Fatal("missing device risk")
	}
}

// This short opt-in diagnostic is independent of the unchanged network and
// soak schedules, criteria and sender counts.
func TestTeamProcessReplay(t *testing.T) {
	if os.Getenv("BLUE_SOC_TEAMLOAD_PROCESSES") != "1" {
		t.Skip("set BLUE_SOC_TEAMLOAD_PROCESSES=1 for the disposable process profile")
	}
	p := profile(100)
	if preflight() != nil || available() < p.Disk+diskReserve {
		t.Fatal("resource preflight failed")
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(2))
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(p.heapLimit()))
	ctx, stop := context.WithTimeout(t.Context(), time.Duration(p.Seconds)*time.Second)
	defer stop()
	root, err := os.MkdirTemp("/tmp", "bluesoc-process-")
	if err != nil {
		t.Fatal("private temporary directory required")
	}
	c := cluster{root: root}
	defer func() {
		if err := c.stop(); err != nil {
			t.Error(err)
		} else if os.RemoveAll(root) != nil {
			t.Error("temporary cleanup failed")
		}
	}()
	if err := c.start(ctx, object{}); err != nil {
		t.Fatal(err)
	}
	l := lab{dir: root, pg: c.db, scope: spaceName(0), accounts: 3, streams: 2}
	defer l.close()
	// Cancel the active readers before closing the receiver on early exit.
	readerContext, stopReaders := context.WithCancel(ctx)
	defer stopReaders()
	if err := l.start(ctx, p); err != nil {
		t.Fatal(err)
	}
	devices := make([]fleet.Identity, 4)
	plan := map[string]json.RawMessage{}
	expected := map[string]string{}
	for i := range devices {
		devices[i], err = l.enroll(ctx, i)
		if err != nil {
			t.Fatal(err)
		}
		for j, data := range processTimeline(t, devices[i].Device) {
			id := devices[i].Device.ID + ":" + strconv.Itoa(j+1)
			plan[id], expected[id] = data, hash(data)
		}
	}
	// The second pass opens fresh authenticated streams on the restarted
	// application. Only the first pass overlaps live delivery.
	subscribe := func() func() []*stream {
		t.Helper()
		live, closeStreams := context.WithCancel(readerContext)
		var feeds []*stream
		done := make(chan error, l.streams)
		for _, actor := range []string{"one", "two"} {
			response, err := l.request(live, actor, "GET", "live?after=0", nil, 200)
			if err != nil {
				closeStreams()
				t.Fatal(err)
			}
			feed := &stream{}
			feeds = append(feeds, feed)
			go func() {
				err := feed.read(response.Body, l.scope, expected)
				response.Body.Close()
				done <- err
			}()
		}
		return func() []*stream {
			t.Helper()
			defer closeStreams()
			for range feeds {
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
			return feeds
		}
	}
	finish := subscribe()
	var ids []string
	send := func(first, last int, repeat bool) {
		t.Helper()
		for _, d := range devices {
			var batch []json.RawMessage
			for seq := first; seq <= last; seq++ {
				id := d.Device.ID + ":" + strconv.Itoa(seq)
				batch = append(batch, plan[id])
				if !repeat {
					ids = append(ids, id)
				}
			}
			want := fleet.Receipt{Accepted: len(batch)}
			if repeat {
				want = fleet.Receipt{Duplicates: len(batch)}
			}
			got, err := fleet.Send(ctx, l.sensor.URL, l.ca, d, batch, "1.0.0")
			if err != nil || got != want {
				t.Fatalf("unexpected process receipt for sequence %d..%d: accepted=%d duplicates=%d", first, last, got.Accepted, got.Duplicates)
			}
		}
	}
	send(1, 9, false)
	send(12, 27, false)
	checkProcessRisk(t, ctx, &l, devices, 25, 26, true)
	send(10, 11, false)
	checkProcessRisk(t, ctx, &l, devices, 27, 26, false)
	t.Log("four devices: late launch 6 withdrew four novelty alerts, risk 10 to 0 per device")
	start := time.Now()
	for _, block := range [][2]int{{28, 157}, {160, 256}} {
		for first := block[0]; first <= block[1]; first += 8 {
			wait := time.Until(start.Add(time.Duration(len(ids)-108) * time.Second / 100))
			select {
			case <-ctx.Done():
				t.Fatal("process profile deadline")
			case <-time.After(wait):
			}
			send(first, min(first+7, block[1]), false)
		}
	}
	send(158, 159, false)
	send(158, 159, true)
	feeds := finish()
	checkProcessRisk(t, ctx, &l, devices, 256, 254, false)
	checkProcessEvidence(t, ctx, &l, ids, plan, feeds)
	before := l.ca
	l.close()
	l = lab{dir: root, pg: c.db, scope: l.scope, accounts: 3, streams: 2, tokens: l.tokens}
	policy, err := access.Load(filepath.Join(root, "access.json"))
	if err != nil || l.startWithPolicy(ctx, p, policy) != nil || l.ca != before {
		t.Fatal("cannot reopen the same receiver, projection and test policy")
	}
	send(158, 159, true)
	checkProcessRisk(t, ctx, &l, devices, 256, 254, false)
	finishReplay := subscribe()
	replayed := finishReplay()
	checkProcessEvidence(t, ctx, &l, ids, plan, replayed)
	var b budget
	if err := b.sample(root, p); err != nil {
		t.Fatal(err)
	}
	t.Logf("process_start=512 process_exit=512 linked_children=508 late_pairs=8 duplicates_recognized=16 PostgreSQL=%d SQLite=%d live_frames=%d replay_frames=%d restart=verified", len(ids), len(ids), len(ids)*len(feeds), len(ids)*len(replayed))
}
