package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/fleet"
	"bluesoc/internal/investigate"
	"bluesoc/internal/model"
	"bluesoc/internal/team"
	_ "github.com/lib/pq"
)

type projectionLab struct {
	dir, dsn string
	tokens   map[string]string
	policy   *access.Policy
}

func projectionCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Keep the two application pools independent. The maintenance connection
// creates and removes only a randomly named database on the private socket.
func newProjectionLab(t *testing.T) projectionLab {
	t.Helper()
	dsn := os.Getenv("BLUESOC_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set BLUESOC_TEST_POSTGRES to a disposable test cluster")
	}
	if !regexp.MustCompile(`^host=/[A-Za-z0-9_./-]+ port=[0-9]{1,5} user=[A-Za-z0-9_-]+ dbname=postgres sslmode=disable$`).MatchString(dsn) {
		t.Fatal("a disposable PostgreSQL Unix socket is required")
	}
	control, err := sql.Open("postgres", dsn+" connect_timeout=3")
	projectionCheck(t, err)
	t.Cleanup(func() { control.Close() })
	name := "bluesoc_projection_" + uid()
	if _, err = control.ExecContext(t.Context(), "CREATE DATABASE "+name); err != nil {
		t.Fatal("could not create projection test database")
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if _, err := control.ExecContext(ctx, "DROP DATABASE "+name); err != nil {
			t.Error("projection test database still in use")
		}
	})
	p := projectionLab{dir: t.TempDir(), dsn: strings.Replace(dsn, " dbname=postgres ", " dbname="+name+" ", 1), tokens: map[string]string{}}
	var users []obj
	for _, role := range []string{"admin", "analyst", "viewer"} {
		p.tokens[role] = hash(uid())
		users = append(users, obj{"id": "lab-" + role, "role": role, "token_sha256": hash(p.tokens[role]), "workspaces": []string{fleetTestSpace}})
	}
	path := filepath.Join(p.dir, "access.json")
	projectionCheck(t, os.WriteFile(path, []byte(encode(users)), 0600))
	p.policy, err = access.Load(path)
	projectionCheck(t, err)
	return p
}

func (p projectionLab) pool(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("postgres", p.dsn+" connect_timeout=3 statement_timeout=5000")
	projectionCheck(t, err)
	t.Cleanup(func() { db.Close() })
	return db
}

// Each node has its own HTTP handler and PostgreSQL pool. Only the primary
// opens a TLS listener and the indexed registry. The SQLite file is shared.
func (p projectionLab) start(t *testing.T, primary bool) *fleetLab {
	t.Helper()
	ctx := t.Context()
	seed := Seed{Data: `{"id":"unrelated","kind":"login","ts":"2026-02-04T12:00:00Z"}`, A: defaultFleetRule, B: defaultFleetRule}
	s, err := Open(filepath.Join(p.dir, "projection.db"), seed, false)
	projectionCheck(t, err)
	t.Cleanup(func() { s.DB.Close() })
	projectionCheck(t, s.CheckFleetMode(ctx, fleetTestSpace, true, primary, p.policy))
	projectionCheck(t, s.Bootstrap(ctx))
	f := &fleetLab{t: t, store: s, tokens: p.tokens}
	var manager *fleet.Manager
	if primary {
		f.sensor = httptest.NewUnstartedServer(nil)
		t.Cleanup(f.sensor.Close)
		manager, err = s.EnableIndexedFleet(ctx, filepath.Join(p.dir, "registry"), fleetTestSpace, "127.0.0.1", "https://"+f.sensor.Listener.Addr().String(), "")
		projectionCheck(t, err)
	}
	projectionCheck(t, s.EnableTeam(ctx, p.pool(t), p.policy))
	if primary {
		f.sensor.Config.Handler, f.sensor.TLS = manager.Handler(), manager.TLSConfig()
		f.sensor.StartTLS()
	}
	f.ui = httptest.NewUnstartedServer(nil)
	t.Cleanup(f.ui.Close)
	f.ui.Config.Handler = p.policy.Wrap(s.Handler(f.ui.Listener.Addr().String(), http.NotFoundHandler()))
	f.ui.Start()
	return f
}

func projectionCase(t *testing.T, f *fleetLab, count, version int) model.Case {
	t.Helper()
	var v struct {
		TeamLive        bool `json:"team_live"`
		Profile, Source string
		Count           int
		Cases           []model.Case
	}
	f.expect(f.request("viewer", "GET", "state", nil), 200, &v)
	if !v.TeamLive || v.Profile != "team" || v.Source != fleetSource || v.Count != count ||
		len(v.Cases) != 1 || v.Cases[0].Version != version || len(v.Cases[0].Alerts) != 1 {
		t.Fatalf("expected one shared Team case at version %d with %d events", version, count)
	}
	return v.Cases[0]
}

func projectionDetail(t *testing.T, f *fleetLab, id string, want json.RawMessage) model.Event {
	t.Helper()
	var detail struct {
		Event model.Event
		Raw   string
	}
	f.expect(f.request("viewer", "GET", "events/detail?id="+id, nil), 200, &detail)
	e := detail.Event
	if e.ID != id || e.Hash != hash(detail.Raw) || e.Attrs["original"] != string(want) || e.Attrs["original_sha256"] != hash(string(want)) {
		t.Fatal("projection differs from original record")
	}
	return e
}

// The payload is synthetic. Nothing is launched or collected on the host.
func TestTeamProjectionRecovery(t *testing.T) {
	lab := newProjectionLab(t)
	var identity fleet.Identity
	var ca, casePath, firstID, lateID string
	var saved Test
	var first, late json.RawMessage
	var initial model.Event
	if !t.Run("accepted ledger ahead of SQLite", func(t *testing.T) {
		primary := lab.start(t, true)
		peer := lab.start(t, false)
		identity = primary.enroll(fleet.Spec{Alias: "maple-lab", OS: "linux", Arch: "arm64", Profile: "custom", Tags: []string{"synthetic"}})
		ca = primary.ca
		d := identity.Device
		firstID, lateID = d.ID+":1", d.ID+":2"
		first = fleetRow(d, 1, "process_start", obj{
			"proc": d.ID + ":7:302", "parent": "", "pid": 7, "ppid": 1, "name": "su",
			"process_start_marker": 302, "process_start_clock": "boot_ticks",
		})
		late = fleetRow(d, 2, "process_start", obj{
			"proc": d.ID + ":8:207", "parent": "", "pid": 8, "ppid": 1, "name": "lab-su",
			"process_start_marker": 207, "process_start_clock": "boot_ticks",
			"observed_unix_ms": time.Date(2026, 2, 4, 12, 4, 55, 0, time.UTC).UnixMilli(),
		})
		primary.send(identity, fleet.Receipt{Accepted: 1}, nil, first)
		primary.send(identity, fleet.Receipt{Duplicates: 1}, nil, first)
		primary.send(identity, fleet.Receipt{}, fleet.ErrConflict, late, fleetRow(d, 1, "connection_test", nil))
		a, b := projectionCase(t, primary, 1, 1), projectionCase(t, peer, 1, 1)
		if encode(a) != encode(b) || !slices.Equal(a.EventIDs, []string{firstID}) || a.Alerts[0].EventID != firstID {
			t.Fatal("reader nodes disagree before interruption")
		}
		initial = projectionDetail(t, primary, firstID, first)
		if encode(initial) != encode(projectionDetail(t, peer, firstID, first)) {
			t.Fatal("different initial evidence")
		}
		casePath = "cases/" + a.ID
		peer.expect(peer.request("analyst", "PATCH", casePath, obj{"version": 1, "note": "First review", "disposition": "benign"}), 200, nil)
		primary.expect(primary.request("admin", "PATCH", casePath, obj{"version": 1, "note": "Old revision"}), 409, nil)
		if c := projectionCase(t, primary, 1, 2); !slices.Equal(c.Notes, []string{"First review"}) {
			t.Fatal("decision failed to cross node boundary")
		}
		var preview Preview
		rule := strings.Replace(defaultFleetRule, "name: su", "name|endswith: su", 1)
		peer.expect(peer.request("analyst", "POST", "preview", obj{"case_id": a.ID, "rule": rule}), 200, &preview)
		if !slices.Equal(preview.Retained, []string{firstID}) || preview.Candidate.Digest == preview.Base.Digest {
			t.Fatal("comparison did not trace both revisions")
		}
		peer.expect(peer.request("analyst", "POST", "tests", Test{CaseID: a.ID, Rule: rule, Positive: []string{firstID}, Snapshot: preview.Candidate.Snapshot}), 200, &saved)
		if saved.ID == "" {
			t.Fatal("no saved test")
		}

		// The temporary trigger affects only the receiver's SQLite connection.
		// It disappears when that connection closes. The agent gets no ACK.
		_, err := primary.store.DB.Exec(`CREATE TEMP TRIGGER stop_projection BEFORE INSERT ON events
            BEGIN SELECT RAISE(ABORT,'synthetic interrupted projection'); END`)
		projectionCheck(t, err)
		primary.send(identity, fleet.Receipt{}, fleet.ErrUnavailable, late)
		var projected, count int64
		projectionCheck(t, peer.store.DB.QueryRow("SELECT position,(SELECT count(*) FROM events WHERE w=?) FROM team_projection WHERE w=?", fleetTestSpace, fleetTestSpace).Scan(&projected, &count))
		head, err := team.LiveHead(t.Context(), peer.store.teamDB, fleetTestSpace)
		projectionCheck(t, err)
		if head != 2 || projected != 1 || count != 1 {
			t.Fatal("did not isolate the durable append from the rolled back projection")
		}
		peer.expect(peer.request("analyst", "PATCH", casePath, obj{"version": 2, "note": "Incomplete projection"}), 409, nil)
	}) {
		return
	}

	primary := lab.start(t, true)
	primary.ca = ca
	peer := lab.start(t, false)
	// No agent call since the failed delivery. Startup must recover the row.
	a, b := projectionCase(t, primary, 2, 3), projectionCase(t, peer, 2, 3)
	if encode(a) != encode(b) || "cases/"+a.ID != casePath ||
		!slices.Equal(a.EventIDs, []string{lateID, firstID}) || !slices.Equal(a.Notes, []string{"First review"}) || a.Disposition != "benign" {
		t.Fatal("catch-up changed the decision, lost event ordering or duplicated the incident")
	}
	journal, err := team.LivePage(t.Context(), primary.store.teamDB, fleetTestSpace, 0, 2)
	projectionCheck(t, err)
	if len(journal) != 2 || journal[0].ID != firstID || journal[1].ID != lateID {
		t.Fatal("journal order must preserve arrival order")
	}
	for _, f := range []*fleetLab{primary, peer} {
		outside := f.request("viewer", "GET", "events/detail?id="+firstID, nil)
		outside.Header.Set("X-Workspace", Demo)
		f.expect(outside, 403, nil)
		early := projectionDetail(t, f, firstID, first)
		recovered := projectionDetail(t, f, lateID, late)
		if encode(initial) != encode(early) || recovered.Ingested != journal[1].Ingested ||
			recovered.Hash != hash(string(journal[1].Raw)) || recovered.Locator != "line:2" {
			t.Fatal("catch-up changed original content, stamp or locator")
		}
		var old, now investigate.View
		f.expect(f.request("viewer", "GET", casePath+"/replay?version=2", nil), 200, &old)
		f.expect(f.request("viewer", "GET", casePath+"/replay", nil), 200, &now)
		if len(old.Events) != 1 || old.Events[0].ID != firstID || len(now.Events) != 2 || now.Events[0].ID != lateID ||
			len(old.Alerts) != 1 || len(now.Alerts) != 1 {
			t.Fatal("historical replay included a late arrival or current replay lost it")
		}
		var history []team.Change
		f.expect(f.request("viewer", "GET", casePath+"/history", nil), 200, &history)
		if len(history) != 1 || history[0].Version != 2 || history[0].EvidenceVersion != 1 || history[0].EvidencePosition != 1 {
			t.Fatal("decision lost its reviewed evidence version")
		}
		// The late process matches the candidate's suffix, but the frozen
		// regression must still execute only against the original evidence.
		var expanded Preview
		f.expect(f.request("analyst", "POST", "preview", obj{"case_id": a.ID, "rule": saved.Rule}), 200, &expanded)
		if expanded.Candidate.Snapshot == saved.Snapshot || !slices.Equal(expanded.Added, []string{lateID}) {
			t.Fatal("a fresh comparison missed the late matching event")
		}
		f.expect(f.request("analyst", "POST", "tests", saved), 400, nil)
		var result Result
		f.expect(f.request("analyst", "POST", "tests/"+saved.ID+"/run", obj{}), 200, &result)
		if !result.Pass || !slices.Equal(result.Matches, []string{firstID}) {
			t.Fatal("frozen test changed after restart")
		}
	}
	peer.expect(peer.request("analyst", "PATCH", casePath, obj{"version": 2, "note": "Stale evidence"}), 409, nil)
	primary.send(identity, fleet.Receipt{Duplicates: 2}, nil, late, first)
	projectionCase(t, peer, 2, 3)
	if dev, ok := primary.devices()[identity.Device.ID]; !ok || dev.Risk != 0 || dev.Alerts != 0 {
		t.Error("Fleet counted an incident already marked benign in Team")
	}

	for _, bad := range []struct{ name, query string }{
		{"source bytes", `UPDATE originals SET raw=raw||' ' WHERE w=? AND id=?`},
		{"normalized content", `UPDATE events SET data=json_set(data,'$.attrs.name','unexpected') WHERE w=? AND id=?`},
		{"sort timestamp", `UPDATE events SET ts='2021-01-01T00:00:00.000000000Z' WHERE w=? AND id=?`},
	} {
		t.Run("reject mismatched "+bad.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "copy.db")
			projectionCheck(t, primary.store.Backup(t.Context(), path))
			copy, err := Open(path, Seed{}, false)
			projectionCheck(t, err)
			defer copy.DB.Close()
			result, err := copy.DB.Exec(bad.query, fleetTestSpace, firstID)
			projectionCheck(t, err)
			if changed, err := result.RowsAffected(); err != nil || changed != 1 {
				t.Fatal("corruption fixture not applied")
			}
			if err = copy.CheckFleetMode(t.Context(), fleetTestSpace, false, false, lab.policy); !errors.Is(err, errProjection) {
				t.Fatal("Lite opened a Team projection")
			}
			projectionCheck(t, copy.CheckFleetMode(t.Context(), fleetTestSpace, true, false, lab.policy))
			if err = copy.EnableTeam(t.Context(), lab.pool(t), lab.policy); !errors.Is(err, errProjection) {
				t.Fatalf("divergent projection accepted or unexpected error: %v", err)
			}
		})
	}
}
