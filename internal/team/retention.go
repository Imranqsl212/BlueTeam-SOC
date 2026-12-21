package team

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"time"
)

const (
	retentionBatch = 500
	retentionTTL   = 10 * time.Minute
)

type RetentionRequest struct {
	KeepDays   int    `json:"keep_days"`
	KeepLatest int    `json:"keep_latest"`
	Cutoff     string `json:"cutoff,omitempty"`
	Confirm    string `json:"confirm,omitempty"`
}

type RetentionResult struct {
	Cutoff     string `json:"cutoff"`
	KeepDays   int    `json:"keep_days"`
	KeepLatest int    `json:"keep_latest"`
	Digest     string `json:"digest"`
	Eligible   int    `json:"eligible"`
	More       bool   `json:"more"`
	Removed    int    `json:"removed"`
	Applied    bool   `json:"applied"`
}

type retentionRow struct {
	CaseID      string `json:"case_id"`
	Version     int64  `json:"version"`
	Head        int64  `json:"head"`
	Fingerprint string `json:"fingerprint"`
}

// The server clock, not the caller, sets the oldest permissible cutoff. A
// UTC minute makes retries within that minute produce the same preview.
func retentionCutoff(now time.Time, req RetentionRequest) (time.Time, error) {
	if req.KeepDays < 30 || req.KeepDays > 3650 || req.KeepLatest < 1 || req.KeepLatest > 1000 ||
		(req.Cutoff == "") != (req.Confirm == "") {
		return time.Time{}, ErrInvalid
	}
	age := time.Duration(req.KeepDays) * 24 * time.Hour
	if req.Confirm == "" {
		return now.UTC().Truncate(time.Minute).Add(-age), nil
	}
	cutoff, err := time.Parse(time.RFC3339, req.Cutoff)
	if err != nil || cutoff.UTC().Format(time.RFC3339) != req.Cutoff || cutoff.Second() != 0 {
		return time.Time{}, ErrInvalid
	}
	issued := cutoff.Add(age)
	if issued.After(now) || !now.Before(issued.Add(retentionTTL)) {
		return time.Time{}, ErrStale
	}
	return cutoff, nil
}

// Rank by revision before filtering by age, so clock skew and missing older
// versions cannot reduce the number of protected entries. Hash the complete
// nullable contents in the database without returning notes to the operator.
const planHistory = `
WITH ranked AS (
 SELECT h.case_id,h.version,h.at,d.version AS head,
        row_number() OVER (PARTITION BY h.case_id ORDER BY h.version DESC) AS position,
        count(*) OVER () AS total
 FROM bluesoc_team.history h
 JOIN bluesoc_team.decisions d USING(workspace,case_id)
 WHERE h.workspace=$1
), batch AS (
 SELECT case_id,version,at,head,total FROM ranked
 WHERE position>$3 AND version<head AND at<$2
 ORDER BY at,case_id,version LIMIT $4
)
SELECT b.case_id,b.version,b.head,b.total,
       encode(sha256(convert_to(jsonb_build_array(
         extract(epoch FROM h.at),h.actor,h.role,h.owner,h.disposition,h.note
       )::text,'UTF8')),'hex')
FROM batch b JOIN bluesoc_team.history h USING(case_id,version)
WHERE h.workspace=$1
ORDER BY b.at,b.case_id,b.version`

func historyPlan(ctx context.Context, tx *sql.Tx, operator, w string, req RetentionRequest, cutoff time.Time) (RetentionResult, []byte, error) {
	result := RetentionResult{KeepDays: req.KeepDays, KeepLatest: req.KeepLatest, Cutoff: cutoff.Format(time.RFC3339)}
	query := planHistory
	if req.Confirm != "" {
		query += " FOR UPDATE OF h"
	}
	rows, err := tx.QueryContext(ctx, query, w, cutoff, req.KeepLatest, retentionBatch+1)
	if err != nil {
		return result, nil, err
	}
	defer rows.Close()
	batch := make([]retentionRow, 0, retentionBatch)
	var total int64
	for rows.Next() {
		var row retentionRow
		if err := rows.Scan(&row.CaseID, &row.Version, &row.Head, &total, &row.Fingerprint); err != nil {
			return result, nil, err
		}
		if len(batch) == retentionBatch {
			result.More = true
			continue
		}
		batch = append(batch, row)
	}
	if err := rows.Err(); err != nil {
		return result, nil, err
	}
	result.Eligible = len(batch)
	// Length-safe JSON framing binds the exact actor, workspace, policy,
	// issue minute, ordered row identities, contents and history population.
	payload, err := json.Marshal(batch)
	if err != nil {
		return result, nil, err
	}
	framed, err := json.Marshal([]any{"team-history/v1", operator, w, result, total, json.RawMessage(payload)})
	if err != nil {
		return result, nil, err
	}
	sum := sha256.Sum256(framed)
	result.Digest = hex.EncodeToString(sum[:])
	return result, payload, nil
}

// RetainHistory is an explicit action. Empty cutoff and confirmation preview
// one batch without writing a plan. The caller authenticates the operator.
// PostgreSQL authorizes the operation again inside the transaction.
func RetainHistory(ctx context.Context, db *sql.DB, operator, workspace string, req RetentionRequest) (RetentionResult, error) {
	if db == nil {
		return RetentionResult{}, ErrStore
	}
	return transact(ctx, db, func(tx *sql.Tx) (RetentionResult, error) {
		var empty RetentionResult
		role, err := grant(ctx, tx, operator, workspace)
		if err != nil {
			return empty, err
		}
		if role != "admin" {
			return empty, ErrDenied
		}
		var now time.Time
		if err = tx.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
			return empty, err
		}
		cutoff, err := retentionCutoff(now, req)
		if err != nil {
			return empty, err
		}

		if req.Confirm != "" {
			// Decision writers lock their case before appending history. Take
			// those same locks in a stable order, then use a fresh READ COMMITTED
			// snapshot to plan after any preceding writer or cleanup commits.
			if _, err = tx.ExecContext(ctx, `
				SELECT case_id FROM bluesoc_team.decisions
				WHERE workspace=$1 ORDER BY case_id FOR UPDATE`, workspace); err != nil {
				return empty, err
			}
		}
		result, batch, err := historyPlan(ctx, tx, operator, workspace, req, cutoff)
		if err != nil {
			return empty, err
		}
		if req.Confirm == "" {
			return result, nil
		}
		if req.Confirm != result.Digest {
			return empty, ErrStale
		}
		// Include time spent waiting on locks and ranking rows in the TTL.
		if err = tx.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
			return empty, err
		}
		if _, err = retentionCutoff(now, req); err != nil {
			return empty, err
		}
		if result.Eligible == 0 {
			return result, nil
		}

		deleted, err := tx.ExecContext(ctx, `
			DELETE FROM bluesoc_team.history h
			USING jsonb_to_recordset($2::jsonb) AS b(case_id text,version bigint)
			WHERE h.workspace=$1 AND h.case_id=b.case_id AND h.version=b.version`, workspace, string(batch))
		if err != nil {
			return empty, err
		}
		n, err := deleted.RowsAffected()
		if err != nil {
			return empty, err
		}
		if n != int64(result.Eligible) {
			return empty, ErrStale
		}
		audit, err := tx.ExecContext(ctx, `
			INSERT INTO bluesoc_team.retention_audit(workspace,operator,cutoff,keep_days,keep_latest,removed,digest)
			VALUES($1,$2,$3,$4,$5,$6,$7)`, workspace, operator, cutoff, req.KeepDays, req.KeepLatest, n, result.Digest)
		if err != nil {
			return empty, err
		}
		if written, err := audit.RowsAffected(); err != nil || written != 1 {
			return empty, ErrStore
		}
		result.Removed, result.Applied = int(n), true
		return result, nil
	})
}
