package app

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"bluesoc/internal/fleet"
	"bluesoc/internal/investigate"
	"bluesoc/internal/model"
	"bluesoc/internal/team"
)

func teamNoveltyRows(d fleet.Device) ([]json.RawMessage, json.RawMessage) {
	var rows []json.RawMessage
	var late json.RawMessage
	for n := 1; n <= 14; n++ {
		name := "lab-juniper"
		if n == 6 || n == 14 {
			name = "lab-cedar"
		}
		row := syntheticLaunch(d, n, name, nil)
		if n == 6 {
			late = row
			continue
		}
		rows = append(rows, row)
	}
	return rows, late
}

func TestTeamBackfillPreservesSharedDecision(t *testing.T) {
	lab := newProjectionLab(t)
	var identity fleet.Identity
	var ca string
	var late json.RawMessage
	var want model.Case

	check := func(t *testing.T, f *fleetLab) {
		t.Helper()
		var state struct {
			Count      int
			Cases      []model.Case
			Superseded []model.Case `json:"superseded_cases"`
		}
		f.expect(f.request("viewer", "GET", "state", nil), 200, &state)
		if state.Count != 14 || len(state.Cases) != 0 || len(state.Superseded) != 1 {
			t.Fatalf("after backfill: %d events, %d active cases, %d historical cases",
				state.Count, len(state.Cases), len(state.Superseded))
		}
		if got := state.Superseded[0]; encode(got) != encode(want) {
			t.Fatalf("unexpected shared decision or evidence\ngot %s\nwant %s", encode(got), encode(want))
		}
		path := "cases/" + want.ID
		var history []team.Change
		f.expect(f.request("viewer", "GET", path+"/history", nil), 200, &history)
		if len(history) != 1 || history[0].Actor != "lab-analyst" || history[0].Version != 2 ||
			history[0].EvidenceVersion != 1 || history[0].EvidencePosition != 13 {
			t.Fatal("withdrawal changed the analyst's original evidence binding", history)
		}
		var reviewed investigate.View
		f.expect(f.request("viewer", "GET", path+"/replay?version=2", nil), 200, &reviewed)
		if len(reviewed.Alerts) != 1 || reviewed.Alerts[0].ID != want.Alerts[0].ID ||
			len(reviewed.Events) != 13 || slices.ContainsFunc(reviewed.Events, func(e model.Event) bool { return e.ID == identity.Device.ID+":6" }) {
			t.Fatal("the analyst's replay lost the alert or included a later delivery")
		}
		if f.sensor != nil {
			if d, ok := f.devices()[identity.Device.ID]; !ok || d.Events != 14 || d.Alerts != 0 || d.Risk != 0 {
				t.Fatal("superseded evidence still contributes to Team Fleet risk")
			}
		}
	}

	if !t.Run("late observation", func(t *testing.T) {
		primary, peer := lab.start(t, true), lab.start(t, false)
		identity = primary.enroll(fleet.Spec{Alias: "birch-lab", OS: "linux", Arch: "arm64", Profile: "standard"})
		ca = primary.ca
		var rows []json.RawMessage
		rows, late = teamNoveltyRows(identity.Device)
		primary.send(identity, fleet.Receipt{Accepted: 13}, nil, rows...)
		want = projectionCase(t, primary, 13, 1)
		if want.Superseded || want.Alerts[0].RuleID != "fleet-novel-process" || want.Alerts[0].EventID != identity.Device.ID+":14" {
			t.Fatal("expected a novel process before backfill")
		}
		path := "cases/" + want.ID
		want.Owner, want.Disposition, want.Notes = "lab-analyst", "investigating", []string{"Review earlier observations"}
		peer.expect(peer.request("analyst", "PATCH", path, obj{
			"version": 1, "owner": want.Owner, "disposition": want.Disposition, "note": want.Notes[0],
		}), 200, nil)
		want.Version = 2
		if got := projectionCase(t, primary, 13, 2); encode(got) != encode(want) {
			t.Fatal("the primary did not see the peer's decision")
		}
		if d := primary.devices()[identity.Device.ID]; d.Events != 13 || d.Alerts != 1 || d.Risk <= 0 {
			t.Fatal("expected one active Team Fleet alert before backfill")
		}
		preview := obj{"case_id": want.ID, "rule": strings.Replace(defaultFleetRule, "name: su", "name: lab-cedar", 1)}
		peer.expect(peer.request("analyst", "POST", "preview", preview), 200, nil)

		primary.send(identity, fleet.Receipt{Accepted: 1}, nil, late)
		want.Superseded, want.Version = true, 3
		check(t, primary)
		// Even an up-to-date revision cannot turn a withdrawal into an edit.
		peer.expect(peer.request("analyst", "PATCH", path, obj{"version": 3, "note": "Reopen"}), 409, nil)
		peer.expect(peer.request("analyst", "POST", "preview", preview), 409, nil)
		check(t, peer)
	}) {
		return
	}

	// Reopening and retrying both exercise publication at an unchanged head.
	primary := lab.start(t, true)
	primary.ca = ca
	check(t, primary)
	primary.send(identity, fleet.Receipt{Duplicates: 1}, nil, late)
	check(t, lab.start(t, false))
}

func TestTeamLegacyWithdrawalFollowsPublishedCursor(t *testing.T) {
	lab := newProjectionLab(t)
	var before model.Case
	var cursor string
	var identity fleet.Identity
	var late json.RawMessage
	var ca string
	if !t.Run("legacy publication", func(t *testing.T) {
		primary := lab.start(t, true)
		identity = primary.enroll(fleet.Spec{Alias: "elm-lab", OS: "linux", Arch: "arm64", Profile: "standard"})
		ca = primary.ca
		var rows []json.RawMessage
		rows, late = teamNoveltyRows(identity.Device)
		primary.send(identity, fleet.Receipt{Accepted: 13}, nil, rows...)
		before = projectionCase(t, primary, 13, 1)

		// Emulate the old receiver, which published the late event without
		// withdrawing its invalidated case. Keep the real journal and digest.
		db := primary.store.DB
		_, err := db.Exec(`CREATE TEMP TRIGGER legacy_case BEFORE UPDATE OF data ON incidents
			WHEN json_extract(NEW.data,'$.superseded')=1 BEGIN SELECT RAISE(IGNORE); END`)
		projectionCheck(t, err)
		primary.send(identity, fleet.Receipt{Accepted: 1}, nil, late)
		_, err = db.Exec(`DROP TRIGGER legacy_case;
			DELETE FROM history WHERE case_id GLOB '@withdrawn:*';
			DROP TABLE fleet_reconciled;`)
		projectionCheck(t, err)
		if got := projectionCase(t, primary, 14, 1); encode(got) != encode(before) {
			t.Fatal("legacy fixture did not preserve the stale case")
		}
		cursor, err = primary.store.LiveCursor(t.Context(), fleetTestSpace)
		projectionCheck(t, err)
	}) {
		return
	}

	if got := projectionCase(t, lab.start(t, false), 14, 1); encode(got) != encode(before) {
		t.Fatal("opening a secondary first changed the published case")
	}
	primary := lab.start(t, true)
	primary.ca = ca
	primary.send(identity, fleet.Receipt{Duplicates: 1}, nil, late)
	if got := projectionCase(t, primary, 14, 1); encode(got) != encode(before) {
		t.Fatal("restart or retry changed an already published revision")
	}
	after, err := parseLiveCursor(cursor)
	projectionCheck(t, err)
	// A different device advances the workspace journal. A subscriber
	// resuming from the old head must see the withdrawal on this new row.
	other := primary.enroll(fleet.Spec{Alias: "oak-lab", OS: "linux", Arch: "arm64", Profile: "minimal"})
	primary.send(other, fleet.Receipt{Accepted: 1}, nil, fleetRow(other.Device, 1, "connection_test", nil))
	items, err := primary.store.readLiveBatch(t.Context(), fleetTestSpace, after.rowID, 10)
	projectionCheck(t, err)
	if len(items) != 1 || items[0].Event.ID != other.Device.ID+":1" || len(items[0].Alerts) != 0 ||
		!slices.Equal(items[0].SupersededIDs, []string{before.Alerts[0].ID}) {
		t.Fatal("resumed stream missed the legacy withdrawal on the new journal position")
	}
	var state struct {
		Cases      []model.Case
		Superseded []model.Case `json:"superseded_cases"`
	}
	primary.expect(primary.request("viewer", "GET", "state", nil), 200, &state)
	before.Superseded, before.Version = true, 2
	if len(state.Cases) != 0 || len(state.Superseded) != 1 || encode(state.Superseded[0]) != encode(before) {
		t.Fatal("the first advancing delivery did not publish the corrected historical case")
	}
}
