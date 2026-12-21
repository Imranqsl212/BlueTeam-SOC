package main

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// This lab runs its own PostgreSQL instance with track_commit_timestamp.
// Both endpoints of this interval come from the same PostgreSQL clock.
// A receipt also includes TLS, response delivery and projection work.
type commitSamples struct {
	events []time.Duration
	health []time.Duration
}

func (s *commitSamples) observe(ingested, committed time.Time, health bool) error {
	if ingested.IsZero() || committed.IsZero() || committed.Before(ingested) {
		return errors.New("missing or reversed PostgreSQL commit clock")
	}
	if health {
		s.health = append(s.health, committed.Sub(ingested))
	} else {
		s.events = append(s.events, committed.Sub(ingested))
	}
	return nil
}

func (s *commitSamples) result() object {
	return object{"events": distribution(s.events), "heartbeats": distribution(s.health),
		"clock": "Per row, PostgreSQL INSERT statement_timestamp() to its transaction commit timestamp. Both use the private database clock. Excludes earlier receiver work and subsequent projection."}
}

func walPosition(ctx context.Context, pg *sql.DB) (string, error) {
	var lsn string
	if err := pg.QueryRowContext(ctx, "SELECT pg_current_wal_insert_lsn()::text").Scan(&lsn); err != nil || lsn == "" {
		return "", errors.New("cannot read initial private WAL position")
	}
	return lsn, nil
}

func journalGrowth(ctx context.Context, pg *sql.DB, start string, out object) error {
	var wal, journal int64
	if err := pg.QueryRowContext(ctx, `SELECT pg_wal_lsn_diff(pg_current_wal_insert_lsn(), $1::pg_lsn)::bigint,
        pg_total_relation_size('bluesoc_live.events') +
        (SELECT coalesce(sum(pg_total_relation_size(inhrelid)),0)::bigint
         FROM pg_catalog.pg_inherits WHERE inhparent='bluesoc_live.events'::regclass)`, start).Scan(&wal, &journal); err != nil || wal <= 0 || journal <= 0 {
		return errors.New("cannot measure private WAL and live journal growth")
	}
	out["postgres_storage"] = object{"wal_generated_bytes": wal, "live_events_relation_bytes": journal,
		"scope": "WAL insert position difference across the timed load for the entire private cluster, including checkpoints. Journal size includes all event partitions and indexes at the end of delivery."}
	return nil
}

// Clock availability is an independent requirement. Preserve the outcome of
// comparing the bytes even if PostgreSQL cannot report a commit timestamp.
type clockGaps struct {
	missing, reversed int
	first             int
}

func (g *clockGaps) measure(row *journalRow, samples *commitSamples, health bool) {
	switch {
	case !row.committed.Valid || row.committed.Time.IsZero() || row.ingested.IsZero():
		g.missing++
	case samples == nil:
		if !row.committed.Time.Before(row.ingested) {
			return
		}
		g.reversed++
	case samples.observe(row.ingested, row.committed.Time, health) != nil:
		g.reversed++
	default:
		return
	}
	if g.first == 0 {
		g.first = row.position
	}
}

func (g clockGaps) finish(out object) error {
	if g.missing == 0 && g.reversed == 0 {
		return nil
	}
	out["commit_clock_gaps"] = object{"first_position": g.first, "missing": g.missing, "reversed": g.reversed}
	return errors.New("persisted evidence verified but PostgreSQL commit clock missing or reversed")
}
