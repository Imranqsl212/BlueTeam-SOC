package team

import (
	"context"
	"database/sql"
	"sync"
)

// Multiple projections can share a pool. Standalone grant reads must leave
// capacity for ingestion, publication and decisions during a burst of polls.
// Operations that already hold a connection never wait here.
type roleGate struct {
	slots chan struct{}
	users int
}

var rolePools = struct {
	sync.Mutex
	active map[*sql.DB]*roleGate
}{active: make(map[*sql.DB]*roleGate)}

func admitRole(ctx context.Context, db *sql.DB) (func(), error) {
	limit := db.Stats().MaxOpenConnections
	if limit <= 1 { // Unlimited pool, or no capacity to reserve.
		return func() {}, nil
	}
	rolePools.Lock()
	gate := rolePools.active[db]
	if gate == nil {
		// Reserve one third of a bounded pool, at least one connection.
		gate = &roleGate{slots: make(chan struct{}, limit-max(1, limit/3))}
		rolePools.active[db] = gate
	}
	gate.users++
	rolePools.Unlock()

	// Drop even the pool reference after the last active or waiting read.
	// No identity, role or authorization result is shared across requests.
	drop := func() {
		rolePools.Lock()
		gate.users--
		if gate.users == 0 {
			delete(rolePools.active, db)
		}
		rolePools.Unlock()
	}
	select {
	case gate.slots <- struct{}{}:
		return func() {
			<-gate.slots
			drop()
		}, nil
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	}
}
