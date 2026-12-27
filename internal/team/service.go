package team

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"unicode/utf8"

	"bluesoc/internal/ingest"
	"bluesoc/internal/serviceid"
)

// Service journals have their own namespace and row contract. A service
// cannot enroll as an endpoint or impersonate an authenticated Fleet sender.
// Both use the same ordered PostgreSQL journal and evidence publication rules.
func BindService(ctx context.Context, db *sql.DB, w, identity, rules string) error {
	if !serviceid.Workspace(w) {
		return ErrInvalid
	}
	return bindJournal(ctx, db, w, identity, rules)
}

func AppendService(ctx context.Context, db *sql.DB, w, service, environment string, rows []LiveRow) (LiveReceipt, error) {
	if !serviceid.Workspace(w) || !serviceid.Valid(service) || !serviceid.Valid(environment) {
		return LiveReceipt{}, ErrInvalid
	}
	// Match one bounded ReadTail page. A checkpoint covers the entire page.
	return appendJournal(ctx, db, w, serviceid.Prefix(w, service, environment), rows, 1000)
}

func journalWorkspace(w string) bool {
	return liveWorkspace.MatchString(w) || serviceid.Workspace(w)
}

func validJournalRow(w, prefix string, row LiveRow) bool {
	if !serviceid.Workspace(w) {
		return row.valid(prefix)
	}
	if len(row.Raw) == 0 || len(row.Raw) > ingest.MaxRowBytes || !utf8.Valid(row.Raw) ||
		bytes.ContainsAny(row.Raw, "\r\n") || !serviceid.Belongs(row.ID, prefix) {
		return false
	}
	var e struct {
		ID          string `json:"id"`
		Host        string `json:"host"`
		Product     string `json:"product"`
		Service     string `json:"service"`
		Environment string `json:"environment"`
		Source      string `json:"source_id"`
	}
	return json.Unmarshal(row.Raw, &e) == nil && e.ID == row.ID && e.Host == e.Service &&
		e.Product == "bluesoc-service" && serviceid.Valid(e.Service) && serviceid.Valid(e.Environment) &&
		serviceid.Valid(e.Source) && serviceid.Prefix(w, e.Service, e.Environment) == prefix
}
