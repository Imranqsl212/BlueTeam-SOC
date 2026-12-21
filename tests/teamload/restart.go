package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/fleet"
	"bluesoc/internal/model"
)

func restartTeam(ctx context.Context, p stage, nodes []*partition, batches []batch, out object) error {
	return restartReceivers(ctx, p, nodes, batches, out, false)
}

func restartPartialTeam(ctx context.Context, p stage, nodes []*partition, batches []batch, out object) error {
	return restartReceivers(ctx, p, nodes, batches, out, true)
}

// Delivery, the subscribers and the initial store comparison have finished.
// Restart each application against its original files and shared PostgreSQL.
// Keep this exercise separate from timed delivery and its receipt counts.
func restartReceivers(ctx context.Context, p stage, nodes []*partition, batches []batch, out object, partial bool) (err error) {
	started := time.Now()
	report := object{"partial_delivery": partial, "workspaces_verified": 0,
		"scope": "Sequential in-process Team application, SQLite and mTLS receiver restarts. PostgreSQL stays running. Recheck ordered IDs against the original receipts. SSE counts refer to the original delivery."}
	out["restart"] = report
	var entries []object
	var replayed int
	defer func() {
		report["status"] = result(err == nil)
		if ctx.Err() != nil && err != nil {
			report["status"] = "INCOMPLETE"
		}
		report["workspaces"] = entries
		report["replayed_duplicate_rows"] = replayed
		report["elapsed_ms"] = milliseconds(time.Since(started))
	}()
	queues, ok := out["delivery_queues"].([spaces]deliveryQueue)
	if !ok || len(nodes) != spaces {
		return errors.New("missing restart receipt plan")
	}
	var first [spaces]batch
	for _, b := range batches {
		if b.space < 0 || b.space >= spaces {
			return errors.New("invalid restart workspace")
		}
		if first[b.space].rows == 0 {
			first[b.space] = b
		}
	}
	for i, n := range nodes {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		q, b := queues[i], first[i]
		if n == nil || n.scope != spaceName(i) || q.Workspace != i || b.rows < 1 || b.rows > hotBatch || b.device != 0 || b.first != 1 || b.health ||
			q.ConfirmedRows < 0 || q.ConfirmedRows > len(n.orderedIDs) || !partial && q.ConfirmedRows != len(n.orderedIDs) {
			return errors.New("invalid workspace restart plan")
		}
		entry := object{"workspace_index": i, "confirmed_rows": q.ConfirmedRows}
		entries = append(entries, entry)
		if err := n.restart(ctx, p, q, b, partial, entry); err != nil {
			return fmt.Errorf("restart workspace %d: %w", i, err)
		}
		if q.ConfirmedRows > 0 {
			replayed += b.rows
		}
		report["workspaces_verified"] = i + 1
	}
	// Preserve the original scan, including any unacknowledged tail present
	// before the startup projection caught up to the journal.
	check := object{"delivery_queues": queues}
	err = checkReceiptPrefixes(ctx, nodes, check)
	report["receipt_prefix"] = check["receipt_prefix"]
	return err
}

type restartState struct {
	Actor, Workspace, Profile, Source string
	TeamLive                          bool `json:"team_live"`
	Count                             int
	Cases                             []model.Case
}

func (n *partition) readRestartState(ctx context.Context, confirmed int) (restartState, error) {
	var s restartState
	if err := n.api(ctx, "one", "GET", "state", nil, 200, &s); err != nil {
		return s, err
	}
	if s.Actor != n.grant(1).Actor || s.Workspace != n.scope || s.Profile != "team" || !s.TeamLive ||
		s.Source != "authenticated-endpoint" || s.Count < confirmed || s.Count > len(n.orderedIDs) {
		return s, errors.New("unexpected Team state after delivery")
	}
	if s.Count == 0 && len(s.Cases) == 0 {
		return s, nil
	}
	if s.Count == 0 || len(s.Cases) != 1 || s.Cases[0].Workspace != n.scope || len(s.Cases[0].Alerts) != 1 ||
		s.Cases[0].Alerts[0].EventID != n.devices[0].Device.ID+":1" || s.Cases[0].Alerts[0].RuleID != "lab-load-sleep" {
		return s, errors.New("unexpected Team case after delivery")
	}
	return s, nil
}

func (n *partition) restart(ctx context.Context, p stage, q deliveryQueue, first batch, partial bool, entry object) error {
	// A cancelled request can leave a committed but unpublished journal
	// tail. Only require a readable pre-restart case for complete trials.
	var before restartState
	var err error
	if !partial {
		before, err = n.readRestartState(ctx, q.ConfirmedRows)
		if err != nil {
			return err
		}
	}
	started := time.Now()
	ca := n.ca
	n.close()
	// The caller's deferred close still owns this same lab address.
	n.lab = lab{dir: n.dir, scope: n.scope, accounts: n.accounts, streams: n.streams, pg: n.pg, tokens: n.tokens}
	policy, err := access.Load(filepath.Join(n.dir, "access.json"))
	if err != nil {
		return errors.New("cannot reload the original test policy")
	}
	if info, err := os.Lstat(filepath.Join(n.dir, "projection.db")); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("original test projection unavailable")
	}
	if err := n.startWithPolicy(ctx, p, policy); err != nil {
		return err
	}
	entry["startup_ms"] = milliseconds(time.Since(started))
	if ca == "" || n.ca != ca {
		return errors.New("receiver authority changed during restart")
	}
	// Never replay a batch that may not have committed. A workspace with
	// no confirmed receipts can still be checked using the original login.
	if q.ConfirmedRows > 0 {
		if q.ConfirmedRows < first.rows {
			return errors.New("incomplete first batch receipt")
		}
		d := n.devices[0]
		receipt, err := fleet.Send(ctx, n.sensor.URL, ca, d, first.payload(d.Device), "1.0.0")
		if err != nil || receipt != (fleet.Receipt{Duplicates: first.rows}) {
			return errors.New("original device retry did not return only duplicates")
		}
		entry["replayed_duplicate_rows"] = first.rows
	}
	after, err := n.readRestartState(ctx, q.ConfirmedRows)
	if err != nil {
		return err
	}
	if !partial && !reflect.DeepEqual(before, after) {
		return errors.New("restart changed evidence or analyst decisions")
	}
	entry["rows_visible"] = after.Count
	entry["ready_ms"] = milliseconds(time.Since(started))
	if len(after.Cases) == 1 {
		entry["case_version"] = after.Cases[0].Version
		entry["notes"] = len(after.Cases[0].Notes)
	}
	return nil
}
