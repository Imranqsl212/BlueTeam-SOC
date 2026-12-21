package main

import (
	"database/sql"
	"time"
)

const poolInterval = 5 * time.Second

type poolSamples struct {
	first, previous sql.DBStats
	peak            sql.DBStats
	samples         int
}

func (p *poolSamples) observe(s sql.DBStats) {
	if p.samples == 0 {
		p.first, p.previous = s, s
	}
	// Gauges include the baseline. Each counter peak is the largest change
	// in any one window, independently of when the other peaks occurred.
	p.peak.OpenConnections = max(p.peak.OpenConnections, s.OpenConnections)
	p.peak.InUse = max(p.peak.InUse, s.InUse)
	p.peak.Idle = max(p.peak.Idle, s.Idle)
	p.peak.WaitCount = max(p.peak.WaitCount, s.WaitCount-p.previous.WaitCount)
	p.peak.WaitDuration = max(p.peak.WaitDuration, s.WaitDuration-p.previous.WaitDuration)
	p.peak.MaxIdleClosed = max(p.peak.MaxIdleClosed, s.MaxIdleClosed-p.previous.MaxIdleClosed)
	p.peak.MaxLifetimeClosed = max(p.peak.MaxLifetimeClosed, s.MaxLifetimeClosed-p.previous.MaxLifetimeClosed)
	p.previous = s
	p.samples++
}

func (p poolSamples) result() object {
	delta := func(s, from sql.DBStats) object {
		return object{
			"wait_count":          s.WaitCount - from.WaitCount,
			"wait_duration_ms":    milliseconds(s.WaitDuration - from.WaitDuration),
			"max_idle_closed":     s.MaxIdleClosed - from.MaxIdleClosed,
			"max_lifetime_closed": s.MaxLifetimeClosed - from.MaxLifetimeClosed,
		}
	}
	return object{
		"interval_ms":      poolInterval.Milliseconds(),
		"windows":          p.samples - 1,
		"max_open":         p.peak.OpenConnections,
		"max_in_use":       p.peak.InUse,
		"max_idle":         p.peak.Idle,
		"max_window_delta": delta(p.peak, sql.DBStats{}),
		"total_delta":      delta(p.previous, p.first),
	}
}

func sampleDeliveryPools(pg *sql.DB, nodes []*partition) func() (object, object) {
	projections := make([]func() sql.DBStats, len(nodes))
	for i, n := range nodes {
		projections[i] = n.store.DB.Stats
	}
	return samplePools(pg.Stats, projections)
}

// Read only counters, without issuing SQL. Sum projection gauges and
// counters within each tick before computing their aggregate peaks.
func samplePools(pg func() sql.DBStats, projections []func() sql.DBStats) func() (object, object) {
	var postgres, sqlite poolSamples
	perSpace := make([]poolSamples, len(projections))
	sample := func() {
		postgres.observe(pg())
		var sum sql.DBStats
		for i, read := range projections {
			s := read()
			perSpace[i].observe(s)
			sum.OpenConnections += s.OpenConnections
			sum.InUse += s.InUse
			sum.Idle += s.Idle
			sum.WaitCount += s.WaitCount
			sum.WaitDuration += s.WaitDuration
			sum.MaxIdleClosed += s.MaxIdleClosed
			sum.MaxLifetimeClosed += s.MaxLifetimeClosed
		}
		sqlite.observe(sum)
	}
	sample()
	ticker := time.NewTicker(poolInterval)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ticker.C:
				sample()
			case <-stop:
				return
			}
		}
	}()
	return func() (object, object) {
		ticker.Stop()
		close(stop)
		<-done
		sample() // Include the final partial window even on early termination.
		report := sqlite.result()
		spaces := make([]object, len(perSpace))
		for i, p := range perSpace {
			spaces[i] = object{
				"workspace_index":             i,
				"wait_count":                  p.previous.WaitCount - p.first.WaitCount,
				"wait_duration_ms":            milliseconds(p.previous.WaitDuration - p.first.WaitDuration),
				"max_window_wait_duration_ms": milliseconds(p.peak.WaitDuration),
			}
		}
		report["workspaces"] = spaces
		return postgres.result(), report
	}
}
