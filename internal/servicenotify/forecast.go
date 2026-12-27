package servicenotify

import (
	"database/sql"
	"errors"
)

// QueueForecast separates the selected recipient's outstanding case notices
// from the service-wide capacity used by all recipients, including tests.
// Binding is for a server-side comparison across preview and confirmation.
type QueueForecast struct {
	Route    Route  `json:"route"`
	Waiting  int    `json:"waiting"`
	Sending  int    `json:"sending"`
	Pending  int    `json:"pending"`
	Capacity int    `json:"capacity"`
	Binding  string `json:"-"`
}

func readRoute(tx *sql.Tx, target Target) (Route, error) {
	route := Route{Receiver: target.ID, Channel: target.Channel, MinSeverity: "high"}
	err := tx.QueryRow(`SELECT minimum,enabled FROM service_notify_routes
        WHERE w=? AND sid=? AND receiver=? AND binding=?`, target.Workspace, target.Service,
		target.ID, target.binding()).Scan(&route.MinSeverity, &route.Enabled)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Route{}, err
	}
	return route, nil
}

// Forecast reads the current operator binding and queue in one caller-owned
// transaction. A renamed or removed target cannot select an old delivery.
func Forecast(tx *sql.Tx, targets []Target, w, sid, receiver string) (QueueForecast, error) {
	t, err := find(targets, w, sid, receiver)
	if err != nil || tx == nil {
		return QueueForecast{}, ErrInvalid
	}
	r, err := readRoute(tx, t)
	if err != nil {
		return QueueForecast{}, err
	}
	q := QueueForecast{Route: r, Capacity: maxPending, Binding: t.binding()}
	err = tx.QueryRow(`SELECT count(*),
        count(CASE WHEN receiver=?3 AND binding=?4 AND kind IN ('incident','recovery')
            AND status IN ('queued','retrying') THEN 1 END),
        count(CASE WHEN receiver=?3 AND binding=?4 AND kind IN ('incident','recovery')
            AND status='sending' THEN 1 END)
        FROM service_notify_outbox WHERE w=?1 AND sid=?2 AND status IN ('queued','retrying','sending')`,
		w, sid, receiver, q.Binding).Scan(&q.Pending, &q.Waiting, &q.Sending)
	if err != nil {
		return QueueForecast{}, err
	}
	return q, nil
}

// Matches applies the same filter as Enqueue to a proposed or current route.
// An incident may be hypothetical. A recovery always refers to a real case
// with a prior notification on this exact binding. No history is replayed and
// no capacity, duplicate suppression or future channel success is assumed.
func Matches(tx *sql.Tx, targets []Target, w, sid string, route Route, kind, severity, id string) (bool, error) {
	t, err := find(targets, w, sid, route.Receiver)
	if err != nil || tx == nil || route.Channel != "" && route.Channel != t.Channel ||
		level(route.MinSeverity) == 0 || level(severity) == 0 || kind != "incident" && kind != "recovery" ||
		(id != "" || kind == "recovery") && !caseID.MatchString(id) {
		return false, ErrInvalid
	}
	return matchesRoute(tx, t, route, kind, severity, id)
}

func matchesRoute(tx *sql.Tx, target Target, route Route, kind, severity, id string) (bool, error) {
	if !route.Enabled {
		return false, nil
	}
	if kind == "incident" {
		return level(severity) >= level(route.MinSeverity), nil
	}
	var prior bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM service_notify_outbox
        WHERE w=? AND sid=? AND receiver=? AND binding=? AND case_id=? AND kind='incident' AND status!='failed')`,
		target.Workspace, target.Service, target.ID, target.binding(), id).Scan(&prior)
	return prior, err
}
