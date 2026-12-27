package app

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"bluesoc/internal/privatefs"
	"bluesoc/internal/readers"
	"bluesoc/internal/servicenotify"
	"bluesoc/internal/team"
)

// StartServiceWorkers belongs to the same lifetime as the loopback server.
// Neither imports nor file reads depend on an open browser. No configured
// inputs means no polling of the host.
func (s *Store) StartServiceWorkers(parent context.Context) func() {
	ctx, stop := context.WithCancel(parent)
	var wg sync.WaitGroup
	start := func(work func()) {
		wg.Add(1)
		go func() { defer wg.Done(); work() }()
	}
	if s.teamDB == nil {
		start(func() { s.serviceExpiryWorker(ctx) })
	}
	var readers []fileBinding
	permits := make(chan struct{}, 2)
	for _, b := range s.services.Inputs {
		if b.LocalCheck != nil {
			start(func() { s.checkWorker(ctx, b, permits) })
		} else {
			readers = append(readers, b)
		}
	}
	if len(readers) > 0 {
		start(func() {
			ticker := time.NewTicker(350 * time.Millisecond)
			defer ticker.Stop()
			for {
				for _, b := range readers {
					if ctx.Err() != nil {
						return
					}
					each, cancel := context.WithTimeout(ctx, 10*time.Second)
					_, err := s.pollService(each, b)
					cancel()
					s.notePollError(ctx, b, err)
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		})
	}
	if s.services.Lab != nil {
		start(func() { s.watchGateway(ctx) })
	}
	if len(s.services.Receivers) > 0 {
		start(func() {
			for ctx.Err() == nil {
				if servicenotify.Run(ctx, s.DB, s.services.Receivers) == nil {
					return
				}
				// A transient store failure leaves jobs in the bounded outbox.
				select {
				case <-ctx.Done():
					return
				case <-time.After(2 * time.Second):
				}
			}
		})
	}
	return func() { stop(); wg.Wait() }
}

func (s *Store) notePollError(ctx context.Context, b fileBinding, err error) {
	if err == nil || ctx.Err() != nil || errors.Is(err, stale) {
		return
	}
	reason := "storage_unavailable"
	if errors.Is(err, errServiceCapacity) {
		reason = "storage_limit"
	}
	recoverCtx, end := context.WithTimeout(ctx, time.Second)
	defer end()
	_ = s.readerFailure(recoverCtx, b, 0, reason)
}

func (s *Store) readerFailure(ctx context.Context, b fileBinding, generation int64, reason string) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		source, err := readSource(tx, b.Workspace, b.Service, b.Source)
		if err != nil {
			return err
		}
		if generation != 0 && generation != source.generation || source.Status == "paused" || source.Status == "revoked" || source.Mode != "live" {
			return nil
		}
		if source.Reason == reason && (source.Status == "offline" || source.Status == "error") {
			return nil
		}
		source.Status, source.Reason = "offline", reason
		if reason == "file_changed" || reason == "invalid_file" {
			source.Status = "error"
		}
		item, _, err := serviceByID(tx, b.Workspace, b.Service)
		if err != nil {
			return err
		}
		if !b.matches(item, source.sourceDefinition) {
			return stale
		}
		return s.persistReaderState(ctx, tx, b, item, source)
	})
}

func approvedTail(b fileBinding, checkpoint string) (readers.TailBatch, error) {
	path, err := filepath.EvalSymlinks(b.Path)
	if err != nil {
		return readers.TailBatch{}, err
	}
	if privatefs.RestrictedSource("", path) {
		return readers.TailBatch{}, readers.ErrSourceType
	}
	return readers.ReadTail(b.Path, checkpoint)
}

func (s *Store) pollService(ctx context.Context, b fileBinding) (int, error) {
	if b.LocalCheck != nil {
		return 0, errServiceConfig
	}
	var initial storedSource
	w := b.Workspace
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		src, err := readSource(tx, w, b.Service, b.Source)
		if err != nil {
			return err
		}
		if src.Status == "paused" || src.Status == "revoked" || src.Mode != "live" {
			return sql.ErrNoRows
		}
		item, _, err := serviceByID(tx, w, b.Service)
		if err != nil {
			return err
		}
		if !b.matches(item, src.sourceDefinition) {
			return sql.ErrNoRows
		}
		initial = src
		return nil
	})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if b.Fleet != nil {
		return s.pollServiceFleet(ctx, b, initial)
	}
	// The file is bounded and checked without holding the evidence writer.
	// Recheck generation and config after IO so pause/revoke wins the race.
	batch, err := approvedTail(b, initial.checkpoint)
	if err != nil {
		reason := "invalid_file"
		if errors.Is(err, readers.ErrTailReset) {
			reason = "file_changed"
		} else if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
			reason = "reader_unavailable"
		}
		return 0, s.readerFailure(ctx, b, initial.generation, reason)
	}
	checked, _ := time.Parse(time.RFC3339Nano, initial.Checked)
	if len(batch.Rows) == 0 && batch.Checkpoint == initial.checkpoint && time.Since(checked) < 4*time.Second &&
		initial.Status != "error" && (initial.Status != "offline" || initial.Reason == "heartbeat_overdue" || initial.Reason == "source_lag") {
		return 0, nil
	}
	accepted := 0
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		item, _, err := serviceByID(tx, w, b.Service)
		if err != nil {
			return err
		}
		current, err := readSource(tx, w, b.Service, b.Source)
		if err != nil {
			return err
		}
		if initial.generation != current.generation || !b.matches(item, current.sourceDefinition) {
			return stale
		}
		sum, err := s.ingestService(ctx, tx, w, item, current, batch.Rows, batch.Checkpoint)
		accepted = sum.Accepted
		return err
	})
	if err != nil {
		return 0, err
	}
	return accepted, nil
}

// sampleService issues one ordinary order read to the operator-wired private
// lab. Domain names, caller headers and request bodies never leave the UI.
func (s *Store) sampleService(r *http.Request, w, sid string) (any, error) {
	if !s.services.inLab(w) || !s.serviceCapabilities(r.Context(), w).Manage {
		return nil, team.ErrDenied
	}
	if err := adminBody(r, map[string]any{}); err != nil {
		return nil, err
	}
	ctx := r.Context()
	var bindings []fileBinding
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		item, _, err := serviceByID(tx, w, sid)
		if err != nil {
			return err
		}
		if !s.services.labService(w, item) {
			return team.ErrDenied
		}
		for _, b := range s.services.Inputs {
			if b.Workspace != w || b.Service != sid || b.Format != "nginx" && b.Format != "app" {
				continue
			}
			src, err := readSource(tx, w, sid, b.Source)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if b.matches(item, src.sourceDefinition) && src.Status != "paused" && src.Status != "revoked" {
				bindings = append(bindings, b)
			}
		}
		if len(bindings) == 0 {
			return errors.New("register a live website or application source first")
		}
		return writeAudit(tx, r, w, "services/lab/read/"+sid)
	})
	if err != nil {
		return nil, err
	}
	if _, err := s.authorize(ctx, w); err != nil {
		return nil, err
	}
	port := s.services.Lab.ShopPort
	if sid == "second" {
		port = s.services.Lab.SecondPort
	}
	call, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(call, http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(port)+"/api/orders", nil)
	if err != nil {
		return nil, err
	}
	t := &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 8192}
	resp, err := t.RoundTrip(request)
	if err != nil {
		return nil, errors.New("private lab did not respond")
	}
	defer resp.Body.Close()
	_, err = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if err != nil || resp.StatusCode != http.StatusOK || resp.Header.Get("X-Request-ID") == "" {
		return nil, errors.New("the lab order check did not return a verified request")
	}
	count := 0
	for _, b := range bindings {
		n, err := s.pollService(ctx, b)
		if err != nil && !errors.Is(err, stale) {
			return nil, err
		}
		count += n
	}
	return obj{"accepted": count, "request_id": resp.Header.Get("X-Request-ID")}, nil
}
