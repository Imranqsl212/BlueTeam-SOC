package servicenotify

import (
	"context"
	"database/sql"
	"time"
)

// ReportReceipt is deliberately independent of Delivery. A report can
// include acceptance and human acknowledgement without exporting a retry
// reference, endpoint, recipient, request payload or binding.
type ReportReceipt struct {
	CaseID       string `json:"case_id"`
	Kind         string `json:"kind"`
	Status       string `json:"status"`
	Attempts     int    `json:"attempts"`
	Created      string `json:"created_at"`
	Accepted     string `json:"accepted_at"`
	Acknowledged string `json:"acknowledged_at"`
	Actor        string `json:"acknowledged_by"`
}

// Report filters before pagination. A case report covers retained history
// for that case. An owner report covers creations in [from, until).
// Neither channel tests nor unrelated cases should hide older receipts.
func Report(ctx context.Context, tx *sql.Tx, w, sid, incidentID string, from, until time.Time) ([]ReportReceipt, int, error) {
	if !scope(w, sid) || incidentID != "" && !caseID.MatchString(incidentID) || !from.Before(until) {
		return nil, 0, ErrInvalid
	}
	query := `SELECT case_id,kind,status,attempts,created_ns,accepted_ns,ack_ns,ack_by,count(*) OVER()
        FROM service_notify_outbox WHERE w=? AND sid=? AND kind IN ('incident','recovery')`
	args := []any{w, sid}
	if incidentID != "" {
		query += " AND case_id=?"
		args = append(args, incidentID)
	} else {
		query += " AND created_ns>=? AND created_ns<?"
		args = append(args, from.UnixNano(), until.UnixNano())
	}
	rows, err := tx.QueryContext(ctx, query+" ORDER BY seq DESC LIMIT ?", append(args, deliveryPageSize)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	records := []ReportReceipt{}
	var total int
	for rows.Next() {
		var r ReportReceipt
		var created, accepted, ack int64
		if err = rows.Scan(&r.CaseID, &r.Kind, &r.Status, &r.Attempts, &created, &accepted, &ack, &r.Actor, &total); err != nil {
			return nil, 0, err
		}
		if !caseID.MatchString(r.CaseID) || created <= 0 {
			return nil, 0, ErrInvalid
		}
		r.Created, r.Accepted, r.Acknowledged = stamp(created), stamp(accepted), stamp(ack)
		records = append(records, r)
	}
	if err = rows.Err(); err != nil {
		return nil, 0, err
	}
	return records, total, nil
}
