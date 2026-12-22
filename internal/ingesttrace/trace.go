// Package ingesttrace exposes timing boundaries to an in-process observer.
// Only the synthetic load driver installs one. Neither rows nor credentials
// cross this interface.
package ingesttrace

import (
	"context"
	"database/sql"
)

type Phase uint8

const (
	TLS Phase = iota
	Handler
	DeviceAccess
	Delivery
	LocalCheckout
	LocalBegin
	Append
	SharedCheckout
	SharedBegin
	HeadLock
	SharedCommit
	Page
	Projection
	Cases
	Advance
	Publish
	LocalCommit
	ClientTLS
	Accept
	PriorRows
	InsertRows
	UpdateHead
	PageHeadCheckout
	PageHeadQuery
	PageCheckout
	PageQuery
	AdvanceCheckout
	AdvanceQuery
	PublishCheckout
	PublishBegin
	PublishCommit
	RoleAdmission
	Count
)

type Observer interface {
	Mark(phase Phase, begin bool)
}

type key struct{}

// SSE production and disclosure can run concurrently on the same HTTP
// context. Give each role read its own observer to avoid overlapping spans.
type roleKey struct{}
type RoleStart func() (Observer, func())

func WithRoleTiming(ctx context.Context, begin RoleStart) context.Context {
	return context.WithValue(ctx, roleKey{}, begin)
}

func RoleTiming(ctx context.Context) (context.Context, func()) {
	if start, ok := ctx.Value(roleKey{}).(RoleStart); ok {
		if o, finish := start(); o != nil {
			return With(ctx, o), finish
		}
	}
	return ctx, noop
}

func With(ctx context.Context, observer Observer) context.Context {
	return context.WithValue(ctx, key{}, observer)
}

func noop() {}

func Start(ctx context.Context, phase Phase) func() {
	if o, ok := ctx.Value(key{}).(Observer); ok {
		o.Mark(phase, true)
		return func() { o.Mark(phase, false) }
	}
	return noop
}

// Statements is the common subset used by a pool and one checked-out connection.
type Statements interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// Checkout separates pool acquisition from the client-observed statement.
// Normal callers retain database/sql's default connection and retry policy.
func Checkout(ctx context.Context, db *sql.DB, phase Phase) (Statements, func(), error) {
	o, ok := ctx.Value(key{}).(Observer)
	if !ok {
		return db, noop, nil
	}
	o.Mark(phase, true)
	conn, err := db.Conn(ctx)
	o.Mark(phase, false)
	if err != nil {
		return nil, noop, err
	}
	return conn, func() { conn.Close() }, nil
}

// Begin separates checkout from BEGIN (including SQLite's immediate lock).
// The caller releases the connection after commit or rollback, in that order.
func Begin(ctx context.Context, db *sql.DB, opts *sql.TxOptions, checkout, begin Phase) (*sql.Tx, func(), error) {
	o, ok := ctx.Value(key{}).(Observer)
	if !ok {
		tx, err := db.BeginTx(ctx, opts)
		return tx, noop, err
	}
	o.Mark(checkout, true)
	conn, err := db.Conn(ctx)
	o.Mark(checkout, false)
	if err != nil {
		return nil, noop, err
	}
	o.Mark(begin, true)
	tx, err := conn.BeginTx(ctx, opts)
	o.Mark(begin, false)
	if err != nil {
		conn.Close()
		return nil, noop, err
	}
	return tx, func() { conn.Close() }, nil
}
