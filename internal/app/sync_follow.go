package app

import (
	"context"
	"errors"
	"time"
)

var errSyncSourceUnavailable = errors.New("sync source unavailable")

type SyncFollowStatus struct {
	State  string     `json:"state"`
	Report SyncReport `json:"report"`
	Error  string     `json:"error,omitempty"`
}

// FollowFile explicitly polls a local append-only export. SyncFile commits
// each page and its prefix cursor together. A temporarily unavailable file is
// reported and retried; malformed input, rotation and prefix changes stop the
// loop so an operator can review the new source before continuing.
func (s *Store) FollowFile(ctx context.Context, path, format, source string, batch int, interval time.Duration, emit func(SyncFollowStatus)) error {
	if emit == nil || interval < 100*time.Millisecond || interval > time.Minute {
		return errors.New("follow requires a status callback and polling interval from 100ms to 1m")
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		report, err := s.SyncFile(ctx, path, format, source, batch, true)
		if err != nil {
			if !errors.Is(err, errSyncSourceUnavailable) {
				return err
			}
			emit(SyncFollowStatus{State: "unavailable", Error: "source_unavailable"})
		} else {
			emit(SyncFollowStatus{State: "connected", Report: report})
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return ctx.Err()
		case <-timer.C:
		}
	}
}
