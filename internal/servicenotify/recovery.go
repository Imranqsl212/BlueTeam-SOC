package servicenotify

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"bluesoc/internal/serviceid"
)

// A recovery can wait through a pause, a restart or a long outage. Once
// the original acceptance leaves history, keep only a consistency digest
// tied to this already queued recovery. It cannot qualify another delivery
// or start a manual retry. It is not a provider receipt or a signature.
func recoveryDigest(r receipt, binding string) string {
	return fingerprint("accepted-before-recovery/1", r.Workspace, r.Service, r.DeliveryID,
		r.Receiver, binding, r.CaseID, r.Rule, r.Route, r.Severity)
}

const expiredHistory = `SELECT seq FROM service_notify_outbox
    WHERE w=?1 AND sid=?2 AND status IN ('accepted','failed') AND (created_ns<?3 OR seq IN (
        SELECT seq FROM service_notify_outbox WHERE w=?1 AND sid=?2 AND status IN ('accepted','failed')
        ORDER BY seq DESC LIMIT -1 OFFSET ?4))`

const recoveryFields = `o.w,o.sid,o.id,o.receiver,o.binding,o.case_id,o.rule,o.route,o.severity`

func readRecovery(rows *sql.Rows, extra ...any) (receipt, string, error) {
	r := receipt{Kind: "recovery"}
	var binding string
	dest := []any{&r.Workspace, &r.Service, &r.DeliveryID, &r.Receiver, &binding, &r.CaseID, &r.Rule, &r.Route, &r.Severity}
	if err := rows.Scan(append(dest, extra...)...); err != nil {
		return receipt{}, "", err
	}
	return r, binding, nil
}

func prune(ctx context.Context, db *sql.DB, w, sid string, now time.Time) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = pruneTx(ctx, tx, w, sid, now); err != nil {
		return err
	}
	return tx.Commit()
}

func pruneTx(ctx context.Context, tx *sql.Tx, w, sid string, now time.Time) error {
	args := []any{w, sid, now.Add(-historyLifetime).UnixNano(), maxHistory}
	// Only an accepted incident on this exact binding may sustain an
	// already pending recovery. New recoveries still need retained history.
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT `+recoveryFields+`
        FROM service_notify_outbox prior JOIN service_notify_outbox o
          ON o.w=prior.w AND o.sid=prior.sid AND o.receiver=prior.receiver AND o.binding=prior.binding
           AND o.case_id=prior.case_id AND o.rule=prior.rule AND o.route=prior.route AND o.seq>prior.seq
        WHERE prior.seq IN (`+expiredHistory+`)
          AND prior.kind='incident' AND prior.status='accepted' AND prior.accepted_ns>0
          AND o.kind='recovery' AND o.status IN ('queued','sending','retrying')`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	type link struct{ id, proof string }
	var pending []link
	for rows.Next() {
		r, binding, err := readRecovery(rows)
		if err != nil {
			return err
		}
		if len(pending) >= maxPending || r.Workspace != w || r.Service != sid {
			return ErrInvalid
		}
		pending = append(pending, link{r.DeliveryID, recoveryDigest(r, binding)})
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if err = rows.Close(); err != nil {
		return err
	}
	for _, item := range pending {
		if _, err = tx.ExecContext(ctx, `INSERT INTO service_notify_recovery(w,sid,id,proof)
            VALUES(?,?,?,?) ON CONFLICT(w,sid,id) DO NOTHING`, w, sid, item.id, item.proof); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM service_notify_outbox WHERE seq IN (`+expiredHistory+`)`, args...)
	return err
}

// ValidateRecovery checks an offline snapshot, including pending links on
// disabled or unconfigured routes. Older databases have no link table.
func ValidateRecovery(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return ErrInvalid
	}
	var kind string
	err := db.QueryRowContext(ctx, `SELECT type FROM sqlite_schema WHERE name='service_notify_recovery'`).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if kind != "table" {
		return ErrInvalid
	}
	rows, err := db.QueryContext(ctx, `SELECT `+recoveryFields+`,p.proof,c.id IS NOT NULL,
        count(*) OVER (PARTITION BY p.w,p.sid)
        FROM service_notify_recovery p
        LEFT JOIN service_notify_outbox o ON o.w=p.w AND o.sid=p.sid AND o.id=p.id
          AND o.kind='recovery' AND o.status IN ('queued','sending','retrying')
        LEFT JOIN service_cases c ON c.w=o.w AND c.sid=o.sid AND c.id=o.case_id
          AND c.rule=o.rule AND c.route=o.route`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var proof string
		var found bool
		var n int
		r, binding, err := readRecovery(rows, &proof, &found, &n)
		if err != nil || !found || n > maxPending || !scope(r.Workspace, r.Service) || !serviceid.Valid(r.Receiver) ||
			!hexID.MatchString(binding) || proof != recoveryDigest(r, binding) {
			return ErrInvalid
		}
		m := Message{Key: r.DeliveryID, CaseID: r.CaseID, Kind: r.Kind, Rule: r.Rule, Route: r.Route, Severity: r.Severity}
		if !m.valid() {
			return ErrInvalid
		}
	}
	return rows.Err()
}
