//go:build go1.25

package main

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"bluesoc/internal/ingesttrace"
	"bluesoc/internal/team"
)

// A single occupied pool slot makes the acquisition delay deterministic.
// Empty-page lookup needs no PostgreSQL-specific operators.
func TestPostgresCheckoutDoesNotChargeSQLForPoolWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := receiptFixture(t)
		if _, err := db.Exec("CREATE TABLE bluesoc_live.workspaces(workspace TEXT,head INTEGER); INSERT INTO bluesoc_live.workspaces VALUES('fleet-example',0)"); err != nil {
			t.Fatal(err)
		}
		held, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer held.Close()
		req := &observedRequest{start: time.Now()}
		ctx := ingesttrace.With(t.Context(), req)
		done := make(chan error, 1)
		go func() {
			_, err := team.LivePage(ctx, db, "fleet-example", 0, 1)
			done <- err
		}()
		synctest.Wait()
		if db.Stats().WaitCount != 1 || req.sample.Spans[ingesttrace.PageHeadQuery][0] != 0 {
			t.Fatal("SQL started without a connection")
		}
		time.Sleep(200 * time.Millisecond)
		if err = held.Close(); err != nil {
			t.Fatal(err)
		}
		if err = <-done; err != nil {
			t.Fatal(err)
		}
		wait := req.sample.Spans[ingesttrace.PageHeadCheckout]
		query := req.sample.Spans[ingesttrace.PageHeadQuery]
		if wait[1]-wait[0] != 200000 || query[0] < wait[1] || query[0] != query[1] || db.Stats().InUse != 0 {
			t.Fatalf("acquisition %v and SQL %v overlap or leaked", wait, query)
		}
	})
}

func TestPostgresCheckoutExpiryDoesNotStartPublication(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := receiptFixture(t)
		held, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer held.Close()
		req := &observedRequest{start: time.Now()}
		ctx, cancel := context.WithTimeout(ingesttrace.With(t.Context(), req), time.Second)
		defer cancel()
		advanced, err := team.AdvanceUnchangedLive(ctx, db, "fleet-example", 1, 2)
		wait := req.sample.Spans[ingesttrace.AdvanceCheckout]
		if advanced || !errors.Is(err, context.DeadlineExceeded) || wait[1]-wait[0] != 1000000 || req.sample.Spans[ingesttrace.AdvanceQuery][0] != 0 {
			t.Fatalf("publication after expired wait %v: %v", wait, err)
		}
	})
}
