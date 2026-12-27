package app

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"bluesoc/internal/serviceid"
)

// A change hint is not a second telemetry stream. Clients keep using the
// authorized, filtered event pages. The hint discloses no event, grant,
// database position or evidence from another service.
type serviceWatchers struct {
	active atomic.Int32
}

type serviceChange struct {
	Revision string `json:"revision"`
	From     string `json:"from"`
	To       string `json:"to"`
}

type serviceQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func serviceRevision(ctx context.Context, q serviceQuerier, w, sid string) (string, error) {
	// Insertion order matters. A late arrival may be older than every
	// timestamp in the current chart. Match the latest committed ID and
	// the latest history entry within this service only.
	var created, event string
	var sequence int64
	err := q.QueryRowContext(ctx, `SELECT s.created,
        coalesce((SELECT id FROM service_events e WHERE e.w=s.w AND e.sid=s.sid ORDER BY e.rowid DESC LIMIT 1),''),
        coalesce((SELECT seq FROM service_history h WHERE h.w=s.w AND h.sid=s.sid ORDER BY h.seq DESC LIMIT 1),0)
        FROM services s WHERE s.w=? AND s.sid=?`, w, sid).Scan(&created, &event, &sequence)
	if err != nil {
		return "", err
	}
	return hash(encode([]any{"service-changes-v1", w, sid, created, event, sequence})), nil
}

func (s *Store) serviceChanges(ctx context.Context, w, sid string, query url.Values) (serviceChange, error) {
	var out serviceChange
	if !serviceid.Workspace(w) || !serviceid.Valid(sid) {
		return out, sql.ErrNoRows
	}
	minutes, err := serviceMinutes(query)
	if err != nil {
		return out, err
	}
	for key, v := range query {
		if key != "since" && key != "minutes" || len(v) != 1 {
			return out, errServiceQuery
		}
	}
	since := query.Get("since")
	if query.Has("since") && (len(since) != 64 || strings.Trim(since, "0123456789abcdef") != "") {
		return out, errServiceQuery
	}
	if s.serviceWatches.active.Add(1) > 128 {
		s.serviceWatches.active.Add(-1)
		return out, errors.New("too many service change requests, retry after a pause")
	}
	defer s.serviceWatches.active.Add(-1)
	var ok int
	if err := s.DB.QueryRowContext(ctx, "SELECT 1 FROM spaces WHERE w=? AND source=?", w, serviceid.Source).Scan(&ok); err != nil {
		return out, err
	}
	deadline := time.Now().Add(10 * time.Second)
	poll := time.NewTicker(200 * time.Millisecond)
	defer poll.Stop()
	for {
		// QueryRowContext releases the connection before we wait. The
		// ordinary API handler rechecks the Team grant before disclosure.
		out.Revision, err = serviceRevision(ctx, s.DB, w, sid)
		if err != nil {
			return serviceChange{}, err
		}
		now := time.Now()
		if out.Revision != since || !now.Before(deadline) {
			out.From = serviceStamp(now.Add(-time.Duration(minutes) * time.Minute))
			out.To = serviceStamp(now.Add(-time.Nanosecond))
			return out, nil
		}
		select {
		case <-ctx.Done():
			return serviceChange{}, ctx.Err()
		case <-poll.C:
		}
	}
}
