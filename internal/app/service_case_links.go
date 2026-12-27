package app

import (
	"context"
	"database/sql"
	"slices"
)

type relatedCases struct {
	IDs   []string `json:"case_ids"`
	Total int      `json:"total"`
}

// Only current case references belong in this index. The separate retention
// pins keep earlier evidence even if a later assessment no longer cites it.
// Both keys are unique per workspace. The service is checked on both sides
// when reading or validating the projection.
func installServiceLinks(tx *sql.Tx) error {
	var present bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='service_case_events')").Scan(&present); err != nil || present {
		return err
	}
	// Older catalogs already have full case membership in incidents. Build
	// this derived index exactly once in the same transaction as installation.
	_, err := tx.Exec(`CREATE TABLE service_case_events(
        w TEXT NOT NULL, event_id TEXT NOT NULL, case_id TEXT NOT NULL,
        PRIMARY KEY(w,event_id,case_id),
        FOREIGN KEY(w,event_id) REFERENCES service_events(w,id),
        FOREIGN KEY(w,case_id) REFERENCES service_cases(w,id)
    ) WITHOUT ROWID;
    INSERT INTO service_case_events(w,event_id,case_id)
        SELECT c.w,j.value,c.id FROM service_cases c JOIN incidents i USING(w,id),
        json_each(i.data,'$.event_ids') j;`)
	return err
}

func updateServiceLinks(tx *sql.Tx, w, cid string, previous, current []string) error {
	if slices.Equal(previous, current) {
		return nil
	}
	if len(previous) > 0 {
		if _, err := tx.Exec(`DELETE FROM service_case_events WHERE w=? AND case_id=?
            AND event_id IN (SELECT value FROM json_each(?))`, w, cid, encode(previous)); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`INSERT INTO service_case_events(w,event_id,case_id)
        SELECT ?,value,? FROM json_each(?)`, w, cid, encode(current))
	return err
}

func checkServiceLinksSnapshot(ctx context.Context, db *sql.DB) error {
	var installed bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='service_case_events')").Scan(&installed); err != nil || !installed {
		return err
	}
	// Check every expected edge and the total. The primary key then also
	// excludes additional stale edges. Case/event scope is verified first.
	var bad bool
	err := db.QueryRowContext(ctx, `SELECT
        (SELECT count(*) FROM service_case_events) <>
        (SELECT coalesce(sum(json_array_length(i.data,'$.event_ids')),0) FROM service_cases c JOIN incidents i USING(w,id))
        OR EXISTS(
            SELECT 1 FROM service_cases c JOIN incidents i USING(w,id),json_each(i.data,'$.event_ids') j
            WHERE NOT EXISTS(SELECT 1 FROM service_case_events r WHERE r.w=c.w AND r.event_id=j.value AND r.case_id=c.id)
        )`).Scan(&bad)
	if err != nil {
		return err
	}
	if bad {
		return errServiceMode
	}
	return nil
}

func serviceRelatedCases(ctx context.Context, tx *sql.Tx, w, sid, eventID string) (*relatedCases, error) {
	keys, err := serviceCaseIndex(ctx, tx, w, []string{sid}, "all", false, eventID)
	if err != nil {
		return nil, err
	}
	sortServiceCases(keys)
	result := &relatedCases{IDs: []string{}, Total: len(keys)}
	for _, k := range keys[:min(servicePageSize, len(keys))] {
		result.IDs = append(result.IDs, k.ID)
	}
	return result, nil
}
