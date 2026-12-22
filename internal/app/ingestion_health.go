package app

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"bluesoc/internal/ingest"
)

type IngestionHealth struct {
	Recent             []obj          `json:"recent,omitempty"`
	Workspace          string         `json:"workspace"`
	Source             string         `json:"source"`
	State              string         `json:"state"`
	EventCount         int            `json:"event_count"`
	AlertCount         int            `json:"alert_count"`
	Cursor             string         `json:"cursor"`
	SourceLines        *int           `json:"source_lines,omitempty"`
	CommitCount        int            `json:"commit_count"`
	LastCommit         string         `json:"last_commit,omitempty"`
	LastEvent          string         `json:"last_event,omitempty"`
	LastObserved       string         `json:"last_observed,omitempty"`
	LastIngested       string         `json:"last_ingested,omitempty"`
	TransportLatencyMS *int64         `json:"transport_latency_ms,omitempty"`
	EventDelayMS       *int64         `json:"event_delay_ms,omitempty"`
	LastSummary        ingest.Summary `json:"last_summary"`
}

// IngestionHealthReport returns only values persisted in the workspace.
// "checkpointed" means a file cursor exists; it does not claim the source is
// currently connected. Runtime connection state is reported by FollowFile.
func (s *Store) IngestionHealthReport(ctx context.Context, workspace string) (IngestionHealth, error) {
	return s.ingestionHealthReport(ctx, workspace, 0)
}
func (s *Store) ingestionHealthReport(ctx context.Context, workspace string, recent int) (IngestionHealth, error) {
	report := IngestionHealth{Workspace: workspace, LastSummary: ingest.Summary{Issues: []ingest.Issue{}}}
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	var summary string
	if err := tx.QueryRowContext(ctx, "SELECT source,summary FROM spaces WHERE w=?", workspace).Scan(&report.Source, &summary); err != nil {
		return report, err
	}
	if err := decode(summary, &report.LastSummary); err != nil {
		return report, err
	}
	if report.LastSummary.Issues == nil {
		report.LastSummary.Issues = []ingest.Issue{}
	}
	if err := eventTotal(ctx, tx, workspace, &report.EventCount); err != nil {
		return report, err
	}
	if report.EventCount == 0 {
		report.Cursor = "0"
	} else {
		var rowID int64
		var raw string
		if err := tx.QueryRowContext(ctx, `SELECT rowid,data FROM events WHERE w=? ORDER BY rowid DESC LIMIT 1`, workspace).Scan(&rowID, &raw); err != nil {
			return report, err
		}
		report.Cursor = encodeLiveCursor(rowID, raw)
	}
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(sum(json_array_length(json_extract(data,'$.alerts'))),0)
		FROM incidents WHERE w=? AND json_extract(data,'$.superseded') IS NOT 1`, workspace).Scan(&report.AlertCount); err != nil {
		return report, err
	}
	var lines sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT json_extract(data,'$.lines') FROM history WHERE w=? AND case_id='@file' ORDER BY rowid DESC LIMIT 1`, workspace).Scan(&lines); err != nil && err != sql.ErrNoRows {
		return report, err
	}
	if lines.Valid {
		n := int(lines.Int64)
		report.SourceLines = &n
	}
	if err := commitTotal(ctx, tx, &report); err != nil {
		return report, err
	}
	if report.EventCount > 0 {
		if err := tx.QueryRowContext(ctx, `SELECT json_extract(data,'$.ts'),json_extract(data,'$.observed'),json_extract(data,'$.ingested') FROM events WHERE w=? ORDER BY rowid DESC LIMIT 1`, workspace).Scan(&report.LastEvent, &report.LastObserved, &report.LastIngested); err != nil {
			return report, err
		}
		observed, err := time.Parse(time.RFC3339Nano, report.LastObserved)
		if err != nil {
			return report, err
		}
		ingested, err := time.Parse(time.RFC3339Nano, report.LastIngested)
		if err != nil {
			return report, err
		}
		eventTime, err := time.Parse(time.RFC3339Nano, report.LastEvent)
		if err != nil {
			return report, err
		}
		transport := ingested.Sub(observed).Milliseconds()
		delay := ingested.Sub(eventTime).Milliseconds()
		report.TransportLatencyMS = &transport
		report.EventDelayMS = &delay
	}
	switch {
	case report.EventCount == 0:
		report.State = "empty"
	case report.SourceLines != nil:
		report.State = "checkpointed"
	default:
		report.State = "observed"
	}
	if recent > 0 {
		report.Recent, err = readRows[obj](tx, `SELECT json_object('workspace',w,'id',id,'hash',hash,'ts',json_extract(data,'$.ts'),
  'observed',json_extract(data,'$.observed'),'ingested',json_extract(data,'$.ingested'),
  'kind',json_extract(data,'$.kind'),'host',json_extract(data,'$.host'),'source',json_extract(data,'$.source'),
  'process_name',CASE WHEN json_extract(data,'$.kind') GLOB 'process_*' THEN json_extract(data,'$.attrs.name') END)
  FROM events WHERE w=? ORDER BY rowid DESC LIMIT ?`, workspace, recent)
		if err != nil {
			return report, err
		}
	}
	if err := tx.Commit(); err != nil {
		return report, err
	}
	return report, nil
}

// Old and read-only workspaces can lack either projection. Never create
// tables in a read transaction or turn a projection error into a zero.
func aggregatePresent(ctx context.Context, tx *sql.Tx, w, table string) (bool, error) {
	if !strings.HasPrefix(w, "fleet-") {
		return false, nil
	}
	var ok bool
	err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name=?)", table).Scan(&ok)
	return ok, err
}

func eventTotal(ctx context.Context, tx *sql.Tx, w string, n *int) error {
	ok, err := aggregatePresent(ctx, tx, w, "fleet_totals")
	if err != nil {
		return err
	}
	if ok {
		err = tx.QueryRowContext(ctx, "SELECT events FROM fleet_totals WHERE w=?", w).Scan(n)
		if err != sql.ErrNoRows {
			return err
		}
	}
	return tx.QueryRowContext(ctx, "SELECT count(*) FROM events WHERE w=?", w).Scan(n)
}
func commitTotal(ctx context.Context, tx *sql.Tx, r *IngestionHealth) error {
	ok, err := aggregatePresent(ctx, tx, r.Workspace, "fleet_commits")
	if err != nil {
		return err
	}
	if ok {
		err = tx.QueryRowContext(ctx, "SELECT commits,last_commit FROM fleet_commits WHERE w=?", r.Workspace).Scan(&r.CommitCount, &r.LastCommit)
		if err != sql.ErrNoRows {
			return err
		}
	}
	return tx.QueryRowContext(ctx, `SELECT count(*),coalesce(max(stamp),'') FROM audit WHERE w=? AND action IN ('sync file','fleet ingest')`, r.Workspace).Scan(&r.CommitCount, &r.LastCommit)
}
