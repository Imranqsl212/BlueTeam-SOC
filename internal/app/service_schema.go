package app

import (
	"context"
	"database/sql"
	"errors"

	"bluesoc/internal/ingest"
	"bluesoc/internal/serviceid"
	"bluesoc/internal/servicenotify"
)

// Keep the existing evidence store, case editor, audit log, live stream and
// frozen regression tests. Only explicitly created service workspaces need
// these additional tables. No migration runs when opening a snapshot read-only.
const serviceSchema = `
CREATE TABLE IF NOT EXISTS service_spaces(
 w TEXT PRIMARY KEY REFERENCES spaces(w), identity TEXT NOT NULL UNIQUE,
 profile TEXT NOT NULL CHECK(profile IN ('lite','team')), position INTEGER NOT NULL DEFAULT 0 CHECK(position>=0),
 version INTEGER NOT NULL CHECK(version=1)
);
CREATE TABLE IF NOT EXISTS services(
 w TEXT REFERENCES service_spaces(w), sid TEXT, definition TEXT NOT NULL, created TEXT NOT NULL, PRIMARY KEY(w,sid)
);
CREATE TABLE IF NOT EXISTS service_minima(
 w TEXT, sid TEXT, revision TEXT NOT NULL, denied INTEGER NOT NULL CHECK(denied BETWEEN 4 AND 20),
 errors INTEGER NOT NULL CHECK(errors BETWEEN 3 AND 20), actor TEXT NOT NULL, stamp TEXT NOT NULL,
 PRIMARY KEY(w,sid), FOREIGN KEY (w,sid) REFERENCES services(w,sid)
);
CREATE TABLE IF NOT EXISTS service_rule_reviews(
 w TEXT, sid TEXT, actor TEXT, token_hash TEXT NOT NULL, epoch TEXT NOT NULL, revision TEXT NOT NULL,
 denied INTEGER NOT NULL, errors INTEGER NOT NULL, created TEXT NOT NULL, expires TEXT NOT NULL,
 observations INTEGER NOT NULL, truncated INTEGER NOT NULL, comparison TEXT NOT NULL,
 PRIMARY KEY(w,sid,actor), FOREIGN KEY (w,sid) REFERENCES services(w,sid)
);
CREATE TABLE IF NOT EXISTS service_route_reviews(
 w TEXT, sid TEXT, actor TEXT, token_hash TEXT NOT NULL, epoch TEXT NOT NULL, selection TEXT NOT NULL,
 created TEXT NOT NULL, expires TEXT NOT NULL, PRIMARY KEY(w,sid,actor),
 FOREIGN KEY(w,sid) REFERENCES services(w,sid)
);
CREATE TABLE IF NOT EXISTS service_exercises(
 w TEXT, sid TEXT, anchor TEXT NOT NULL, PRIMARY KEY(w,sid), FOREIGN KEY (w,sid) REFERENCES services(w,sid)
);
CREATE TABLE IF NOT EXISTS service_inputs(
 w TEXT, sid TEXT, iid TEXT, config TEXT NOT NULL, stats TEXT NOT NULL,
 checkpoint TEXT NOT NULL DEFAULT '', generation INTEGER NOT NULL DEFAULT 1,
 PRIMARY KEY(w,sid,iid), FOREIGN KEY (w,sid) REFERENCES services(w,sid)
);
CREATE TABLE IF NOT EXISTS service_events(
 w TEXT, sid TEXT NOT NULL, iid TEXT NOT NULL, id TEXT, ts TEXT NOT NULL, received TEXT NOT NULL, size INTEGER NOT NULL,
 PRIMARY KEY(w,id), FOREIGN KEY(w,id) REFERENCES events(w,id),
 FOREIGN KEY(w,sid,iid) REFERENCES service_inputs(w,sid,iid)
);
CREATE INDEX IF NOT EXISTS service_fleet_order ON events(w,substr(id,1,32)) WHERE w GLOB 'fleet-*';
CREATE INDEX IF NOT EXISTS service_arrivals ON service_events(w,sid);
CREATE INDEX IF NOT EXISTS service_order ON service_events(w,sid,ts,id);
CREATE INDEX IF NOT EXISTS service_input_order ON service_events(w,sid,iid,ts,id);
CREATE INDEX IF NOT EXISTS service_receipt ON service_events(w,received);
CREATE TABLE IF NOT EXISTS service_event_path(
 w TEXT, id TEXT, position INTEGER NOT NULL CHECK(position>0), stored TEXT NOT NULL, projected TEXT NOT NULL,
 PRIMARY KEY(w,id), FOREIGN KEY(w,id) REFERENCES service_events(w,id) ON DELETE CASCADE
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS service_request ON events(w,json_extract(data,'$.attrs.request_id'))
 WHERE w GLOB 'svc-*' AND json_extract(data,'$.attrs.request_id') IS NOT NULL;
CREATE INDEX IF NOT EXISTS service_edge_counts ON events(
 w,json_extract(data,'$.host'),json_extract(data,'$.attrs.source_id'),ts,id,
 json_extract(data,'$.kind'),json_extract(data,'$.attrs.edge_source'),json_extract(data,'$.attrs.action'))
 WHERE w GLOB 'svc-*' AND json_extract(data,'$.attrs.reader')='cloudflare/1';
CREATE TABLE IF NOT EXISTS service_usage(
 w TEXT PRIMARY KEY REFERENCES service_spaces(w), records INTEGER NOT NULL CHECK(records>=0),
 bytes INTEGER NOT NULL CHECK(bytes>=0)
);
CREATE TRIGGER IF NOT EXISTS service_added AFTER INSERT ON service_events BEGIN
 INSERT INTO service_usage VALUES(new.w,1,new.size)
 ON CONFLICT(w) DO UPDATE SET records=records+1, bytes=bytes+new.size;
END;
CREATE TRIGGER IF NOT EXISTS service_expired AFTER DELETE ON service_events BEGIN
 UPDATE service_usage SET records=records-1, bytes=bytes-old.size WHERE w=old.w;
END;
CREATE TABLE IF NOT EXISTS service_cases(
 w TEXT, sid TEXT NOT NULL, id TEXT, rule TEXT NOT NULL, route TEXT NOT NULL, info TEXT NOT NULL,
 PRIMARY KEY(w,id), FOREIGN KEY(w,id) REFERENCES incidents(w,id),
 FOREIGN KEY(w,sid) REFERENCES services(w,sid)
);
CREATE INDEX IF NOT EXISTS service_episodes ON service_cases(w,sid,rule,route);
CREATE INDEX IF NOT EXISTS service_episode_subject ON service_cases(w,sid,rule,route,json_extract(info,'$.subject'));
CREATE TABLE IF NOT EXISTS service_history(
 seq INTEGER PRIMARY KEY, w TEXT NOT NULL, sid TEXT NOT NULL, case_id TEXT NOT NULL, stamp TEXT NOT NULL,
 actor TEXT NOT NULL, action TEXT NOT NULL, details TEXT NOT NULL,
 FOREIGN KEY(w,sid) REFERENCES services(w,sid)
);
CREATE INDEX IF NOT EXISTS service_history_opening ON service_history(w,sid,json_extract(details,'$.event_id'))
 WHERE actor='service-rules' AND action='opened';
CREATE INDEX IF NOT EXISTS service_changes ON service_history(w,sid,seq);
CREATE INDEX IF NOT EXISTS service_history_scope ON service_history(w,sid,case_id,seq);
CREATE INDEX IF NOT EXISTS service_signal_times ON service_history(w,sid,stamp,seq)
 WHERE actor='service-rules';
CREATE TABLE IF NOT EXISTS service_actions(
 w TEXT, sid TEXT NOT NULL, id TEXT, case_id TEXT NOT NULL, operation_id TEXT NOT NULL UNIQUE,
 status TEXT NOT NULL, plan TEXT NOT NULL,
 PRIMARY KEY(w,id), FOREIGN KEY(w,sid) REFERENCES services(w,sid),
 FOREIGN KEY(w,case_id) REFERENCES service_cases(w,id)
);
CREATE INDEX IF NOT EXISTS service_action_case ON service_actions(w,sid,case_id);
CREATE UNIQUE INDEX IF NOT EXISTS service_one_open ON service_actions(w,sid)
 WHERE status IN ('pending','applying','active','rolling_back','unconfirmed');
`

const serviceRuleA = `title: Application authentication outcomes
id: 6dc0075a-5f2a-4e25-91ec-a62bf620bd11
logsource:
    product: bluesoc-service
    category: http_request
detection:
    selection:
        reader: app/1
    condition: selection
`

const serviceRuleB = `title: Application-confirmed sign-in refusals
id: 6dc0075a-5f2a-4e25-91ec-a62bf620bd11
logsource:
    product: bluesoc-service
    category: http_request
detection:
    selection:
        reader: app/1
        auth: denied
    condition: selection
`

var errServiceMode = errors.New("service journal requires its original profile, matching local evidence and configured workspaces")

func installServiceTables(tx *sql.Tx) error {
	// Older local service journals have the same partial index without
	// the event ID tie-breaker. Replace just that layout in the caller's
	// transaction. A failed installation must also restore the old index.
	const previous = `SELECT EXISTS (
		SELECT 1 FROM sqlite_schema WHERE type='index' AND tbl_name='events' AND name='service_edge_counts'
	) AND (SELECT group_concat(coalesce(name,'*'),',') FROM (
		SELECT name FROM pragma_index_info('service_edge_counts') ORDER BY seqno
	)) IS 'w,*,*,ts,*,*,*'`
	var rebuild bool
	if err := tx.QueryRow(previous).Scan(&rebuild); err != nil {
		return err
	}
	if rebuild {
		if _, err := tx.Exec("DROP INDEX service_edge_counts"); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(serviceSchema + serviceStorageSchema + filterSchema); err != nil {
		return err
	}
	if err := installServiceLinks(tx); err != nil {
		return err
	}
	return servicenotify.Install(tx)
}

func ensureServiceSpace(tx *sql.Tx, w, profile string, createOnly bool) error {
	if !serviceid.Workspace(w) {
		return errors.New("invalid service workspace ID")
	}
	if err := installServiceTables(tx); err != nil {
		return err
	}
	var source string
	err := tx.QueryRow("SELECT source FROM spaces WHERE w=?", w).Scan(&source)
	if err == nil {
		if createOnly {
			return errors.New("workspace already exists")
		}
		var stored string
		if source != serviceid.Source || tx.QueryRow("SELECT profile FROM service_spaces WHERE w=? AND version=1", w).Scan(&stored) != nil || stored != profile {
			return errServiceMode
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err = tx.Exec("INSERT INTO spaces VALUES(?,?,?,?,?)", w, serviceid.Source, serviceRuleA, serviceRuleB, encode(ingest.Summary{Issues: []ingest.Issue{}})); err != nil {
		return err
	}
	for _, text := range []string{serviceRuleA, serviceRuleB} {
		if _, err = recordRule(tx, w, text); err != nil {
			return err
		}
	}
	_, err = tx.Exec("INSERT INTO service_spaces(w,identity,profile,version) VALUES(?,?,?,1)", w, uid(), profile)
	return err
}

func serviceSpaceIDs(ctx context.Context, tx *sql.Tx) ([]string, error) {
	return readRowsContext[string](ctx, tx, "SELECT json_quote(w) FROM spaces WHERE source=? AND w GLOB 'svc-*' ORDER BY w", serviceid.Source)
}

// A stopped Team copy must never silently start without the paired grants.
func checkServiceMode(ctx context.Context, tx *sql.Tx, profile string, configured map[string]bool) error {
	spaces, err := serviceSpaceIDs(ctx, tx)
	if err != nil {
		return err
	}
	for _, w := range spaces {
		var stored string
		if !serviceid.Workspace(w) || tx.QueryRowContext(ctx, "SELECT profile FROM service_spaces WHERE w=? AND version=1", w).Scan(&stored) != nil ||
			stored != profile || profile == "team" && !configured[w] {
			return errServiceMode
		}
	}
	// Imported Lite services can reopen without a connector configuration.
	// Install additive tables only after validating every existing mode.
	if len(spaces) > 0 {
		return installServiceTables(tx)
	}
	return nil
}
