package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"bluesoc/internal/access"
	"bluesoc/internal/fleet"
	"bluesoc/internal/team"
)

const outgoingTransferAdmin = "transfer-owner"

// Restart the same temporary projection, registry and PostgreSQL database
// with a newly reviewed policy. Only the loopback test ports are ephemeral.
func startPairFleet(t *testing.T, p projectionLab, inputs []fileBinding, outgoing bool) *fleetLab {
	t.Helper()
	ctx := t.Context()
	workspaces := []string{fleetTestSpace, serviceTestSpace}
	users := []obj{{"id": "lab-admin", "role": "admin", "token_sha256": hash(p.tokens["admin"]), "workspaces": workspaces}}
	if outgoing {
		users = append(users, obj{"id": outgoingTransferAdmin, "role": "admin", "token_sha256": hash(p.tokens["outgoing"]), "workspaces": workspaces})
	}
	private := func(name string, value any) string {
		path := filepath.Join(t.TempDir(), name)
		projectionCheck(t, os.WriteFile(path, []byte(encode(value)), 0600))
		return path
	}
	policy, err := access.Load(private("policy.json", users))
	projectionCheck(t, err)
	s, err := Open(filepath.Join(p.dir, "site.db"), Seed{}, false)
	projectionCheck(t, err)
	t.Cleanup(func() { s.DB.Close() })
	projectionCheck(t, s.CheckFleetMode(ctx, fleetTestSpace, true, true, policy))
	cfg := serviceConfig{Workspaces: []string{serviceTestSpace}, Inputs: inputs}
	projectionCheck(t, s.ConfigureServices(ctx, private("sources.json", cfg), "team", false, policy))
	sensor := httptest.NewUnstartedServer(nil)
	t.Cleanup(sensor.Close)
	manager, err := s.EnableIndexedFleet(ctx, filepath.Join(p.dir, "receiver"), fleetTestSpace, "127.0.0.1", "https://"+sensor.Listener.Addr().String(), "")
	projectionCheck(t, err)
	projectionCheck(t, s.EnableTeam(ctx, p.pool(t), policy))
	sensor.Config.Handler, sensor.TLS = manager.Handler(), manager.TLSConfig()
	sensor.StartTLS()
	ui := httptest.NewUnstartedServer(nil)
	t.Cleanup(ui.Close)
	ui.Config.Handler = policy.Wrap(s.Handler(ui.Listener.Addr().String(), http.NotFoundHandler()))
	ui.Start()
	return &fleetLab{t: t, store: s, ui: ui, sensor: sensor, tokens: p.tokens, ca: manager.CAPEM()}
}

// Make changes through the same reviewed role and revision used by Team
// administration. The successor, never the departing actor, confirms them.
func changePairGrant(f *fleetLab, workspace, role string) {
	f.t.Helper()
	req := f.request("admin", "GET", "team/grants", nil)
	req.Header.Set("X-Workspace", workspace)
	var members []team.Member
	f.expect(req, http.StatusOK, &members)
	for _, m := range members {
		if m.Actor != outgoingTransferAdmin {
			continue
		}
		req = f.request("admin", "POST", "team/grants", obj{
			"actor": m.Actor, "role": role, "revision": m.Revision, "reason": "synthetic receiver handoff",
		})
		req.Header.Set("X-Workspace", workspace)
		var result team.Member
		f.expect(req, http.StatusOK, &result)
		want := role
		if role == "revoked" {
			want = ""
		}
		if result.Actor != m.Actor || result.Role != want || result.Revision == m.Revision {
			f.t.Fatal("the reviewed assignment did not change")
		}
		audit := f.request("admin", "GET", "team/audit?stream=grants", nil)
		audit.Header.Set("X-Workspace", workspace)
		var page team.AuditPage
		f.expect(audit, http.StatusOK, &page)
		if len(page.Entries) == 0 || page.Entries[0].ID != result.Revision || page.Entries[0].Actor != m.Actor ||
			page.Entries[0].Operator != "lab-admin" || page.Entries[0].New != want {
			f.t.Fatal("grant audit did not record the reviewed change")
		}
		return
	}
	f.t.Fatal("missing assignment for the outgoing administrator")
}

func verifyPairJournal(t *testing.T, s *Store, workspace string, want int) []team.LiveRecord {
	t.Helper()
	records, err := team.LivePage(t.Context(), s.teamDB, workspace, 0, 128)
	projectionCheck(t, err)
	if len(records) != want {
		t.Fatalf("%s journal has %d records, want %d", workspace, len(records), want)
	}
	rows, err := s.DB.QueryContext(t.Context(), "SELECT e.id,o.raw FROM events e LEFT JOIN originals o USING(w,id) WHERE e.w=? ORDER BY e.rowid", workspace)
	projectionCheck(t, err)
	defer rows.Close()
	for i, record := range records {
		var id string
		var raw []byte
		if !rows.Next() || rows.Scan(&id, &raw) != nil || id != record.ID || !bytes.Equal(raw, record.Raw) {
			t.Fatalf("%s SQLite and PostgreSQL disagree at row %d", workspace, i+1)
		}
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatal("incomplete comparison or unexpected SQLite evidence")
	}
	return records
}

func TestServiceFleetTeamHandoff(t *testing.T) {
	p := newProjectionLab(t)
	p.tokens["outgoing"] = hash(uid())
	var nodes [2]fleet.Identity
	var initial, replacement []fileBinding
	if !t.Run("enroll", func(t *testing.T) {
		f := startPairFleet(t, p, []fileBinding{}, true)
		for i, suffix := range []string{"a", "b"} {
			spec := fleet.Spec{Alias: "site-" + suffix, OS: "linux", Arch: "amd64", Profile: "minimal"}
			var invitation struct {
				fleet.Grant
				Origin string
				CA     string `json:"ca_pem"`
			}
			f.expect(f.request("admin", "POST", "fleet/grants", spec), http.StatusOK, &invitation)
			if invitation.CA != f.ca || invitation.Origin != f.sensor.URL {
				t.Fatal("unexpected loopback receiver scope")
			}
			id, err := fleet.Enroll(t.Context(), f.sensor.URL, f.ca, invitation.Token)
			projectionCheck(t, err)
			if id.Device.ID != invitation.ExpectedDeviceID() || id.Device.Alias != spec.Alias || id.Device.Profile != "minimal" {
				t.Fatal("the issued invitation did not match the intended sensor")
			}
			nodes[i] = id
			f.send(id, fleet.Receipt{Accepted: 1}, nil, fleetRow(id.Device, 1, "connection_test", nil))
			b := fileBinding{Workspace: serviceTestSpace, Service: "shop", Environment: "production", Source: "node-" + suffix,
				Format: "linux", Resource: spec.Alias, Fleet: &serviceFleetBinding{Workspace: fleetTestSpace, DeviceID: id.Device.ID, Admin: outgoingTransferAdmin}}
			initial = append(initial, b)
			fresh := *b.Fleet
			fresh.Admin = "lab-admin"
			b.Source += "-2"
			b.Fleet = &fresh
			replacement = append(replacement, b)
		}
	}) {
		return
	}

	post := func(f *fleetLab, account, path string, body any) {
		f.t.Helper()
		req := f.request(account, "POST", "services"+path, body)
		req.Header.Set("X-Workspace", serviceTestSpace)
		f.expect(req, http.StatusOK, nil)
	}
	register := func(f *fleetLab, b fileBinding) {
		f.t.Helper()
		account := "admin"
		if b.Fleet.Admin == outgoingTransferAdmin {
			account = "outgoing"
		}
		post(f, account, "/shop/sources", sourceDefinition{ID: b.Source, Mode: "live", Format: b.Format, Resource: b.Resource})
		if state := pollBoundFleet(f.t, f.store, b, 0); state.Accepted != 0 {
			f.t.Fatal("registration copied existing receipts")
		}
	}
	send := func(f *fleetLab, sequence int) {
		f.t.Helper()
		for _, id := range nodes {
			f.send(id, fleet.Receipt{Accepted: 1}, nil, serviceFleetHealth(id.Device, sequence, "disabled"))
		}
	}

	if !t.Run("handoff", func(t *testing.T) {
		f := startPairFleet(t, p, initial, true)
		post(f, "outgoing", "", shopDefinition())
		for _, b := range initial {
			register(f, b)
		}
		var cursors [2]string
		verify := func(index, count int) {
			t.Helper()
			state := pollBoundFleet(t, f.store, initial[index], 1)
			if state.Status != "healthy" || state.Accepted != count || state.checkpoint == cursors[index] {
				t.Fatal("unexpected reader position after one heartbeat")
			}
			cursors[index] = state.checkpoint
		}
		denied := func() {
			t.Helper()
			for i, b := range initial {
				state := pollBoundFleet(t, f.store, b, 0)
				if state.Reason != "fleet_access_denied" || state.checkpoint != cursors[i] {
					t.Fatal("lack of one shared grant must preserve both reader positions")
				}
			}
		}
		send(f, 2)
		verify(0, 1)
		verify(1, 1)
		changePairGrant(f, fleetTestSpace, "revoked")
		send(f, 3)
		denied()
		changePairGrant(f, fleetTestSpace, "admin")
		verify(0, 2)
		verify(1, 2)
		post(f, "outgoing", "/shop/sources/node-b/pause", obj{})
		send(f, 4)
		verify(0, 3)
		if b := pollBoundFleet(t, f.store, initial[1], 0); b.Status != "paused" || b.checkpoint != cursors[1] {
			t.Fatal("a paused device advanced with its sibling")
		}
		post(f, "outgoing", "/shop/sources/node-b/resume", obj{})
		verify(1, 3)
		changePairGrant(f, serviceTestSpace, "revoked")
		// This receipt stays in Fleet. The old actor lacks the service
		// grant and the next reader cannot silently import older receipts.
		send(f, 5)
		denied()
		changePairGrant(f, fleetTestSpace, "revoked")
		for i, b := range initial {
			changed := b
			changed.Fleet = replacement[i].Fleet
			state := pollBoundFleet(t, f.store, changed, 0)
			if state.Reason != "fleet_source_changed" || state.checkpoint != cursors[i] {
				t.Fatal("changing the transfer owner requires a new source ID")
			}
			post(f, "admin", "/shop/sources/"+b.Source+"/revoke", obj{})
		}
	}) {
		return
	}

	t.Run("successor", func(t *testing.T) {
		f := startPairFleet(t, p, replacement, false)
		old := serviceConfig{Workspaces: []string{serviceTestSpace}, Inputs: initial}
		if !errors.Is(old.validFleetPolicy(f.store.serviceAuth), team.ErrDenied) {
			t.Fatal("retired operator remained a valid configuration")
		}
		for _, b := range replacement {
			register(f, b)
		}
		send(f, 6)
		for i, b := range replacement {
			state := pollBoundFleet(t, f.store, b, 1)
			previous := serviceFleetStatus(t, f.store, initial[i])
			if state.Status != "healthy" || state.Accepted != 1 || previous.Status != "revoked" || previous.Accepted != 3 {
				t.Fatal("handoff changed the retained history or missed a new receipt")
			}
		}
		verifyPairJournal(t, f.store, fleetTestSpace, 12)
		records := verifyPairJournal(t, f.store, serviceTestSpace, 8)
		for i, record := range records {
			b := initial[i%2]
			if i >= 6 {
				b = replacement[i%2]
			}
			var row obj
			projectionCheck(t, json.Unmarshal(record.Raw, &row))
			if row["id"] != record.ID || row["kind"] != "heartbeat" || row["source_id"] != b.Source || row["resource"] != b.Resource ||
				bytes.Contains(record.Raw, []byte(nodes[0].Device.ID)) || bytes.Contains(record.Raw, []byte(nodes[1].Device.ID)) {
				t.Fatal("crossed devices, exposed a device ID or changed persisted observation order or contents")
			}
		}
		t.Log("2 Minimal devices, 2 administrators, 12 Fleet receipts, 6 retained and 2 new service records, no automatic backfill")
	})
}
