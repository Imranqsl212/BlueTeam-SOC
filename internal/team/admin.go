package team

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Use the last grant journal ID including revocations to guard stale edits.
// IDs travel as decimal strings to preserve PostgreSQL bigint in browsers.
type Member struct {
	Actor    string `json:"actor"`
	Role     string `json:"role"`
	Policy   string `json:"policy"`
	Revision string `json:"revision"`
}

type AccessChange struct {
	Actor    string `json:"actor"`
	Role     string `json:"role"`
	Revision string `json:"revision"`
	Reason   string `json:"reason"`
}

func requireAdmin(ctx context.Context, tx *sql.Tx, operator, workspace string) error {
	role, err := grant(ctx, tx, operator, workspace)
	if err != nil {
		return err
	}
	if role != "admin" {
		return ErrDenied
	}
	return nil
}

// Include revoked subjects from the policy and orphaned grants for cleanup.
// Only IDs and roles for this workspace enter the query, never credential data.
func Members(ctx context.Context, db *sql.DB, operator, w string, policy map[string]string) ([]Member, error) {
	return transact(ctx, db, func(tx *sql.Tx) ([]Member, error) {
		if err := requireAdmin(ctx, tx, operator, w); err != nil {
			return nil, err
		}
		values, err := json.Marshal(policy)
		if err != nil || len(policy) == 0 {
			return nil, ErrDenied
		}
		rows, err := tx.QueryContext(ctx, `WITH allowed AS (SELECT key COLLATE "C" AS actor, value AS policy FROM jsonb_each_text($2::jsonb)),
    active AS (SELECT actor, role FROM bluesoc_team.grants WHERE workspace=$1),
    latest AS (SELECT actor,max(id) AS revision FROM bluesoc_team.grant_audit WHERE workspace=$1 GROUP BY actor)
    SELECT actor,coalesce(role,''),coalesce(policy,''),coalesce(revision,0)::text
    FROM allowed FULL JOIN active USING (actor) LEFT JOIN latest USING (actor)
    ORDER BY actor LIMIT 513`, w, string(values))
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		members := []Member{}
		for rows.Next() {
			var m Member
			if err := rows.Scan(&m.Actor, &m.Role, &m.Policy, &m.Revision); err != nil {
				return nil, err
			}
			if len(members) >= 512 {
				return nil, ErrStore
			}
			members = append(members, m)
		}
		return members, rows.Err()
	})
}

func validID(s string) bool {
	n, err := strconv.ParseInt(s, 10, 64)
	return err == nil && n > 0 && strconv.FormatInt(n, 10) == s
}

// ChangeAccess may revoke or synchronize a policy entry. It cannot
// mint accounts, expand the policy or change its own authority.
func ChangeAccess(ctx context.Context, db *sql.DB, operator, w string, policy map[string]string, c AccessChange) (Member, error) {
	c.Reason = strings.TrimSpace(c.Reason)
	if !actorID(c.Actor) || !validText(c.Reason) || len(c.Reason) == 0 || len(c.Reason) > 512 ||
		strings.IndexFunc(c.Reason, unicode.IsControl) >= 0 || (c.Revision != "0" && !validID(c.Revision)) || (c.Role != "revoked" && !validRole(c.Role)) {
		return Member{}, ErrInvalid
	}
	if c.Actor == operator || policy[operator] != "admin" || c.Role != "revoked" && policy[c.Actor] != c.Role {
		return Member{}, ErrDenied
	}
	return transact(ctx, db, func(tx *sql.Tx) (Member, error) {
		// Serialize administrative writes, including re-grants where no subject
		// row exists. Grant checks and case reads can continue during this lock.
		if _, err := tx.ExecContext(ctx, "LOCK TABLE bluesoc_team.grants IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return Member{}, err
		}
		if err := requireAdmin(ctx, tx, operator, w); err != nil {
			return Member{}, err
		}
		var previous, revision string
		err := tx.QueryRowContext(ctx, `SELECT
   coalesce((SELECT role FROM bluesoc_team.grants WHERE workspace=$1 AND actor=$2),''),
   coalesce(max(id),0)::text FROM bluesoc_team.grant_audit WHERE workspace=$1 AND actor=$2`, w, c.Actor).Scan(&previous, &revision)
		if err != nil {
			return Member{}, err
		}
		if revision != c.Revision {
			return Member{}, ErrStale
		}
		if previous == c.Role || previous == "" && c.Role == "revoked" {
			return Member{}, ErrInvalid
		}
		if _, err := tx.ExecContext(ctx, `SELECT set_config('bluesoc.operator',$1,true),set_config('bluesoc.reason',$2,true)`, operator, c.Reason); err != nil {
			return Member{}, err
		}
		after := c.Role
		if c.Role == "revoked" {
			after = ""
			_, err = tx.ExecContext(ctx, `DELETE FROM bluesoc_team.grants WHERE workspace=$1 AND actor=$2`, w, c.Actor)
		} else {
			_, err = tx.ExecContext(ctx, `INSERT INTO bluesoc_team.grants (workspace,actor,role) VALUES($1,$2,$3)
    ON CONFLICT (actor,workspace) DO UPDATE SET role=excluded.role`, w, c.Actor, c.Role)
		}
		if err != nil {
			return Member{}, err
		}
		// Reject the write if the trigger did not produce its exact audit record.
		m := Member{Actor: c.Actor, Role: after, Policy: policy[c.Actor]}
		err = tx.QueryRowContext(ctx, `SELECT id::text FROM bluesoc_team.grant_audit
   WHERE workspace=$1 AND actor=$2 AND id>$3::bigint AND operator=$4 AND reason=$5
    AND coalesce(old_role,'')=$6 AND coalesce(new_role,'')=$7 ORDER BY id DESC LIMIT 1`,
			w, c.Actor, c.Revision, operator, c.Reason, previous, after).Scan(&m.Revision)
		return m, err
	})
}

type AuditPage struct {
	Entries []AuditEntry `json:"entries"`
	Next    string       `json:"next"`
}

type AuditEntry struct {
	ID       string `json:"id"`
	At       string `json:"at"`
	Operator string `json:"operator"`
	User     string `json:"db_user,omitempty"`
	Action   string `json:"action"`
	Actor    string `json:"actor,omitempty"`
	Old      string `json:"old_role,omitempty"`
	New      string `json:"new_role,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Cutoff   string `json:"cutoff,omitempty"`
	Days     int    `json:"keep_days,omitempty"`
	Latest   int    `json:"keep_latest,omitempty"`
	Removed  int    `json:"removed,omitempty"`
	Digest   string `json:"digest,omitempty"`
}

func ReadAudit(ctx context.Context, db *sql.DB, operator, w, stream, before string) (AuditPage, error) {
	if before != "" && !validID(before) {
		return AuditPage{}, ErrInvalid
	}
	query := `SELECT id::text, at, operator,db_user,action,actor,coalesce(old_role,''),coalesce(new_role,''),reason FROM bluesoc_team.grant_audit`
	switch stream {
	case "grants":
	case "retention":
		query = `SELECT id::text,at,operator,cutoff,keep_days,keep_latest,removed,digest FROM bluesoc_team.retention_audit`
	default:
		return AuditPage{}, ErrInvalid
	}
	query += ` AS journal WHERE workspace=$1 AND (NULLIF($2,'')::bigint IS NULL OR journal.id<NULLIF($2,'')::bigint)
  ORDER BY journal.id DESC LIMIT 26`
	return transact(ctx, db, func(tx *sql.Tx) (AuditPage, error) {
		if err := requireAdmin(ctx, tx, operator, w); err != nil {
			return AuditPage{}, err
		}
		rows, err := tx.QueryContext(ctx, query, w, before)
		if err != nil {
			return AuditPage{}, err
		}
		defer rows.Close()
		page := AuditPage{Entries: []AuditEntry{}}
		for rows.Next() {
			if len(page.Entries) == 25 {
				page.Next = page.Entries[24].ID
				break
			}
			var entry AuditEntry
			var at, cutoff time.Time
			if stream == "grants" {
				err = rows.Scan(&entry.ID, &at, &entry.Operator, &entry.User, &entry.Action, &entry.Actor, &entry.Old, &entry.New, &entry.Reason)
			} else {
				err = rows.Scan(&entry.ID, &at, &entry.Operator, &cutoff, &entry.Days, &entry.Latest, &entry.Removed, &entry.Digest)
				entry.Cutoff = cutoff.UTC().Format(time.RFC3339Nano)
				entry.Action = "prune"
			}
			if err != nil {
				return AuditPage{}, err
			}
			entry.At = at.UTC().Format(time.RFC3339Nano)
			page.Entries = append(page.Entries, entry)
		}
		return page, rows.Err()
	})
}
