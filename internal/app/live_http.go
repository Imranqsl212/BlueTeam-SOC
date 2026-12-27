package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"bluesoc/internal/team"
)

const (
	liveRetry      = time.Second
	liveHeartbeat  = 10 * time.Second
	liveWriteLimit = 15 * time.Second
)

// liveAfter accepts only an opaque cursor previously emitted by this server.
// The query form lets the fetch-based web client resume with its authenticated
// headers; native EventSource clients may use Last-Event-ID instead.
func liveAfter(r *http.Request) (string, error) {
	header := strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	query := strings.TrimSpace(r.URL.Query().Get("after"))
	if header != "" && query != "" && header != query {
		return "", errors.New("conflicting live cursors")
	}
	if query != "" {
		header = query
	}
	if header == "" {
		return "", nil
	}
	if _, err := parseLiveCursor(header); err != nil {
		return "", errors.New("invalid live cursor")
	}
	return header, nil
}

// serveLive writes a bounded, resumable SSE stream. SubscribeLive performs
// fresh SQLite reads so events committed by a separate importer process are
// visible. The authorization callback is evaluated throughout the stream;
// revocation therefore closes delivery before another event is released.
func (s *Store) serveLive(out http.ResponseWriter, r *http.Request, workspace string) error {
	if q := r.URL.Query(); q.Has("event") || q.Has("service") {
		return s.replayServiceFrame(out, r, workspace)
	}
	after, err := liveAfter(r)
	if err != nil {
		return err
	}
	if _, ok := out.(http.Flusher); !ok {
		return errors.New("streaming response unsupported")
	}
	authorize := func(ctx context.Context, w string) error {
		_, err := s.authorize(ctx, w)
		return err
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	subscription, err := s.SubscribeLive(ctx, workspace, LiveOptions{
		After:        after,
		PollInterval: 250 * time.Millisecond,
		Batch:        100,
		Buffer:       200,
	}, authorize)
	if err != nil {
		return err
	}

	header := out.Header()
	header.Set("Content-Type", "text/event-stream; charset=utf-8")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Accel-Buffering", "no")
	if err = writeStreamPart(out, "retry: %d\n\n", liveRetry.Milliseconds()); err != nil {
		return nil
	}
	return streamLiveFrames(out, r, workspace, subscription, authorize, func(frame LiveEvent) { s.sentFrame(r, frame, false) })
}

// The HTTP server has an absolute write deadline for ordinary responses.
// A subscribed stream can stay healthy for hours. Bound each individual
// write and flush instead, including when only heartbeats are flowing.
// A failed write cannot be recorded as evidence of a delivered frame.
func writeStreamPart(out http.ResponseWriter, format string, args ...any) error {
	controller := http.NewResponseController(out)
	if err := controller.SetWriteDeadline(time.Now().Add(liveWriteLimit)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	if _, err := fmt.Fprintf(out, format, args...); err != nil {
		return err
	}
	return controller.Flush()
}

func writeLiveFrame(out http.ResponseWriter, event LiveEvent) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return writeStreamPart(out, "id: %s\nevent: telemetry\ndata: %s\n\n", event.Cursor, payload)
}

// streamLiveFrames drains both subscription channels. A producer reports its
// terminal error and closes Events and Errors independently; keeping each
// channel active until it closes prevents a closed Events channel from winning
// a select and hiding the buffered terminal error.
func streamLiveFrames(out http.ResponseWriter, r *http.Request, workspace string, subscription LiveSubscription, authorize LiveAuthorize, observers ...func(LiveEvent)) error {
	heartbeat := time.NewTicker(liveHeartbeat)
	defer heartbeat.Stop()
	writeTerminal := func(streamErr error) {
		if errors.Is(streamErr, team.ErrDenied) {
			_ = writeStreamPart(out, "event: access-revoked\ndata: {\"error\":\"access revoked\"}\n\n")
		} else {
			_ = writeStreamPart(out, "event: unavailable\ndata: {\"error\":\"live stream unavailable\"}\n\n")
		}
	}
	events := subscription.Events
	errorsOut := subscription.Errors
	for events != nil || errorsOut != nil {
		select {
		case <-r.Context().Done():
			return nil
		case <-heartbeat.C:
			if writeStreamPart(out, ": keep-alive\n\n") != nil {
				return nil
			}
		case event, open := <-events:
			if !open {
				events = nil
				continue
			}
			// SubscribeLive authorizes before queueing, but its bounded channel
			// can already contain several envelopes when a grant is revoked.
			// Recheck at the HTTP disclosure boundary so queued content is
			// discarded instead of being written under stale authorization.
			if err := authorize(r.Context(), workspace); err != nil {
				writeTerminal(err)
				return nil
			}
			if err := writeLiveFrame(out, event); err != nil {
				return nil
			}
			for _, observer := range observers {
				observer(event)
			}
		case streamErr, open := <-errorsOut:
			if !open {
				errorsOut = nil
				continue
			}
			if streamErr == nil || errors.Is(streamErr, context.Canceled) {
				continue
			}
			writeTerminal(streamErr)
			return nil
		}
	}
	return nil
}
