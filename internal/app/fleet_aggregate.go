package app

import (
	"context"
	"database/sql"
	"net/url"
	"strconv"
	"strings"

	"bluesoc/internal/fleet"
	"bluesoc/internal/model"
	"bluesoc/internal/team"
)

// This optional projection lives in the evidence database, never in the
// signing registry. Triggers run in the event or decision transaction, even
// if an older Lite receiver resumes writing after a registry rollback.
// Accepted events are immutable. A conflicting insert never reaches AFTER
// INSERT. A failed delivery rolls the counters back with the evidence.
// All receipt and audit timestamps are UTC RFC3339Nano. Their fractional
// part has variable width. Ignore the trailing Z when comparing so that
// 10Z < 10.1Z < 10.12Z, preserving every digit of the original timestamp.
const latestAuditStamp = `coalesce(max(rtrim(stamp,'Z'))||'Z','')`

const fleetProjection = `
CREATE TABLE IF NOT EXISTS fleet_totals (
 w TEXT PRIMARY KEY REFERENCES spaces(w) ON DELETE CASCADE,
 events INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS fleet_reconciled (
 w TEXT PRIMARY KEY REFERENCES fleet_totals(w) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS fleet_clock_v2 (
 w TEXT PRIMARY KEY REFERENCES fleet_totals(w) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS fleet_commits (
 w TEXT PRIMARY KEY REFERENCES fleet_totals(w) ON DELETE CASCADE,
 commits INTEGER NOT NULL, last_commit TEXT NOT NULL
);
CREATE TRIGGER IF NOT EXISTS fleet_commit_insert AFTER INSERT ON audit
 WHEN NEW.w GLOB 'fleet-*' AND NEW.action IN ('sync file','fleet ingest')
 BEGIN
   UPDATE fleet_commits SET commits=commits+1,
     last_commit=CASE WHEN rtrim(NEW.stamp,'Z')>rtrim(last_commit,'Z') THEN NEW.stamp ELSE last_commit END
     WHERE w=NEW.w;
 END;
CREATE TABLE IF NOT EXISTS fleet_stats (
 w TEXT REFERENCES fleet_totals(w) ON DELETE CASCADE, device TEXT NOT NULL,
 events INTEGER NOT NULL, last_event TEXT NOT NULL, verified_at TEXT NOT NULL,
 alerts INTEGER NOT NULL DEFAULT 0, weight INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(w,device)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS fleet_case_risk (
 w TEXT REFERENCES fleet_totals(w) ON DELETE CASCADE, case_id TEXT NOT NULL,
 device TEXT NOT NULL, start INTEGER NOT NULL, end INTEGER NOT NULL,
 alerts INTEGER NOT NULL, weight INTEGER NOT NULL,
 PRIMARY KEY(w,case_id,device)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS fleet_risk_device ON fleet_case_risk(w,device,end,start);
CREATE INDEX IF NOT EXISTS fleet_withdrawals ON history(w,case_id) WHERE case_id GLOB '@withdrawn:*';
CREATE INDEX IF NOT EXISTS fleet_kind_time ON events(w,json_extract(data,'$.kind'),ts,id)
 WHERE w GLOB 'fleet-*';
CREATE INDEX IF NOT EXISTS fleet_timeline ON events(w,substr(id,1,32),ts,length(id),id,json_extract(data,'$.kind'))
 WHERE w GLOB 'fleet-*';
CREATE INDEX IF NOT EXISTS fleet_starts ON events(w,substr(id,1,32),ts,length(id),id)
 WHERE w GLOB 'fleet-*' AND json_extract(data,'$.kind')='process_start';
CREATE INDEX IF NOT EXISTS fleet_health ON events(w,substr(id,1,32))
 WHERE w GLOB 'fleet-*' AND json_extract(data,'$.kind')='endpoint_health';
CREATE TRIGGER IF NOT EXISTS fleet_stat_event AFTER INSERT ON events
 WHEN NEW.w GLOB 'fleet-*' AND EXISTS (SELECT 1 FROM fleet_totals WHERE w=NEW.w)
 BEGIN
   UPDATE fleet_totals SET events=events+1 WHERE w=NEW.w;
   INSERT INTO fleet_stats(w,device,events,last_event,verified_at)
   VALUES (NEW.w,substr(NEW.id,1,32),1,json_extract(NEW.data,'$.ingested'),
     CASE WHEN json_extract(NEW.data,'$.kind')='connection_test'
          THEN json_extract(NEW.data,'$.ingested') ELSE '' END)
   ON CONFLICT(w,device) DO UPDATE SET events=events+1,
     last_event=CASE WHEN rtrim(excluded.last_event,'Z')>rtrim(last_event,'Z')
                     THEN excluded.last_event ELSE last_event END,
     verified_at=CASE WHEN rtrim(excluded.verified_at,'Z')>rtrim(verified_at,'Z')
                      THEN excluded.verified_at ELSE verified_at END;
 END;
CREATE TRIGGER IF NOT EXISTS fleet_risk_add AFTER INSERT ON fleet_case_risk
 BEGIN
   UPDATE fleet_stats SET alerts=alerts+NEW.alerts,weight=weight+NEW.weight WHERE w=NEW.w AND device=NEW.device;
 END;
CREATE TRIGGER IF NOT EXISTS fleet_risk_remove AFTER DELETE ON fleet_case_risk
 BEGIN
   UPDATE fleet_stats SET alerts=alerts-OLD.alerts,weight=weight-OLD.weight WHERE w=OLD.w AND device=OLD.device;
 END;
CREATE TRIGGER IF NOT EXISTS fleet_case_remove AFTER DELETE ON incidents WHEN OLD.w GLOB 'fleet-*'
 BEGIN
   DELETE FROM fleet_case_risk WHERE w=OLD.w AND case_id=OLD.id;
 END;
`

// Weight is uncapped in storage so a later close can undo the exact
// contribution. Keep even closed case IDs for Team, where the effective
// disposition belongs to the shared decision store.
const fleetCaseRisk = `
INSERT INTO fleet_case_risk(w,case_id,device,start,end,alerts,weight)
 SELECT c.w,c.id,substr(json_extract(a.value,'$.event_id'),1,32),
        unixepoch(json_extract(c.data,'$.start')),unixepoch(json_extract(c.data,'$.end')),
        CASE WHEN json_extract(c.data,'$.superseded') OR json_extract(c.data,'$.disposition') IN ('benign','closed') THEN 0 ELSE count(*) END,
        CASE WHEN json_extract(c.data,'$.superseded') OR json_extract(c.data,'$.disposition') IN ('benign','closed') THEN 0
             ELSE sum(coalesce(json_extract(a.value,'$.weight'),0)) END
 FROM incidents AS c,json_each(c.data,'$.alerts') AS a WHERE `

const riskGroup = " GROUP BY c.w,c.id,3;"

// An older receiver may already have retained alerts that a late delivery
// disproved. Replay just the devices with behavioral cases once. The marker
// commits with the corrected incidents, so a failed upgrade can be retried.
func reconcileLegacyFleet(tx *sql.Tx, w string) error {
	result, err := tx.Exec("INSERT OR IGNORE INTO fleet_reconciled VALUES(?)", w)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err
	}
	devices, err := readRows[string](tx, `SELECT DISTINCT json_quote(r.device)
		FROM fleet_case_risk r JOIN incidents c ON c.w=r.w AND c.id=r.case_id
		WHERE r.w=? AND json_extract(c.data,'$.alerts[0].revision') GLOB 'behavior/*'
		ORDER BY 1`, w)
	if err != nil || len(devices) == 0 {
		return err
	}
	var rule string
	if err := tx.QueryRow("SELECT a FROM spaces WHERE w=?", w).Scan(&rule); err != nil {
		return err
	}
	for _, device := range devices {
		if err := correlateDevice(tx, w, rule, device); err != nil {
			return err
		}
	}
	return nil
}

func installFleetAggregates(tx *sql.Tx, w string) error {
	// Triggers are database-wide. Upgrade the pair atomically. Each workspace
	// repairs its own materialized times once when it is next attached.
	var legacyClocks bool
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type='trigger'
		AND name IN ('fleet_stat_event','fleet_commit_insert') AND instr(lower(sql),'rtrim(')=0)`).Scan(&legacyClocks); err != nil {
		return err
	}
	if legacyClocks {
		if _, err := tx.Exec("DROP TRIGGER IF EXISTS fleet_stat_event; DROP TRIGGER IF EXISTS fleet_commit_insert"); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(fleetProjection); err != nil {
		return err
	}
	// INSERT OR REPLACE may skip a delete trigger on the parent table.
	// Explicitly remove the previously attributed risk before reindexing.
	// A note or ownership change leaves the risk projection untouched.
	for _, op := range []struct{ name, event, condition string }{
		{"insert", "INSERT", ""},
		{"update", "UPDATE OF data", ` AND (
			(json_extract(OLD.data,'$.disposition') IN ('closed','benign')) IS NOT
			(json_extract(NEW.data,'$.disposition') IN ('closed','benign'))
			OR json_extract(OLD.data,'$.superseded') IS NOT json_extract(NEW.data,'$.superseded')
			OR json_extract(OLD.data,'$.alerts') IS NOT json_extract(NEW.data,'$.alerts')
			OR json_extract(OLD.data,'$.start') IS NOT json_extract(NEW.data,'$.start')
			OR json_extract(OLD.data,'$.end') IS NOT json_extract(NEW.data,'$.end'))`},
	} {
		// Replace pre-withdrawal triggers once, within the pairing transaction.
		var legacy bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='trigger'
			AND name=? AND instr(sql,'$.superseded')=0)`, "fleet_case_"+op.name).Scan(&legacy); err != nil {
			return err
		}
		if legacy {
			if _, err := tx.Exec("DROP TRIGGER fleet_case_" + op.name); err != nil {
				return err
			}
		}
		stmt := `CREATE TRIGGER IF NOT EXISTS fleet_case_` + op.name + ` AFTER ` + op.event + ` ON incidents
		WHEN NEW.w GLOB 'fleet-*' AND EXISTS (SELECT 1 FROM fleet_totals WHERE w=NEW.w)` + op.condition + `
		BEGIN
		  DELETE FROM fleet_case_risk WHERE w=NEW.w AND case_id=NEW.id;
		` + fleetCaseRisk + "c.w=NEW.w AND c.id=NEW.id" + riskGroup + " END;"
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	result, err := tx.Exec("INSERT OR IGNORE INTO fleet_totals VALUES(?,0)", w)
	if err != nil {
		return err
	}
	if legacyClocks {
		if _, err := tx.Exec("DELETE FROM fleet_clock_v2"); err != nil {
			return err
		}
	}
	marker, err := tx.Exec("INSERT OR IGNORE INTO fleet_clock_v2 VALUES(?)", w)
	if err != nil {
		return err
	}
	repair, err := marker.RowsAffected()
	if err != nil {
		return err
	}
	var commits bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM fleet_commits WHERE w=?)", w).Scan(&commits); err != nil {
		return err
	}
	if !commits || repair != 0 {
		if _, err := tx.Exec(`INSERT INTO fleet_commits(w,commits,last_commit)
			SELECT ?,count(*),`+latestAuditStamp+` FROM audit
			WHERE w=? AND action IN ('sync file','fleet ingest')
			ON CONFLICT(w) DO UPDATE SET last_commit=excluded.last_commit, commits=excluded.commits`, w, w); err != nil {
			return err
		}
	}
	if repair == 0 {
		return nil
	}
	// Never rewrite original evidence or recompute the risk of an existing
	// device here. The marker and repair commit or roll back together.
	if _, err := tx.Exec(`INSERT INTO fleet_stats(w,device,events,last_event,verified_at)
		SELECT w,substr(id,1,32),count(*),max(rtrim(json_extract(data,'$.ingested'),'Z'))||'Z',
		       coalesce(max(CASE WHEN json_extract(data,'$.kind')='connection_test'
		                THEN rtrim(json_extract(data,'$.ingested'),'Z') END)||'Z','')
		FROM events WHERE w=? GROUP BY w,substr(id,1,32)
		ON CONFLICT(w,device) DO UPDATE SET last_event=excluded.last_event, verified_at=excluded.verified_at
		WHERE last_event<>excluded.last_event OR verified_at<>excluded.verified_at`, w); err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err
	}
	if _, err := tx.Exec(`UPDATE fleet_totals SET events=(SELECT coalesce(sum(events),0)
		FROM fleet_stats WHERE w=?) WHERE w=?`, w, w); err != nil {
		return err
	}
	_, err = tx.Exec(fleetCaseRisk+"c.w=?"+riskGroup, w)
	return err
}

func (f *Fleet) devicePage(rawQuery string) ([]fleet.Device, bool, error) {
	// Keep the unpaged contract for existing clients. A cursor always
	// travels with an explicit page size and includes both tie breakers.
	if rawQuery == "" {
		list := f.manager.Devices(f.workspace)
		if list == nil {
			return nil, false, fleet.ErrUnavailable
		}
		return list, false, nil
	}
	q, err := url.ParseQuery(rawQuery)
	if err == nil && len(q) == 1 && len(q["active_alias"]) == 1 {
		list, err := f.manager.ActiveAlias(f.workspace, q.Get("active_alias"))
		return list, false, err
	}
	if err != nil || len(q["limit"]) != 1 || len(q["after_alias"]) != len(q["after_id"]) ||
		len(q["after_alias"]) > 1 || len(q) != 1+2*len(q["after_alias"]) ||
		(q.Has("after_id") && (q.Get("after_alias") == "" || q.Get("after_id") == "")) {
		return nil, false, fleet.ErrInvalid
	}
	limit, err := strconv.Atoi(q.Get("limit"))
	if err != nil {
		return nil, false, fleet.ErrInvalid
	}
	return f.manager.DevicesPage(f.workspace, q.Get("after_alias"), q.Get("after_id"), limit)
}

// Use the health-only index in reverse insertion order. The out-of-order
// observation clock must not evict a newer arrival from this chart.
// CROSS JOIN keeps the small ID list outside the bounded rowid lookups.
const fleetReadings = `SELECT e.data FROM json_each(?) AS page CROSS JOIN events AS e
 WHERE e.rowid IN (
   SELECT rowid FROM events INDEXED BY fleet_health
   WHERE w=? AND w GLOB 'fleet-*' AND substr(id,1,32)=page.value
     AND json_extract(data,'$.kind')='endpoint_health'
   ORDER BY rowid DESC LIMIT 20
 ) ORDER BY e.rowid`

// LastEvent follows receipt time for all traffic. A reverse seek per device
// keeps process evidence separate even when a newer heartbeat arrives first.
// Unary + strips the column affinity to match the substr expression index.
// A plain TEXT comparison forces a scan of all starts in the workspace.
const fleetPageStats = `SELECT f.device,f.events,f.last_event,f.verified_at,f.alerts,min(f.weight,100),
 coalesce((SELECT e.ts FROM events AS e INDEXED BY fleet_starts
   WHERE e.w GLOB 'fleet-*' AND e.w=f.w AND substr(e.id,1,32)=+f.device
     AND json_extract(e.data,'$.kind')='process_start'
   ORDER BY e.ts DESC,length(e.id) DESC,e.id DESC LIMIT 1),'')
 FROM fleet_stats AS f WHERE f.w=? AND f.device IN (SELECT value FROM json_each(?))`

func readFleetPage(ctx context.Context, tx *sql.Tx, w string, byID map[string]*fleetDevice) error {
	if len(byID) == 0 {
		return nil
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	page := encode(ids)
	live := sessionFor(ctx).live
	rows, err := tx.QueryContext(ctx, fleetPageStats, w, page)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, last, verified, started string
		var n, alerts, risk int
		if err := rows.Scan(&id, &n, &last, &verified, &alerts, &risk, &started); err != nil {
			return err
		}
		v := byID[id]
		v.Events, v.LastEvent, v.VerifiedAt, v.LastProcessStart = n, last, verified, started
		if !live {
			v.Alerts, v.Risk = alerts, risk
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	data, err := readRows[model.Event](tx, fleetReadings, page, w)
	if err != nil {
		return err
	}
	for _, e := range data {
		id, _, _ := strings.Cut(e.ID, ":")
		v := byID[id]
		if v == nil || e.Workspace != w || e.Attrs == nil {
			return fleet.ErrUnavailable
		}
		delete(e.Attrs, "original")
		e.Attrs["ts"] = e.TS
		v.Readings = append(v.Readings, e.Attrs)
	}
	if !live {
		return nil
	}
	// The SQLite projection supplies evidence. Only the live, authorized
	// PostgreSQL decision can suppress a Team alert as closed or benign.
	cs, err := readRows[model.Case](tx, `SELECT data FROM incidents WHERE w=? AND id IN (
	   SELECT case_id FROM fleet_case_risk WHERE w=? AND device IN (SELECT value FROM json_each(?))
	)`, w, w, page)
	if err != nil {
		return err
	}
	spaces, cs, err := teamState(ctx, []string{w}, cs)
	if err != nil {
		return err
	}
	if len(spaces) != 1 {
		return team.ErrDenied
	}
	for _, c := range cs {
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
