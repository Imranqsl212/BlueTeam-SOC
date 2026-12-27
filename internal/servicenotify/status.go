package servicenotify

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

const deliveryPageSize = 100

var ErrCursorExpired = errors.New("notification is no longer in this service history")

func stamp(ns int64) string {
	if ns == 0 {
		return ""
	}
	return time.Unix(0, ns).UTC().Format(time.RFC3339Nano)
}

const (
	pendingRows     = `status IN ('queued','sending','retrying')`
	pausedRows      = `status IN ('queued','retrying') AND shown_reason='paused'`
	unavailableRows = `status IN ('queued','retrying') AND shown_reason IN ('receiver_unavailable','receiver_busy','receiver_storage_unavailable')`
)

// Keep all filter expressions fixed. No request data enters the SQL text.
func viewFilter(state string) (string, error) {
	switch state {
	case "", "all":
		return "1", nil
	case "pending":
		return pendingRows, nil
	case "paused":
		return pausedRows, nil
	case "unavailable":
		return unavailableRows, nil
	case "failed":
		return "status='failed'", nil
	case "accepted":
		return "status='accepted'", nil
	default:
		return "", ErrInvalid
	}
}

// The binding digest includes scope, receiver and local port. Missing or
// reassigned targets cannot claim a future attempt. An active send may still
// complete after a pause. Channel checks do not require enabled routing.
func historyView(targets []Target, w, sid string) (string, []any) {
	bindings := make([]any, 0, len(targets)+2)
	for _, target := range targets {
		if target.Workspace == w && target.Service == sid {
			bindings = append(bindings, target.binding())
		}
	}
	missing := "1"
	if len(bindings) > 0 {
		missing = "o.binding NOT IN (" + strings.TrimSuffix(strings.Repeat("?,", len(bindings)), ",") + ")"
	}
	return `WITH history AS (
    SELECT o.*,coalesce(m.retry_count,0) AS retry_count,coalesce(m.base_attempts,0) AS base_attempts,
      coalesce(m.requested_ns,o.created_ns) AS since_ns,
      CASE WHEN o.status NOT IN ('queued','retrying') THEN ''
           WHEN ` + missing + ` THEN 'receiver_unavailable'
           WHEN o.kind!='test' AND coalesce(r.enabled,0)=0 THEN 'paused'
           ELSE '' END AS held
    FROM service_notify_outbox o
    LEFT JOIN service_notify_retries m ON m.w=o.w AND m.sid=o.sid AND m.id=o.id
    LEFT JOIN service_notify_routes r ON r.w=o.w AND r.sid=o.sid AND r.receiver=o.receiver AND r.binding=o.binding
    WHERE o.w=? AND o.sid=?
  ), presented AS (
    SELECT *,CASE WHEN held='' THEN reason ELSE held END AS shown_reason FROM history
  ) `, append(bindings, w, sid)
}

// Status preserves the original unfiltered, newest-first view.
func Status(tx *sql.Tx, targets []Target, w, sid string) (Snapshot, error) {
	return StatusPage(tx, targets, w, sid, "", "")
}

// StatusPage returns at most 100 deliveries before the supplied receipt.
// The cursor is scoped to this service, including when the receipt changed
// status between reads. Counters span the retained history on every page.
func StatusPage(tx *sql.Tx, targets []Target, w, sid, state, before string) (Snapshot, error) {
	return readWindow(tx, targets, w, sid, state, before, "")
}

// DeliveryByID lets an authorized handler recheck an older delivery without
// requiring it to appear on the first unfiltered page.
func DeliveryByID(tx *sql.Tx, targets []Target, w, sid, id string) (Delivery, error) {
	if !hexID.MatchString(id) {
		return Delivery{}, ErrInvalid
	}
	s, err := readWindow(tx, targets, w, sid, "", "", id)
	if err != nil {
		return Delivery{}, err
	}
	if len(s.Deliveries) != 1 {
		return Delivery{}, ErrCursorExpired
	}
	return s.Deliveries[0], nil
}

func readWindow(tx *sql.Tx, targets []Target, w, sid, state, before, only string) (Snapshot, error) {
	filter, err := viewFilter(state)
	if err != nil || before != "" && !hexID.MatchString(before) {
		return Snapshot{}, ErrInvalid
	}
	rr, err := routes(tx, targets, w, sid)
	if err != nil {
		return Snapshot{}, err
	}
	snap := Snapshot{Routes: rr, Deliveries: []Delivery{}}
	view, args := historyView(targets, w, sid)
	var oldest int64
	now := time.Now()
	err = tx.QueryRow(view+`SELECT count(*),count(*) FILTER(WHERE `+filter+`),
        count(*) FILTER(WHERE `+pendingRows+`),count(*) FILTER(WHERE `+pausedRows+`),
        count(*) FILTER(WHERE `+unavailableRows+`),count(*) FILTER(WHERE status='accepted'),
        count(*) FILTER(WHERE status='failed'),coalesce(min(since_ns) FILTER(WHERE `+pendingRows+`),0),
        coalesce((SELECT dropped FROM service_notify_stats WHERE w=? AND sid=?),0)
        FROM presented`, append(args, w, sid)...).Scan(&snap.Total, &snap.Matching, &snap.Pending, &snap.Paused,
		&snap.Unavailable, &snap.Accepted, &snap.Failed, &oldest, &snap.Dropped)
	if err != nil {
		return Snapshot{}, err
	}
	if oldest > 0 {
		snap.OldestPendingAt = stamp(oldest)
		snap.OldestPendingSeconds = max(0, int64(now.Sub(time.Unix(0, oldest))/time.Second))
	}
	if before != "" {
		var seq int64
		err = tx.QueryRow(`SELECT seq FROM service_notify_outbox WHERE w=? AND sid=? AND id=?`, w, sid, before).Scan(&seq)
		if errors.Is(err, sql.ErrNoRows) {
			return Snapshot{}, ErrCursorExpired
		}
		if err != nil {
			return Snapshot{}, err
		}
		filter += " AND seq<?"
		args = append(args, seq)
	}
	if only != "" {
		filter += " AND id=?"
		args = append(args, only)
	}
	rows, err := tx.Query(view+`SELECT id,receiver,kind,case_id,rule,route,severity,status,attempts,shown_reason,created_ns,
        CASE WHEN held='' THEN next_ns ELSE 0 END,accepted_ns,ack_ns,ack_by,retry_count,base_attempts
        FROM presented WHERE `+filter+` ORDER BY seq DESC LIMIT ?`, append(args, deliveryPageSize+1)...)
	if err != nil {
		return Snapshot{}, err
	}
	defer rows.Close()
	var candidates []int
	for rows.Next() {
		var d Delivery
		var base int
		var created, next, accepted, ack int64
		if err := rows.Scan(&d.ID, &d.Receiver, &d.Kind, &d.CaseID, &d.Rule, &d.Route, &d.Severity, &d.Status, &d.Attempts, &d.Reason,
			&created, &next, &accepted, &ack, &d.AcknowledgedBy, &d.RetryCount, &base); err != nil {
			return Snapshot{}, err
		}
		if len(snap.Deliveries) == deliveryPageSize {
			snap.NextBefore = snap.Deliveries[deliveryPageSize-1].ID
			continue
		}
		d.CreatedAt, d.NextAt, d.AcceptedAt, d.AcknowledgedAt = stamp(created), stamp(next), stamp(accepted), stamp(ack)
		if snap.Pending < maxPending && d.Status == "failed" && d.Kind != "test" && retryCandidate(d.RetryCount, d.Attempts, base, d.Reason) {
			candidates = append(candidates, len(snap.Deliveries))
		}
		snap.Deliveries = append(snap.Deliveries, d)
	}
	if err := rows.Err(); err != nil {
		return Snapshot{}, err
	}
	snap.Visible = len(snap.Deliveries)
	if len(candidates) > 0 {
		// Reuse the episode check for an entire page. The current target digest
		// is matched to the original binding in SQL, just as in the write path.
		bindings := make(map[string]string, len(targets))
		for _, t := range targets {
			if t.Workspace == w && t.Service == sid {
				bindings[t.ID] = t.binding()
			}
		}
		check, err := tx.Prepare(currentEpisodeSQL)
		if err != nil {
			return Snapshot{}, err
		}
		defer check.Close()
		for _, i := range candidates {
			d := &snap.Deliveries[i]
			if binding := bindings[d.Receiver]; binding != "" {
				err = check.QueryRow(episodeArgs(w, sid, d.ID, binding, now)...).Scan(&d.Retryable)
				if err != nil {
					return Snapshot{}, err
				}
			}
		}
	}
	return snap, nil
}

// Acknowledge is a human action, separate from the receiver's HTTP 2xx.
func Acknowledge(tx *sql.Tx, w, sid, deliveryID, actor string) error {
	if !scope(w, sid) || !hexID.MatchString(deliveryID) || !actorPattern.MatchString(actor) {
		return ErrInvalid
	}
	result, err := tx.Exec(`UPDATE service_notify_outbox SET ack_ns=?,ack_by=?
        WHERE w=? AND sid=? AND id=? AND status='accepted' AND ack_ns=0`,
		time.Now().UnixNano(), actor, w, sid, deliveryID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 1 {
		return err
	}
	var owner string
	err = tx.QueryRow(`SELECT ack_by FROM service_notify_outbox
        WHERE w=? AND sid=? AND id=? AND status='accepted'`, w, sid, deliveryID).Scan(&owner)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if owner != actor {
		return ErrConflict
	}
	return nil
}
