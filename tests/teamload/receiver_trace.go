package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"bluesoc/internal/ingesttrace"
)

// Fixed columns keep the ring small. Nested durations overlap. A missing
// end is in progress at the last observation, never a zero latency.
var phaseNames = [ingesttrace.Count]string{
	ingesttrace.TLS:              "server_hello_to_client_cert",
	ingesttrace.Handler:          "handler",
	ingesttrace.DeviceAccess:     "device_lock_and_lookup",
	ingesttrace.Delivery:         "delivery",
	ingesttrace.LocalCheckout:    "sqlite_checkout",
	ingesttrace.LocalBegin:       "sqlite_begin_immediate",
	ingesttrace.Append:           "append_live",
	ingesttrace.SharedCheckout:   "postgres_checkout",
	ingesttrace.SharedBegin:      "postgres_begin",
	ingesttrace.HeadLock:         "head_for_update",
	ingesttrace.SharedCommit:     "postgres_commit",
	ingesttrace.Page:             "journal_page",
	ingesttrace.Projection:       "sqlite_load",
	ingesttrace.Cases:            "cases",
	ingesttrace.Advance:          "advance_unchanged",
	ingesttrace.Publish:          "publish_live",
	ingesttrace.LocalCommit:      "sqlite_commit",
	ingesttrace.ClientTLS:        "client_tls",
	ingesttrace.Accept:           "accept_to_handler",
	ingesttrace.PriorRows:        "append_prior_sql",
	ingesttrace.InsertRows:       "append_insert_sql",
	ingesttrace.UpdateHead:       "append_head_update_sql",
	ingesttrace.PageHeadCheckout: "journal_head_checkout",
	ingesttrace.PageHeadQuery:    "journal_head_sql",
	ingesttrace.PageCheckout:     "journal_rows_checkout",
	ingesttrace.PageQuery:        "journal_rows_sql",
	ingesttrace.AdvanceCheckout:  "advance_checkout",
	ingesttrace.AdvanceQuery:     "advance_sql",
	ingesttrace.PublishCheckout:  "publish_checkout",
	ingesttrace.PublishBegin:     "publish_begin",
	ingesttrace.PublishCommit:    "publish_commit",
	ingesttrace.RoleAdmission:    "role_admission",
}

type receiverSample struct {
	Batch     int                         `json:"batch"`
	Workspace int                         `json:"workspace"`
	At        int64                       `json:"at_us"`
	Spans     [ingesttrace.Count][2]int64 `json:"spans_us"`
}

type observedRequest struct {
	start  time.Time
	mu     sync.Mutex
	sample receiverSample
}

func (r *observedRequest) Mark(p ingesttrace.Phase, begin bool) {
	t := time.Since(r.start).Microseconds() + 1
	r.mu.Lock()
	defer r.mu.Unlock()
	// A full publication uses a second PostgreSQL transaction. Merging
	// these boundaries would count projection work as pool wait time.
	if span := r.sample.Spans[ingesttrace.Publish]; span[0] != 0 && span[1] == 0 {
		switch p {
		case ingesttrace.SharedCheckout:
			p = ingesttrace.PublishCheckout
		case ingesttrace.SharedBegin:
			p = ingesttrace.PublishBegin
		case ingesttrace.SharedCommit:
			p = ingesttrace.PublishCommit
		}
	}
	pair := &r.sample.Spans[p]
	if begin {
		if pair[0] == 0 {
			pair[0] = t
		}
	} else {
		pair[1] = t
	}
}

// Each receiver has exactly one FIFO sender and every send creates a fresh
// connection. Bind the sample at accept, without sending any diagnostic header.
type receiverObserver struct {
	current atomic.Pointer[observedRequest]
	roles   atomic.Pointer[roleWindow]
	window  *receiverWindow
	space   int
}

func instrumentReceiver(sensor *httptest.Server) *receiverObserver {
	o := &receiverObserver{}
	sensor.Config.ConnContext = func(ctx context.Context, _ net.Conn) context.Context {
		if r := o.current.Load(); r != nil {
			r.Mark(ingesttrace.Accept, true)
			ctx = ingesttrace.With(ctx, r)
		}
		return ctx
	}
	// Preserve the receiver's certificate verification and client auth policy.
	cfg := sensor.TLS
	get, verify := cfg.GetConfigForClient, cfg.VerifyConnection
	cfg.GetConfigForClient = func(info *tls.ClientHelloInfo) (*tls.Config, error) {
		if r := o.current.Load(); r != nil {
			r.Mark(ingesttrace.TLS, true)
		}
		if get != nil {
			return get(info)
		}
		return nil, nil
	}
	cfg.VerifyConnection = func(state tls.ConnectionState) error {
		if r := o.current.Load(); r != nil {
			r.Mark(ingesttrace.TLS, false)
		}
		if verify != nil {
			return verify(state)
		}
		return nil
	}
	next := sensor.Config.Handler
	sensor.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if r := o.current.Load(); r != nil {
			r.Mark(ingesttrace.Accept, false)
			r.Mark(ingesttrace.Handler, true)
			defer r.Mark(ingesttrace.Handler, false)
		}
		next.ServeHTTP(w, req)
	})
	return o
}

type receiverWindow struct {
	start time.Time
	mu    sync.Mutex
	ring  [rate*60 + workers]*observedRequest
	next  int
}

func markDelivery(ctx context.Context, n *partition, j int) context.Context {
	if n == nil || n.observer == nil || n.observer.window == nil {
		return ctx
	}
	o := n.observer
	w := o.window
	r := &observedRequest{start: w.start, sample: receiverSample{Batch: j, Workspace: o.space, At: time.Since(w.start).Microseconds()}}
	w.mu.Lock()
	w.ring[w.next%len(w.ring)] = r
	w.next++
	w.mu.Unlock()
	o.current.Store(r)
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		TLSHandshakeStart: func() { r.Mark(ingesttrace.ClientTLS, true) },
		TLSHandshakeDone:  func(tls.ConnectionState, error) { r.Mark(ingesttrace.ClientTLS, false) },
	})
}

func (w *receiverWindow) snapshot(elapsed time.Duration) []receiverSample {
	var samples []receiverSample
	for i := max(0, w.next-len(w.ring)); i < w.next; i++ {
		r := w.ring[i%len(w.ring)]
		r.mu.Lock()
		row := r.sample
		r.mu.Unlock()
		// A send can straddle the left edge. Retain its earlier spans
		// if the handler was still running inside the observed minute.
		end := row.Spans[ingesttrace.Handler][1]
		if max(row.At, end-1) >= (elapsed - time.Minute).Microseconds() {
			samples = append(samples, row)
		}
	}
	return samples
}

type runtimeSample struct {
	At          int64 `json:"at_us"`
	ClockSkew   int64 `json:"wall_minus_monotonic_us"`
	CPU         int64 `json:"cpu_us"`
	RSS         int64 `json:"peak_rss_bytes"`
	Collections int64 `json:"gc_count"`
	Pauses      int64 `json:"gc_pause_us"`
}

func observeDelivery(start time.Time, nodes []*partition, out object) func() {
	w := &receiverWindow{start: start}
	roles := &roleWindow{start: start}
	for i, n := range nodes {
		if n != nil && n.observer != nil {
			n.observer.window = w
			n.observer.space = i
			n.observer.roles.Store(roles)
		}
	}
	if checkpoints, ok := out["postgres_checkpoints"].(*checkpointLog); ok {
		checkpoints.reset(start)
	}
	var history [62]runtimeSample
	var count int
	var gc debug.GCStats
	sample := func() {
		now := time.Now()
		elapsed := now.Sub(start)
		cpu, rss := process()
		debug.ReadGCStats(&gc)
		history[count%len(history)] = runtimeSample{elapsed.Microseconds(), (now.UnixNano() - start.UnixNano() - int64(elapsed)) / 1000, cpu / 1000, rss, gc.NumGC, gc.PauseTotal.Microseconds()}
		count++
	}
	sample()
	tick := time.NewTicker(time.Second)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-tick.C:
				sample()
			case <-stop:
				return
			}
		}
	}()
	return func() {
		tick.Stop()
		close(stop)
		<-done
		sample()
		for _, n := range nodes {
			if n != nil && n.observer != nil {
				n.observer.current.Store(nil)
				n.observer.roles.Store(nil)
				n.observer.window = nil
			}
		}
		elapsed := time.Since(start)
		if dispatch, ok := out["dispatch_trace"].(object); ok {
			if us, ok := dispatch["through_us"].(int64); ok {
				elapsed = time.Duration(us) * time.Microsecond
			}
		}
		var runtime []runtimeSample
		for i := max(0, count-len(history)); i < count; i++ {
			s := history[i%len(history)]
			if s.At >= (elapsed - time.Minute).Microseconds() {
				runtime = append(runtime, s)
			}
		}
		out["role_trace"] = roles.snapshot(elapsed)
		out["receiver_trace"] = object{
			"scope":   "Final 60 seconds. Driver monotonic clock from steady start. Spans are [start,end] in microseconds plus one. Zero means unobserved. Nested spans overlap. Checkout includes connection acquisition. SQL spans are client elapsed times including locks, transport, row scanning and validation. Repeated phases cover first start to last end. CPU and GC exclude PostgreSQL.",
			"columns": phaseNames, "batches": w.snapshot(elapsed), "runtime": runtime,
		}
	}
}

// Timestamp receipt in the driver. Retain only two marker types, never a
// server log line, statement, path, or time read from another process.
type checkpointLog struct {
	mu    sync.Mutex
	start time.Time
	tail  []byte
	marks []object
}

func (l *checkpointLog) reset(start time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.start = start
	l.marks = nil
}
func (l *checkpointLog) Write(buf []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	size := len(buf)
	for len(buf) > 0 {
		line, rest, found := bytes.Cut(buf, []byte{'\n'})
		l.tail = append(l.tail, line[:min(len(line), 256-len(l.tail))]...)
		if !found {
			break
		}
		label := ""
		if bytes.Contains(l.tail, []byte("checkpoint starting:")) {
			label = "start"
		}
		if bytes.Contains(l.tail, []byte("checkpoint complete:")) {
			label = "complete"
		}
		if label != "" && !l.start.IsZero() {
			if len(l.marks) == 64 {
				l.marks = l.marks[1:]
			}
			l.marks = append(l.marks, object{"observed_us": time.Since(l.start).Microseconds(), "checkpoint": label})
		}
		l.tail = l.tail[:0]
		buf = rest
	}
	return size, nil
}
func (l *checkpointLog) MarshalJSON() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return json.Marshal(l.marks)
}
