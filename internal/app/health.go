package app

import (
	"database/sql"
	"time"
)

// Health covers recorded data only. Local files have no continuously reporting sensor.
func health(tx *sql.Tx, w string) (any, error) {
	var raw, total int64
	if err := tx.QueryRow("SELECT coalesce(sum(length(raw)),0) FROM originals WHERE w=?", w).Scan(&raw); err != nil {
		return nil, err
	}
	if err := tx.QueryRow("SELECT page_size*page_count FROM pragma_page_size, pragma_page_count").Scan(&total); err != nil {
		return nil, err
	}
	kinds, err := readRows[obj](tx, `SELECT json_object('kind',json_extract(data,'$.kind'),'count',count(*)) FROM events WHERE w=? GROUP BY json_extract(data,'$.kind') ORDER BY count(*) DESC LIMIT 20`, w)
	if err != nil {
		return nil, err
	}
	var stamp, ingested, observed string
	err = tx.QueryRow(`SELECT json_extract(data,'$.ts'),json_extract(data,'$.ingested'),json_extract(data,'$.observed') FROM events WHERE w=? ORDER BY ts DESC,id DESC LIMIT 1`, w).Scan(&stamp, &ingested, &observed)
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	var delay *int64
	if stamp != "" {
		a, e := time.Parse(time.RFC3339Nano, stamp)
		if e != nil {
			return nil, e
		}
		b, e := time.Parse(time.RFC3339Nano, ingested)
		if e != nil {
			return nil, e
		}
		n := b.Unix() - a.Unix()
		delay = &n
	}
	var parent sql.NullString
	if err := tx.QueryRow("SELECT json_extract(data,'$.from') FROM history WHERE w=? AND case_id='' LIMIT 1", w).Scan(&parent); err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	var lines int
	if err := tx.QueryRow("SELECT json_extract(data,'$.lines') FROM history WHERE w=? AND case_id='@file' ORDER BY rowid DESC LIMIT 1", w).Scan(&lines); err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	return obj{"source_lines": lines, "raw_bytes": raw, "database_bytes": total, "last_event": stamp, "observed": observed, "ingested": ingested, "lag_seconds": delay, "kinds": kinds, "parent": parent.String}, nil
}
