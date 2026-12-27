package app

import (
	"bluesoc/internal/access"
	"bluesoc/internal/detect"
	"bluesoc/internal/investigate"
	"bluesoc/internal/model"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
)

// Each promoted copy has a single workspace-level history entry. Legacy
// workspaces, fresh imports and reopened portable cases default to five minutes.
func window(tx *sql.Tx, w string) (int, error) {
	var minutes int
	err := tx.QueryRow(`SELECT coalesce((SELECT json_extract(data,'$.minutes') FROM history WHERE w=? AND case_id='' LIMIT 1),5)`, w).Scan(&minutes)
	if err != nil {
		return 0, err
	}
	return minutes, investigate.ValidateWindow(minutes)
}

// The default action is a copy. A separate, cursor-bound confirmation can
// switch a continuing file in place without reevaluating earlier incidents.
func revisions(tx *sql.Tx, w string, r *http.Request) (any, error) {
	if r.Method == "GET" {
		return readRows[map[string]string](tx, `SELECT json_object('digest',digest,'stamp',stamp,'rule',rule)
 FROM revisions WHERE w=? ORDER BY rowid DESC LIMIT 100`, w)
	}
	var p struct {
		Rule, Snapshot   string
		Activate, Stream bool
		Minutes          *int
	}
	if err := body(r, &p); err != nil {
		return nil, err
	}
	if p.Activate && !access.MayCreate(r.Context()) {
		return nil, createDenied
	}
	prior, err := window(tx, w)
	if err != nil {
		return nil, err
	}
	minutes := prior
	if p.Minutes != nil {
		minutes = *p.Minutes
		if err := investigate.ValidateWindow(minutes); err != nil {
			return nil, err
		}
	}
	var a, b string
	if err := tx.QueryRow("SELECT a,b FROM spaces WHERE w=?", w).Scan(&a, &b); err != nil {
		return nil, err
	}
	base, err := detect.Parse(a)
	if err != nil {
		return nil, err
	}
	candidate, err := recordRule(tx, w, p.Rule)
	if err != nil {
		return nil, err
	}
	ev, err := events(tx, w)
	if err != nil {
		return nil, err
	}
	before, after := evaluate(base, ev), evaluate(candidate, ev)
	// A changed grouping interval needs a new preview even if the rule did
	// not change. The stored history retains the actual event digest.
	gate, blocked, err := revisionGuard(r.Context(), tx, w, base, candidate, p.Rule)
	if err != nil {
		return nil, err
	}
	snapshot := hash(encode([]any{after.Snapshot, minutes, gate}))
	summary := obj{"snapshot": snapshot, "active": before.Matches, "candidate": after.Matches, "digest": candidate.Digest}
	if blocked {
		summary["blocked"] = true
	}
	var change fileRule
	var token string
	if strings.HasPrefix(w, "stream-") && base.ID == candidate.ID && minutes == prior && base.Digest != candidate.Digest {
		change, token, err = streamPlan(tx, w, base.Digest, candidate.Digest, snapshot)
		if err != nil {
			return nil, err
		}
		summary["stream_snapshot"], summary["through"] = token, change.Through
	}
	if p.Stream && token == "" {
		return nil, errors.New("stream switching requires a committed file, a different revision of the same rule and unchanged grouping")
	}
	if !p.Activate {
		return summary, nil
	}
	if p.Stream {
		snapshot = token
	}
	if snapshot != p.Snapshot || (base.Digest == candidate.Digest && prior == minutes) {
		return nil, stale
	}
	// Include the complete revision digest to prevent stale-edit activation.
	if r.Header.Get("If-Match") != candidate.Digest {
		return nil, errors.New("preview this exact revision before activating")
	}
	if blocked {
		return nil, impactBlocked
	}
	if p.Stream {
		if err = switchFileRule(tx, w, p.Rule, change); err != nil {
			return nil, err
		}
		summary["workspace"] = w
		return summary, writeAudit(tx, r, w, "switch file rule")
	}
	dest, err := copyRevision(tx, w, a, b, p.Rule, minutes, base, candidate, after.Snapshot)
	if err != nil {
		return nil, err
	}
	summary["workspace"] = dest
	return summary, nil
}

func copyRevision(tx *sql.Tx, w, a, b, rule string, minutes int, base, candidate *detect.Rule, snapshot string) (string, error) {
	var err error
	dest := "local-" + uid()[:12]
	comparison := a
	if base.Digest == candidate.Digest {
		comparison = b
	} else if base.ID != candidate.ID {
		comparison = rule
	}
	if _, err = tx.Exec("INSERT INTO spaces SELECT ?,source,?,?,summary FROM spaces WHERE w=?", dest, rule, comparison, w); err != nil {
		return "", err
	}
	if _, err = tx.Exec(`INSERT INTO events SELECT ?,id,ts,hash,json_set(data,'$.workspace',?) FROM events WHERE w=?`, dest, dest, w); err != nil {
		return "", err
	}
	if _, err = tx.Exec("INSERT INTO originals SELECT ?,id,raw FROM originals WHERE w=?", dest, w); err != nil {
		return "", err
	}
	if _, err = tx.Exec("INSERT INTO revisions SELECT ?,digest,stamp,rule FROM revisions WHERE w=?", dest, w); err != nil {
		return "", err
	}
	if _, err = tx.Exec("INSERT INTO history VALUES(?,?,?,?)", dest, "", now(), encode(obj{"from": w, "prior": base.Digest, "active": candidate.Digest, "snapshot": snapshot, "minutes": minutes})); err != nil {
		return "", err
	}
	if err = correlate(tx, dest, rule); err != nil {
		return "", err
	}
	return dest, nil
}
func handoff(ctx context.Context, tx *sql.Tx, w, id string) (any, error) {
	c, err := scopedCase(ctx, tx, w, id)
	if err != nil {
		return nil, err
	}
	ev, err := evidence(tx, c)
	if err != nil {
		return nil, err
	}
	v := investigate.Snapshot(ev, c.Alerts, "")
	rule, err := caseRule(tx, w, c)
	if err != nil {
		return nil, err
	}
	timeline := []obj{}
	for _, e := range ev {
		timeline = append(timeline, obj{"id": e.ID, "ts": e.TS, "kind": e.Kind, "hash": e.Hash})
	}
	var history any
	result := obj{"case": c, "timeline": timeline, "rule_sha256": hash(rule), "findings": v.Findings, "created": now(), "scope": "Local analyst handoff, contains private identifiers and notes"}
	if sessionFor(ctx).db != nil {
		history, err = teamHistory(ctx, tx, w, id)
	} else {
		if c.Source == fleetSource {
			past, err := readRows[model.Case](tx, "SELECT data FROM history WHERE w=? AND case_id=? ORDER BY rowid", w, "@superseded:"+id)
			if err != nil {
				return nil, err
			}
			if len(past) != 0 {
				result["superseded_evidence"] = past
			}
		}
		history, err = readRows[obj](tx, `SELECT json_object('time',stamp,'decision',json(data)) FROM history WHERE w=? AND case_id=? ORDER BY rowid`, w, id)
	}
	result["history"] = history
	return result, err
}
