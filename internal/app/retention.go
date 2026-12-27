package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"strings"

	"bluesoc/internal/serviceid"
)

// These are the only SQL identifiers used by retention. Keep child tables
// first. The independent audit journal survives workspace removal.
var retentionTables = [...]string{
	"history", "tests", "assistance", "submissions", "saved", "runs",
	"revisions", "incidents", "originals", "events", "spaces",
}

type retentionReport struct {
	Workspace string           `json:"workspace"`
	Counts    map[string]int64 `json:"counts"`
	Digest    string           `json:"digest"`
	Purged    bool             `json:"purged"`
}

// Retention supports an explicit local CLI action only. An empty confirmation
// previews the exact rows. A writable store holds an immediate SQLite
// transaction from recomputing the digest through deletion and the audit write.
func (s *Store) Retention(ctx context.Context, w, confirm string) (any, error) {
	if w == "" || w == Demo || strings.TrimSpace(w) != w {
		return nil, errors.New("specify one non-demo workspace ID")
	}
	report := retentionReport{Workspace: w, Counts: make(map[string]int64)}
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		var source string
		if err := tx.QueryRowContext(ctx, "SELECT source FROM spaces WHERE w=?", w).Scan(&source); err != nil {
			return err
		}
		if source == serviceid.Source && serviceid.Workspace(w) {
			return errors.New("the workspace purge cannot remove a service journal, use the scoped service storage review")
		}
		if err := retentionIntegrity(ctx, tx); err != nil {
			return err
		}
		h := sha256.New()
		io.WriteString(h, "bluesoc/workspace-retention/1\n")
		for _, table := range retentionTables {
			count, err := hashRetentionRows(ctx, tx, table, w, h)
			if err != nil {
				return err
			}
			report.Counts[table] = count
		}
		report.Digest = fmt.Sprintf("%x", h.Sum(nil))
		if confirm == "" {
			return nil
		}
		if confirm != report.Digest {
			return errors.New("retention digest mismatch, preview the current workspace again")
		}
		for _, table := range retentionTables {
			result, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE w=?", w)
			if err != nil {
				return err
			}
			count, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if count != report.Counts[table] {
				return errors.New("workspace changed during retention")
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO audit(stamp,w,actor,action) VALUES(?,?,'local-cli','retention.purge')`, now(), w); err != nil {
			return err
		}
		if err := retentionIntegrity(ctx, tx); err != nil {
			return err
		}
		report.Purged = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	return report, nil
}

func retentionIntegrity(ctx context.Context, tx *sql.Tx) error {
	var enabled, invalid bool
	if err := tx.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&enabled); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_foreign_key_check)").Scan(&invalid); err != nil {
		return err
	}
	if !enabled || invalid {
		return errors.New("retention requires enforced and valid foreign keys")
	}
	return nil
}

// Hash a row at a time in insertion order. Length and type framing prevents
// ambiguity even for binary originals, embedded delimiters and nullable fields.
// Include every column, so editing a note or frozen snapshot without changing
// the number of records invalidates a previous confirmation.
func hashRetentionRows(ctx context.Context, tx *sql.Tx, table, w string, h io.Writer) (int64, error) {
	rows, err := tx.QueryContext(ctx, "SELECT * FROM "+table+" WHERE w=? ORDER BY rowid", w)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return 0, err
	}
	fmt.Fprintf(h, "T%d:%s%d:", len(table), table, len(columns))
	values := make([]any, len(columns))
	dest := make([]any, len(columns))
	for i := range values {
		dest[i] = &values[i]
	}
	var count int64
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return 0, err
		}
		io.WriteString(h, "R")
		for _, field := range values {
			switch v := field.(type) {
			case string:
				fmt.Fprintf(h, "s%d:", len(v))
				io.WriteString(h, v)
			case []byte:
				fmt.Fprintf(h, "b%d:", len(v))
				h.Write(v)
			case int64:
				fmt.Fprintf(h, "i%d:", v)
			case nil:
				io.WriteString(h, "n")
			default:
				return 0, errors.New("unexpected workspace column type")
			}
		}
		count++
	}
	return count, rows.Err()
}
