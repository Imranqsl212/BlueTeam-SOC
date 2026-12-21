//go:build capacity

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"testing"
	"time"

	"bluesoc/internal/fleet"
	"bluesoc/internal/model"
	"bluesoc/internal/team"
)

// All endpoint activity is synthetic. No file, process, service or login
// named in a record is accessed or started.
func mixedRows(t *testing.T, d fleet.Device) []json.RawMessage {
	t.Helper()
	const unit = "violet-lab.service"
	const content = "synthetic unit revision two"
	at := time.Date(2026, 4, 3, 9, 10, 0, 0, time.UTC)
	var rows []json.RawMessage
	add := func(kind string, fields object) {
		sequence := len(rows) + 1
		fields["schema"], fields["kind"], fields["sequence"] = 1, kind, sequence
		fields["device_id"], fields["host_alias"] = d.ID, d.Alias
		fields["observed_unix_ms"] = at.Add(time.Duration(sequence) * time.Second).UnixMilli()
		row, err := json.Marshal(fields)
		if err != nil {
			t.Fatal("invalid mixed fixture")
		}
		rows = append(rows, row)
	}
	login := func(result string) {
		add("login", object{"service": "sshd", "src_ip": "192.0.2.103", "result": result})
	}
	add("process_start", object{"name": "sleep", "pid": 41, "ppid": 1, "parent": "", "proc": d.ID + ":41:501",
		"process_start_marker": 501, "process_start_clock": "boot_ticks"})
	login("failure")
	add("file_integrity_change", object{"path": "/etc/systemd/system/" + unit, "sha256": hash([]byte(content)),
		"bytes": len(content), "modified_unix_ms": at.UnixMilli()})
	login("failure")
	add("service_change", object{"service": unit, "change": "started"})
	login("failure")
	login("success")
	// A different unit has no related file change and must not alert.
	add("service_change", object{"service": "lilac-lab.service", "change": "started"})
	return rows
}

func mixedEnrollment(t *testing.T, ctx context.Context, l *lab) fleet.Identity {
	t.Helper()
	spec := fleet.Spec{Alias: "lab-violet", OS: "linux", Arch: "arm64", Profile: "advanced", Tags: []string{"synthetic"}}
	var invite struct {
		fleet.Grant
		Origin   string
		CA       string `json:"ca_pem"`
		Expected string `json:"expected_device_id"`
	}
	if err := l.api(ctx, "admin", "POST", "fleet/grants", spec, 200, &invite); err != nil {
		t.Fatal(err)
	}
	if invite.Origin != l.sensor.URL || invite.CA != l.ca || invite.Expected != invite.Grant.ExpectedDeviceID() {
		t.Fatal("unexpected advanced invitation")
	}
	id, err := fleet.Enroll(ctx, l.sensor.URL, l.ca, invite.Token)
	if err != nil || id.Device.ID != invite.Expected || id.Device.Workspace != l.scope || id.Device.Profile != spec.Profile || id.Device.Alias != spec.Alias {
		t.Fatal("advanced enrollment failed or changed scope")
	}
	return id
}

func verifyMixedEvidence(t *testing.T, ctx context.Context, l *lab, d fleet.Device, rows []json.RawMessage, feed *stream) {
	t.Helper()
	kinds := []string{"process_start", "login", "file_integrity_change", "login", "service_change", "login", "login", "service_change"}
	page, err := team.LivePage(ctx, l.pg, l.scope, 0, len(kinds)+1)
	if err != nil || len(page) != len(kinds) || len(feed.records) != len(kinds) || len(rows) != len(kinds) {
		t.Fatal("mixed journal or subscriber count mismatch")
	}
	var position, ingests int
	if err := l.store.DB.QueryRowContext(ctx, `SELECT position,(SELECT count(*) FROM audit WHERE w=? AND actor=? AND action='fleet ingest')
		FROM team_projection WHERE w=?`, l.scope, d.ID, l.scope).Scan(&position, &ingests); err != nil || position != len(kinds) || ingests != 2 {
		t.Fatal("unexpected projection position or number of committed batches")
	}
	for i, record := range page {
		var raw []byte
		var data string
		var e model.Event
		var envelope struct {
			Kind, Original string
			OriginalSHA256 string `json:"original_sha256"`
		}
		id := d.ID + ":" + strconv.Itoa(i+1)
		if json.Unmarshal(record.Raw, &envelope) != nil || envelope.Kind != kinds[i] ||
			envelope.Original != string(rows[i]) || envelope.OriginalSHA256 != hash(rows[i]) {
			t.Fatalf("journal event or source digest differs at position %d", i+1)
		}
		err := l.store.DB.QueryRowContext(ctx, `SELECT e.data,o.raw FROM events e JOIN originals o USING(w,id) WHERE e.w=? AND e.id=?`, l.scope, id).Scan(&data, &raw)
		if err != nil || json.Unmarshal([]byte(data), &e) != nil || record.Device != d.ID || record.ID != id || !bytes.Equal(raw, record.Raw) ||
			e.ID != id || e.Kind != kinds[i] || e.Ingested != record.Ingested || e.Workspace != l.scope || e.Host != d.Alias || e.Source != "authenticated-endpoint" ||
			e.Attrs["original"] != string(rows[i]) || e.Attrs["original_sha256"] != hash(rows[i]) ||
			e.Hash != hash(raw) || feed.records[i] != (reference{id, e.Hash}) {
			t.Fatalf("source, journal, projection or SSE mismatch at position %d", i+1)
		}
	}
}

func verifyMixedAlerts(t *testing.T, ctx context.Context, l *lab, d fleet.Device) {
	t.Helper()
	var state struct {
		Count    int
		TeamLive bool `json:"team_live"`
		Cases    []model.Case
	}
	if err := l.api(ctx, "two", "GET", "state", nil, 200, &state); err != nil {
		t.Fatal(err)
	}
	ids := func(seq ...int) []string {
		var result []string
		for _, i := range seq {
			result = append(result, d.ID+":"+strconv.Itoa(i))
		}
		return result
	}
	want := map[string][]string{
		"lab-load-sleep":                   ids(1),
		"fleet-file-integrity":             ids(3),
		"fleet-service-after-file-change":  ids(3, 5),
		"fleet-ssh-success-after-failures": ids(2, 4, 6, 7),
	}
	if !state.TeamLive || state.Count != 8 || len(state.Cases) != len(want) {
		t.Fatal("incorrect mixed Team totals", state.Count, len(state.Cases))
	}
	for _, c := range state.Cases {
		if c.Workspace != l.scope || c.Host != d.Alias || len(c.Alerts) != 1 || !slices.Equal(c.EventIDs, ids(1, 2, 3, 4, 5, 6, 7, 8)) {
			t.Fatal("case scope, alert count or contextual evidence changed")
		}
		a := c.Alerts[0]
		expected, ok := want[a.RuleID]
		if !ok || a.EventID != expected[len(expected)-1] || !slices.Equal(a.EvidenceIDs, expected) {
			t.Fatal("unexpected, duplicated or incorrectly cited alert")
		}
		delete(want, a.RuleID)
	}
}

// A small functional test separate from the unchanged paced reference run.
func TestMixedFleetReceipts(t *testing.T) {
	if os.Getenv("BLUE_SOC_TEAMLOAD_MIXED") != "1" {
		t.Skip("set BLUE_SOC_TEAMLOAD_MIXED=1 for the disposable mixed Team receiver test")
	}
	p := profile(100)
	if preflight() != nil || available() < p.Disk+diskReserve {
		t.Fatal("resource preflight failed")
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(2))
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(p.heapLimit()))
	ctx, stop := context.WithTimeout(t.Context(), time.Duration(p.Seconds)*time.Second)
	defer stop()
	root, err := os.MkdirTemp("/tmp", "bluesoc-mixed-")
	if err != nil {
		t.Fatal("private temporary directory required")
	}
	c := cluster{root: root}
	defer func() {
		if err := c.stop(); err != nil {
			t.Error(err)
		} else if os.RemoveAll(root) != nil {
			t.Error("temporary cleanup failed")
		} else {
			t.Log("private PostgreSQL stopped, temporary tree removed")
		}
	}()
	if err := c.start(ctx, object{}); err != nil {
		t.Fatal(err)
	}
	l := lab{dir: root, pg: c.db, scope: spaceName(0), accounts: 3, streams: 1}
	defer l.close()
	if err := l.start(ctx, p); err != nil {
		t.Fatal(err)
	}
	standard, err := l.enroll(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := fleet.Send(ctx, l.sensor.URL, l.ca, standard, mixedRows(t, standard.Device), "1.0.0")
	if !errors.Is(err, fleet.ErrInvalid) || got != (fleet.Receipt{}) {
		t.Fatal("standard profile accepted advanced records")
	}
	if head, err := team.LiveHead(ctx, c.db, l.scope); err != nil || head != 0 {
		t.Fatal("rejected batch changed the journal")
	}
	advanced := mixedEnrollment(t, ctx, &l)
	rows := mixedRows(t, advanced.Device)
	expected := map[string]string{}
	for i, row := range rows {
		expected[advanced.Device.ID+":"+strconv.Itoa(i+1)] = hash(row)
	}
	live, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	response, err := l.request(live, "one", "GET", "live", nil, 200)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	// The login trail and service configuration each span two requests.
	for i, batch := range [][]json.RawMessage{rows[:4], rows[4:], rows} {
		want := fleet.Receipt{Accepted: 4}
		if i == 2 {
			want = fleet.Receipt{Duplicates: len(rows)}
		}
		got, err := fleet.Send(ctx, l.sensor.URL, l.ca, advanced, batch, "1.0.0")
		if err != nil || got != want {
			t.Fatalf("unexpected mixed receipt %d: %+v", i+1, got)
		}
	}
	feed := stream{}
	if err := feed.read(response.Body, l.scope, expected); err != nil {
		t.Fatal(err)
	}
	verifyMixedEvidence(t, ctx, &l, advanced.Device, rows, &feed)
	verifyMixedAlerts(t, ctx, &l, advanced.Device)
	var b budget
	if err := b.sample(root, p); err != nil {
		t.Fatal(err)
	}
	t.Log("synthetic loopback: standard batch denied, advanced mTLS batches=2 accepted=8 replay_duplicates=8 PostgreSQL=8 SQLite=8 SSE=8")
	t.Log("process_start=1 service_change=2 file_integrity_change=1 login=4 alerts=4 checked_evidence_links=8")
}
