package app

import (
	"context"
	"database/sql"
	"time"

	"bluesoc/internal/model"
	gw "bluesoc/internal/servicegateway"
	"bluesoc/internal/serviceinput"
	"bluesoc/internal/servicesignals"
)

type servicePreview struct {
	Requests   int    `json:"requests"`
	Observed   int    `json:"observed"`
	WouldLimit int    `json:"would_limit"`
	Enough     bool   `json:"enough"`
	From       string `json:"from"`
	To         string `json:"to"`
}

type serviceMetrics struct {
	From         string  `json:"from"`
	To           string  `json:"to"`
	Requests     int     `json:"requests"`
	Orders       int     `json:"orders"`
	OrderSuccess int     `json:"order_success"`
	Passed       int     `json:"passed"`
	Limited      int     `json:"limited"`
	Success      int     `json:"success"`
	Errors       int     `json:"errors"`
	P95          float64 `json:"p95_ms"`
}

type serviceEffect struct {
	Comparable bool           `json:"comparable"`
	Before     serviceMetrics `json:"before"`
	After      serviceMetrics `json:"after"`
	Reason     string         `json:"reason"`
}

// Take observations from just the bound access log. Never count a fixture,
// an imported copy of that log or the application's half of the same request.
func gatewayTraffic(ctx context.Context, tx *sql.Tx, w string, from, until time.Time) ([]serviceinput.Request, bool, error) {
	ev, err := readRowsContext[model.Event](ctx, tx, serviceSelect+` AND i.iid='nginx' AND i.ts>=? AND i.ts<?
  AND json_extract(e.data,'$.kind')='http_request'
  AND json_extract(e.data,'$.attrs.route') IN (?, '/api/orders')
  ORDER BY i.ts DESC,i.id DESC LIMIT ?`, w, "shop", serviceStamp(from), serviceStamp(until), gw.Route, serviceWindowRows+1)
	if err != nil {
		return nil, false, err
	}
	if len(ev) > serviceWindowRows {
		return nil, false, nil
	}
	return serviceinput.Correlate(ev), true, nil
}

func (s *Store) gatewayFresh(tx *sql.Tx, w string, at time.Time) bool {
	item, _, err := serviceByID(tx, w, "shop")
	if err != nil || !s.services.labService(w, item) {
		return false
	}
	src, err := readSource(tx, w, "shop", "nginx")
	if err != nil || src.Mode != "live" || src.Format != "nginx" || src.Invalid+src.Conflicts > 0 {
		return false
	}
	visible := s.describeSource(w, item, src.serviceSource, at)
	return visible.Status == "healthy" || visible.Status == "quiet"
}

func (s *Store) previewGateway(ctx context.Context, tx *sql.Tx, w string, at time.Time) (servicePreview, error) {
	from := at.Add(-15 * time.Minute)
	out := servicePreview{From: serviceStamp(from), To: serviceStamp(at)}
	rows, complete, err := gatewayTraffic(ctx, tx, w, from, at)
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		if !r.Counted || r.Route != gw.Route {
			continue
		}
		out.Requests++
		switch r.Decision {
		case "PASSED":
			out.Observed++
		case "REJECTED_DRY_RUN":
			out.Observed++
			out.WouldLimit++
		}
	}
	gap, err := gatewayGap(ctx, tx, w, from, at)
	if err != nil {
		return out, err
	}
	out.Enough = complete && !gap && out.Observed >= 2 && s.gatewayFresh(tx, w, at)
	return out, nil
}

func effectWindow(rows []serviceinput.Request, from, until time.Time) (serviceMetrics, bool) {
	v, _ := servicesignals.Summarize(rows, from, until, gw.Route, 1)
	orders, _ := servicesignals.Summarize(rows, from, until, "/api/orders", 1)
	known := 0
	for _, r := range rows {
		at, err := time.Parse(time.RFC3339Nano, r.TS)
		if err != nil || !r.Counted || r.Route != gw.Route || at.Before(from) || !at.Before(until) {
			continue
		}
		switch r.Decision {
		case "REJECTED", "REJECTED_DRY_RUN", "PASSED":
			known++
		}
	}
	return serviceMetrics{From: serviceStamp(from), To: serviceStamp(until), Requests: v.Requests,
		Orders: orders.Requests, OrderSuccess: orders.Success, Passed: known - v.Limited, Limited: v.Limited, Success: v.Success, Errors: v.Errors, P95: v.P95}, known == v.Requests && v.Requests > 0
}

// Compare adjacent half-open windows, at most one minute on each side
// of the executor's recorded start. Stop at rollback *intent* or lease
// expiry to exclude the controls emitted while restoring observation.
func (s *Store) computeEffect(ctx context.Context, tx *sql.Tx, w string, a *actionRecord, at time.Time) (serviceEffect, error) {
	out := serviceEffect{Reason: "insufficient_data"}
	if a == nil || a.Proposal.Started == "" {
		return out, nil
	}
	p := a.Proposal
	start, err := time.Parse(time.RFC3339Nano, p.Started)
	if err != nil {
		return out, errServiceMode
	}
	end := start.Add(min(time.Minute, time.Duration(p.Duration)*time.Second))
	for _, stamp := range []string{p.Ended, a.StopRequested, serviceStamp(at)} {
		if stamp == "" {
			continue
		}
		bound, e := time.Parse(time.RFC3339Nano, stamp)
		if e != nil {
			return out, errServiceMode
		}
		if bound.Before(end) {
			end = bound
		}
	}
	if !end.After(start) || a.Binding != s.labSignature(w, "shop") {
		return out, nil
	}
	if p.Status == "rolled_back" || p.Status == "expired" {
		src, err := readSource(tx, w, "shop", "nginx")
		if err != nil {
			return out, err
		}
		readAt, err := time.Parse(time.RFC3339Nano, src.Checked)
		if err != nil || readAt.Before(end) {
			return out, nil
		}
	}
	from := start.Add(-end.Sub(start))
	rows, complete, err := gatewayTraffic(ctx, tx, w, from, end)
	if err != nil {
		return out, err
	}
	before, prior := effectWindow(rows, from, start)
	after, later := effectWindow(rows, start, end)
	out.Before, out.After = before, after
	// A restored source can be healthy today while the measurement still
	// contains a gap. Check both edges, including a gap spanning the interval.
	gap, err := gatewayGap(ctx, tx, w, from, end)
	if err != nil {
		return out, err
	}
	if gap {
		out.Reason = "source_gap"
		return out, nil
	}
	for _, r := range rows {
		if !r.Counted || r.Route != gw.Route {
			continue
		}
		t, parseErr := time.Parse(time.RFC3339Nano, r.TS)
		if parseErr != nil || t.Before(start) && r.Decision == "REJECTED" || !t.Before(start) && r.Decision == "REJECTED_DRY_RUN" {
			out.Reason = "mixed_modes"
			return out, nil
		}
	}
	out.Comparable = complete && prior && later && s.gatewayFresh(tx, w, at) && end.Sub(start) >= time.Millisecond &&
		(p.Status == "active" || p.Status == "rolled_back" || p.Status == "expired")
	if out.Comparable {
		out.Reason = ""
	}
	return out, nil
}

func gatewayGap(ctx context.Context, tx *sql.Tx, w string, from, until time.Time) (bool, error) {
	var gap bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM service_cases
        WHERE w=? AND sid='shop' AND rule=? AND json_extract(info,'$.subject')='nginx'
        AND json_extract(info,'$.started_at')<? AND
        (json_extract(info,'$.status')='open' OR json_extract(info,'$.updated_at')>=?))`,
		w, servicesignals.Lost, serviceStamp(until), serviceStamp(from)).Scan(&gap)
	return gap, err
}

// An observation confirmed in a completed measurement window remains
// attributable to the operation even when the current reader goes offline.
// Never reuse an intermediate active sample as a final effect.
func (s *Store) reportedEffect(ctx context.Context, tx *sql.Tx, w string, a *actionRecord, at time.Time) (serviceEffect, error) {
	if a != nil && (a.Proposal.Status == "rolled_back" || a.Proposal.Status == "expired") && a.Effect.Comparable {
		return a.Effect, nil
	}
	return s.computeEffect(ctx, tx, w, a, at)
}
