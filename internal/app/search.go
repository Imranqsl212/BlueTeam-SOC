package app

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"bluesoc/internal/model"
)

// searchQuery is shared by the CLI, HTTP requests and saved-search validation.
func searchQuery(w string, q url.Values, deviceIndex bool) (string, []any, error) {
	query := "SELECT data FROM events WHERE w=?"
	args := []any{w}
	if rule := q.Get("rule"); rule != "" {
		// Project the requested workspace's actual alert triggers once. A
		// case's other evidence and any rule IDs in raw data are not hits.
		// Drive indexed (w,id) lookups from the deduplicated trigger IDs;
		// don't reparse the incident array for every event in the timeline.
		query = `SELECT data FROM (
			SELECT DISTINCT json_extract(a.value,'$.event_id') AS trigger_id
			FROM incidents AS c JOIN json_each(c.data,'$.alerts') AS a
			WHERE c.w=? AND json_extract(c.data,'$.superseded') IS NOT 1 AND json_extract(a.value,'$.rule_id')=?
		) AS triggers CROSS JOIN events ON id=trigger_id WHERE w=?`
		args = []any{w, rule, w}
	} else if deviceIndex && strings.HasPrefix(w, "fleet-") && q.Get("device") != "" {
		// SQLite can prefer a timeline scan over a seek when two indexes
		// differ only in their tie-break order. Bound the scan by device.
		query = "SELECT data FROM events INDEXED BY fleet_timeline WHERE w=?"
	}
	// SQLite needs the partial index predicate even when the bound workspace
	// matches it. Old read-only stores still use their existing search plans.
	fleet := strings.HasPrefix(w, "fleet-")
	if fleet && (q.Get("kind") != "" || q.Get("device") != "") {
		query += " AND w GLOB 'fleet-*'"
	}
	var from, to string
	ordering, after := "ts,id", ">"
	switch q.Get("order") {
	case "", "asc":
	case "desc":
		ordering, after = "ts DESC,id DESC", "<"
	default:
		return "", nil, errors.New("use asc or desc for event order")
	}
	for _, key := range slices.Sorted(maps.Keys(q)) {
		list := q[key]
		if len(list) != 1 || len(list[0]) > 512 {
			return "", nil, errors.New("use a single filter of at most 512 bytes")
		}
		value := list[0]
		switch key {
		case "host", "user", "proc", "kind", "id", "source", "device", "rule", "q", "from", "to", "cursor", "order":
		default:
			return "", nil, errors.New("unsupported search field")
		}
		if value == "" || key == "rule" || key == "order" {
			continue
		}
		switch key {
		case "host", "user", "proc", "kind", "source":
			query += " AND json_extract(data,'$." + key + "')=?"
		case "id":
			query += " AND id=?"
		case "device":
			if fleet {
				// The authenticated receiver binds the ID prefix. Imported
				// records may use unrelated event IDs, so only Fleet has this index.
				query += " AND substr(id,1,32)=?"
				args = append(args, value)
			}
			query += " AND json_extract(data,'$.attrs.device_id')=?"
		case "q":
			query += " AND instr(lower(data),lower(?))>0"
		case "from", "to":
			t, err := time.Parse(time.RFC3339Nano, value)
			if err != nil {
				return "", nil, errors.New("use UTC or offset date and time")
			}
			value = t.UTC().Format("2006-01-02T15:04:05.000000000Z")
			if key == "from" {
				from = value
				query += " AND ts>=?"
			} else {
				to = value
				query += " AND ts<=?"
			}
		case "cursor":
			query += " AND (ts,id)" + after + "(SELECT ts,id FROM events WHERE w=? AND id=?)"
			args = append(args, w)
		}
		args = append(args, value)
	}
	if to != "" && from > to {
		return "", nil, errors.New("start is after end")
	}
	return query + " ORDER BY " + ordering + " LIMIT 101", args, nil
}

func searchContext(ctx context.Context, tx *sql.Tx, w string, q url.Values) (any, error) {
	var deviceIndex bool
	if strings.HasPrefix(w, "fleet-") && q.Get("device") != "" && q.Get("rule") == "" && q.Get("id") == "" && q.Get("kind") == "" {
		err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='index' AND name='fleet_timeline')").Scan(&deviceIndex)
		if err != nil {
			return nil, err
		}
	}
	query, args, err := searchQuery(w, q, deviceIndex)
	if err != nil {
		return nil, err
	}
	ev, err := readRowsContext[model.Event](ctx, tx, query, args...)
	if err != nil {
		return nil, err
	}
	next := ""
	if len(ev) > 100 {
		next = ev[99].ID
		ev = ev[:100]
	}
	return obj{"events": ev, "next": next}, nil
}
func (s *Store) Search(ctx context.Context, w, filters string) (any, error) {
	q, err := url.ParseQuery(strings.TrimPrefix(filters, "?"))
	if err != nil {
		return nil, err
	}
	var result any
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		var err error
		result, err = searchContext(ctx, tx, w, q)
		return err
	})
	return result, err
}
