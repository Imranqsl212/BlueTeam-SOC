package main

import (
	"database/sql"
	"reflect"
	"testing"
	"time"

	_ "github.com/lib/pq"
)

func TestTeamProfilePostgresPoolUsesDeclaredLimit(t *testing.T) {
	db, err := sql.Open("postgres", "host=127.0.0.1 port=1 dbname=unused sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	configurePostgresPool(db)
	if postgresAppConnections+postgresReservedConnections != postgresServerConnections {
		t.Fatalf("application pool %d plus reserved %d does not match server max %d", postgresAppConnections, postgresReservedConnections, postgresServerConnections)
	}
	if got := db.Stats().MaxOpenConnections; got != postgresAppConnections {
		t.Fatalf("PostgreSQL application pool cap = %d; want available app slots %d", got, postgresAppConnections)
	}
}

func TestPoolStatsCounterWindowsAndGaugePeaks(t *testing.T) {
	var p poolSamples
	p.observe(sql.DBStats{
		OpenConnections: 3, Idle: 3, WaitCount: 12, WaitDuration: 57 * time.Millisecond,
		MaxIdleClosed: 4, MaxLifetimeClosed: 22,
	})
	p.observe(sql.DBStats{
		OpenConnections: 4, InUse: 3, Idle: 1, WaitCount: 19, WaitDuration: 59250 * time.Microsecond,
		MaxIdleClosed: 4, MaxLifetimeClosed: 24,
	})
	p.observe(sql.DBStats{
		OpenConnections: 3, InUse: 2, Idle: 1, WaitCount: 21, WaitDuration: 72750 * time.Microsecond,
		MaxIdleClosed: 13, MaxLifetimeClosed: 25,
	})
	p.observe(p.previous) // An idle final window cannot erase earlier peaks.
	want := object{
		"interval_ms": int64(5000), "windows": 3, "max_open": 4, "max_in_use": 3, "max_idle": 3,
		"max_window_delta": object{
			"wait_count": int64(7), "wait_duration_ms": 13.5,
			"max_idle_closed": int64(9), "max_lifetime_closed": int64(2),
		},
		"total_delta": object{
			"wait_count": int64(9), "wait_duration_ms": 15.75,
			"max_idle_closed": int64(9), "max_lifetime_closed": int64(3),
		},
	}
	if got := p.result(); !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected pool report: %#v", got)
	}
}

func TestPoolStatsIncludeFinalWindow(t *testing.T) {
	var reads int64
	projections := make([]func() sql.DBStats, spaces)
	for i := range projections {
		projections[i] = func() sql.DBStats {
			s := sql.DBStats{OpenConnections: 1, Idle: 1, WaitCount: 10}
			if i == 7 && reads > 1 {
				s.InUse, s.Idle = 1, 0
				s.WaitCount += 3
				s.WaitDuration = 9 * time.Millisecond
				s.MaxIdleClosed = 2
				s.MaxLifetimeClosed = 1
			}
			return s
		}
	}
	finish := samplePools(func() sql.DBStats {
		reads++
		return sql.DBStats{WaitCount: 100 + reads}
	}, projections)
	got, sqlite := finish()
	if reads < 2 || got["windows"] != int(reads)-1 || got["total_delta"].(object)["wait_count"] != reads-1 {
		t.Fatalf("missing final pool sample after %d reads: %#v", reads, got)
	}
	want := object{
		"wait_count": int64(3), "wait_duration_ms": float64(9),
		"max_idle_closed": int64(2), "max_lifetime_closed": int64(1),
	}
	if sqlite["windows"] != got["windows"] || sqlite["max_open"] != spaces || sqlite["max_idle"] != spaces ||
		sqlite["max_in_use"] != 1 || !reflect.DeepEqual(sqlite["total_delta"], want) ||
		!reflect.DeepEqual(sqlite["max_window_delta"], want) {
		t.Fatalf("incorrect aggregate projection counters: %#v", sqlite)
	}
	breakdown := sqlite["workspaces"].([]object)
	if len(breakdown) != spaces || breakdown[7]["workspace_index"] != 7 || breakdown[7]["wait_duration_ms"] != float64(9) ||
		breakdown[7]["max_window_wait_duration_ms"] != float64(9) || breakdown[0]["wait_count"] != int64(0) {
		t.Fatalf("incorrect workspace attribution: %#v", breakdown)
	}
}
