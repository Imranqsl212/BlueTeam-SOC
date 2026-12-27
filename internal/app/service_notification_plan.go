package app

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"time"

	"bluesoc/internal/servicenotify"
	"bluesoc/internal/servicesignals"
	"bluesoc/internal/team"
)

// A preview is a read, even for a disabled route. The output contains only
// case references and admission reasons. Raw events, analyst notes, endpoint
// addresses and delivery commands have no place in it.
type noticeRule struct {
	Rule     string `json:"rule"`
	Severity string `json:"severity"`
	Eligible bool   `json:"eligible"`
}

type noticeExample struct {
	noticeRule
	At       string `json:"at"`
	Case     string `json:"case_id"`
	Action   string `json:"action"`
	Training bool   `json:"training"`
	Reason   string `json:"reason"`
}

type noticePlan struct {
	Workspace        string              `json:"workspace"`
	Service          string              `json:"service"`
	From             string              `json:"from"`
	To               string              `json:"to"`
	Current          servicenotify.Route `json:"current"`
	Proposed         servicenotify.Route `json:"proposed"`
	Revision         string              `json:"revision"`
	Pending          int                 `json:"pending"`
	Capacity         int                 `json:"capacity"`
	Waiting          int                 `json:"waiting"`
	Sending          int                 `json:"sending"`
	Rules            []noticeRule        `json:"rules"`
	Reviewed         int                 `json:"reviewed"`
	Eligible         int                 `json:"eligible"`
	Training         int                 `json:"training"`
	EligibleTraining int                 `json:"eligible_training"`
	Truncated        bool                `json:"truncated"`
	Examples         []noticeExample     `json:"examples"`
}

// Make a reviewed setting stale across operator changes, including a switch
// away and back. The last change sequence belongs to this receiver only.
// New evidence and normal queue progress do not change the reviewed setting.
func (s *Store) noticeRevision(ctx context.Context, tx *sql.Tx, w, sid string, q servicenotify.QueueForecast, route servicenotify.Route) (string, error) {
	actor, role := serviceActor(ctx)
	epoch, err := s.serviceAdminEpoch(ctx, w, actor)
	if err != nil {
		return "", err
	}
	var sequence int64
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(seq),0) FROM service_history
        WHERE w=? AND sid=? AND case_id='' AND action='notification_route'
          AND json_extract(details,'$.recipient')=?`, w, sid, hash(route.Receiver)).Scan(&sequence); err != nil {
		return "", err
	}
	return hash(encode([]any{"notification-review-1", s.noticeSession, w, sid, actor, role, epoch, q.Binding, sequence, q.Route, route})), nil
}

func (s *Store) notificationRoute(tx *sql.Tx, r *http.Request, w, sid string, preview bool) (*noticePlan, error) {
	ctx := r.Context()
	if !s.serviceCapabilities(ctx, w).Notify {
		return nil, team.ErrDenied
	}
	var route servicenotify.Route
	var revision string
	fields := map[string]any{"receiver": &route.Receiver, "min_severity": &route.MinSeverity, "enabled": &route.Enabled}
	if !preview {
		fields["revision"] = &revision
	}
	if err := adminBody(r, fields); err != nil || fields["enabled"] != nil || fields["receiver"] != nil || fields["min_severity"] != nil {
		return nil, servicenotify.ErrInvalid
	}
	reviewed := !preview && fields["revision"] == nil
	if reviewed && (len(revision) != 64 || strings.Trim(revision, "0123456789abcdef") != "") {
		return nil, team.ErrInvalid
	}
	targets := s.services.Receivers
	q, err := servicenotify.Forecast(tx, targets, w, sid, route.Receiver)
	if err != nil {
		return nil, err
	}
	route.Channel = q.Route.Channel
	current, err := s.noticeRevision(ctx, tx, w, sid, q, route)
	if err != nil {
		return nil, err
	}
	if preview {
		at := time.Now().UTC()
		plan := &noticePlan{
			Workspace: w, Service: sid, From: serviceStamp(at.Add(-24 * time.Hour)), To: serviceStamp(at.Add(-time.Nanosecond)),
			Current: q.Route, Proposed: route, Revision: current, Pending: q.Pending, Capacity: q.Capacity, Waiting: q.Waiting, Sending: q.Sending,
			Rules: []noticeRule{}, Examples: []noticeExample{},
		}
		return plan, plan.assess(ctx, tx, targets)
	}
	if reviewed && revision != current {
		return nil, stale
	}
	if err := servicenotify.Configure(tx, targets, w, sid, route.Receiver, route.MinSeverity, route.Enabled); err != nil {
		return nil, err
	}
	if route == q.Route {
		return nil, nil
	}
	actor, _ := serviceActor(ctx)
	details := obj{
		"recipient": hash(route.Receiver),
		"reason":    fmt.Sprintf("Notification delivery changed from %s to %s. Earlier incidents were not replayed.", noticeSetting(q.Route), noticeSetting(route)),
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO service_history(w,sid,case_id,stamp,actor,action,details)
      VALUES(?,?,'',?,?,'notification_route',?)`, w, sid, serviceStamp(time.Now()), actor, encode(details))
	return nil, err
}

func noticeSetting(r servicenotify.Route) string {
	if r.Enabled {
		return "enabled at " + r.MinSeverity
	}
	return "paused at " + r.MinSeverity
}

const noticeHistoryLimit = 100

func (p *noticePlan) assess(ctx context.Context, tx *sql.Tx, targets []servicenotify.Target) error {
	match := func(kind, severity, id string) (bool, error) {
		return servicenotify.Matches(tx, targets, p.Workspace, p.Service, p.Proposed, kind, severity, id)
	}
	for _, r := range servicesignals.Catalog() {
		ok, err := match("incident", r.Severity, "")
		if err != nil {
			return err
		}
		p.Rules = append(p.Rules, noticeRule{r.ID, r.Severity, ok})
	}
	// Use severity at the transition. The case's current severity may have
	// fallen since opening, particularly after a correction or recovery.
	rows, err := tx.QueryContext(ctx, `SELECT h.stamp,h.case_id,h.action,json_extract(h.details,'$.severity'),c.rule,
        coalesce(json_extract(c.info,'$.example'),0)
        FROM service_history h JOIN service_cases c ON c.w=h.w AND c.sid=h.sid AND c.id=h.case_id
        WHERE h.w=? AND h.sid=? AND h.actor='service-rules' AND h.stamp>=? AND h.stamp<=?
        AND h.action IN ('opened','updated','corrected','recovered') ORDER BY h.stamp DESC,h.seq DESC LIMIT ?`,
		p.Workspace, p.Service, p.From, p.To, noticeHistoryLimit+1)
	if err != nil {
		return err
	}
	defer rows.Close()
	var list []noticeExample
	for rows.Next() {
		if len(list) == noticeHistoryLimit {
			p.Truncated = true
			break
		}
		var v noticeExample
		if err := rows.Scan(&v.At, &v.Case, &v.Action, &v.Severity, &v.Rule, &v.Training); err != nil {
			return err
		}
		if _, ok := servicesignals.Definition(v.Rule); !ok || !oneCase(v.Case) {
			return errServiceMode
		}
		list = append(list, v)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, v := range list {
		p.Reviewed++
		switch v.Action {
		case "updated", "corrected":
			v.Reason = "update_only"
		case "opened":
			v.Eligible, err = match("incident", v.Severity, v.Case)
			v.Reason = "below_threshold"
			if v.Eligible {
				v.Reason = "above_threshold"
			} else if !p.Proposed.Enabled {
				v.Reason = "paused"
			}
		case "recovered":
			v.Eligible, err = match("recovery", v.Severity, v.Case)
			v.Reason = "no_prior_incident"
			if v.Eligible {
				v.Reason = "prior_incident"
			} else if !p.Proposed.Enabled {
				v.Reason = "paused"
			}
		}
		if err != nil {
			return err
		}
		if v.Eligible {
			p.Eligible++
		}
		if v.Training {
			p.Training++
			if v.Eligible {
				p.EligibleTraining++
			}
		}
		if len(p.Examples) < 5 {
			p.Examples = append(p.Examples, v)
		}
	}
	return nil
}
