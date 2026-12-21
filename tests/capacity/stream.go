package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"bluesoc/internal/app"
)

// No socket or extra queue. Inspect each frame at the handler's Flush boundary.
// This measures server delivery only, with one controlled disconnection.
type streamWriter struct {
	boundedReply
	ctx                    context.Context
	stop                   context.CancelFunc
	m                      *metrics
	subscriber             int
	ready                  chan<- struct{}
	cursor                 string
	rejoin, opened, paused bool
	err                    error
}

func (w *streamWriter) Write(p []byte) (int, error) {
	if w.ctx.Err() != nil {
		return 0, context.Canceled
	}
	return w.boundedReply.Write(p)
}
func (w *streamWriter) Flush() {
	if w.ctx.Err() != nil {
		return
	}
	frame := w.buf.Bytes()
	defer w.buf.Reset()
	w.m.mu.Lock()
	w.m.streamBytes += len(frame)
	w.m.mu.Unlock()
	if !w.opened && w.code == 200 && bytes.HasPrefix(frame, []byte("retry: ")) {
		w.opened = true
		if w.rejoin {
			w.m.mu.Lock()
			w.m.reconnects++
			w.m.mu.Unlock()
		} else {
			w.ready <- struct{}{}
		}
		return
	}
	if bytes.Equal(frame, []byte(": keep-alive\n\n")) {
		return
	}
	prefix, payload, found := bytes.Cut(frame, []byte("\ndata: "))
	var v app.LiveEvent
	if !w.opened || !found || json.Unmarshal(payload, &v) != nil || string(prefix) != "id: "+v.Cursor+"\nevent: telemetry" {
		w.err = errors.New("invalid or terminal SSE frame")
	} else {
		w.err = w.m.deliver(w.subscriber, v)
	}
	if w.err != nil {
		w.stop()
		return
	}
	w.cursor = v.Cursor
	if w.subscriber == 0 && !w.rejoin {
		w.paused = true
		w.stop()
	}
}

func (l *lab) follow(ctx context.Context, subscriber int, ready chan<- struct{}) error {
	tenant := subscriber % l.profile.Workspaces
	cursor, err := l.store.LiveCursor(ctx, workspace(tenant))
	if err != nil {
		return errors.New("initial cursor unavailable")
	}
	for attempt := 0; attempt < 2; attempt++ {
		session, stop := context.WithCancel(ctx)
		writer := streamWriter{
			boundedReply: boundedReply{headers: make(http.Header)}, ctx: session, stop: stop,
			m: l.m, subscriber: subscriber, ready: ready, rejoin: attempt == 1,
		}
		req := l.request(session, subscriber, tenant, "GET", "live", nil)
		req.Header.Set("Last-Event-ID", cursor)
		l.handler.ServeHTTP(&writer, req)
		stop()
		if writer.err != nil {
			return writer.err
		}
		if ctx.Err() != nil {
			return nil
		}
		if !writer.paused || writer.overflow {
			return errors.New("unexpected end of SSE stream")
		}
		cursor = writer.cursor
		if err := waitUntil(ctx, time.Now().Add(time.Second)); err != nil {
			return err
		}
	}
	return errors.New("unexpected repeated disconnect")
}

func waitUntil(ctx context.Context, at time.Time) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if delay := time.Until(at); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
	return nil
}

func (l *lab) steady(parent context.Context, p plan, result object) (err error) {
	ctx, cancel := context.WithCancelCause(parent)
	var group sync.WaitGroup
	launch := func(fn func() error) {
		group.Add(1)
		go func() {
			defer group.Done()
			if cause := fn(); cause != nil {
				cancel(cause)
			}
		}()
	}
	defer func() {
		cancel(nil)
		group.Wait()
		if err == nil && !errors.Is(context.Cause(ctx), context.Canceled) {
			err = context.Cause(ctx)
		}
	}()
	ready := make(chan struct{}, p.live())
	for i := range p.live() {
		launch(func() error { return l.follow(ctx, i, ready) })
	}
	for range p.live() {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-ready:
		}
	}
	start := time.Now()
	end := start.Add(time.Duration(p.Profile.Seconds) * time.Second)
	done := make(chan struct{}, p.Profile.Sessions)
	for i := range p.Profile.Sessions {
		launch(func() error {
			for j := i; j < len(l.f.Actions); j += p.Profile.Sessions {
				offset := time.Duration(250+j/p.Profile.Sessions*p.PeriodMS) * time.Millisecond
				if err := waitUntil(ctx, start.Add(offset)); err != nil {
					return err
				}
				if err := l.interact(ctx, i, l.f.Actions[j]); err != nil {
					return err
				}
			}
			done <- struct{}{}
			return nil
		})
	}
	var lag time.Duration
	for i, r := range l.f.Events {
		at := start.Add(time.Duration(i) * time.Second / time.Duration(p.Profile.EPS))
		if err := waitUntil(ctx, at); err != nil {
			return err
		}
		if _, rss := process(); rss <= 0 || rss > rssLimit {
			return errors.New("process memory limit or measurement failure")
		}
		if i == p.Profile.EPS*p.Work.Heartbeat {
			for _, beat := range l.f.Heartbeats[p.Profile.Endpoints:] {
				if err := l.send(ctx, beat, "heartbeat"); err != nil {
					return err
				}
			}
		}
		lag = max(lag, time.Since(at))
		if err := l.send(ctx, r, "ingest"); err != nil {
			return err
		}
		if r.Retry {
			if err := l.send(ctx, r, "retry"); err != nil {
				return err
			}
		}
	}
	for range p.Profile.Sessions {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-done:
		}
	}
	if err := waitUntil(ctx, end); err != nil {
		return err
	}
	elapsed := time.Since(start)
	result["steady"] = object{"duration_ms": ms(elapsed), "achieved_eps": float64(len(l.f.Events)) / elapsed.Seconds(),
		"max_ingress_start_lag_ms": ms(lag), "active_logical_sessions": p.Profile.Sessions,
		"live_subscribers": p.live(), "interactions": len(l.f.Actions)}
	drain := time.Now()
	for l.m.backlog() > 0 {
		if time.Since(drain) > 2*time.Second {
			return errors.New("SSE drain deadline exceeded")
		}
		if err := waitUntil(ctx, time.Now().Add(10*time.Millisecond)); err != nil {
			return err
		}
	}
	result["drain_ms"] = ms(time.Since(drain))
	return context.Cause(ctx)
}
