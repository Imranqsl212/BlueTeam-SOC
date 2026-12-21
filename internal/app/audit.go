package app

import (
	"bluesoc/internal/access"
	"context"
	"database/sql"
	"net/http"
	"strings"
)

// Log only committed calls. Never persist URLs, credentials, or request bodies.
func writeAudit(tx *sql.Tx, r *http.Request, w, action string) error {
	actor := "local"
	if u, ok := access.From(r.Context()); ok {
		actor = u.ID
	}
	_, err := tx.Exec("INSERT INTO audit(stamp,w,actor,action) VALUES(?,?,?,?)", now(), w, actor, action)
	return err
}
func logAction(tx *sql.Tx, r *http.Request, w string) error {
	seg := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/"), "/")
	if seg[0] == "assist" {
		return nil
	} // Recorded at the validated operation, within this transaction.
	action := r.Method + " " + seg[0]
	if len(seg) > 1 && (seg[0] == "bundles" || seg[0] == "events") {
		action += "/" + seg[1]
	}
	if len(seg) > 2 {
		action += "/" + seg[2]
	}
	if r.Method == "GET" && seg[0] != "events" && seg[0] != "cases" {
		return nil
	}
	return writeAudit(tx, r, w, action)
}
func (s *Store) Audit(ctx context.Context, w string) (any, error) {
	var entries []obj
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		var err error
		entries, err = readRows[obj](tx, `SELECT json_object('seq',seq,'at',stamp,'actor',actor,'action',action)
 FROM audit WHERE w=? ORDER BY seq DESC LIMIT 100`, w)
		return err
	})
	return entries, err
}
