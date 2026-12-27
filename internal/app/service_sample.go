package app

import (
	"context"
	"database/sql"
	"strings"

	"bluesoc/internal/model"
)

func httpServiceInput(s sourceDefinition) bool {
	return s.Format == "nginx" || s.Format == "app"
}

// readServiceSample merges the eligible per-source indexes in time order.
// A large import from an unrelated reader must neither displace evidence
// nor require decoding every unrelated record before reaching that evidence.
// Read the catalog in the same snapshot and include retained, revoked sources.
// Only literal clauses from the caller are SQL. Every value stays bound.
func readServiceSample(ctx context.Context, tx *sql.Tx, w, sid string, include func(sourceDefinition) bool, limit int, clause string, values ...any) ([]model.Event, error) {
	sources, err := readRowsContext[sourceDefinition](ctx, tx, `SELECT json_object('id',iid,'format',json_extract(config,'$.format'))
        FROM service_inputs WHERE w=? AND sid=?`, w, sid)
	if err != nil {
		return nil, err
	}
	if len(sources) > maxServiceInputs {
		return nil, errServiceMode
	}
	var selected []sourceDefinition
	var decisions bool
	for _, s := range sources {
		if include(s) {
			selected = append(selected, s)
			decisions = decisions || s.Format == "cloudflare"
		}
	}
	if len(selected) == 0 {
		return []model.Event{}, nil
	}
	args := []any{w, sid}
	if !decisions && len(selected) == len(sources) {
		// A single scan of the service time index can stop at the limit.
		args = append(args, values...)
		return readRowsContext[model.Event](ctx, tx, serviceSelect+clause+" ORDER BY i.ts DESC,i.id DESC LIMIT ?", append(args, limit)...)
	}
	// At most 32 readers. SQLite can merge the already ordered ranges.
	// A single IN query with a global sort would visit all matching rows
	// even for the first page. Apply the limit once, after the merge.
	const arm = `SELECT e.data AS body,i.ts AS stamp,i.id AS eid
        FROM service_events i INDEXED BY service_input_order
        CROSS JOIN events e ON e.w=i.w AND e.id=i.id
        WHERE i.w=?1 AND i.sid=?2 AND i.iid=?`
	// The partial index contains the normalized kind, module and action.
	// Reject nonmatches there before opening a full event document. Both
	// tables receive identical timestamps in the same transaction. Keep
	// service membership and reader checks even for indexed matches.
	const edgeArm = `SELECT e.data AS body,e.ts AS stamp,e.id AS eid
        FROM events e INDEXED BY service_edge_counts
        CROSS JOIN service_events i ON i.w=e.w AND i.id=e.id
        WHERE e.w=?1 AND e.w GLOB 'svc-*' AND json_extract(e.data,'$.host')=?2
        AND json_extract(e.data,'$.attrs.reader')='cloudflare/1'
        AND json_extract(e.data,'$.attrs.source_id')=?
        AND i.sid=?2 AND i.iid=json_extract(e.data,'$.attrs.source_id')`
	edgeClause := strings.NewReplacer("i.ts", "e.ts", "i.id", "e.id").Replace(clause)
	parts := make([]string, len(selected))
	for i, s := range selected {
		parts[i] = arm + clause
		if s.Format == "cloudflare" {
			parts[i] = edgeArm + edgeClause
		}
		args = append(args, s.ID)
		args = append(args, values...)
	}
	query := "SELECT body FROM (" + strings.Join(parts, " UNION ALL ") + " ORDER BY stamp DESC,eid DESC LIMIT ?)"
	return readRowsContext[model.Event](ctx, tx, query, append(args, limit)...)
}
