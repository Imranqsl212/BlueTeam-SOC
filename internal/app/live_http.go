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

const liveRetry = time.Second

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
	after, err := liveAfter(r)
	if err != nil {
		return err
	}
	flusher, ok := out.(http.Flusher)
	if !ok {
		return errors.New("streaming response unsupported")
	}
	authorize := func(ctx context.Context, w string) error {
		_, err := s.authorize(ctx, w)
		return err
	}
	subscription, err := s.SubscribeLive(r.Context(), workspace, LiveOptions{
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
	out.WriteHeader(http.StatusOK)
	fmt.Fprintf(out, "retry: %d\n\n", liveRetry.Milliseconds())
	flusher.Flush()
	return streamLiveFrames(out, flusher, r, workspace, subscription, authorize)
}

// streamLiveFrames drains both subscription channels. A producer reports its
// terminal error and closes Events and Errors independently; keeping each
// channel active until it closes prevents a closed Events channel from winning
// a select and hiding the buffered terminal error.
func streamLiveFrames(out http.ResponseWriter, flusher http.Flusher, r *http.Request, workspace string, subscription LiveSubscription, authorize LiveAuthorize) error {
	heartbeat := time.NewTicker(10 * time.Second)
	defer heartbeat.Stop()
	writeTerminal := func(streamErr error) {
		if errors.Is(streamErr, team.ErrDenied) {
			fmt.Fprint(out, "event: access-revoked\ndata: {\"error\":\"access revoked\"}\n\n")
		} else {
			fmt.Fprint(out, "event: unavailable\ndata: {\"error\":\"live stream unavailable\"}\n\n")
		}
		flusher.Flush()
	}
	events := subscription.Events
	errorsOut := subscription.Errors
	for events != nil || errorsOut != nil {
		select {
		case <-r.Context().Done():
			return nil
		case <-heartbeat.C:
			fmt.Fprint(out, ": keep-alive\n\n")
			flusher.Flush()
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
			payload, err := json.Marshal(event)
			if err != nil {
				return nil
			}
			fmt.Fprintf(out, "id: %s\nevent: telemetry\ndata: %s\n\n", event.Cursor, payload)
			flusher.Flush()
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
