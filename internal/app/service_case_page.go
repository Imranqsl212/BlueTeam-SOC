package app

import (
	"cmp"
	"context"
	"database/sql"
	"net/url"
	"slices"
	"strings"

	"bluesoc/internal/model"
	"bluesoc/internal/team"
)

type casePage struct {
	Cases []serviceIncident `json:"cases"`
	Next  string            `json:"next,omitempty"`
	Total int               `json:"total"`
	open  int
}

type caseKey struct {
	ID, At, Severity string
	Version          int
	Training, Open   bool
	service          string
	assigned         bool
}

func (k caseKey) priority() int {
	if !k.Open {
		return 6
	}
	rank := 2
	switch k.Severity {
	case "high":
		rank = 0
	case "medium":
		rank = 1
	}
	if k.Training {
		rank += 3
	}
	return rank
}

func openServiceCases(keys []caseKey) int {
	var total int
	for _, key := range keys {
		if key.Open {
			total++
		}
	}
	return total
}

// Load all selected services in one Team decision snapshot. No analyst names or
// notes are needed to determine priority, assignment or current disposition.
func serviceCaseIndex(ctx context.Context, tx *sql.Tx, w string, services []string, scope string, onlyOpen bool, eventID string) ([]caseKey, error) {
	if len(services) == 0 {
		return nil, nil
	}
	sqlText := `SELECT sc.sid,sc.id,json_extract(sc.info,'$.evidence_at'),json_extract(sc.info,'$.severity'),
		coalesce(json_extract(sc.info,'$.example'),0),json_extract(sc.info,'$.status')='open' AND coalesce(json_extract(i.data,'$.superseded'),0)=0,
		i.version,CASE WHEN ?1 THEN 0 ELSE json_extract(i.data,'$.disposition') IN ('closed','benign') END,
        CASE WHEN ?1 THEN 0 ELSE coalesce(json_extract(i.data,'$.owner'),'')<>'' END
		FROM service_cases sc JOIN incidents i ON sc.w=i.w AND sc.id=i.id WHERE sc.w=?`
	args := []any{sessionFor(ctx).db != nil, w}
	if len(services) == 1 {
		sqlText += " AND sc.sid=?"
		args = append(args, services[0])
	} else {
		sqlText += " AND sc.sid IN (SELECT value FROM json_each(?))"
		args = append(args, encode(services))
	}
	if eventID != "" {
		// Look up candidates by event ID. Verify membership against the
		// current case before returning a hint, even on an older projection.
		sqlText += ` AND sc.id IN (SELECT case_id FROM service_case_events WHERE w=? AND event_id=?)
          AND EXISTS (SELECT 1 FROM json_each(i.data,'$.event_ids') WHERE value=?)`
		args = append(args, w, eventID, eventID)
	}
	if onlyOpen {
		sqlText += " AND json_extract(sc.info,'$.status')='open'"
	}
	if scope != "all" {
		sqlText += " AND coalesce(json_extract(sc.info,'$.example'),0)=?"
		args = append(args, scope == "training")
	}
	rows, err := tx.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []caseKey
	for rows.Next() {
		var k caseKey
		var closed bool
		if err := rows.Scan(&k.service, &k.ID, &k.At, &k.Severity, &k.Training, &k.Open, &k.Version, &closed, &k.assigned); err != nil {
			return nil, err
		}
		k.Open = k.Open && !closed
		keys = append(keys, k)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if u := sessionFor(ctx); u.db != nil && len(keys) > 0 {
		ids := make([]string, len(keys))
		for i, k := range keys {
			ids[i] = k.ID
		}
		states, err := team.ServiceDecisions(ctx, u.db, u.actor, w, ids)
		if err != nil {
			return nil, err
		}
		for i, k := range keys {
			state, ok := states[k.ID]
			if !ok {
				return nil, stale
			}
			keys[i].Open = k.Open && !state.Closed
			keys[i].assigned = state.Assigned
			keys[i].Version = state.Version
		}
	}
	return keys, nil
}

func sortServiceCases(keys []caseKey) {
	slices.SortFunc(keys, func(a, b caseKey) int {
		return cmp.Or(cmp.Compare(a.priority(), b.priority()), strings.Compare(b.At, a.At), strings.Compare(a.ID, b.ID))
	})
}

func serviceCasePage(ctx context.Context, tx *sql.Tx, w, sid string, q url.Values) (casePage, error) {
	page := casePage{Cases: []serviceIncident{}}
	for k, v := range q {
		if len(v) != 1 || v[0] == "" || k != "state" && k != "scope" && k != "cursor" && k != "event_id" {
			return page, errServiceQuery
		}
	}
	state, scope, cursor := cmp.Or(q.Get("state"), "all"), cmp.Or(q.Get("scope"), "all"), q.Get("cursor")
	if state != "all" && state != "open" || scope != "all" && scope != "service" && scope != "training" ||
		cursor != "" && (len(cursor) != 64 || strings.Trim(cursor, "0123456789abcdef") != "") {
		return page, errServiceQuery
	}
	eventID := q.Get("event_id")
	if eventID != "" {
		if len(eventID) > 128 {
			return page, errServiceQuery
		}
		var owned int
		if err := tx.QueryRowContext(ctx, "SELECT 1 FROM service_events WHERE w=? AND sid=? AND id=?", w, sid, eventID).Scan(&owned); err != nil {
			return page, err
		}
	}
	keys, err := serviceCaseIndex(ctx, tx, w, []string{sid}, scope, state == "open", eventID)
	if err != nil {
		return page, err
	}
	if state == "open" {
		keys = slices.DeleteFunc(keys, func(k caseKey) bool { return !k.Open })
	}
	sortServiceCases(keys)
	page.Total = len(keys)
	page.open = openServiceCases(keys)
	var snapshot string
	if cursor != "" || len(keys) > servicePageSize {
		snapshot = hash(encode([]any{"cases-v1", w, sid, state, scope, keys}))
		if eventID != "" {
			snapshot = hash(encode([]string{"service-event-v1", snapshot, eventID}))
		}
	}
	token := func(offset int) string { return hash(encode([]any{snapshot, offset})) }
	start := 0
	if cursor != "" {
		for start = servicePageSize; start < len(keys) && token(start) != cursor; start += servicePageSize {
		}
		if start >= len(keys) {
			return page, stale
		}
	}
	if start+servicePageSize < len(keys) {
		page.Next = token(start + servicePageSize)
	}
	picks := keys[start:min(len(keys), start+servicePageSize)]
	if len(picks) == 0 {
		return page, nil
	}
	ids := make([]string, len(picks))
	for i, k := range picks {
		ids[i] = k.ID
	}
	rows, err := tx.QueryContext(ctx, `SELECT sc.info,i.data FROM json_each(?) x
		JOIN service_cases sc ON sc.w=? AND sc.sid=? AND sc.id=x.value
		JOIN incidents i ON i.w=sc.w AND i.id=sc.id ORDER BY x.key`, encode(ids), w, sid)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	var cases []model.Case
	for rows.Next() {
		var info, data string
		if err := rows.Scan(&info, &data); err != nil {
			return page, err
		}
		var issue serviceIncident
		var c model.Case
		if decode(info, &issue) != nil || decode(data, &c) != nil || c.Workspace != w || c.Host != sid || issue.Service != sid ||
			len(cases) >= len(picks) || c.ID != picks[len(cases)].ID || issue.ID != c.ID {
			return page, errServiceMode
		}
		cases = append(cases, c)
		page.Cases = append(page.Cases, issue)
	}
	if err := rows.Err(); err != nil {
		return page, err
	}
	if len(cases) != len(picks) {
		return page, errServiceMode
	}
	if u := sessionFor(ctx); u.db != nil {
		cases, err = team.LiveReads(ctx, u.db, u.actor, cases)
		if err != nil {
			return page, err
		}
	}
	for i, c := range cases {
		if c.Version != picks[i].Version {
			return page, stale
		}
		if c.Disposition == "closed" || c.Disposition == "benign" {
			page.Cases[i].Status = "closed"
		}
		page.Cases[i].Case = &cases[i]
	}
	return page, nil
}
