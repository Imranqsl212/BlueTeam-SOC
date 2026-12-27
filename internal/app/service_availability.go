package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceid"
	"bluesoc/internal/serviceinput"
	"bluesoc/internal/team"
)

const (
	checkEvery   = 30 * time.Second
	checkTimeout = 2 * time.Second
)

type localCheckConfig struct {
	Port int `json:"port"`
}

func (b fileBinding) localCheckID() string {
	// The endpoint can only be changed by registering a new source. Keep
	// this opaque binding in the private checkpoint, outside responses.
	return hash(encode([]any{"local-readiness-v1", b}))
}

func staleReader(format string, checked, at time.Time) bool {
	if format == "availability" {
		return checked.After(at) || at.Sub(checked) > 2*checkEvery+15*time.Second
	}
	// A file checkpoint taken after a historical comparison window can
	// establish coverage through that window. Preserve the reader cutoff.
	return at.Sub(checked) > 15*time.Second
}

// Only these bounded, cleaned facts cross the journal boundary. A reader
// that successfully recorded an unhealthy target is still operational.
type localReadiness struct {
	Outcome    string `json:"outcome"`
	HTTPStatus int    `json:"http_status"`
	LatencyMS  int    `json:"latency_ms"`
	LastOK     string `json:"last_ok_at"`
	Failures   int    `json:"failures"`
	Resumed    string `json:"resumed_at,omitempty"`
}

type serviceAvailability struct {
	Source     string `json:"source_id"`
	Status     string `json:"status"`
	Reason     string `json:"reason"`
	Checked    string `json:"checked_at"`
	LastOK     string `json:"last_ok_at"`
	HTTPStatus int    `json:"http_status"`
	LatencyMS  int    `json:"latency_ms"`
	Failures   int    `json:"failures"`
	Interval   int    `json:"interval_seconds"`
}

func describeReadiness(src serviceSource) *serviceAvailability {
	v := &serviceAvailability{Source: src.ID, Status: "unknown", Reason: "reader", Checked: src.Checked, Interval: int(checkEvery / time.Second)}
	c := src.Readiness
	if c != nil {
		v.HTTPStatus, v.LatencyMS, v.LastOK, v.Failures = c.HTTPStatus, c.LatencyMS, c.LastOK, c.Failures
	}
	switch src.Status {
	case "paused", "revoked", "waiting":
		v.Status, v.Reason = src.Status, ""
	case "offline":
		switch src.Reason {
		case "not_configured":
			v.Reason = "configuration"
		case "reader_stopped":
			v.Reason = "stale"
		}
	case "healthy":
		if c == nil || src.Checked == "" || src.Checked != src.Latest || src.Last == "" {
			return v
		}
		a := serviceinput.Availability{Outcome: c.Outcome, Status: c.HTTPStatus, LatencyMS: c.LatencyMS}
		if !a.Valid() {
			return v
		}
		switch c.Outcome {
		case "up":
			if c.LastOK == src.Checked && c.Failures == 0 {
				v.Status, v.Reason = "up", ""
			}
		case "identity":
			v.Reason = "identity"
		default:
			v.Status, v.Reason = "down", c.Outcome
		}
	}
	return v
}

func (state *storedSource) applyCheck(e model.Event, observed time.Time) error {
	a, valid := serviceinput.ReadAvailability(e)
	if !valid || state.Format != "availability" || state.Mode != "live" || state.TrustedRequestID {
		return errServiceMode
	}
	stamp := serviceStamp(observed)
	if state.Readiness == nil {
		state.Readiness = &localReadiness{}
	}
	c := state.Readiness
	if stamp <= state.Latest || stamp < c.Resumed {
		return nil
	}
	if a.Outcome == "up" {
		c.LastOK, c.Failures = stamp, 0
		state.LastOK = stamp
	} else {
		c.Failures++
	}
	c.Outcome, c.HTTPStatus, c.LatencyMS = a.Outcome, a.Status, a.LatencyMS
	state.Checked = stamp
	return nil
}

// One fixed route on the approved loopback application. RoundTrip does
// not follow redirects, use a cookie jar or consult proxy environment
// variables. The body, other headers and transport errors are discarded.
func checkApplication(ctx context.Context, b fileBinding) serviceinput.Availability {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	url := "http://127.0.0.1:" + strconv.Itoa(b.LocalCheck.Port) + "/healthz"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return serviceinput.Availability{Outcome: "connection"}
	}
	transport := &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 8192}
	started := time.Now()
	resp, err := transport.RoundTrip(req)
	a := serviceinput.Availability{Outcome: "connection", LatencyMS: int(min(time.Since(started).Milliseconds(), 60000))}
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
			a.Outcome = "timeout"
		}
		return a
	}
	resp.Body.Close()
	if resp.StatusCode < 100 || resp.StatusCode > 599 {
		return a
	}
	a.Status = resp.StatusCode
	id := resp.Header.Values("X-Blue-SOC-Service")
	switch {
	case len(id) != 1 || id[0] != b.Workspace+"/"+b.Service+"/"+b.Environment:
		a.Outcome = "identity"
	case a.Status == http.StatusOK || a.Status == http.StatusNoContent:
		a.Outcome = "up"
	default:
		a.Outcome = "http"
	}
	return a
}

func (s *Store) saveApplicationCheck(ctx context.Context, b fileBinding, generation int64, observed time.Time, result serviceinput.Availability) error {
	if !result.Valid() || b.LocalCheck == nil {
		return errServiceMode
	}
	w := b.Workspace
	return s.transaction(ctx, func(tx *sql.Tx) error {
		item, _, err := serviceByID(tx, w, b.Service)
		if err != nil {
			return err
		}
		state, err := readSource(tx, w, b.Service, b.Source)
		if err != nil {
			return err
		}
		stamp := serviceStamp(observed)
		if state.generation != generation || state.checkpoint != b.localCheckID() || !b.matches(item, state.sourceDefinition) ||
			state.Status == "paused" || state.Status == "revoked" || stamp <= state.Latest {
			return stale
		}
		id := serviceid.Prefix(w, item.ID, item.Environment) + ":svc-" + hash(encode([]string{"local-readiness-v1", w, item.ID, b.Source, stamp}))
		entry := obj{"id": id, "ts": stamp, "kind": "availability", "product": serviceinput.Product, "host": item.ID,
			"service": item.ID, "environment": item.Environment, "reader": "availability/1", "source_id": b.Source,
			"resource": b.Resource, "outcome": result.Outcome, "latency_ms": result.LatencyMS}
		if result.Status != 0 {
			entry["status"] = result.Status
		}
		raw := []byte(encode(entry))
		if err := s.serviceCapacity(tx, w, 1, len(raw)); err != nil {
			return err
		}
		_, err = s.appendService(ctx, tx, w, item, []team.LiveRow{{ID: id, Raw: raw}})
		return err
	})
}

func (s *Store) pollApplication(ctx context.Context, b fileBinding) (time.Duration, error) {
	const idle = 2 * time.Second
	if b.LocalCheck == nil || b.Format != "availability" || !servicePort(b.LocalCheck.Port) {
		return idle, errServiceConfig
	}
	var initial storedSource
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		state, err := readSource(tx, b.Workspace, b.Service, b.Source)
		if err != nil {
			return err
		}
		if state.Status == "paused" || state.Status == "revoked" || state.checkpoint != b.localCheckID() {
			return sql.ErrNoRows
		}
		item, _, err := serviceByID(tx, b.Workspace, b.Service)
		if err != nil {
			return err
		}
		if !b.matches(item, state.sourceDefinition) {
			return sql.ErrNoRows
		}
		initial = state
		return nil
	})
	if errors.Is(err, sql.ErrNoRows) {
		return idle, nil
	}
	if err != nil {
		return idle, err
	}
	if at, err := time.Parse(time.RFC3339Nano, initial.Checked); err == nil {
		if left := checkEvery - time.Since(at); left > 0 {
			return min(left, checkEvery), nil
		}
	}
	// No SQLite lock or PostgreSQL connection is held during the request.
	result := checkApplication(ctx, b)
	if err := ctx.Err(); err != nil {
		return checkEvery, err
	}
	err = s.saveApplicationCheck(ctx, b, initial.generation, time.Now(), result)
	if errors.Is(err, stale) {
		return idle, nil // an operator paused or revoked the monitor
	}
	return checkEvery, err
}

// Bound concurrency independently of the file reader so a slow application
// cannot hold up traffic ingestion, notification retries or the watchdog.
func (s *Store) checkWorker(ctx context.Context, b fileBinding, permits chan struct{}) {
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case permits <- struct{}{}:
		}
		each, cancel := context.WithTimeout(ctx, 10*time.Second)
		delay, err := s.pollApplication(each, b)
		cancel()
		<-permits
		s.notePollError(ctx, b, err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}
