package team

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"strings"

	"bluesoc/internal/ingesttrace"
	"bluesoc/internal/model"
	"bluesoc/internal/serviceid"
	"github.com/lib/pq"
)

const liveSource = "authenticated-endpoint"

func liveBinding(ctx context.Context, tx *sql.Tx, w string) (bool, error) {
	if !journalWorkspace(w) {
		return false, nil
	}
	var installed bool
	if err := tx.QueryRowContext(ctx, `SELECT to_regnamespace('bluesoc_live') IS NOT NULL`).Scan(&installed); err != nil || !installed {
		return false, err
	}
	return hasLiveBinding(ctx, tx, w)
}

// A reader may use only a complete projection. The shared lock holds the
// evidence head stable through an optimistic decision and its history write.
func requireProjection(ctx context.Context, tx *sql.Tx, w string, live bool) error {
	if !live {
		bound, err := liveBinding(ctx, tx, w)
		if err != nil {
			return err
		}
		if bound {
			return ErrStale
		}
		return nil
	}
	if !journalWorkspace(w) {
		return ErrInvalid
	}
	var published bool
	err := tx.QueryRowContext(ctx, `SELECT head=published FROM bluesoc_live.workspaces WHERE workspace=$1 FOR SHARE`, w).Scan(&published)
	if err == sql.ErrNoRows || err == nil && !published {
		return ErrStale
	}
	return err
}

// Cases originate in the projection, never in a request body. Local analyst
// state must not become either evidence or the initial shared decision.
func liveSnapshot(w string, c model.Case) ([]byte, error) {
	source := liveSource
	if serviceid.Workspace(w) {
		source = serviceid.Source
	}
	if c.Workspace != w || c.Source != source || !name.MatchString(c.ID) || len(c.EventIDs) == 0 || len(c.Alerts) == 0 {
		return nil, ErrInvalid
	}
	device, _, _ := strings.Cut(c.EventIDs[0], ":")
	if !liveDevice.MatchString(device) {
		return nil, ErrInvalid
	}
	present := make(map[string]bool, len(c.EventIDs))
	for _, id := range c.EventIDs {
		if !strings.HasPrefix(id, device+":") || present[id] || (source == serviceid.Source && !serviceid.Belongs(id, device)) {
			return nil, ErrInvalid
		}
		present[id] = true
	}
	for _, a := range c.Alerts {
		if !present[a.EventID] {
			return nil, ErrInvalid
		}
		for _, id := range a.EvidenceIDs {
			if !present[id] {
				return nil, ErrInvalid
			}
		}
	}
	return snapshotBytes(c), nil
}

const liveDecisionVersions = `FROM bluesoc_team.decisions d LEFT JOIN LATERAL (
             SELECT digest FROM bluesoc_live.case_versions
             WHERE workspace=d.workspace AND case_id=d.case_id
             ORDER BY version DESC LIMIT 1
            ) s ON true WHERE d.workspace=$1`

// AdvanceUnchangedLive publishes a freshly projected batch that skipped
// correlation for every device. Both cursor endpoints must still match and
// every shared decision must still refer to its latest recorded evidence.
// A miss leaves the cursor untouched and requires full PublishLive validation.
func AdvanceUnchangedLive(ctx context.Context, db *sql.DB, w string, from, to int64) (bool, error) {
	if !journalWorkspace(w) || from < 0 || from >= to {
		return false, ErrInvalid
	}
	conn, release, err := ingesttrace.Checkout(ctx, db, ingesttrace.AdvanceCheckout)
	if err != nil {
		return false, safeError(ctx, err)
	}
	defer release()
	defer ingesttrace.Start(ctx, ingesttrace.AdvanceQuery)()
	result, err := conn.ExecContext(ctx, `UPDATE bluesoc_live.workspaces SET published=head
		WHERE workspace=$1 AND published=$2 AND head=$3
		  AND NOT EXISTS (SELECT 1 `+liveDecisionVersions+` AND d.evidence IS DISTINCT FROM s.digest)`, w, from, to)
	if err != nil {
		return false, safeError(ctx, err)
	}
	n, err := result.RowsAffected()
	return n == 1, safeError(ctx, err)
}

// PublishLive binds the complete case list to the projected ledger head.
// A changed case advances the same revision counter as a manual edit, so a
// stale browser cannot save an old judgment against silently updated inputs.
// Only changed snapshots are written. Retries at the same head must agree.
func PublishLive(ctx context.Context, db *sql.DB, w string, position int64, cs []model.Case) error {
	if !journalWorkspace(w) || position < 0 {
		return ErrInvalid
	}
	entries := make(map[string][]byte, len(cs))
	for _, c := range cs {
		data, err := liveSnapshot(w, c)
		if err != nil || entries[c.ID] != nil {
			return ErrInvalid
		}
		entries[c.ID] = data
	}
	_, err := transact(ctx, db, func(tx *sql.Tx) (bool, error) {
		var head, published int64
		err := tx.QueryRowContext(ctx, `SELECT head,published FROM bluesoc_live.workspaces WHERE workspace=$1 FOR UPDATE`, w).Scan(&head, &published)
		if err != nil {
			return false, err
		}
		if head != position {
			return false, ErrStale
		}
		rows, err := tx.QueryContext(ctx, `SELECT d.case_id,d.evidence,s.digest `+liveDecisionVersions, w)
		if err != nil {
			return false, err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var current, stored []byte
			if err = rows.Scan(&id, &current, &stored); err != nil {
				return false, err
			}
			if !bytes.Equal(current, stored) {
				return false, ErrStore
			}
			candidate, ok := entries[id]
			if !ok {
				return false, ErrStale
			}
			digest := sha256.Sum256(candidate)
			if bytes.Equal(current, digest[:]) {
				delete(entries, id)
			}
		}
		if err = rows.Err(); err != nil {
			return false, err
		}
		if head == published {
			if len(entries) > 0 {
				return false, ErrStale
			}
			return true, nil
		}
		if len(entries) != 0 {
			var ids []string
			var snapshots pq.ByteaArray
			cited := map[string]bool{}
			var evidence []string
			for _, c := range cs {
				snapshot, changed := entries[c.ID]
				if !changed {
					continue
				}
				ids = append(ids, c.ID)
				snapshots = append(snapshots, snapshot)
				for _, id := range c.EventIDs {
					if !cited[id] {
						cited[id] = true
						evidence = append(evidence, id)
					}
				}
			}
			var count int
			if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM bluesoc_live.events WHERE workspace=$1
                AND position<=$2 AND event_id=ANY($3)`, w, head, pq.Array(evidence)).Scan(&count); err != nil {
				return false, err
			}
			if count != len(evidence) {
				return false, ErrStale
			}
			result, err := tx.ExecContext(ctx, `WITH incoming AS (
              SELECT case_id,snapshot,sha256(snapshot) AS digest
              FROM unnest($3::text[],$4::bytea[]) AS items(case_id,snapshot)
            ), changed AS (
              INSERT INTO bluesoc_team.decisions AS d(workspace,case_id,evidence)
              SELECT $1,case_id,digest FROM incoming ORDER BY case_id COLLATE "C"
              ON CONFLICT(workspace,case_id) DO UPDATE
                SET evidence=excluded.evidence,version=d.version+1
              RETURNING case_id,version
            )
            INSERT INTO bluesoc_live.case_versions(workspace,case_id,version,position,snapshot,digest)
              SELECT $1,case_id,version,$2,snapshot,digest FROM changed JOIN incoming USING(case_id)`, w, head, pq.Array(ids), snapshots)
			if err != nil {
				return false, err
			}
			if n, err := result.RowsAffected(); err != nil || n != int64(len(entries)) {
				return false, ErrStore
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE bluesoc_live.workspaces SET published=head WHERE workspace=$1`, w)
		return true, err
	})
	return err
}

func LiveReads(ctx context.Context, db *sql.DB, actor string, cs []model.Case) ([]model.Case, error) {
	return reads(ctx, db, actor, cs, true)
}

func LiveUpdate(ctx context.Context, db *sql.DB, actor string, c model.Case, p Patch) (model.Case, error) {
	return update(ctx, db, actor, c, p, true)
}

// LiveEvidence returns only the evidence considered at a decision revision.
// Version zero selects the current published evidence. The returned case
// version is the first decision revision bound to that snapshot. Notes and
// ownership remain in the grant-protected decision history.
func LiveEvidence(ctx context.Context, db *sql.DB, actor, w, id string, version int) (model.Case, int64, error) {
	type result struct {
		evidence model.Case
		position int64
	}
	data, err := transact(ctx, db, func(tx *sql.Tx) (result, error) {
		if _, err := grant(ctx, tx, actor, w); err != nil {
			return result{}, err
		}
		if !journalWorkspace(w) || !name.MatchString(id) || version < 0 {
			return result{}, ErrInvalid
		}
		if version == 0 {
			if err := requireProjection(ctx, tx, w, true); err != nil {
				return result{}, err
			}
		}
		var snapshot, digest []byte
		var answer result
		var first int
		err := tx.QueryRowContext(ctx, `SELECT s.snapshot,s.digest,s.position,s.version
            FROM bluesoc_live.case_versions s JOIN bluesoc_team.decisions d USING(workspace,case_id)
            WHERE s.workspace=$1 AND s.case_id=$2 AND $3::bigint<=d.version
              AND s.version<=coalesce(nullif($3::bigint,0),d.version)
            ORDER BY s.version DESC LIMIT 1`, w, id, version).Scan(&snapshot, &digest, &answer.position, &first)
		if err == sql.ErrNoRows {
			return result{}, ErrStale
		}
		if err != nil {
			return result{}, err
		}
		sum := sha256.Sum256(snapshot)
		if !bytes.Equal(sum[:], digest) || json.Unmarshal(snapshot, &answer.evidence) != nil ||
			answer.evidence.Workspace != w || answer.evidence.ID != id {
			return result{}, ErrStore
		}
		answer.evidence.Version = first
		return answer, nil
	})
	return data.evidence, data.position, err
}
