package servicenotify

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"bluesoc/internal/serviceid"
)

const maxManualCycles = 3

var ErrNotRetryable = errors.New("notification is no longer eligible for retry")

type queryRower interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Match the latest episode exactly as the service reconciler does. In Team
// mode the handler additionally verifies the current analyst disposition in
// the authoritative store. Only the local projection is available here.
const currentEpisodeSQL = `SELECT EXISTS(
        SELECT 1 FROM service_notify_outbox o
        JOIN service_notify_routes r ON r.w=o.w AND r.sid=o.sid AND r.receiver=o.receiver
             AND r.binding=o.binding AND r.enabled=1
        JOIN service_cases c ON c.w=o.w AND c.sid=o.sid AND c.id=o.case_id AND c.rule=o.rule AND c.route=o.route
        JOIN incidents i ON i.w=c.w AND i.id=c.id
        WHERE o.w=? AND o.sid=? AND o.id=? AND o.binding=? AND o.created_ns>=?
          AND json_extract(i.data,'$.workspace')=o.w AND json_extract(i.data,'$.host')=o.sid
          AND json_extract(i.data,'$.id')=o.case_id AND json_extract(i.data,'$.source')=?
          AND json_extract(i.data,'$.disposition') IN ('open','investigating','escalated')
          AND coalesce(json_extract(i.data,'$.superseded'),0)=0
          AND json_extract(c.info,'$.severity')=o.severity
          AND c.rowid=(SELECT e.rowid FROM service_cases e
             WHERE e.w=c.w AND e.sid=c.sid AND e.rule=c.rule AND e.route=c.route
             AND json_extract(e.info,'$.subject')=json_extract(c.info,'$.subject')
             ORDER BY e.rowid DESC LIMIT 1)
          AND NOT EXISTS(SELECT 1 FROM service_notify_outbox later
             WHERE later.w=o.w AND later.sid=o.sid AND later.receiver=o.receiver AND later.binding=o.binding
             AND later.case_id=o.case_id AND later.seq>o.seq)
          AND (
            (o.kind='incident' AND json_extract(c.info,'$.status')='open'
             AND (o.severity='high' OR r.minimum='low' OR (o.severity='medium' AND r.minimum='medium')))
            OR
            (o.kind='recovery' AND json_extract(c.info,'$.status')='recovered'
             AND (EXISTS(SELECT 1 FROM service_notify_outbox prior
                WHERE prior.w=o.w AND prior.sid=o.sid AND prior.receiver=o.receiver AND prior.binding=o.binding
                  AND prior.case_id=o.case_id AND prior.kind='incident' AND prior.seq<o.seq
                  AND prior.rule=o.rule AND prior.route=o.route
                  AND prior.status='accepted' AND prior.accepted_ns>0 AND prior.created_ns>=?)
                OR (o.status='sending' AND EXISTS(SELECT 1 FROM service_notify_recovery link
                    WHERE link.w=o.w AND link.sid=o.sid AND link.id=o.id))))
          )
    )`

func episodeArgs(w, sid, id, binding string, now time.Time) []any {
	cutoff := now.Add(-historyLifetime).UnixNano()
	return []any{w, sid, id, binding, cutoff, serviceid.Source, cutoff}
}

func currentEpisode(ctx context.Context, db queryRower, w, sid, id, binding string, now time.Time) (bool, error) {
	var current bool
	err := db.QueryRowContext(ctx, currentEpisodeSQL, episodeArgs(w, sid, id, binding, now)...).Scan(&current)
	return current, err
}

func retryCandidate(count, attempts, base int, reason string) bool {
	if count >= maxManualCycles || attempts-base < maxAttempts {
		return false
	}
	switch reason {
	case "receiver_busy", "receiver_unavailable", "receiver_storage_unavailable", "delivery_unconfirmed":
		return true
	}
	return false
}

// All decisions are repeated in the transaction that performs the update.
// A displayed button is only a snapshot. The attempt counter prevents an
// older tab from starting a second cycle after another one has finished.
func canRetry(tx *sql.Tx, targets []Target, w, sid, id string, attempts int, now time.Time) (bool, error) {
	var receiver, binding, reason string
	var count, base int
	err := tx.QueryRow(`SELECT o.receiver,o.binding,o.reason,coalesce(m.retry_count,0),coalesce(m.base_attempts,0)
        FROM service_notify_outbox o LEFT JOIN service_notify_retries m
          ON m.w=o.w AND m.sid=o.sid AND m.id=o.id
        WHERE o.w=? AND o.sid=? AND o.id=? AND o.attempts=? AND o.status='failed' AND o.kind!='test'`,
		w, sid, id, attempts).Scan(&receiver, &binding, &reason, &count, &base)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !retryCandidate(count, attempts, base, reason) {
		return false, nil
	}
	target, err := find(targets, w, sid, receiver)
	if err != nil || target.binding() != binding {
		return false, nil
	}
	return currentEpisode(context.Background(), tx, w, sid, id, binding, now)
}

// Retry starts one more bounded cycle on the existing delivery. It never
// enqueues a partner or changes the original receipt, ID or cumulative count.
// As with Enqueue, the caller must roll back the transaction on any error.
func Retry(tx *sql.Tx, targets []Target, w, sid, id string, attempts int) error {
	if !scope(w, sid) || !hexID.MatchString(id) || attempts < 0 || validate(targets) != nil {
		return ErrInvalid
	}
	now := time.Now()
	ok, err := canRetry(tx, targets, w, sid, id, attempts, now)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotRetryable
	}
	result, err := tx.Exec(`UPDATE service_notify_outbox SET status='queued',next_ns=?,reason='',lease=''
        WHERE w=? AND sid=? AND id=? AND status='failed' AND attempts=?
        AND (SELECT count(*) FROM service_notify_outbox WHERE w=? AND sid=?
          AND status IN ('queued','sending','retrying'))<?`,
		now.UnixNano(), w, sid, id, attempts, w, sid, maxPending)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrNotRetryable
	}
	_, err = tx.Exec(`INSERT INTO service_notify_retries(w,sid,id,retry_count,base_attempts,requested_ns)
        VALUES(?,?,?,1,?,?) ON CONFLICT(w,sid,id) DO UPDATE SET
        retry_count=retry_count+1,base_attempts=excluded.base_attempts,requested_ns=excluded.requested_ns`,
		w, sid, id, attempts, now.UnixNano())
	return err
}
