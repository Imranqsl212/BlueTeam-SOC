package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/fleet"
	"bluesoc/internal/model"
)

// Keep the previous GET computation as an independent reference for both
// correctness checks and the bounded database-only benchmark below.
func replayFleetPage(tx *sql.Tx, w string, byID map[string]*fleetDevice) error {
	for _, d := range byID {
		if err := tx.QueryRow(`SELECT count(*),coalesce(max(replace(json_extract(data,'$.ingested'),'Z',''))||'Z',''),
			coalesce(max(CASE WHEN json_extract(data,'$.kind')='connection_test'
			THEN replace(json_extract(data,'$.ingested'),'Z','') END)||'Z',''),
			coalesce(max(CASE WHEN json_extract(data,'$.kind')='process_start' THEN ts END),'')
			FROM events WHERE w=? AND id>=? AND id<?`,
			w, d.ID+":", d.ID+";").Scan(&d.Events, &d.LastEvent, &d.VerifiedAt, &d.LastProcessStart); err != nil {
			return err
		}
		events, err := readRows[model.Event](tx, `SELECT data FROM events WHERE w=? AND id>=? AND id<?
			AND json_extract(data,'$.kind')='endpoint_health' ORDER BY rowid DESC LIMIT 20`, w, d.ID+":", d.ID+";")
		if err != nil {
			return err
		}
		slices.Reverse(events)
		for _, e := range events {
			delete(e.Attrs, "original")
			e.Attrs["ts"] = e.TS
			d.Readings = append(d.Readings, e.Attrs)
		}
	}
	all, err := cases(tx, w)
	if err != nil {
		return err
	}
	for _, c := range all {
		if c.Superseded || c.Disposition == "benign" || c.Disposition == "closed" {
			continue
		}
		for _, a := range c.Alerts {
			id, _, _ := strings.Cut(a.EventID, ":")
			if d := byID[id]; d != nil {
				d.Alerts++
				d.Risk = min(100, d.Risk+a.Weight)
			}
		}
	}
	return nil
}

func deviceMap(devices ...fleet.Device) map[string]*fleetDevice {
	out := map[string]*fleetDevice{}
	for _, d := range devices {
		out[d.ID] = &fleetDevice{Device: d, Readings: []obj{}}
	}
	return out
}

func checkFleetProjection(t testing.TB, s *Store, devices ...fleet.Device) map[string]*fleetDevice {
	t.Helper()
	got, want := deviceMap(devices...), deviceMap(devices...)
	w := devices[0].Workspace
	err := s.transaction(t.Context(), func(tx *sql.Tx) error {
		var total, count int
		if err := tx.QueryRow(`SELECT events,(SELECT count(*) FROM events WHERE w=?) FROM fleet_totals WHERE w=?`, w, w).Scan(&total, &count); err != nil {
			return err
		}
		if total != count {
			return fmt.Errorf("workspace total %d, expected %d", total, count)
		}
		if err := readFleetPage(t.Context(), tx, w, got); err != nil {
			return err
		}
		return replayFleetPage(tx, w, want)
	})
	if err != nil {
		t.Fatal(err)
	}
	if encode(got) != encode(want) {
		for _, d := range devices {
			a, b := got[d.ID], want[d.ID]
			if encode(a) != encode(b) {
				t.Fatalf("projection for %s differs from full replay, events %d/%d, alerts %d/%d, risk %d/%d, readings %d/%d",
					d.Alias, a.Events, b.Events, a.Alerts, b.Alerts, a.Risk, b.Risk, len(a.Readings), len(b.Readings))
			}
		}
	}
	return got
}

func syntheticLaunch(d fleet.Device, n int, name string, extra obj) json.RawMessage {
	fields := obj{"proc": fmt.Sprintf("%s:7:%d", d.ID, n), "parent": "", "pid": 7, "ppid": 1,
		"process_start_marker": n, "process_start_clock": "boot_ticks", "name": name}
	for k, v := range extra {
		fields[k] = v
	}
	return fleetRow(d, n, "process_start", fields)
}

func syntheticMixed(d fleet.Device, n int) []json.RawMessage {
	return []json.RawMessage{healthSample(d, n, nil), syntheticLaunch(d, n+1, "sleep", nil), fleetRow(d, n+2, "connection_test", nil)}
}

func TestFleetAggregatesAgreeWithReplayUnderMixedDelivery(t *testing.T) {
	s, d := healthStore(t, t.TempDir())
	control := d
	control.ID = strings.Repeat("d", 31) + "e"
	acceptSamples(t, s, control, syntheticMixed(control, 1)...)
	// Any accidental workspace-wide UPDATE, even one writing back the
	// original values, must fail this test.
	if _, err := s.DB.Exec(`CREATE TEMP TRIGGER test_guard BEFORE UPDATE ON fleet_stats
	  WHEN OLD.device='` + control.ID + `' BEGIN SELECT raise(ABORT,'touched an unrelated device'); END`); err != nil {
		t.Fatal(err)
	}
	for i := range 12 {
		acceptSamples(t, s, d, syntheticMixed(d, 1+3*i)...)
		if len(checkHealthReplay(t, s, d)) > 0 {
			t.Fatal("normal process baseline raised a case")
		}
	}
	// Two observations from one poll share a time. The first unseen
	// process must still have its twelve preceding numeric sequence IDs.
	shared := time.Date(2026, 2, 4, 12, 6, 0, 0, time.UTC).UnixMilli()
	spike := syntheticLaunch(d, 38, "lab-check", obj{"observed_unix_ms": shared})
	packet := []json.RawMessage{spike, healthSample(d, 37, obj{"observed_unix_ms": shared}),
		fleetRow(d, 39, "connection_test", obj{"observed_unix_ms": shared})}
	acceptSamples(t, s, d, packet...)
	current := checkHealthReplay(t, s, d)
	if len(current) != 1 || current[0].Alerts[0].RuleID != "fleet-novel-process" || len(current[0].Alerts[0].EvidenceIDs) != 13 {
		t.Fatal("novel launch lost the rolling baseline")
	}
	// Grow an existing incident's context without adding a new alert.
	quiet := syntheticLaunch(d, 41, "sleep", obj{"observed_unix_ms": shared + 2000})
	acceptSamples(t, s, d, quiet)
	after := checkHealthReplay(t, s, d)
	if len(after) != 1 || after[0].Version != current[0].Version+1 || !slices.Contains(after[0].EventIDs, d.ID+":41") {
		t.Fatal("new context omitted from an existing case")
	}
	// A delayed Sigma hit between the first two deliveries is attributed
	// to this identity, including when another identity has the same alias.
	late := syntheticLaunch(d, 40, "su", obj{"observed_unix_ms": shared + 1000})
	acceptSamples(t, s, d, late)
	if len(checkHealthReplay(t, s, d)) != 2 {
		t.Fatal("late Sigma hit missed")
	}
	got := checkFleetProjection(t, s, d, control)
	// Two novel names, one of which also matches the configured rule.
	if got[d.ID].Alerts != 3 || got[control.ID].Alerts != 0 {
		t.Fatalf("wrong alert counts for the two identities: %d, %d", got[d.ID].Alerts, got[control.ID].Alerts)
	}
	if receipt, err := s.receiveFleet(t.Context(), d, packet); err != nil || receipt.Duplicates != len(packet) {
		t.Fatal(receipt, err)
	}
	conflict := []json.RawMessage{healthSample(d, 42, nil), syntheticLaunch(d, 40, "changed", nil)}
	if _, err := s.receiveFleet(t.Context(), d, conflict); !errors.Is(err, fleet.ErrConflict) {
		t.Fatal("expected conflict", err)
	}
	if encode(got) != encode(checkFleetProjection(t, s, d, control)) {
		t.Fatal("retry or rollback moved aggregate counters")
	}
	var later []json.RawMessage
	for n := 42; n < 65; n++ {
		later = append(later, healthSample(d, n, obj{"observed_unix_ms": shared + int64(n)*1000}))
	}
	acceptSamples(t, s, d, later...)
	// The chart follows ingestion order even when a sample arrives late.
	acceptSamples(t, s, d, healthSample(d, 65, obj{"observed_unix_ms": shared + 5000}))
	checkHealthReplay(t, s, d)
	stats := checkFleetProjection(t, s, d, control)[d.ID]
	if len(stats.Readings) != 20 || stats.Readings[19]["original"] != nil || stats.Events != 65 {
		t.Fatal("bounded readings differ")
	}
}

func TestFleetAggregatesBackfillAndUncappedRisk(t *testing.T) {
	s, d := healthStore(t, t.TempDir())
	var rows []json.RawMessage
	for i := 1; i <= 12; i++ {
		rows = append(rows, syntheticLaunch(d, i, "su", nil))
	}
	acceptSamples(t, s, d, rows...)
	page := checkFleetProjection(t, s, d)[d.ID]
	if page.Risk != 100 || page.Alerts != 12 {
		t.Fatal("wrong capped risk", page.Risk, page.Alerts)
	}
	// Remove only the derived cache. Recreate it twice on existing evidence.
	if err := s.transaction(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM fleet_totals WHERE w=?", d.Workspace); err != nil {
			return err
		}
		if err := installFleetAggregates(tx, d.Workspace); err != nil {
			return err
		}
		return installFleetAggregates(tx, d.Workspace)
	}); err != nil {
		t.Fatal(err)
	}
	if encode(checkFleetProjection(t, s, d)[d.ID]) != encode(page) {
		t.Fatal("non-idempotent aggregate backfill")
	}
	cs := checkHealthReplay(t, s, d)
	if len(cs) != 2 {
		t.Fatal("expected two five-minute buckets")
	}
	c := cs[0]
	if _, err := s.DB.Exec(`CREATE TEMP TRIGGER test_note BEFORE UPDATE ON fleet_stats
	 BEGIN SELECT raise(ABORT,'note rewrote risk'); END`); err != nil {
		t.Fatal(err)
	}
	rec := inferenceRequest(t.Context(), s.Handler("127.0.0.1", nil), d.Workspace, "PATCH", "cases/"+c.ID, "", obj{"version": c.Version, "note": "Synthetic review"})
	if rec.Code != 200 {
		t.Fatal("note", rec.Code)
	}
	c.Version++
	if _, err := s.DB.Exec("DROP TRIGGER test_note"); err != nil {
		t.Fatal(err)
	}
	for _, disposition := range []string{"closed", "open", "benign", "investigating"} {
		rec := inferenceRequest(t.Context(), s.Handler("127.0.0.1", nil), d.Workspace, "PATCH", "cases/"+c.ID, "", obj{"version": c.Version, "disposition": disposition})
		if rec.Code != 200 {
			t.Fatal("case decision", rec.Code)
		}
		c.Version++
		checkFleetProjection(t, s, d)
	}
}

func TestFleetPageCursorAndLegacyEnvelope(t *testing.T) {
	lab := startFleetLab(t, t.TempDir())
	spec := fleet.Spec{Alias: "lab-amber", OS: "linux", Arch: "amd64", Profile: "standard", Tags: []string{"test"}}
	first := lab.enroll(spec)
	lab.send(first, fleet.Receipt{Accepted: 3}, nil, syntheticMixed(first.Device, 1)...)
	lab.expect(lab.request("admin", "POST", "fleet/revoke", obj{"id": first.Device.ID}), 200, nil)
	active := lab.enroll(spec)
	var match struct{ Devices []fleetDevice }
	lab.expect(lab.request("viewer", "GET", "fleet?active_alias=lab-amber", nil), 200, &match)
	if len(match.Devices) != 1 || match.Devices[0].ID != active.Device.ID || match.Devices[0].Events != 0 {
		t.Fatal("used an earlier enrollment")
	}
	lab.expect(lab.request("viewer", "GET", "fleet?active_alias=lab-jade", nil), 200, &match)
	if len(match.Devices) != 0 {
		t.Fatal("unregistered alias")
	}
	spec.Alias = "lab-jade"
	lab.enroll(spec)
	var all map[string]json.RawMessage
	lab.expect(lab.request("viewer", "GET", "fleet", nil), 200, &all)
	var want []fleetDevice
	if len(all) != 5 || json.Unmarshal(all["devices"], &want) != nil || len(want) != 3 {
		t.Fatal("legacy envelope changed")
	}
	cursor := ""
	var got []fleetDevice
	for i := range want {
		var page struct {
			Devices []fleetDevice `json:"devices"`
			More    bool          `json:"has_more"`
			Alias   string        `json:"next_alias"`
			ID      string        `json:"next_id"`
		}
		lab.expect(lab.request("viewer", "GET", "fleet?limit=1"+cursor, nil), 200, &page)
		if len(page.Devices) != 1 || page.More != (i+1 < len(want)) {
			t.Fatal("bad page boundary")
		}
		got = append(got, page.Devices...)
		if page.More {
			if page.ID != got[i].ID || page.Alias != got[i].Alias {
				t.Fatal("wrong cursor")
			}
			cursor = "&after_alias=" + page.Alias + "&after_id=" + page.ID
		} else if page.ID != "" || page.Alias != "" {
			t.Fatal("final page still offers a cursor")
		}
	}
	if encode(got) != encode(want) {
		t.Fatal("paged results changed order or conflated a revoked alias")
	}
	for _, invalid := range []string{"active_alias=", "active_alias=a&active_alias=b", "active_alias=x&limit=1", "active_alias=/", "limit=0", "limit=501", "limit=1&limit=2", "after_alias=a", "limit=1&after_alias=a", "limit=1&after_alias=&after_id=", "limit=1&after_alias=a&after_id=bad"} {
		lab.expect(lab.request("viewer", "GET", "fleet?"+invalid, nil), 400, nil)
	}
}

func TestFleetPendingGrantStatus(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(filepath.Join(dir, "lite.db"), Seed{}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.DB.Close() })
	_, err = store.EnableFleet(t.Context(), filepath.Join(dir, "registry"), fleetTestSpace, "127.0.0.1", "https://127.0.0.1:9999", "")
	if err != nil {
		t.Fatal(err)
	}
	tokens := map[string]string{}
	var accounts []obj
	for _, role := range []string{"admin", "viewer"} {
		tokens[role] = hash(uid())
		accounts = append(accounts, obj{
			"id": "lab-" + role, "role": role, "token_sha256": hash(tokens[role]),
			"workspaces": []string{fleetTestSpace},
		})
	}
	policyFile := filepath.Join(dir, "policy.json")
	if err := os.WriteFile(policyFile, []byte(encode(accounts)), 0600); err != nil {
		t.Fatal(err)
	}
	policy, err := access.Load(policyFile)
	if err != nil {
		t.Fatal(err)
	}
	handler := policy.Wrap(store.Handler("127.0.0.1", http.NotFoundHandler()))
	call := func(role, method, path string, value any, hashes []string) (int, []byte) {
		t.Helper()
		req := httptest.NewRequest(method, "http://127.0.0.1/api/v1/"+path, strings.NewReader(encode(value)))
		req.Header.Set("Origin", "http://127.0.0.1")
		req.Header.Set("X-Workspace", fleetTestSpace)
		req.Header.Set("Content-Type", "application/json")
		if role != "" {
			req.Header.Set("Authorization", "Bearer "+tokens[role])
		}
		for _, digest := range hashes {
			req.Header.Add("X-Fleet-Grant-SHA256", digest)
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("grant status was cacheable")
		}
		return res.Code, res.Body.Bytes()
	}
	type invitation struct {
		Token    string `json:"token"`
		Expected string `json:"expected_device_id"`
		CA       string `json:"ca_pem"`
	}
	issue := func(alias string) invitation {
		t.Helper()
		spec := fleet.Spec{Alias: alias, OS: "linux", Arch: "amd64", Profile: "minimal"}
		status, data := call("admin", "POST", "fleet/grants", spec, nil)
		if status != http.StatusOK {
			t.Fatalf("grant issuance returned %d", status)
		}
		var g invitation
		if err := json.Unmarshal(data, &g); err != nil {
			t.Fatal(err)
		}
		return g
	}
	query := func(role, alias string, hashes []string, extra string) (int, []byte) {
		t.Helper()
		status, data := call(role, http.MethodGet, "fleet?active_alias="+alias+extra, nil, hashes)
		return status, data
	}
	active := func(data []byte) (*bool, []fleetDevice) {
		t.Helper()
		var result struct {
			Pending *bool         `json:"grant_pending"`
			Devices []fleetDevice `json:"devices"`
		}
		if err := json.Unmarshal(data, &result); err != nil {
			t.Fatal(err)
		}
		return result.Pending, result.Devices
	}
	digest := func(token string) string {
		sum := sha256.Sum256([]byte(token))
		return hex.EncodeToString(sum[:])
	}

	old := issue("status-replaced")
	oldHash := digest(old.Token)
	status, data := query("admin", "status-replaced", []string{oldHash}, "")
	pending, _ := active(data)
	if status != 200 || pending == nil || !*pending ||
		strings.Contains(string(data), old.Token) || strings.Contains(string(data), oldHash) {
		t.Fatal("active grant status exposed its credential or returned the wrong state")
	}
	if status, _ := query("viewer", "status-replaced", []string{oldHash}, ""); status != 403 {
		t.Fatalf("viewer grant status returned %d", status)
	}
	if status, _ := query("admin", "status-replaced", []string{"bad"}, ""); status != 400 {
		t.Fatalf("malformed grant digest returned %d", status)
	}
	if status, _ := query("admin", "status-replaced", []string{oldHash, oldHash}, ""); status != 400 {
		t.Fatalf("duplicate grant digest returned %d", status)
	}
	if status, _ := query("admin", "status-replaced", []string{oldHash}, "&limit=1"); status != 400 {
		t.Fatalf("grant status accepted a paged alias query: %d", status)
	}
	status, data = query("admin", "status-other", []string{oldHash}, "")
	if status != 200 {
		t.Fatalf("different alias status returned %d", status)
	}
	if pending, devices := active(data); pending == nil || *pending || len(devices) != 0 {
		t.Fatal("grant status crossed aliases")
	}

	current := issue("status-replaced")
	if current.Expected == old.Expected {
		t.Fatal("replacement reused the expected device ID")
	}
	status, data = query("admin", "status-replaced", []string{oldHash}, "")
	pending, _ = active(data)
	if status != 200 || pending == nil || *pending {
		t.Fatal("superseded grant remained pending")
	}
	currentHash := digest(current.Token)
	status, data = query("admin", "status-replaced", []string{currentHash}, "")
	pending, _ = active(data)
	if status != 200 || pending == nil || !*pending {
		t.Fatal("replacement grant was not pending")
	}
	status, data = query("admin", "status-replaced", nil, "")
	if status != 200 || strings.Contains(string(data), `"grant_pending"`) {
		t.Fatal("legacy Fleet response gained grant status without the hash header")
	}
}

// Synthetic conversion, actual SQLite insert, detection and commit. No
// running collector or transport. Each iteration accepts exactly three rows.
func BenchmarkFleetMixedPoll(b *testing.B) {
	for _, size := range []int{30, 600} {
		b.Run(fmt.Sprintf("history-%d", size), func(b *testing.B) {
			s, d := healthStore(b, b.TempDir())
			write := func(rows []json.RawMessage) {
				b.Helper()
				got, err := s.receiveFleet(b.Context(), d, rows)
				if err != nil || got.Accepted != len(rows) {
					b.Fatal("accept", got, err)
				}
			}
			for offset := 0; offset < size; offset += 150 {
				var rows []json.RawMessage
				for n := offset + 1; n <= min(offset+150, size); n += 3 {
					rows = append(rows, syntheticMixed(d, n)...)
				}
				write(rows)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				write(syntheticMixed(d, size+i*3+1))
			}
		})
	}
}

// Use the same stored rows and device page for all three measurements.
// Only the GET measurement includes the real registry and JSON encoding.
func BenchmarkFleetPage(b *testing.B) {
	dir := b.TempDir()
	s, err := Open(filepath.Join(dir, "lab.db"), Seed{}, false)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { s.DB.Close() })
	m, err := s.EnableIndexedFleet(b.Context(), filepath.Join(dir, "registry"), fleetTestSpace, "127.0.0.1", "https://127.0.0.1:8443", "")
	if err != nil {
		b.Fatal(err)
	}
	receiver := httptest.NewUnstartedServer(m.Handler())
	receiver.TLS = m.TLSConfig()
	receiver.StartTLS()
	b.Cleanup(receiver.Close)
	for i := range 8 {
		spec := fleet.Spec{Alias: fmt.Sprintf("lab-%02d", i), OS: "linux", Arch: "amd64", Profile: "standard"}
		grant, err := m.Grant(fleetTestSpace, spec)
		if err != nil {
			b.Fatal(err)
		}
		identity, err := fleet.Enroll(b.Context(), receiver.URL, m.CAPEM(), grant.Token)
		if err != nil {
			b.Fatal(err)
		}
		var rows []json.RawMessage
		for n := 1; n <= 120; n += 3 {
			rows = append(rows, syntheticMixed(identity.Device, n)...)
		}
		if receipt, err := s.receiveFleet(b.Context(), identity.Device, rows); err != nil || receipt.Accepted != len(rows) {
			b.Fatal(receipt, err)
		}
	}
	devices := m.Devices(fleetTestSpace)
	if len(devices) != 8 {
		b.Fatal("invalid benchmark fixture")
	}
	checkFleetProjection(b, s, devices...)
	for _, mode := range []string{"full-scan", "projection"} {
		b.Run(mode, func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				out := deviceMap(devices...)
				err := s.transaction(b.Context(), func(tx *sql.Tx) error {
					if mode == "full-scan" {
						return replayFleetPage(tx, fleetTestSpace, out)
					}
					return readFleetPage(b.Context(), tx, fleetTestSpace, out)
				})
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
	b.Run("get-and-encode", func(b *testing.B) {
		req := httptest.NewRequestWithContext(context.Background(), "GET", "/api/v1/fleet?limit=8", nil)
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			out, err := s.fleetAPI(req, fleetTestSpace, "fleet")
			if err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(encode(out))))
		}
	})
}

func TestLifecycleRuleOnQuietFleetBatch(t *testing.T) {
	for category, kind := range map[string]string{"process_termination": "process_exit", "process_observed": "process_observed"} {
		t.Run(category, func(t *testing.T) {
			s, d := healthStore(t, t.TempDir())
			active := strings.Replace(defaultFleetRule, "process_creation", category, 1)
			active = strings.Replace(active, "name: su", "name|startswith: [sample, other]", 1)
			if _, err := s.DB.Exec("UPDATE spaces SET a=? WHERE w=?", active, d.Workspace); err != nil {
				t.Fatal(err)
			}
			sample := func(n int, name string) json.RawMessage {
				return json.RawMessage(strings.Replace(string(syntheticLaunch(d, n, name, nil)), `"kind":"process_start"`, `"kind":"`+kind+`"`, 1))
			}
			acceptSamples(t, s, d, sample(1, "benign"))
			if checkFleetProjection(t, s, d)[d.ID].Alerts != 0 {
				t.Fatal("negative control raised an alert")
			}
			acceptSamples(t, s, d, sample(2, "sample-lab"))
			if checkFleetProjection(t, s, d)[d.ID].Alerts != 1 {
				t.Fatal("quiet match missed")
			}
		})
	}
}

func TestFleetIngestionHealthRollup(t *testing.T) {
	s, d := healthStore(t, t.TempDir())
	check := func(n, commits int) {
		t.Helper()
		var latest string
		if err := s.DB.QueryRow("SELECT coalesce(max(replace(stamp,'Z',''))||'Z','') FROM audit WHERE w=? AND action='fleet ingest'", d.Workspace).Scan(&latest); err != nil {
			t.Fatal(err)
		}
		v, err := s.IngestionHealthReport(t.Context(), d.Workspace)
		if err != nil || v.CommitCount != commits || v.EventCount != n || v.LastCommit != latest {
			t.Fatal(v, err)
		}
	}
	check(0, 0)
	acceptSamples(t, s, d, syntheticMixed(d, 1)...)
	check(3, 1)
	if _, err := s.receiveFleet(t.Context(), d, syntheticMixed(d, 1)); err != nil {
		t.Fatal(err)
	}
	check(3, 1)
	if _, err := s.DB.Exec("DROP TRIGGER fleet_commit_insert; DROP TABLE fleet_commits"); err != nil {
		t.Fatal(err)
	}
	check(3, 1)
	if err := s.transaction(t.Context(), func(tx *sql.Tx) error {
		if err := installFleetAggregates(tx, d.Workspace); err != nil {
			return err
		}
		return installFleetAggregates(tx, d.Workspace)
	}); err != nil {
		t.Fatal(err)
	}
	check(3, 1)
	acceptSamples(t, s, d, healthSample(d, 4, nil))
	check(4, 2)
}

func BenchmarkFleetIngestionCounts(b *testing.B) {
	for _, size := range []int{100, 10000} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			s, d := healthStore(b, b.TempDir())
			// Isolate counting from JSON parsing and transport overhead.
			err := s.transaction(b.Context(), func(tx *sql.Tx) error {
				if _, err := tx.Exec(`WITH RECURSIVE sample(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM sample WHERE n<?)
      INSERT INTO audit(stamp,w,actor,action) SELECT printf('%08d',n),?,?,'fleet ingest' FROM sample`, size, d.Workspace, d.ID); err != nil {
					return err
				}
				_, err := tx.Exec(`WITH RECURSIVE sample(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM sample WHERE n<?)
      INSERT INTO events(w,id,ts,hash,data) SELECT ?,?||':'||n,'','','{"kind":"connection_test","ingested":"2026-02-04T12:00:00Z"}' FROM sample`, size, d.Workspace, d.ID)
				return err
			})
			if err != nil {
				b.Fatal(err)
			}
			for _, rollup := range []bool{false, true} {
				name := "scan"
				if rollup {
					name = "indexed"
				}
				b.Run(name, func(b *testing.B) {
					tx, err := s.DB.Begin()
					if err != nil {
						b.Fatal(err)
					}
					defer tx.Rollback()
					for b.Loop() {
						h := IngestionHealth{Workspace: d.Workspace}
						if rollup {
							if err = eventTotal(b.Context(), tx, d.Workspace, &h.EventCount); err == nil {
								err = commitTotal(b.Context(), tx, &h)
							}
						} else {
							err = tx.QueryRow(`SELECT (SELECT count(*) FROM events WHERE w=?),count(*),coalesce(max(stamp),'') FROM audit WHERE w=? AND action IN ('sync file','fleet ingest')`, d.Workspace, d.Workspace).Scan(&h.EventCount, &h.CommitCount, &h.LastCommit)
						}
						if err != nil || h.EventCount != size || h.CommitCount != size {
							b.Fatal(h, err)
						}
					}
				})
			}
		})
	}
}

func TestFleetKindCursorWithAndWithoutIndex(t *testing.T) {
	s, d := healthStore(t, t.TempDir())
	if _, err := s.DB.Exec(`WITH RECURSIVE sample(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM sample WHERE n<205)
      INSERT INTO events(w,id,ts,hash,data)
      SELECT ?,?||':'||printf('%03d',n),'2026-02-04T12:00:00.000000000Z','',
      json_object('id',?||':'||printf('%03d',n),'kind',CASE WHEN n%2=1 THEN 'connection_test' ELSE 'endpoint_health' END,
      'ingested','2026-02-04T12:00:00Z') FROM sample`, d.Workspace, d.ID, d.ID); err != nil {
		t.Fatal(err)
	}
	var id, parent, unused int
	var plan string
	if err := s.DB.QueryRow(`EXPLAIN QUERY PLAN SELECT data FROM events WHERE w=? AND w GLOB 'fleet-*' AND json_extract(data,'$.kind')=? ORDER BY ts,id LIMIT 101`, d.Workspace, "connection_test").Scan(&id, &parent, &unused, &plan); err != nil || !strings.Contains(plan, "fleet_kind_time") {
		t.Fatal(plan, err)
	}
	for _, indexed := range []bool{true, false} {
		if !indexed {
			if _, err := s.DB.Exec("DROP INDEX fleet_kind_time"); err != nil {
				t.Fatal(err)
			}
		}
		got, err := s.Search(t.Context(), d.Workspace, "kind=connection_test")
		if err != nil {
			t.Fatal(err)
		}
		first := got.(obj)
		if len(first["events"].([]model.Event)) != 100 || first["next"] != d.ID+":199" {
			t.Fatal(first["next"])
		}
		got, err = s.Search(t.Context(), d.Workspace, "kind=connection_test&cursor="+first["next"].(string))
		if err != nil {
			t.Fatal(err)
		}
		last := got.(obj)
		end := last["events"].([]model.Event)
		if len(end) != 3 || end[0].ID != d.ID+":201" || end[2].ID != d.ID+":205" || last["next"] != "" {
			t.Fatal(end)
		}
	}
}
