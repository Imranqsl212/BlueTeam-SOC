package app

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"bluesoc/internal/detect"
	"bluesoc/internal/fleet"
	"bluesoc/internal/model"
)

func TestFleetBackfillSupersedesNovelProcess(t *testing.T) {
	// Without start 6, start 14 introduces a name absent from all twelve
	// preceding observations. In the complete history it is already known.
	launches := func(d fleet.Device) []json.RawMessage {
		var rows []json.RawMessage
		for n := 1; n <= 14; n++ {
			name := "lab-spruce"
			if n == 6 || n == 14 {
				name = "lab-fern"
			}
			rows = append(rows, syntheticLaunch(d, n, name, nil))
		}
		return rows
	}
	withoutSix := func(rows []json.RawMessage) []json.RawMessage {
		return append(rows[:5:5], rows[6:]...)
	}

	for _, mode := range []string{"ordered", "shuffled", "split"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			s, d := healthStore(t, dir)
			rows := launches(d)
			late := rows[5]
			var want model.Case
			if mode == "split" {
				acceptSamples(t, s, d, withoutSix(rows)...)
				before := deviceMap(d)
				err := s.transaction(t.Context(), func(tx *sql.Tx) error {
					cs, err := cases(tx, d.Workspace)
					if err != nil {
						return err
					}
					if len(cs) != 1 || cs[0].Superseded || len(cs[0].Alerts) != 1 ||
						cs[0].Alerts[0].RuleID != "fleet-novel-process" || cs[0].Alerts[0].EventID != d.ID+":14" {
						t.Fatal("expected one active novelty case for start 14")
					}
					want = cs[0]
					return readFleetPage(t.Context(), tx, d.Workspace, before)
				})
				if err != nil {
					t.Fatal(err)
				}
				if v := before[d.ID]; v.Events != 13 || v.Alerts != 1 || v.Risk <= 0 {
					t.Fatalf("before backfill: events=%d alerts=%d risk=%d", v.Events, v.Alerts, v.Risk)
				}
				want.Owner, want.Disposition, want.Notes = "lab", "investigating", []string{"Check earlier starts"}
				rec := inferenceRequest(t.Context(), s.Handler("127.0.0.1", nil), d.Workspace, "PATCH", "cases/"+want.ID, "",
					obj{"version": want.Version, "owner": want.Owner, "disposition": want.Disposition, "note": want.Notes[0]})
				if rec.Code != 200 {
					t.Fatal("case update", rec.Code)
				}
				want.Version++ // Analyst edit.
				want.Superseded = true
				want.Version++ // Withdrawal after backfill.
			}

			// Same alias and clock, different device. Its alert stays active.
			control := d
			control.ID = strings.Repeat("b", 32)
			acceptSamples(t, s, control, withoutSix(launches(control))...)
			switch mode {
			case "ordered":
				acceptSamples(t, s, d, rows...)
			case "shuffled":
				acceptSamples(t, s, d, append(withoutSix(rows), late)...)
			case "split":
				acceptSamples(t, s, d, late)
			}

			check := func(stage string) {
				t.Helper()
				page := deviceMap(d, control)
				err := s.transaction(t.Context(), func(tx *sql.Tx) error {
					ev, err := events(tx, d.Workspace)
					if err != nil {
						return err
					}
					active := detect.Behavior(ev)
					if len(ev) != 27 || len(active) != 1 || active[0].EventID != control.ID+":14" {
						t.Fatalf("%s: full replay returned %d events and %d alerts, expected only the control alert", stage, len(ev), len(active))
					}
					if want.ID != "" {
						got, err := caseByID(tx, d.Workspace, want.ID)
						if err != nil {
							return err
						}
						if encode(got) != encode(want) {
							t.Errorf("%s: historical case changed\ngot %s\nwant %s", stage, encode(got), encode(want))
						}
					}
					return readFleetPage(t.Context(), tx, d.Workspace, page)
				})
				if err != nil {
					t.Fatal(stage, err)
				}
				if v := page[d.ID]; v.Events != 14 || v.Alerts != 0 || v.Risk != 0 {
					t.Errorf("%s: backfilled device events=%d alerts=%d risk=%d", stage, v.Events, v.Alerts, v.Risk)
				}
				if v := page[control.ID]; v.Events != 13 || v.Alerts != 1 || v.Risk <= 0 {
					t.Errorf("%s: control events=%d alerts=%d risk=%d", stage, v.Events, v.Alerts, v.Risk)
				}
			}
			check("complete history")
			if mode == "split" {
				if receipt, err := s.receiveFleet(t.Context(), d, []json.RawMessage{late}); err != nil || receipt != (fleet.Receipt{Duplicates: 1}) {
					t.Fatal("retry", receipt, err)
				}
				check("retry")
				if err := s.DB.Close(); err != nil {
					t.Fatal(err)
				}
				s, _ = healthStore(t, dir)
				check("restart")
			}
		})
	}
}

func TestFleetWithdrawalAcrossViewsAndUpgrade(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		name := "delivery"
		if legacy {
			name = "existing receiver"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			s, d := healthStore(t, dir)
			w := d.Workspace
			request := func(method, route string, body any, code int, dest any) {
				t.Helper()
				r := inferenceRequest(t.Context(), s.Handler("127.0.0.1", nil), w, method, route, "", body)
				if r.Code != code {
					t.Fatalf("%s %s returned %d: %s", method, route, r.Code, r.Body)
				}
				if dest != nil {
					if err := json.Unmarshal(r.Body.Bytes(), dest); err != nil {
						t.Fatal(err)
					}
				}
			}
			var rows []json.RawMessage
			for i := 1; i <= 13; i++ {
				if i != 6 {
					rows = append(rows, syntheticLaunch(d, i, "lab-acorn", nil))
				}
			}
			acceptSamples(t, s, d, append(rows, syntheticLaunch(d, 14, "lab-cone", nil))...)
			var state struct {
				Cases []model.Case
				Past  []model.Case `json:"superseded_cases"`
			}
			request("GET", "state", nil, 200, &state)
			if len(state.Cases) != 1 {
				t.Fatal("missing initial alert")
			}
			before := state.Cases[0]
			id := before.ID
			rule := strings.Replace(defaultFleetRule, "name: su", "name: lab-cone", 1)
			var p Preview
			request("POST", "preview", obj{"case_id": id, "rule": rule}, 200, &p)
			var saved Test
			request("POST", "tests", Test{CaseID: id, Rule: rule, Positive: []string{d.ID + ":14"}, Snapshot: p.Candidate.Snapshot}, 200, &saved)
			cursor, err := s.LiveCursor(t.Context(), w)
			if err != nil {
				t.Fatal(err)
			}
			position, err := parseLiveCursor(cursor)
			if err != nil {
				t.Fatal(err)
			}
			late := syntheticLaunch(d, 6, "lab-cone", nil)
			if !legacy {
				// A failed notification write must roll back the evidence and risk too.
				if _, err := s.DB.Exec(`CREATE TEMP TRIGGER fail_retirement BEFORE INSERT ON history
     WHEN NEW.case_id GLOB '@withdrawn:*' BEGIN SELECT raise(ABORT,'synthetic rollback'); END`); err != nil {
					t.Fatal(err)
				}
				if _, err := s.receiveFleet(t.Context(), d, []json.RawMessage{late}); err == nil {
					t.Fatal("unexpected commit")
				}
				if got := checkFleetProjection(t, s, d)[d.ID]; got.Alerts != 1 || got.Events != 13 {
					t.Fatal("partial withdrawal")
				}
				if _, err := s.DB.Exec("DROP TRIGGER fail_retirement"); err != nil {
					t.Fatal(err)
				}
			}
			acceptSamples(t, s, d, late)
			if legacy {
				// Recreate a pre-upgrade receiver with an open stale case and old triggers.
				_, err := s.DB.Exec(`UPDATE incidents SET version=?,data=? WHERE w=? AND id=?`, before.Version, encode(before), w, id)
				if err != nil {
					t.Fatal(err)
				}
				if got := checkFleetProjection(t, s, d)[d.ID]; got.Alerts != 1 || got.Events != 14 {
					t.Fatal("invalid legacy fixture")
				}
				if _, err := s.DB.Exec(`DELETE FROM history WHERE case_id GLOB '@withdrawn:*';
     DROP TABLE fleet_reconciled;
     DROP TRIGGER fleet_case_update;
     DROP TRIGGER fleet_case_insert;
     CREATE TRIGGER fleet_case_update AFTER UPDATE ON incidents BEGIN SELECT 1; END;
     CREATE TRIGGER fleet_case_insert AFTER INSERT ON incidents BEGIN SELECT 1; END;`); err != nil {
					t.Fatal(err)
				}
				if err := s.DB.Close(); err != nil {
					t.Fatal(err)
				}
				s, _ = healthStore(t, dir)
			}
			request("GET", "state", nil, 200, &state)
			if len(state.Cases) != 0 || len(state.Past) != 1 || !state.Past[0].Superseded || state.Past[0].ID != id || state.Past[0].Version != before.Version+1 {
				t.Fatal("historical case missing or still active")
			}
			request("PATCH", "cases/"+id, obj{"version": state.Past[0].Version, "note": "should be read only"}, 409, nil)
			request("POST", "preview", obj{"case_id": id, "rule": rule}, 409, nil)
			var replay struct {
				Superseded bool
				Alerts     []model.Alert
			}
			request("GET", "cases/"+id+"/replay", nil, 200, &replay)
			if !replay.Superseded || encode(replay.Alerts) != encode(before.Alerts) {
				t.Fatal("unmarked or incomplete replay")
			}
			result, err := s.Run(t.Context(), w, saved.ID, "")
			if err != nil || !result.Pass {
				t.Fatal("lost frozen regression", err)
			}
			health, err := s.IngestionHealthReport(t.Context(), w)
			if err != nil || health.AlertCount != 0 || health.EventCount != 14 {
				t.Fatal("incorrect ingestion health", err)
			}
			found, err := s.Search(t.Context(), w, "rule=fleet-novel-process")
			if err != nil || len(found.(obj)["events"].([]model.Event)) != 0 {
				t.Fatal("rule search exposed a superseded trigger", err)
			}
			var review automationState
			request("POST", "automation", obj{"mode": "investigate", "review": true}, 200, &review)
			if review.Last == nil || review.Last.Changed != 0 || review.Last.Processed != 0 {
				t.Fatal("review included a superseded incident")
			}
			items, err := s.readLiveBatch(t.Context(), w, position.rowID, 10)
			if err != nil || len(items) != 1 || len(items[0].Alerts) != 0 || len(items[0].SupersededIDs) != 1 || items[0].SupersededIDs[0] != before.Alerts[0].ID {
				t.Fatal("missing withdrawal on resume", err)
			}
			if got := checkFleetProjection(t, s, d)[d.ID]; got.Alerts != 0 || got.Risk != 0 {
				t.Fatal("withdrawal still counted")
			}
			// A genuinely new name in the same bucket can trigger this rule again.
			acceptSamples(t, s, d, syntheticLaunch(d, 15, "lab-poplar", nil))
			if got := checkFleetProjection(t, s, d)[d.ID]; got.Alerts != 1 || got.Risk != 10 {
				t.Fatal("new alert did not restore exactly one contribution")
			}
			state.Past = nil
			request("GET", "state", nil, 200, &state)
			if len(state.Cases) != 1 || len(state.Past) != 0 || state.Cases[0].ID != id || state.Cases[0].Version != before.Version+2 || state.Cases[0].Alerts[0].EventID != d.ID+":15" {
				t.Fatal("wrong evidence on reactivation")
			}
			var handoff struct {
				Past []model.Case `json:"superseded_evidence"`
			}
			request("GET", "cases/"+id+"/handoff", nil, 200, &handoff)
			if len(handoff.Past) != 1 || !handoff.Past[0].Superseded || encode(handoff.Past[0].Alerts) != encode(before.Alerts) {
				t.Fatal("reactivation lost previous evidence")
			}
		})
	}
}

func TestFleetPartialWithdrawalKeepsOtherMatches(t *testing.T) {
	s, d := healthStore(t, t.TempDir())
	var rows []json.RawMessage
	for n := 1; n <= 13; n++ {
		if n != 6 {
			rows = append(rows, syntheticLaunch(d, n, "lab-spruce", nil))
		}
	}
	rows = append(rows, syntheticLaunch(d, 14, "lab-fern", nil), syntheticLaunch(d, 15, "lab-poplar", nil))
	acceptSamples(t, s, d, rows...)
	initial := checkHealthReplay(t, s, d)
	if len(initial) != 1 || len(initial[0].Alerts) != 2 {
		t.Fatal("expected two matches in the same window")
	}
	prev := initial[0]
	acceptSamples(t, s, d, syntheticLaunch(d, 6, "lab-fern", nil))
	active := checkHealthReplay(t, s, d)
	if len(active) != 1 || active[0].Superseded || active[0].Version != prev.Version+1 || len(active[0].Alerts) != 1 || active[0].Alerts[0].EventID != d.ID+":15" {
		t.Fatal("remaining alert lost")
	}
	if page := checkFleetProjection(t, s, d)[d.ID]; page.Alerts != 1 || page.Risk != 10 {
		t.Fatal("wrong partial contribution")
	}
	events, err := s.readLiveBatch(t.Context(), d.Workspace, 0, 16)
	if err != nil || len(events) != 15 || len(events[12].Alerts) != 0 || len(events[13].Alerts) != 1 || len(events[14].SupersededIDs) != 1 || events[14].SupersededIDs[0] != prev.Alerts[0].ID {
		t.Fatal("incorrect live withdrawal", err)
	}
	r := inferenceRequest(t.Context(), s.Handler("127.0.0.1", nil), d.Workspace, "GET", "cases/"+prev.ID+"/handoff", "", nil)
	var handoff struct {
		Past []model.Case `json:"superseded_evidence"`
	}
	prev.Superseded = true
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &handoff) != nil || len(handoff.Past) != 1 || encode(handoff.Past[0]) != encode(prev) {
		t.Fatal("incomplete partial withdrawal history")
	}
}

func TestFleetTiedBackfillReplacesMatchAtSameRisk(t *testing.T) {
	// All rows belong to one poll. Numeric order puts 100 after 99. A
	// subscriber can have seen 101 first, while the missing 100 is the
	// actual novel start. Neither the number of alerts nor the total risk
	// changes, so those counters alone would hide a stale investigation.
	dir := t.TempDir()
	s, d := healthStore(t, dir)
	poll := obj{"observed_unix_ms": int64(1770206700000)}
	var rows []json.RawMessage
	for n := 88; n <= 99; n++ {
		rows = append(rows, syntheticLaunch(d, n, "lab-spruce", poll))
	}
	acceptSamples(t, s, d, append(rows, syntheticLaunch(d, 101, "lab-fern", poll))...)
	before := checkHealthReplay(t, s, d)
	if len(before) != 1 || len(before[0].Alerts) != 1 || before[0].Alerts[0].EventID != d.ID+":101" {
		t.Fatal("expected the first delivery to flag 101")
	}
	prev := before[0]
	prev.Owner, prev.Disposition, prev.Notes = "lab", "investigating", []string{"Confirm the first observation"}
	rec := inferenceRequest(t.Context(), s.Handler("127.0.0.1", nil), d.Workspace, "PATCH", "cases/"+prev.ID, "",
		obj{"version": prev.Version, "owner": prev.Owner, "disposition": prev.Disposition, "note": prev.Notes[0]})
	if rec.Code != 200 {
		t.Fatal("case update", rec.Code)
	}
	prev.Version++
	cursor, err := s.LiveCursor(t.Context(), d.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	position, err := parseLiveCursor(cursor)
	if err != nil {
		t.Fatal(err)
	}
	late := syntheticLaunch(d, 100, "lab-fern", poll)
	acceptSamples(t, s, d, late)
	if err := s.DB.Close(); err != nil {
		t.Fatal(err)
	}
	s, _ = healthStore(t, dir)
	if got, err := s.receiveFleet(t.Context(), d, []json.RawMessage{late}); err != nil || got != (fleet.Receipt{Duplicates: 1}) {
		t.Fatal("duplicate receipt", got, err)
	}
	current := checkHealthReplay(t, s, d)
	if len(current) != 1 || current[0].ID != prev.ID || current[0].Superseded || current[0].Version != prev.Version+1 ||
		current[0].Owner != prev.Owner || current[0].Disposition != prev.Disposition || encode(current[0].Notes) != encode(prev.Notes) ||
		len(current[0].Alerts) != 1 || current[0].Alerts[0].EventID != d.ID+":100" {
		t.Fatal("replacement lost the decision, changed version twice or kept the wrong alert")
	}
	items, err := s.readLiveBatch(t.Context(), d.Workspace, position.rowID, 2)
	if err != nil || len(items) != 1 || encode(items[0].Alerts) != encode(current[0].Alerts) ||
		len(items[0].SupersededIDs) != 1 || items[0].SupersededIDs[0] != prev.Alerts[0].ID {
		t.Fatal("resuming must return the replacement and withdrawal together", err)
	}
	if page := checkFleetProjection(t, s, d)[d.ID]; page.Events != 14 || page.Alerts != 1 || page.Risk != 10 {
		t.Fatal("replacement changed the aggregate contribution")
	}
	prev.Superseded = true
	var handoff struct {
		Past []model.Case `json:"superseded_evidence"`
	}
	rec = inferenceRequest(t.Context(), s.Handler("127.0.0.1", nil), d.Workspace, "GET", "cases/"+prev.ID+"/handoff", "", nil)
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &handoff) != nil || len(handoff.Past) != 1 || encode(handoff.Past[0]) != encode(prev) {
		t.Fatal("replacement did not preserve the previous evidence and decision exactly once")
	}
}
