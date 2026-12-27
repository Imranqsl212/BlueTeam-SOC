package app

import (
	"context"
	"database/sql"

	"bluesoc/internal/serviceinput"
)

// Count retained provider decisions independently from HTTP traffic. One
// request can produce several matches. Multiple files can contain the same
// decision. Ingest deduplicates within one registered source only.
type serviceEdge struct {
	Decisions int            `json:"decisions"`
	ByAction  map[string]int `json:"by_action"`
	BySource  map[string]int `json:"by_source"`
}

// Every service write stores the catalog identity and normalized timestamp
// in events and service_events atomically. The snapshot verifier checks the
// same invariants on restore. Count from the partial index on the events
// so the panel does not decode each retained JSON document on every refresh.
// LIMIT -1 preserves every row but keeps SQLite from flattening the
// projection into GROUP BY. Otherwise its sorter reads and copies the
// entire JSON document alongside each group key, even with the index.
const serviceEdgeCounts = `SELECT kind,source,action,count(*) FROM (
    SELECT json_extract(data,'$.kind') AS kind,json_extract(data,'$.attrs.edge_source') AS source,
        json_extract(data,'$.attrs.action') AS action
    FROM events INDEXED BY service_edge_counts
    WHERE w=? AND w GLOB 'svc-*' AND json_extract(data,'$.host')=?
    AND json_extract(data,'$.attrs.reader')='cloudflare/1'
    AND json_extract(data,'$.attrs.source_id') IN (SELECT value FROM json_each(?))
    AND ts>=? AND ts<=? LIMIT -1
    ) GROUP BY kind,source,action`

// The bounds are the inclusive stamps shown in the console and report.
// Use the source and event-time index, including the history of revoked
// imports. The 12,000-row request correlation sample is unrelated.
func serviceEdgeWindow(ctx context.Context, tx *sql.Tx, w string, item serviceItem, from, to string) (*serviceEdge, error) {
	sources := []string{}
	for _, input := range item.Sources {
		if input.Format == "cloudflare" {
			if input.Mode != "import" || input.TrustedRequestID {
				return nil, errServiceMode
			}
			sources = append(sources, input.ID)
		}
	}
	if len(sources) == 0 {
		return nil, nil
	}
	summary := &serviceEdge{ByAction: map[string]int{}, BySource: map[string]int{}}
	rows, err := tx.QueryContext(ctx, serviceEdgeCounts, w, item.ID, encode(sources), from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, source, action string
		var n int
		if err := rows.Scan(&kind, &source, &action, &n); err != nil {
			return nil, err
		}
		if kind != "edge_decision" || !serviceinput.ValidEdgeSource(source) || !serviceinput.ValidEdgeAction(action) || n < 1 || n > serviceRowLimit-summary.Decisions {
			return nil, errServiceMode
		}
		summary.Decisions += n
		summary.ByAction[action] += n
		summary.BySource[source] += n
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return summary, nil
}
