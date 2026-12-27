package app

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceid"
	"bluesoc/internal/serviceinput"
	"bluesoc/internal/team"
)

const serviceHeartbeatWindow = 30 * time.Second

// A queued sample remains evidence. Only an observation close to the
// receiver's clock can demonstrate liveness. A future outlier must never
// become current merely because the wall clock catches up.
func heartbeatTimes(observed, received string) (time.Time, time.Time, bool) {
	at, e1 := time.Parse(time.RFC3339Nano, observed)
	receipt, e2 := time.Parse(time.RFC3339Nano, received)
	return at, receipt, e1 == nil && e2 == nil && !at.After(receipt.Add(serviceHeartbeatWindow))
}

func preferHeartbeat(observed, received string, at, receipt time.Time) bool {
	previous, _, valid := heartbeatTimes(observed, received)
	return !valid || !at.After(receipt.Add(serviceHeartbeatWindow)) && !at.Before(previous)
}

// Reader transitions are local observations. The JSONL decoders never
// accept reader_status as an input kind. Keep them in the same journal as
// the evidence, outside the source delivery counters and heartbeats.
func (state *storedSource) applyReaderMarker(e model.Event) error {
	if state.Mode != "live" || e.Attrs["origin"] != "reader" {
		return errServiceMode
	}
	switch e.Attrs["state"] {
	case "offline":
		state.Gap = e.TS
		if state.Status != "paused" && state.Status != "revoked" && state.Status != "error" {
			state.Status = "offline"
			state.Reason, _ = e.Attrs["reason"].(string)
		}
	case "restored":
		state.Gap = ""
	default:
		return errServiceMode
	}
	return nil
}

func (state *storedSource) received(e model.Event, at, receipt time.Time) {
	state.Accepted++
	if state.First == "" {
		state.First = e.Ingested
	}
	stamp := serviceStamp(at)
	liveLinux := state.Mode == "live" && state.Format == "linux"
	// Earlier readers could pin the high-water mark to a future entry.
	// Repair the derived clocks when another sample arrives, preserving
	// all original observations, counters and the reader checkpoint.
	if liveLinux && state.Last != "" {
		if previous, err := time.Parse(time.RFC3339Nano, state.Last); err == nil {
			maxStamp := serviceStamp(previous.Add(serviceHeartbeatWindow))
			if state.Latest > maxStamp {
				state.Latest, state.Lag, state.DelayedSince = "", 0, ""
			}
			if state.Shutdown > maxStamp {
				state.Shutdown = ""
			}
		}
	}
	state.Last = e.Ingested
	if e.Kind == "heartbeat" && (liveLinux && preferHeartbeat(state.HeartbeatTime, state.Heartbeat, at, receipt) ||
		!liveLinux && stamp > state.HeartbeatTime) {
		state.Heartbeat = e.Ingested
		state.HeartbeatTime = stamp
	}
	if liveLinux && at.After(receipt.Add(serviceHeartbeatWindow)) {
		return
	}
	if e.Kind == "shutdown" && stamp > state.Shutdown {
		state.Shutdown = stamp
	}
	// A single late record from an older interval cannot make a current
	// source look hours behind. Follow the newest event-time watermark.
	if stamp < state.Latest {
		return
	}
	state.Latest = stamp
	state.Lag = max(int64(0), receipt.Sub(at).Milliseconds())
	switch {
	case state.Mode != "live" || state.Lag <= 60000:
		state.DelayedSince = ""
	case state.DelayedSince == "":
		state.DelayedSince = e.Ingested
	}
}

func (s serviceSource) heartbeatStatus(now time.Time) string {
	if s.Format != "linux" {
		return ""
	}
	if s.Shutdown != "" && s.Shutdown >= s.HeartbeatTime {
		return "offline"
	}
	if s.Heartbeat == "" {
		registered, err := time.Parse(time.RFC3339Nano, s.Registered)
		if err == nil && now.Sub(registered).Abs() <= serviceHeartbeatWindow {
			return "waiting"
		}
		return "offline"
	}
	at, receipt, ok := heartbeatTimes(s.HeartbeatTime, s.Heartbeat)
	if !ok || receipt.Sub(at) > serviceHeartbeatWindow ||
		now.Sub(at).Abs() > serviceHeartbeatWindow || now.Sub(receipt).Abs() > serviceHeartbeatWindow {
		return "offline"
	}
	return ""
}

func (s *Store) finishRead(ctx context.Context, tx *sql.Tx, b fileBinding, item serviceDefinition, state storedSource) error {
	if state.Status != "error" {
		if status := state.heartbeatStatus(time.Now().UTC()); status != "" {
			state.Status, state.Reason = status, ""
			if status == "offline" {
				state.Reason = "heartbeat_overdue"
			}
		}
		since, e1 := time.Parse(time.RFC3339Nano, state.DelayedSince)
		last, e2 := time.Parse(time.RFC3339Nano, state.Last)
		if state.Status == "healthy" && state.Lag > 60000 && e1 == nil && e2 == nil && last.Sub(since) >= 15*time.Second {
			state.Status, state.Reason = "offline", "source_lag"
		}
	}
	return s.persistReaderState(ctx, tx, b, item, state)
}

func (s *Store) persistReaderState(ctx context.Context, tx *sql.Tx, b fileBinding, item serviceDefinition, state storedSource) error {
	if err := state.update(tx, b.Workspace, b.Service); err != nil {
		return err
	}
	if state.Mode != "live" || !b.matches(item, state.sourceDefinition) {
		return nil
	}
	// A revoked transfer must not advance the service journal. Storage
	// pressure remains visible even if recording another row is unsafe.
	switch state.Reason {
	case "storage_limit", "storage_unavailable", "fleet_access_denied", "fleet_unavailable", "fleet_source_changed", "fleet_device_inactive":
		return nil
	}
	transition := ""
	switch {
	case state.Gap == "" && (state.Status == "offline" || state.Status == "error"):
		transition = "offline"
	case state.Gap != "" && state.Status == "healthy" && state.Lag <= 60000:
		transition = "restored"
	default:
		return nil
	}
	at := time.Now().UTC()
	if gap, err := time.Parse(time.RFC3339Nano, state.Gap); err == nil && !at.After(gap) {
		// Never close a newer gap with an earlier wall clock.
		return nil
	}
	stamp := serviceStamp(at)
	w := b.Workspace
	id := serviceid.Prefix(w, item.ID, item.Environment) + ":svc-" + hash(encode([]string{"reader-status-v1", w, item.ID, b.Source, transition, stamp}))
	raw := []byte(encode(obj{
		"id": id, "ts": stamp, "kind": "reader_status", "product": serviceinput.Product,
		"host": item.ID, "service": item.ID, "environment": item.Environment,
		"reader": state.Version, "source_id": b.Source, "resource": b.Resource,
		"origin": "reader", "state": transition, "reason": state.Reason,
	}))
	if err := s.serviceCapacity(tx, w, 1, len(raw)); err != nil {
		if errors.Is(err, errServiceCapacity) {
			return nil
		}
		return err
	}
	_, err := s.appendService(ctx, tx, w, item, []team.LiveRow{{ID: id, Raw: raw}})
	return err
}
