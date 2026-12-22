package team

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestRoleAdmissionReservesOneConnection(t *testing.T) {
	ctx, writer, reader := liveTestClients(t)
	reader.SetMaxOpenConns(4)
	tx, err := writer.BeginTx(ctx, nil)
	check(t, err)
	queries, cancel := context.WithCancel(ctx)
	var ready, done sync.WaitGroup
	defer func() {
		cancel()
		tx.Rollback()
		done.Wait()
	}()
	_, err = tx.ExecContext(ctx, "DELETE FROM bluesoc_team.grants WHERE workspace=$1 AND actor='guest'", liveTestWorkspace)
	check(t, err)

	// A locking read must wait for the pending deletion. Start all readers
	// together and keep that grant locked until every caller has canceled.
	const burst = 8
	type result struct {
		role string
		err  error
	}
	start := make(chan struct{})
	results := make(chan result, burst)
	ready.Add(burst)
	done.Add(burst)
	for range burst {
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			role, err := Role(queries, reader, "guest", liveTestWorkspace)
			results <- result{role, err}
		}()
	}
	ready.Wait()
	close(start)

	// Count real lock waiters in this test's private database. Use another
	// writer connection so each observation gets a fresh statistics snapshot.
	bound, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		var waiting int
		check(t, writer.QueryRowContext(bound, `SELECT count(*) FROM pg_catalog.pg_stat_activity
			WHERE datname=current_database() AND wait_event_type='Lock'`).Scan(&waiting))
		stats := reader.Stats()
		if stats.InUse > 3 || stats.WaitCount != 0 {
			t.Fatalf("role burst exhausted reader pool: %+v", stats)
		}
		if waiting == 3 && stats.InUse == 3 {
			break
		}
		select {
		case early := <-results:
			t.Fatalf("role returned with deletion pending: %+v", early)
		case <-bound.Done():
			t.Fatalf("expected three blocked readers, got %d with %+v", waiting, stats)
		case <-tick.C:
		}
	}
	var one int
	check(t, reader.QueryRowContext(bound, "SELECT 1").Scan(&one))
	if stats := reader.Stats(); one != 1 || stats.WaitCount != 0 || stats.InUse != 3 {
		t.Fatalf("independent read did not use the reserved connection: %+v", stats)
	}

	cancel()
	for range burst {
		select {
		case got := <-results:
			if got.role != "" || !errors.Is(got.err, context.Canceled) {
				t.Fatalf("canceled role returned %+v", got)
			}
		case <-ctx.Done():
			t.Fatal("role cancellation waited for grant release")
		}
	}
	if stats := reader.Stats(); stats.InUse != 0 || stats.WaitCount != 0 {
		t.Fatalf("unexpected connection use after cancellation: %+v", stats)
	}
	check(t, tx.Commit())
	if role, err := Role(ctx, reader, "guest", liveTestWorkspace); role != "" || err != ErrDenied {
		t.Fatalf("role after revocation returned %q, %v", role, err)
	}
}
