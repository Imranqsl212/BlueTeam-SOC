// Package team stores workspace grants and shared decisions for fixed local
// snapshots and opt-in live evidence. The caller supplies an authenticated actor and a
// PostgreSQL connection pool. No constructor opens a connection implicitly.
package team

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"

	"bluesoc/internal/ingesttrace"
)

var (
	ErrDenied  = errors.New("team access denied")
	ErrStale   = errors.New("team case or evidence changed, reload before saving")
	ErrInvalid = errors.New("invalid team grant, case or decision")
	ErrStore   = errors.New("team store unavailable")
	name       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
)

type Grant struct {
	Actor     string `json:"actor"`
	Role      string `json:"role"`
	Workspace string `json:"workspace"`
}

func actorID(actor string) bool { return actor != "local" && name.MatchString(actor) }

func validRole(role string) bool {
	switch role {
	case "viewer", "analyst", "approver", "admin":
		return true
	}
	return false
}

// Never expose driver diagnostics, SQL or connection settings at the API boundary.
func safeError(ctx context.Context, err error) error {
	switch err {
	case nil, ErrInvalid, ErrDenied, ErrStale:
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return ErrStore
}

func transact[T any](ctx context.Context, db *sql.DB, f func(*sql.Tx) (T, error)) (T, error) {
	var zero T
	tx, release, err := ingesttrace.Begin(ctx, db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, ingesttrace.SharedCheckout, ingesttrace.SharedBegin)
	if err != nil {
		return zero, safeError(ctx, err)
	}
	defer release()
	defer tx.Rollback()
	value, err := f(tx)
	if err != nil {
		return zero, safeError(ctx, err)
	}
	finish := ingesttrace.Start(ctx, ingesttrace.SharedCommit)
	err = tx.Commit()
	finish()
	if err != nil {
		return zero, safeError(ctx, err)
	}
	return value, nil
}

// BindEvidence pins the caller's frozen telemetry and rule snapshot at startup.
// Conflicting clients may observe the first pin but can never replace it.
func BindEvidence(ctx context.Context, db *sql.DB, w, digest string) error {
	if !name.MatchString(w) || len(digest) != sha256.Size*2 {
		return ErrInvalid
	}
	raw, err := hex.DecodeString(digest)
	if err != nil {
		return ErrInvalid
	}
	_, err = transact(ctx, db, func(tx *sql.Tx) (bool, error) {
		installed, err := bindingLock(ctx, tx)
		if err != nil {
			return false, err
		}
		if installed {
			live, err := hasLiveBinding(ctx, tx, w)
			if err != nil {
				return false, err
			}
			if live {
				return false, ErrStale
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO bluesoc_team.evidence(workspace,digest)
 VALUES($1,$2) ON CONFLICT (workspace) DO NOTHING`, w, raw); err != nil {
			return false, err
		}
		var same bool
		if err := tx.QueryRowContext(ctx, `SELECT digest=$2 FROM bluesoc_team.evidence WHERE workspace=$1`, w, raw).Scan(&same); err != nil {
			return false, err
		}
		if !same {
			return false, ErrStale
		}
		return true, nil
	})
	return err
}

func validate(grants []Grant) error {
	if len(grants) == 0 || len(grants) > 256*256 {
		return ErrInvalid
	}
	seen := make(map[[2]string]bool, len(grants))
	for _, g := range grants {
		key := [2]string{g.Actor, g.Workspace}
		if !actorID(g.Actor) || !name.MatchString(g.Workspace) || !validRole(g.Role) || seen[key] {
			return ErrInvalid
		}
		seen[key] = true
	}
	return nil
}

// Seed runs once, even when a later revocation removes the final grant.
// A failed first transaction leaves the entire initialization retryable.
func Seed(ctx context.Context, db *sql.DB, grants []Grant) error {
	if err := validate(grants); err != nil {
		return err
	}
	data, err := json.Marshal(grants)
	if err != nil {
		return ErrInvalid
	}
	_, err = transact(ctx, db, func(tx *sql.Tx) (bool, error) {
		var seeded bool
		if err := tx.QueryRowContext(ctx, `SELECT seeded_at IS NOT NULL FROM bluesoc_team.meta WHERE singleton AND version=2 FOR UPDATE`).Scan(&seeded); err != nil || seeded {
			return false, err
		}
		if _, err := tx.ExecContext(ctx, `SELECT set_config('bluesoc.seed','on',true)`); err != nil {
			return false, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO bluesoc_team.grants(actor,workspace,role)
 SELECT actor,workspace,role FROM jsonb_to_recordset($1::jsonb) AS g(actor text,workspace text,role text)`, string(data)); err != nil {
			return false, err
		}
		_, err := tx.ExecContext(ctx, `UPDATE bluesoc_team.meta SET seeded_at=clock_timestamp() WHERE singleton`)
		return true, err
	})
	return err
}

type grantReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Decision callers pass their transaction so the shared row lock lasts
// through the protected work. Standalone reads use the same locking SQL.
func grant(ctx context.Context, q grantReader, actor, w string) (string, error) {
	if !actorID(actor) || !name.MatchString(w) {
		return "", ErrDenied
	}
	var role string
	err := q.QueryRowContext(ctx, `SELECT role FROM bluesoc_team.grants WHERE actor=$1 AND workspace=$2 FOR SHARE`, actor, w).Scan(&role)
	if err == sql.ErrNoRows || (err == nil && !validRole(role)) {
		return "", ErrDenied
	}
	return role, err
}

func Role(ctx context.Context, db *sql.DB, actor, w string) (string, error) {
	ctx, done := ingesttrace.RoleTiming(ctx)
	defer done()
	finish := ingesttrace.Start(ctx, ingesttrace.RoleAdmission)
	leave, err := admitRole(ctx, db)
	finish()
	if err != nil {
		return "", err
	}
	defer leave()
	// PostgreSQL runs this one statement in its own transaction. The row
	// lock is still held through the read, without a separate BEGIN/COMMIT
	// round trip for every SSE poll, enqueue and disclosure.
	conn, release, err := ingesttrace.Checkout(ctx, db, ingesttrace.SharedCheckout)
	if err != nil {
		return "", safeError(ctx, err)
	}
	defer release()
	role, err := grant(ctx, conn, actor, w)
	if err != nil {
		return "", safeError(ctx, err)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return role, nil
}

func List(ctx context.Context, db *sql.DB, actor, role string) ([]string, error) {
	if !actorID(actor) || !validRole(role) {
		return nil, ErrDenied
	}
	rows, err := db.QueryContext(ctx, `SELECT workspace FROM bluesoc_team.grants WHERE actor=$1 AND role=$2 ORDER BY workspace`, actor, role)
	if err != nil {
		return nil, safeError(ctx, err)
	}
	defer rows.Close()
	spaces := []string{}
	for rows.Next() {
		var w string
		if err := rows.Scan(&w); err != nil {
			return nil, safeError(ctx, err)
		}
		spaces = append(spaces, w)
	}
	if err := rows.Err(); err != nil {
		return nil, safeError(ctx, err)
	}
	return spaces, nil
}
