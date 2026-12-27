package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"time"

	"bluesoc/internal/serviceid"
	"bluesoc/internal/team"
)

// Current evidence and previously retained case versions are both protected.
// The first few versions of the service catalog predated service_evidence.
// Read the original decision, test and history references as well. Do not
// remove the tail of a source. In particular the newest events.rowid must
// remain occupied so that SSE readers will see every later append.
// Look up those few rowids directly. Without NOT INDEXED, SQLite may
// instead scan the full time index again to match them.
const protectedServiceIDs = `WITH held(id) AS (
 SELECT id FROM service_evidence WHERE w=?1 AND sid=?2
 UNION SELECT e.id FROM service_events e NOT INDEXED WHERE e.w=?1 AND e.sid=?2 AND e.rowid IN (
    SELECT max(rowid) FROM service_events WHERE w=?1 AND sid=?2 GROUP BY iid)
 UNION SELECT e.id FROM service_events e WHERE e.w=?1 AND e.sid=?2 AND e.iid IN ('example-app','example-nginx')
 UNION SELECT j.value FROM service_cases sc JOIN incidents c USING(w,id),json_each(c.data,'$.event_ids') j
    WHERE sc.w=?1 AND sc.sid=?2
 UNION SELECT json_extract(h.details,'$.event_id') FROM service_history h
    WHERE h.w=?1 AND h.sid=?2 AND json_type(h.details,'$.event_id')='text'
 UNION SELECT json_extract(v.value,'$.id') FROM tests t,json_each(t.events) v WHERE t.w=?1
 UNION SELECT j.value FROM history h,json_tree(h.data) j WHERE h.w=?1 AND j.type='text' AND j.value GLOB '*:svc-*'
 UNION SELECT j.value FROM assistance a,json_tree(a.data) j WHERE a.w=?1 AND j.type='text' AND j.value GLOB '*:svc-*'
 UNION SELECT j.value FROM runs r,json_tree(r.data) j WHERE r.w=?1 AND j.type='text' AND j.value GLOB '*:svc-*'
 UNION SELECT e.id FROM service_actions a JOIN service_events e ON e.w=a.w AND e.sid=a.sid
    WHERE a.w=?1 AND a.sid=?2 AND e.iid='nginx' AND (
      (e.ts>=json_extract(a.plan,'$.forecast.from') AND e.ts<json_extract(a.plan,'$.forecast.to')) OR
      (e.ts>=json_extract(a.plan,'$.effect.before.from') AND e.ts<json_extract(a.plan,'$.effect.after.to')))
) `

type expiryPlan struct {
	records, size, protected, count, eligibleBytes int
	oldest, digest                                 string
	batch                                          []string
}

func reviewExpiry(ctx context.Context, tx *sql.Tx, w, sid, cutoff string, full bool) (expiryPlan, error) {
	var out expiryPlan
	// The status view is aggregate-only. The destructive route hashes every
	// eligible ID, time, size and content digest in a stable order, while
	// materializing at most one batch in memory.
	if !full || cutoff == "" {
		err := tx.QueryRowContext(ctx, protectedServiceIDs+`
            SELECT count(*),coalesce(sum(i.size),0),coalesce(min(i.received),''),count(h.id),
            coalesce(sum(CASE WHEN h.id IS NULL AND i.received<?3 THEN 1 ELSE 0 END),0)
            FROM service_events i LEFT JOIN held h ON h.id=i.id WHERE i.w=?1 AND i.sid=?2`,
			w, sid, cutoff).Scan(&out.records, &out.size, &out.oldest, &out.protected, &out.count)
		if err == nil && full {
			out.digest = hash(encode([]any{"service-expiry-off-v1", w, sid}))
		}
		return out, err
	}
	var err error
	rows, err := tx.QueryContext(ctx, protectedServiceIDs+`
        SELECT i.id,i.received,i.size,h.id IS NOT NULL,
            CASE WHEN h.id IS NULL AND i.received<?3 THEN (SELECT hash FROM events WHERE w=i.w AND id=i.id) ELSE '' END
        FROM service_events i LEFT JOIN held h ON h.id=i.id
        WHERE i.w=?1 AND i.sid=?2 ORDER BY i.received,i.id`, w, sid, cutoff)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	digest := sha256.New()
	fmt.Fprintln(digest, "service-expiry-v1", w, sid, cutoff)
	for rows.Next() {
		var id, stamp, content string
		var size int
		var held bool
		if err = rows.Scan(&id, &stamp, &size, &held, &content); err != nil {
			return out, err
		}
		if held {
			out.protected++
			continue
		}
		if stamp >= cutoff {
			continue
		}
		if len(content) != 64 || size < 1 {
			return out, errServiceMode
		}
		if _, err = time.Parse(eventTimeLayout, stamp); err != nil {
			return out, errServiceMode
		}
		fmt.Fprintln(digest, id, content, stamp, size)
		out.count++
		out.eligibleBytes += size
		if len(out.batch) < expiryBatch {
			out.batch = append(out.batch, id)
		}
	}
	out.digest = hex.EncodeToString(digest.Sum(nil))
	return out, rows.Err()
}

// Only the worker uses this query. The decision to keep a receipt horizon
// has already been confirmed. Select at most one batch per transaction and
// re-evaluate all pins, including cases created since the last pass.
func dueExpiry(ctx context.Context, tx *sql.Tx, w, sid, cutoff string) (expiryPlan, error) {
	var plan expiryPlan
	var err error
	plan.batch, err = readRowsContext[string](ctx, tx, protectedServiceIDs+`
        SELECT json_quote(i.id) FROM service_events i LEFT JOIN held h ON h.id=i.id
        WHERE i.w=?1 AND i.sid=?2 AND i.received<?3 AND h.id IS NULL
        ORDER BY i.received,i.id LIMIT ?4`, w, sid, cutoff, expiryBatch)
	return plan, err
}

func (s *Store) expireServiceBatch(ctx context.Context, tx *sql.Tx, st serviceStorage, plan expiryPlan, at time.Time) error {
	w, sid := st.Workspace, st.Service
	if !s.expiryAuthorized(st) || !serviceid.Workspace(w) || !serviceid.Valid(sid) || st.Hours <= 0 ||
		!validRetentionHours(st.Hours) || len(plan.batch) > expiryBatch || len(st.revision) != 64 {
		return team.ErrDenied
	}
	if s.serviceDisk() != "ok" || st.WorkspaceExpired >= expiryReceiptLimit {
		return errServiceCapacity
	}
	ids := plan.batch[:min(len(plan.batch), expiryReceiptLimit-st.WorkspaceExpired)]
	if len(ids) > 0 {
		if err := purgeServiceRows(ctx, tx, w, sid, ids, expireBefore(at, st.Hours)); err != nil {
			return err
		}
		if err := logGateway(tx, w, sid, "", "retention", "records_expired", "", "",
			fmt.Sprintf("Expired %d unpinned observations after %d hours. Kept replay fingerprints.", len(ids), st.Hours)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO audit(stamp,w,actor,action) VALUES(?,?,?,?)", now(), w, "retention",
			fmt.Sprintf("services/storage/expired/%s/%d", sid, len(ids))); err != nil {
			return err
		}
	}
	if !s.expiryAuthorized(st) {
		return team.ErrDenied
	}
	result, err := tx.ExecContext(ctx, `UPDATE service_retention SET swept=?,paused='' WHERE w=? AND sid=? AND hours=? AND revision=?
        AND EXISTS(SELECT 1 FROM service_spaces WHERE w=? AND profile='lite')`, serviceStamp(at), w, sid, st.Hours, st.revision, w)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return stale
	}
	return nil
}

func purgeServiceRows(ctx context.Context, tx *sql.Tx, w, sid string, ids []string, cutoff string) error {
	keys := encode(ids)
	type receipt struct{ id, content string }
	// Fail closed if even one copy is missing or has changed. Store only
	// digests outside the original tables. Input checkpoints are immutable.
	rows, err := tx.QueryContext(ctx, `SELECT i.id,i.received,e.hash,o.raw,i.size
        FROM json_each(?) j JOIN service_events i ON i.w=? AND i.sid=? AND i.id=j.value
        JOIN events e ON e.w=i.w AND e.id=i.id JOIN originals o ON o.w=e.w AND o.id=e.id
        WHERE json_extract(e.data,'$.workspace')=i.w AND json_extract(e.data,'$.host')=i.sid
         AND json_extract(e.data,'$.id')=i.id AND json_extract(e.data,'$.hash')=e.hash
         AND json_extract(e.data,'$.source')=? ORDER BY j.key`, keys, w, sid, serviceid.Source)
	if err != nil {
		return err
	}
	defer rows.Close()
	batch := make([]receipt, 0, len(ids))
	for rows.Next() {
		var r receipt
		var stamp string
		var raw []byte
		var size int
		if err = rows.Scan(&r.id, &stamp, &r.content, &raw, &size); err != nil {
			return err
		}
		if _, err = time.Parse(eventTimeLayout, stamp); err != nil || stamp >= cutoff || size != len(raw) ||
			hash(string(raw)) != r.content || len(batch) >= len(ids) || ids[len(batch)] != r.id {
			return errServiceMode
		}
		batch = append(batch, r)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if len(batch) != len(ids) {
		return errServiceMode
	}
	for _, r := range batch {
		if err = retainDigest(tx, w, sid, r.id, r.content); err != nil {
			return err
		}
	}
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`DELETE FROM service_events WHERE w=?1 AND id IN (SELECT value FROM json_each(?2)) AND sid=?3`, []any{w, keys, sid}},
		{`DELETE FROM originals WHERE w=?1 AND id IN (SELECT value FROM json_each(?2))`, []any{w, keys}},
		{`DELETE FROM events WHERE w=?1 AND id IN (SELECT value FROM json_each(?2))`, []any{w, keys}},
	} {
		result, err := tx.ExecContext(ctx, stmt.sql, stmt.args...)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != int64(len(ids)) {
			return errServiceMode
		}
	}
	return nil
}
