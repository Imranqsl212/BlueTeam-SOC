package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"bluesoc/internal/model"
)

func expectedRows(f fixture) map[string]row {
	expected := map[string]row{}
	for _, rows := range [][]row{f.Anchors, f.Heartbeats, f.Events} {
		for _, r := range rows {
			expected[r.key()] = r
		}
	}
	return expected
}

func consume(expected map[string]row, w, id string, e model.Event, raw string) error {
	key := w + "/" + id
	r, ok := expected[key]
	if !ok || !r.matches(e) || r.Raw != raw || e.Ingested == "" {
		return errors.New("unknown, duplicate, changed or misplaced durable event")
	}
	delete(expected, key)
	return nil
}

func (l *lab) checkActivity(p plan) error {
	m := l.m
	for op, percent := range p.Work.Mix {
		if len(m.samples[op])*100 != len(l.f.Actions)*percent {
			return errors.New("interaction mix mismatch")
		}
	}
	var frames, duplicates int
	for _, r := range append(slices.Clone(l.f.Events), l.f.Heartbeats[p.Profile.Endpoints:]...) {
		for i := r.Tenant; i < p.live(); i += p.Profile.Workspaces {
			frames++
		}
		if r.Retry {
			duplicates++
		}
	}
	if len(m.samples["ingest"]) != len(l.f.Events) || len(m.samples["heartbeat"]) != len(l.f.Heartbeats) ||
		len(m.samples["anchor"]) != len(l.f.Anchors) || len(m.samples["retry"]) != duplicates ||
		len(m.samples["ingress_to_sse_flush"]) != frames || len(m.pending) != 0 || m.reconnects != 1 ||
		m.failed != 0 || m.rejected != 0 || m.active != 0 || m.denied != p.Profile.Accounts {
		return errors.New("unreconciled requests, streams or ingest counters")
	}
	return nil
}

// Check persisted IDs, original bytes and alert/action cardinality after
// closing the writer and reopening the disposable database read-only.
func (l *lab) reconcile(ctx context.Context, db *sql.DB, result object) error {
	expected := expectedRows(l.f)
	n := len(expected)
	matches := map[string]row{}
	for key, r := range expected {
		if r.Match {
			matches[key] = r
		}
	}
	rows, err := db.QueryContext(ctx, `SELECT e.w,e.id,e.data,o.raw FROM events e LEFT JOIN originals o USING(w,id) LIMIT 1225`)
	if err != nil {
		return errors.New("durable event query failed")
	}
	defer rows.Close()
	for rows.Next() {
		var w, id, data, raw string
		var e model.Event
		if rows.Scan(&w, &id, &data, &raw) != nil || json.Unmarshal([]byte(data), &e) != nil {
			return errors.New("durable evidence unreadable")
		}
		if err := consume(expected, w, id, e, raw); err != nil {
			return err
		}
	}
	if rows.Err() != nil || len(expected) != 0 {
		return errors.New("missing durable events")
	}
	cases, err := db.QueryContext(ctx, "SELECT w,data FROM incidents LIMIT 100")
	if err != nil {
		return errors.New("durable incident query failed")
	}
	defer cases.Close()
	seen := map[string]bool{}
	lateContext := false
	edits := 0
	expectedEdits := map[string]string{}
	for j, op := range l.f.Actions {
		if op == "edit_case" {
			t := (j % l.profile.Sessions) % l.profile.Workspaces
			expectedEdits[workspace(t)] = l.anchors[t].ID
		}
	}
	for cases.Next() {
		var w, data string
		var c model.Case
		if cases.Scan(&w, &data) != nil || json.Unmarshal([]byte(data), &c) != nil || w != c.Workspace || len(c.Alerts) == 0 {
			return errors.New("durable incident scope mismatch")
		}
		if c.Host == "sensor-9" {
			// These three delayed source events fall into the previous UTC window.
			// The heartbeat arrived first but belongs between the second and third.
			if !slices.Equal(c.EventIDs, []string{"sample-009", "sample-019", "heartbeat-9", "sample-029"}) {
				return errors.New("late context includes missing, misordered or future evidence")
			}
			lateContext = true
		}
		for _, alert := range c.Alerts {
			key := w + "/" + alert.EventID
			r, ok := matches[key]
			if !ok || alert.ID == "" || seen[alert.ID] || r.Host != c.Host || source(r.Tenant) != c.Source || !slices.Contains(c.EventIDs, r.ID) {
				return errors.New("duplicate, missing or misplaced alert")
			}
			seen[alert.ID] = true
			delete(matches, key)
		}
		if len(c.Notes) > 0 {
			if c.ID == "" || c.ID != expectedEdits[w] || !slices.Equal(c.Notes, []string{note}) {
				return errors.New("unexpected or duplicated note")
			}
			delete(expectedEdits, w)
			edits++
		}
	}
	if cases.Err() != nil || (l.profile.Endpoints == 10 && !lateContext) || len(matches) != 0 || edits != len(l.m.samples["edit_case"]) || len(expectedEdits) != 0 {
		return errors.New("missing incident evidence or edits")
	}
	var history int
	if db.QueryRowContext(ctx, "SELECT count(*) FROM history").Scan(&history) != nil || history != edits {
		return errors.New("unexpected case history cardinality")
	}
	for j, op := range l.f.Actions {
		if op == "edit_case" {
			t := (j % l.profile.Sessions) % l.profile.Workspaces
			var matching int
			if db.QueryRowContext(ctx, "SELECT count(*) FROM history WHERE w=? AND case_id=?", workspace(t), l.anchors[t].ID).Scan(&matching) != nil || matching != 1 {
				return errors.New("incorrect history scope")
			}
		}
	}
	result["reconciliation"] = object{
		"read_only_reopen": true, "late_window_checked": lateContext, "rows_checked": n, "fixture_anchors": len(l.f.Anchors),
		"accepted_events": len(l.m.samples["ingest"]), "accepted_heartbeats": len(l.m.samples["heartbeat"]),
		"duplicate_retries": len(l.m.samples["retry"]), "alerts": len(seen), "case_edits": edits, "history_entries": history,
		"missing_rows": len(expected), "unexpected_rows": 0, "duplicate_alerts": 0, "duplicate_edits": 0,
	}
	return nil
}
