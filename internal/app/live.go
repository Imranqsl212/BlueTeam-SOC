package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"bluesoc/internal/model"
)

var (
	ErrLiveSlowConsumer = errors.New("live event consumer fell behind; reconnect with the last delivered cursor")
	ErrLiveCursorReset  = errors.New("live cursor does not belong to this workspace snapshot; reconnect without it after review")
)

type LiveEvent struct {
	Cursor        string        `json:"cursor"`
	Event         model.Event   `json:"event"`
	Alerts        []model.Alert `json:"alerts"`
	SupersededIDs []string      `json:"superseded_ids,omitempty"`
}

type LiveOptions struct {
	After        string
	PollInterval time.Duration
	Batch        int
	Buffer       int
}

type LiveSubscription struct {
	Events <-chan LiveEvent
	Errors <-chan error
}

// LiveAuthorize is evaluated before every database poll and immediately
// before each event is queued. A Team route can therefore stop delivery as
// soon as its current grant check fails.
type LiveAuthorize func(context.Context, string) error

// SubscribeLive follows committed SQLite rows for one workspace. Cursors bind
// a SQLite row ID to the digest of the stored event so a restored or rebuilt
// database cannot silently reuse the same position for different evidence.
// Callers reconnect with the last event actually written to their client.
func (s *Store) SubscribeLive(ctx context.Context, workspace string, options LiveOptions, authorize LiveAuthorize) (LiveSubscription, error) {
	after, err := parseLiveCursor(options.After)
	if err != nil {
		return LiveSubscription{}, err
	}
	if options.PollInterval == 0 {
		options.PollInterval = 250 * time.Millisecond
	}
	if options.Batch == 0 {
		options.Batch = 100
	}
	if options.Buffer == 0 {
		options.Buffer = 32
	}
	if options.PollInterval < 10*time.Millisecond || options.PollInterval > 30*time.Second || options.Batch < 1 || options.Batch > 256 || options.Buffer < 1 || options.Buffer > 256 {
		return LiveSubscription{}, errors.New("live stream requires poll 10ms–30s and batch/buffer 1–256")
	}
	if authorize == nil {
		authorize = func(context.Context, string) error { return nil }
	}
	if err := authorize(ctx, workspace); err != nil {
		return LiveSubscription{}, err
	}
	var exists int
	if err := s.DB.QueryRowContext(ctx, "SELECT 1 FROM spaces WHERE w=?", workspace).Scan(&exists); err != nil {
		return LiveSubscription{}, err
	}
	if after.rowID > 0 {
		var raw string
		if err := s.DB.QueryRowContext(ctx, "SELECT data FROM events WHERE w=? AND rowid=?", workspace, after.rowID).Scan(&raw); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return LiveSubscription{}, ErrLiveCursorReset
			}
			return LiveSubscription{}, err
		}
		if encodeLiveCursor(after.rowID, raw) != after.raw {
			return LiveSubscription{}, ErrLiveCursorReset
		}
	}

	events := make(chan LiveEvent, options.Buffer)
	errorsOut := make(chan error, 1)
	go func() {
		defer close(events)
		defer close(errorsOut)
		cursor := after.rowID
		finish := func(err error) {
			if err != nil {
				errorsOut <- err
			}
		}
		for {
			if err := authorize(ctx, workspace); err != nil {
				finish(err)
				return
			}
			batch, err := s.readLiveBatch(ctx, workspace, cursor, options.Batch)
			if err != nil {
				finish(err)
				return
			}
			for _, item := range batch {
				if err := authorize(ctx, workspace); err != nil {
					finish(err)
					return
				}
				select {
				case <-ctx.Done():
					finish(ctx.Err())
					return
				case events <- item:
					parsed, _ := parseLiveCursor(item.Cursor)
					cursor = parsed.rowID
				default:
					finish(ErrLiveSlowConsumer)
					return
				}
			}
			if len(batch) == options.Batch {
				continue
			}
			timer := time.NewTimer(options.PollInterval)
			select {
			case <-ctx.Done():
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				finish(ctx.Err())
				return
			case <-timer.C:
			}
		}
	}()
	return LiveSubscription{Events: events, Errors: errorsOut}, nil
}

type liveCursor struct {
	raw   string
	rowID int64
}

func parseLiveCursor(raw string) (liveCursor, error) {
	if raw == "" || raw == "0" {
		return liveCursor{raw: "0"}, nil
	}
	// The largest valid position is a signed 64-bit decimal followed by a
	// separator and one SHA-256 digest. Reject oversized untrusted headers
	// before parsing so they cannot trigger an avoidable allocation.
	if len(raw) > 20+1+sha256.Size*2 {
		return liveCursor{}, errors.New("live cursor must be an opaque cursor emitted by this server")
	}
	position, digest, found := strings.Cut(raw, ".")
	if !found || strings.Contains(digest, ".") {
		return liveCursor{}, errors.New("live cursor must be an opaque cursor emitted by this server")
	}
	n, err := strconv.ParseInt(position, 10, 64)
	if err != nil || n <= 0 || strconv.FormatInt(n, 10) != position || len(digest) != sha256.Size*2 || digest != strings.ToLower(digest) {
		return liveCursor{}, errors.New("live cursor must be an opaque cursor emitted by this server")
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return liveCursor{}, errors.New("live cursor must be an opaque cursor emitted by this server")
	}
	return liveCursor{raw: raw, rowID: n}, nil
}

func encodeLiveCursor(rowID int64, raw string) string {
	if rowID == 0 {
		return "0"
	}
	sum := sha256.Sum256([]byte(raw))
	return strconv.FormatInt(rowID, 10) + "." + hex.EncodeToString(sum[:])
}

func (s *Store) LiveCursor(ctx context.Context, workspace string) (string, error) {
	var cursor int64
	var raw string
	err := s.DB.QueryRowContext(ctx, `SELECT rowid,data FROM events WHERE w=? ORDER BY rowid DESC LIMIT 1`, workspace).Scan(&cursor, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "0", nil
	}
	if err != nil {
		return "", err
	}
	return encodeLiveCursor(cursor, raw), nil
}

func (s *Store) readLiveBatch(ctx context.Context, workspace string, after int64, limit int) ([]LiveEvent, error) {
	withdrawals := "NULL"
	if strings.HasPrefix(workspace, "fleet-") {
		withdrawals = `(SELECT h.data FROM history h WHERE h.w=events.w
			AND h.case_id GLOB '@withdrawn:*' AND h.case_id='@withdrawn:'||events.id)`
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT rowid,data,`+withdrawals+` FROM events WHERE w=? AND rowid>? ORDER BY rowid LIMIT ?`, workspace, after, limit)
	if err != nil {
		return nil, err
	}
	// Most polls on an open dashboard are empty. Reserve space only after
	// the first row, and grow to the batch limit only on a real backlog.
	items := []LiveEvent{}
	for rows.Next() {
		var cursor int64
		var raw string
		var event model.Event
		var removed sql.NullString
		if err := rows.Scan(&cursor, &raw, &removed); err != nil {
			rows.Close()
			return nil, err
		}
		if err := decode(raw, &event); err != nil {
			rows.Close()
			return nil, err
		}
		item := LiveEvent{Cursor: encodeLiveCursor(cursor, raw), Event: event, Alerts: []model.Alert{}}
		if removed.Valid {
			if err := decode(removed.String, &item.SupersededIDs); err != nil {
				rows.Close()
				return nil, err
			}
		}
		if len(items) == cap(items) {
			capacity := limit
			if len(items) == 0 {
				capacity = min(8, limit)
			}
			next := make([]LiveEvent, len(items), capacity)
			copy(next, items)
			items = next
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return items, nil
	}
	// Event IDs are unique within a workspace. Retain only alerts for
	// this page, in incident order, and release each case as we go.
	positions := make(map[string]int, len(items))
	for i := range items {
		positions[items[i].Event.ID] = i
	}
	cases, err := s.DB.QueryContext(ctx, "SELECT data FROM incidents WHERE w=? ORDER BY id", workspace)
	if err != nil {
		return nil, err
	}
	defer cases.Close()
	for cases.Next() {
		var raw string
		var c model.Case
		if err := cases.Scan(&raw); err != nil {
			return nil, err
		}
		if err := decode(raw, &c); err != nil {
			return nil, fmt.Errorf("decode live case: %w", err)
		}
		if c.Superseded {
			continue
		}
		for _, alert := range c.Alerts {
			if i, ok := positions[alert.EventID]; ok {
				items[i].Alerts = append(items[i].Alerts, alert)
			}
		}
	}
	if err := cases.Err(); err != nil {
		return nil, err
	}
	return items, nil
}
