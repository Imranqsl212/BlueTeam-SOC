package app

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"bluesoc/internal/servicenotify"
	"bluesoc/internal/team"
)

func (s *Store) serviceNotifications(tx *sql.Tx, r *http.Request, w, sid string, p []string) (any, error) {
	targets := s.services.Receivers
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || r.Method != http.MethodGet && r.URL.RawQuery != "" {
		return nil, servicenotify.ErrInvalid
	}
	for key, values := range q {
		if len(values) != 1 || values[0] == "" || key != "state" && key != "before" {
			return nil, servicenotify.ErrInvalid
		}
	}
	status := func() (servicenotify.Snapshot, error) {
		result, err := servicenotify.StatusPage(tx, targets, w, sid, q.Get("state"), q.Get("before"))
		if errors.Is(err, servicenotify.ErrCursorExpired) {
			return servicenotify.Snapshot{}, stale
		}
		if err != nil {
			return result, err
		}
		manage := s.serviceCapabilities(r.Context(), w).Notify
		var ids []string
		seen := make(map[string]bool)
		for i := range result.Deliveries {
			d := &result.Deliveries[i]
			if !d.Retryable {
				continue
			}
			if !manage {
				d.Retryable = false
				continue
			}
			if s.teamDB != nil && !seen[d.CaseID] {
				ids = append(ids, d.CaseID)
				seen[d.CaseID] = true
			}
		}
		if len(ids) > 0 {
			// CurrentEpisode has checked origin, latest episode and local
			// supersession. Read the Team dispositions in a single grant-
			// protected snapshot. Retry still repeats the full case check.
			u := sessionFor(r.Context())
			if u.db != s.teamDB {
				return servicenotify.Snapshot{}, team.ErrDenied
			}
			states, err := team.ServiceDecisions(r.Context(), u.db, u.actor, w, ids)
			if err != nil {
				return servicenotify.Snapshot{}, err
			}
			for i := range result.Deliveries {
				d := &result.Deliveries[i]
				state, ok := states[d.CaseID]
				d.Retryable = d.Retryable && ok && !state.Closed
			}
		}
		return result, nil
	}
	if len(p) == 3 && r.Method == http.MethodGet {
		return status()
	}
	if len(p) != 4 || r.Method != http.MethodPost {
		return nil, sql.ErrNoRows
	}
	actor, role := serviceActor(r.Context())
	var receiver string
	var result any
	audit := "services/notifications/" + p[3] + "/" + sid
	switch p[3] {
	case "retry":
		if !s.serviceCapabilities(r.Context(), w).Notify {
			return nil, team.ErrDenied
		}
		var id string
		var attempts int
		if err := adminBody(r, map[string]any{"id": &id, "attempts": &attempts}); err != nil || attempts < 1 || len(id) != 64 {
			return nil, team.ErrInvalid
		}
		d, err := servicenotify.DeliveryByID(tx, targets, w, sid, id)
		if errors.Is(err, servicenotify.ErrCursorExpired) {
			return nil, stale
		}
		if err != nil {
			return nil, err
		}
		cid := d.CaseID
		if cid == "" || d.ID != id || d.Attempts != attempts || !d.Retryable {
			return nil, stale
		}
		if s.teamDB != nil {
			issue, err := serviceIssue(r.Context(), tx, w, sid, cid)
			if err != nil {
				return nil, err
			}
			if issue.Status == "closed" || issue.Case.Superseded {
				return nil, stale
			}
		}
		if err := servicenotify.Retry(tx, targets, w, sid, id, attempts); err != nil {
			if errors.Is(err, servicenotify.ErrNotRetryable) {
				return nil, stale
			}
			return nil, err
		}
		audit += "/" + id + "/" + strconv.Itoa(attempts)
		if err := logGateway(tx, w, sid, cid, actor, "delivery_retry", "", "", "One failed notification was returned to its original receiver queue."); err != nil {
			return nil, err
		}
	case "acknowledge":
		if role != "local" && role != "admin" && role != "analyst" && role != "approver" {
			return nil, team.ErrDenied
		}
		var id string
		if err := adminBody(r, map[string]any{"id": &id}); err != nil {
			return nil, err
		}
		if err := servicenotify.Acknowledge(tx, w, sid, id, actor); err != nil {
			return nil, err
		}
	case "preview", "configure":
		plan, err := s.notificationRoute(tx, r, w, sid, p[3] == "preview")
		if err != nil {
			return nil, err
		}
		if plan != nil {
			return plan, nil
		}
	case "test":
		if !s.serviceCapabilities(r.Context(), w).Notify {
			return nil, team.ErrDenied
		}
		if err := adminBody(r, map[string]any{"receiver": &receiver}); err != nil {
			return nil, err
		}
		id, err := servicenotify.Test(tx, targets, w, sid, receiver)
		if err != nil {
			return nil, err
		}
		result = obj{"id": id}
	default:
		return nil, sql.ErrNoRows
	}
	if err := writeAudit(tx, r, w, audit); err != nil {
		return nil, err
	}
	if result != nil {
		return result, nil
	}
	return status()
}
