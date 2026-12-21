package main

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// The diagnostic replay uses the existing private lab_app pool. A separate
// admin session could deny the ninth application client on reconnect. Skip
// a sample when fewer than two connections are idle at the sampling instant.
const pgWaitSQL = `
SELECT d.xact_commit, d.xact_rollback, a.*
FROM pg_catalog.pg_stat_database AS d
CROSS JOIN (
  SELECT count(*),
         count(*) FILTER (WHERE state LIKE 'idle in transaction%'),
         count(*) FILTER (WHERE state='active'),
         count(*) FILTER (WHERE state='active' AND wait_event_type IS NOT NULL),
         count(*) FILTER (WHERE state='active' AND wait_event_type='Lock'),
         count(*) FILTER (WHERE state='active' AND wait_event_type='LWLock'),
         count(*) FILTER (WHERE state='active' AND wait_event_type='BufferPin'),
         count(*) FILTER (WHERE state='active' AND wait_event_type='IO'),
         count(*) FILTER (WHERE state='active' AND wait_event_type='IO' AND wait_event IN ('WALSync','WALWrite')),
         count(*) FILTER (WHERE state='active' AND wait_event_type='Client'),
         count(*) FILTER (WHERE state='active' AND wait_event_type='Lock' AND wait_event='extend'),
         count(*) FILTER (WHERE state='active' AND wait_event_type='Lock' AND wait_event='transactionid'),
         count(*) FILTER (WHERE state='active' AND wait_event_type='Lock' AND wait_event='tuple'),
         count(*) FILTER (WHERE state='active' AND wait_event_type='IO' AND wait_event='DataFileExtend'),
         count(*) FILTER (WHERE state='active' AND wait_event_type='IO' AND wait_event='DataFileRead'),
         count(*) FILTER (WHERE state='active' AND wait_event_type='IO' AND wait_event='DataFileWrite')
  FROM pg_catalog.pg_stat_activity
  WHERE datname = current_database() AND usename = current_user
    AND backend_type = 'client backend' AND pid <> pg_backend_pid()
) AS a
WHERE d.datname = current_database()`

type pgActivity struct {
	Commit     int64 `json:"xact_commit"`
	Rollback   int64 `json:"xact_rollback"`
	Clients    int   `json:"clients"`
	IdleInTx   int   `json:"idle_in_transaction"`
	Active     int   `json:"active"`
	Waiting    int   `json:"active_waiting"`
	Lock       int   `json:"lock"`
	LWLock     int   `json:"lwlock"`
	BufferPin  int   `json:"buffer_pin"`
	IO         int   `json:"io"`
	WALWrite   int   `json:"io_wal_write_or_sync"`
	ClientWait int   `json:"client_wait"`
	ExtendLock int   `json:"lock_extend"`
	XactLock   int   `json:"lock_transactionid"`
	TupleLock  int   `json:"lock_tuple"`
	FileExtend int   `json:"io_data_file_extend"`
	FileRead   int   `json:"io_data_file_read"`
	FileWrite  int   `json:"io_data_file_write"`
}

type pgWaitSample struct {
	At       int64       `json:"at_us"`
	Duration int64       `json:"duration_us"`
	Idle     int         `json:"pool_idle"`
	InUse    int         `json:"pool_in_use"`
	Status   string      `json:"status"`
	Counts   *pgActivity `json:"counts,omitempty"`
}

func samplePostgres(ctx context.Context, start time.Time, db *sql.DB) pgWaitSample {
	now := time.Now()
	s := db.Stats()
	row := pgWaitSample{At: now.Sub(start).Microseconds(), Idle: s.Idle, InUse: s.InUse, Status: "skipped_pool_busy"}
	if s.Idle >= 2 {
		read, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		defer cancel()
		var a pgActivity
		err := db.QueryRowContext(read, pgWaitSQL).Scan(&a.Commit, &a.Rollback, &a.Clients, &a.IdleInTx,
			&a.Active, &a.Waiting, &a.Lock, &a.LWLock, &a.BufferPin, &a.IO, &a.WALWrite, &a.ClientWait,
			&a.ExtendLock, &a.XactLock, &a.TupleLock, &a.FileExtend, &a.FileRead, &a.FileWrite)
		switch {
		case err == nil:
			row.Status, row.Counts = "observed", &a
		case errors.Is(read.Err(), context.DeadlineExceeded):
			row.Status = "timeout"
		case read.Err() != nil:
			row.Status = "canceled"
		default:
			row.Status = "unavailable"
		}
	}
	row.Duration = time.Since(now).Microseconds()
	return row
}

type pgWaitHistory struct {
	ring [60]pgWaitSample
	next int
}

func (h *pgWaitHistory) add(row pgWaitSample) {
	h.ring[h.next%len(h.ring)] = row
	h.next++
}

func (h *pgWaitHistory) report(through int64) object {
	var observed, skipped, failed int
	var samples []pgWaitSample
	for i := max(0, h.next-len(h.ring)); i < h.next; i++ {
		s := h.ring[i%len(h.ring)]
		if s.At < through-time.Minute.Microseconds() || s.At > through {
			continue
		}
		switch s.Status {
		case "observed":
			observed++
		case "skipped_pool_busy":
			skipped++
		default:
			failed++
		}
		samples = append(samples, s)
	}
	return object{
		"scope":       "Replay only. Samples use driver monotonic offsets from steady start. Activity excludes the observer. Wait counts cover active clients, with WAL write/sync included in IO. Database transaction counters are cumulative, may lag and include observer transactions. A skipped or failed read provides no wait evidence.",
		"interval_ms": 1000, "observed": observed, "skipped": skipped, "failed": failed, "samples": samples,
	}
}

// Join the observer before returning the report. A missed observation
// never cancels the workload or substitutes for a delivery check.
func observePostgres(ctx context.Context, start time.Time, db *sql.DB, out object) func() {
	if db == nil {
		return func() {}
	}
	var history pgWaitHistory
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stop:
				return
			case <-tick.C:
				history.add(samplePostgres(ctx, start, db))
			}
		}
	}()
	return func() {
		close(stop)
		<-done
		through := time.Since(start).Microseconds()
		if dispatch, ok := out["dispatch_trace"].(object); ok {
			if end, ok := dispatch["through_us"].(int64); ok {
				through = end
			}
		}
		out["postgres_waits"] = history.report(through)
	}
}
