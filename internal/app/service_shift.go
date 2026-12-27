package app

import (
	"context"
	"database/sql"
	"net/url"
	"time"

	"bluesoc/internal/serviceid"
)

// Shift reports use service aliases only. Never serialize a catalog, case,
// gateway proposal, notification target or grant in place of a report row.
type shiftReport struct {
	Workspace   string     `json:"workspace"`
	Environment string     `json:"environment"`
	Generated   string     `json:"generated_at"`
	From        string     `json:"from"`
	To          string     `json:"to"`
	Services    []shiftRow `json:"services"`
}

type shiftRow struct {
	Service     string         `json:"service"`
	Environment string         `json:"environment"`
	OwnerSet    bool           `json:"owner_set"`
	Readers     int            `json:"live_readers"`
	Responding  int            `json:"responding_readers"`
	Readiness   string         `json:"readiness"`
	Checked     string         `json:"checked_at"`
	Cases       shiftQueue     `json:"cases"`
	Training    shiftQueue     `json:"training"`
	Latest      *shiftProposal `json:"latest,omitempty"`
}

type shiftProposal struct {
	CaseID   string `json:"case_id"`
	Status   string `json:"status"`
	Created  string `json:"created_at"`
	Training bool   `json:"training"`
}

type shiftQueue struct {
	Open           int    `json:"open"`
	High           int    `json:"high"`
	Unassigned     int    `json:"unassigned"`
	First          string `json:"first_case_id,omitempty"`
	Pending        int    `json:"pending"`
	Failed         int    `json:"failed"`
	Unacknowledged int    `json:"unacknowledged"`
	Opened         int    `json:"opened"`
	Corrected      int    `json:"corrected"`
	Recovered      int    `json:"recovered"`
}

func (row *shiftRow) queue(training bool) *shiftQueue {
	if training {
		return &row.Training
	}
	return &row.Cases
}

func (s *Store) serviceShift(ctx context.Context, tx *sql.Tx, w string, q url.Values, at time.Time) (shiftReport, error) {
	var out shiftReport
	for k, v := range q {
		if len(v) != 1 || k != "minutes" && k != "environment" {
			return out, errServiceQuery
		}
	}
	env := q.Get("environment")
	minutes, err := serviceMinutes(q)
	if err != nil || q.Has("environment") && !serviceid.Valid(env) {
		return out, errServiceQuery
	}
	from := at.Add(-time.Duration(minutes) * time.Minute)
	out = shiftReport{Workspace: w, Environment: env, Generated: serviceStamp(at), From: serviceStamp(from),
		To: serviceStamp(at.Add(-time.Nanosecond)), Services: []shiftRow{}}
	ids, err := readRowsContext[string](ctx, tx, `SELECT json_quote(sid) FROM services WHERE w=?
        AND (?='' OR json_extract(definition,'$.environment')=?) ORDER BY sid`, w, env, env)
	if err != nil || len(ids) == 0 {
		return out, err
	}
	if len(ids) > 64 {
		return out, errServiceMode
	}
	out.Services = make([]shiftRow, len(ids))
	index := make(map[string]*shiftRow, len(ids))
	for i, sid := range ids {
		item, err := s.serviceItemBase(ctx, tx, w, sid)
		if err != nil {
			return out, err
		}
		row := &out.Services[i]
		index[sid] = row
		row.Service, row.Environment, row.OwnerSet = item.ID, item.Environment, item.Owner != ""
		if a := item.Availability; a != nil {
			row.Readiness, row.Checked = a.Status, a.Checked
		}
		for _, src := range item.Sources {
			if src.Mode != "live" || src.Format == "availability" || src.Status == "revoked" {
				continue
			}
			row.Readers++
			if src.Status == "healthy" || src.Status == "quiet" {
				row.Responding++
			}
		}
		if err := row.shiftActivity(ctx, tx, w, out.From, out.Generated); err != nil {
			return out, err
		}
	}
	// Use the current Team decision version for both assignment and closure.
	// A local snapshot is insufficient once an analyst has edited a case.
	keys, err := serviceCaseIndex(ctx, tx, w, ids, "all", true, "")
	if err != nil {
		return out, err
	}
	sortServiceCases(keys)
	for _, k := range keys {
		if !k.Open {
			continue
		}
		row := index[k.service]
		if row == nil || !oneCase(k.ID) {
			return out, errServiceMode
		}
		q := row.queue(k.Training)
		if q.Open == 0 {
			q.First = k.ID
		}
		q.Open++
		if k.Severity == "high" {
			q.High++
		}
		if !k.assigned {
			q.Unassigned++
		}
	}
	return out, nil
}

// Only signal transitions use the selected time window. An older unread
// alert, an unassigned case or a recorded proposal still matters at handoff.
// Aggregate before any presentation limits. A sample of the last 100
// messages can miss a blocked delivery entirely.
func (row *shiftRow) shiftActivity(ctx context.Context, tx *sql.Tx, w, from, until string) error {
	rows, err := tx.QueryContext(ctx, `WITH activity AS (
        SELECT case_id, action AS kind FROM service_history
          WHERE w=?1 AND sid=?2 AND actor='service-rules' AND stamp>=?3 AND stamp<?4
            AND action IN ('opened','corrected','recovered')
        UNION ALL
        SELECT case_id,status FROM service_notify_outbox
          WHERE w=?1 AND sid=?2 AND kind IN ('incident','recovery') AND ack_ns=0
    )
    SELECT coalesce(json_extract(c.info,'$.example'),0) AS training,
        count(*) FILTER(WHERE a.kind='opened'),count(*) FILTER(WHERE a.kind='corrected'),
        count(*) FILTER(WHERE a.kind='recovered'),
        count(*) FILTER(WHERE a.kind IN ('queued','sending','retrying')),
        count(*) FILTER(WHERE a.kind='failed'), count(*) FILTER(WHERE a.kind='accepted')
    FROM activity a JOIN service_cases c ON c.w=?1 AND c.sid=?2 AND c.id=a.case_id
    GROUP BY training`, w, row.Service, from, until)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var training bool
		var q shiftQueue
		if err := rows.Scan(&training, &q.Opened, &q.Corrected, &q.Recovered, &q.Pending, &q.Failed, &q.Unacknowledged); err != nil {
			return err
		}
		*row.queue(training) = q
	}
	if err := rows.Err(); err != nil {
		return err
	}
	a, err := readAction(tx, w, row.Service, "", "")
	if err != nil || a == nil {
		return err
	}
	p := a.Proposal
	latest := &shiftProposal{CaseID: p.CaseID, Status: p.Status, Created: p.Created}
	err = tx.QueryRowContext(ctx, `SELECT coalesce(json_extract(info,'$.example'),0)
        FROM service_cases WHERE w=? AND sid=? AND id=?`, w, row.Service, p.CaseID).Scan(&latest.Training)
	if err != nil {
		return err
	}
	row.Latest = latest
	return nil
}
