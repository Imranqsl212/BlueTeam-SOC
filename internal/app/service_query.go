package app

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceinput"
	"bluesoc/internal/servicesignals"
)

const (
	servicePageSize   = 50
	serviceWindowRows = 12000
)

const serviceSelect = `SELECT e.data FROM service_events i
    JOIN events e ON e.w=i.w AND e.id=i.id WHERE i.w=? AND i.sid=?`

// Follow a trusted request ID in the event index before joining the scoped
// service rows. Doing this in the opposite order would decode every JSON
// record in the service even for a two-event request at the start of a file.
const serviceRequestSelect = `SELECT e.data FROM events e INDEXED BY service_request
    CROSS JOIN service_events i ON i.w=e.w AND i.id=e.id
    WHERE e.w=? AND i.sid=? AND e.w GLOB 'svc-*'
    AND json_extract(e.data,'$.attrs.request_id') IS NOT NULL`

type serviceDetail struct {
	Edge         *serviceEdge            `json:"edge,omitempty"`
	Revision     string                  `json:"revision"`
	Service      serviceItem             `json:"service"`
	Capabilities serviceCapabilities     `json:"capabilities"`
	Traffic      servicesignals.Traffic  `json:"traffic"`
	Buckets      []servicesignals.Bucket `json:"buckets"`
	Events       []model.Event           `json:"events"`
	Cases        []serviceIncident       `json:"cases"`
	From         string                  `json:"from"`
	To           string                  `json:"to"`
	Truncated    bool                    `json:"truncated"`
}

func serviceMinutes(q url.Values) (int, error) {
	if !q.Has("minutes") {
		return 15, nil
	}
	n, err := strconv.Atoi(q.Get("minutes"))
	if err != nil || len(q["minutes"]) != 1 || n < 1 || n > 1440 {
		return 0, errors.New("choose a period of 1 to 1440 minutes")
	}
	return n, nil
}

func serviceWindow(ctx context.Context, tx *sql.Tx, w, sid string, from, until time.Time) ([]serviceinput.Request, bool, error) {
	// Join before cropping. Counterparts can straddle a selected boundary
	// but can never be joined across workspace or service IDs.
	ev, err := readServiceSample(ctx, tx, w, sid, httpServiceInput, serviceWindowRows+1,
		` AND i.ts>=? AND i.ts<? AND json_extract(e.data,'$.kind')='http_request'`,
		serviceStamp(from.Add(-5*time.Minute)), serviceStamp(until.Add(5*time.Minute)))
	if err != nil {
		return nil, false, err
	}
	truncated := len(ev) > serviceWindowRows
	if truncated {
		ev = ev[:serviceWindowRows]
	}
	return serviceinput.Correlate(ev), truncated, nil
}

func (s *Store) serviceDetail(ctx context.Context, tx *sql.Tx, w, sid string, minutes int, until time.Time) (serviceDetail, error) {
	out := serviceDetail{Capabilities: s.serviceCapabilities(ctx, w)}
	var err error
	out.Service, err = s.serviceItemBase(ctx, tx, w, sid)
	if err != nil {
		return out, err
	}
	from := until.Add(-time.Duration(minutes) * time.Minute)
	out.From = serviceStamp(from)
	out.To = serviceStamp(until.Add(-time.Nanosecond))
	out.Edge, err = serviceEdgeWindow(ctx, tx, w, out.Service, out.From, out.To)
	if err != nil {
		return out, err
	}
	reqs, cut, err := serviceWindow(ctx, tx, w, sid, from, until)
	if err != nil {
		return out, err
	}
	out.Truncated = cut
	out.Traffic, out.Buckets = servicesignals.Summarize(reqs, from, until, "", min(30, minutes*6))
	out.Events, err = readRowsContext[model.Event](ctx, tx, serviceSelect+` AND i.ts>=? AND i.ts<=?
        ORDER BY i.ts DESC,i.id DESC LIMIT 20`, w, sid, out.From, out.To)
	if err != nil {
		return out, err
	}
	out.Revision, err = serviceRevision(ctx, tx, w, sid)
	if err != nil {
		return out, err
	}
	first, err := serviceCasePage(ctx, tx, w, sid, nil)
	out.Cases, out.Service.OpenCases = first.Cases, first.open
	return out, err
}

type servicePage struct {
	Related   *relatedCases `json:"related,omitempty"`
	Events    []model.Event `json:"events"`
	Next      string        `json:"next,omitempty"`
	Truncated bool          `json:"truncated"`
}

var errServiceQuery = errors.New("choose a valid service filter, time range or cursor")

type serviceCursor struct {
	Scope string
	TS    string
	ID    string
}

// Narrow scans only when the normalized field identifies the possible
// readers. Action is shared by three formats, and readiness checks can have
// an HTTP status. The bound SQL predicates still decide every match.
func serviceLogReaders(q url.Values) func(sourceDefinition) bool {
	switch {
	case q.Has("request_id"):
		return nil // the request index already locates the observations
	case q.Has("edge_source") || q.Get("kind") == "edge_decision":
		return func(s sourceDefinition) bool { return s.Format == "cloudflare" }
	case q.Has("action"):
		return func(s sourceDefinition) bool {
			return s.Format == "cloudflare" || s.Format == "cloudtrail" || s.Format == "docker"
		}
	case q.Get("kind") == "http_request" || q.Has("route") || q.Has("method") || q.Has("decision"):
		return httpServiceInput
	case q.Has("status"):
		return func(s sourceDefinition) bool { return httpServiceInput(s) || s.Format == "availability" }
	}
	return nil
}

func serviceEvents(ctx context.Context, tx *sql.Tx, w, sid string, q url.Values) (servicePage, error) {
	if q.Has("context") {
		if len(q) != 1 || len(q["context"]) != 1 || q.Get("context") == "" {
			return servicePage{}, errServiceQuery
		}
		return serviceContext(ctx, tx, w, sid, q.Get("context"))
	}
	// SQL fragments and JSON paths are literals in this allowlist. User
	// selections enter only through placeholders, including cursor values.
	fields := map[string]string{
		"source_id": "i.iid", "kind": "json_extract(e.data,'$.kind')",
		"resource": "json_extract(e.data,'$.attrs.resource')", "method": "json_extract(e.data,'$.attrs.method')",
		"route": "json_extract(e.data,'$.attrs.route')", "process": "json_extract(e.data,'$.attrs.process')",
		"status": "json_extract(e.data,'$.attrs.status')", "request_id": "json_extract(e.data,'$.attrs.request_id')",
		"auth": "json_extract(e.data,'$.attrs.auth')", "decision": "json_extract(e.data,'$.attrs.decision')",
		"action": "json_extract(e.data,'$.attrs.action')", "region": "json_extract(e.data,'$.attrs.region')",
		"actor_ref": "json_extract(e.data,'$.attrs.actor_ref')", "resource_ref": "json_extract(e.data,'$.attrs.resource_ref')",
		"container_ref": "json_extract(e.data,'$.attrs.container_ref')",
		"edge_source":   "json_extract(e.data,'$.attrs.edge_source')",
	}
	args := []any{w, sid}
	var where strings.Builder
	var from, to string
	var page servicePage
	filters := make(url.Values)
	for key, values := range q {
		if len(values) != 1 || values[0] == "" {
			return page, errServiceQuery
		}
		v := values[0]
		if key == "cursor" {
			continue
		}
		if len(v) > 128 {
			return page, errServiceQuery
		}
		filters.Set(key, v)
		if key == "from" || key == "to" {
			t, err := time.Parse(time.RFC3339Nano, v)
			if err != nil {
				return page, errServiceQuery
			}
			if key == "from" {
				from = serviceStamp(t)
				where.WriteString(" AND i.ts>=?")
			} else {
				to = serviceStamp(t)
				where.WriteString(" AND i.ts<=?")
			}
			args = append(args, serviceStamp(t))
			continue
		}
		clause, ok := fields[key]
		if !ok || key == "edge_source" && !serviceinput.ValidEdgeSource(v) {
			return page, errServiceQuery
		}
		where.WriteString(" AND " + clause + "=?")
		if key == "status" {
			code, err := strconv.Atoi(v)
			if err != nil || code < 100 || code > 599 || strconv.Itoa(code) != v {
				return page, errServiceQuery
			}
			args = append(args, code)
		} else {
			args = append(args, v)
		}
	}
	if from != "" && to != "" && from > to {
		return page, errServiceQuery
	}
	scope := hash(encode([]string{w, sid, filters.Encode()}))
	if token := q.Get("cursor"); token != "" {
		if len(token) > 768 {
			return page, errServiceQuery
		}
		raw, err := base64.RawURLEncoding.DecodeString(token)
		var cursor serviceCursor
		if err != nil || decode(string(raw), &cursor) != nil || cursor.Scope != scope || cursor.ID == "" || cursor.TS == "" {
			return page, errServiceQuery
		}
		where.WriteString(" AND (i.ts,i.id)<(?,?)")
		args = append(args, cursor.TS, cursor.ID)
	}
	var events []model.Event
	var err error
	if include := serviceLogReaders(q); include != nil {
		events, err = readServiceSample(ctx, tx, w, sid, include, servicePageSize+1, where.String(), args[2:]...)
	} else {
		query := serviceSelect
		if q.Has("request_id") {
			query = serviceRequestSelect
		}
		events, err = readRowsContext[model.Event](ctx, tx, query+where.String()+" ORDER BY i.ts DESC,i.id DESC LIMIT ?", append(args, servicePageSize+1)...)
	}
	if err != nil {
		return page, err
	}
	if len(events) > servicePageSize {
		events = events[:servicePageSize]
		last := events[len(events)-1]
		stamp, _ := time.Parse(time.RFC3339Nano, last.TS)
		page.Next = base64.RawURLEncoding.EncodeToString([]byte(encode(serviceCursor{scope, serviceStamp(stamp), last.ID})))
	}
	page.Events = events
	return page, nil
}

func serviceContext(ctx context.Context, tx *sql.Tx, w, sid, id string) (servicePage, error) {
	var page servicePage
	var ts string
	if err := tx.QueryRowContext(ctx, "SELECT ts FROM service_events WHERE w=? AND sid=? AND id=?", w, sid, id).Scan(&ts); err != nil {
		return page, err
	}
	newer, err := readRowsContext[model.Event](ctx, tx, serviceSelect+" AND (i.ts,i.id)>(?,?) ORDER BY i.ts,i.id LIMIT 10", w, sid, ts, id)
	if err != nil {
		return page, err
	}
	older, err := readRowsContext[model.Event](ctx, tx, serviceSelect+" AND (i.ts,i.id)<=(?,?) ORDER BY i.ts DESC,i.id DESC LIMIT 11", w, sid, ts, id)
	if err != nil {
		return page, err
	}
	slices.Reverse(newer)
	page.Events = append(newer, older...)
	page.Related, err = serviceRelatedCases(ctx, tx, w, sid, id)
	return page, err
}
