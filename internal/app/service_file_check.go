package app

import (
	"context"
	"database/sql"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceinput"
	"bluesoc/internal/servicesignals"
)

// Replay uses the consent recorded with the source. A secondary does not
// need the primary's Fleet configuration, expected digest or watched path.
// Keep the watermark in the same transaction as the receipt and case so
// expiry of an uneventful match cannot let a late difference reopen it.
func (s *Store) reconcileFileCheck(ctx context.Context, tx *sql.Tx, scope servicesignals.Scope, e model.Event) error {
	label, result, ok := serviceinput.ReadFileResult(e)
	if !ok {
		return errServiceMode
	}
	id, _ := e.Attrs["source_id"].(string)
	source, err := readSource(tx, scope.Workspace, scope.Service, id)
	if err != nil {
		return err
	}
	if source.Format != "linux" || source.Mode != "live" || source.FileLabel != label {
		return errServiceMode
	}
	at, e1 := time.Parse(time.RFC3339Nano, e.TS)
	receipt, e2 := time.Parse(time.RFC3339Nano, e.Ingested)
	if e1 != nil || e2 != nil {
		return errServiceMode
	}
	stamp := serviceStamp(at)
	if at.After(receipt.Add(serviceHeartbeatWindow)) || stamp < source.FileObservedAt ||
		(stamp == source.FileObservedAt && serviceinput.FileResultRank(result) <= serviceinput.FileResultRank(source.FileIntegrity)) {
		return nil
	}
	previous := source.FileIntegrity
	source.FileIntegrity, source.FileObservedAt = result, stamp
	if err := source.update(tx, scope.Workspace, scope.Service); err != nil {
		return err
	}
	// Repeated read errors are logged, but do not generate an unbounded
	// series of protected evidence links. Only a change of result needs
	// a case transition. A first match is a baseline, never a recovery.
	if previous == result || (previous == "" && result == "match") {
		return nil
	}
	events := []model.Event{e}
	findings := servicesignals.Evaluate(scope, events)
	if len(findings) != 1 || findings[0].Rule != servicesignals.FileReview {
		return errServiceMode
	}
	return s.saveServiceFinding(ctx, tx, scope.Workspace, scope.Service, findings[0], events, false, false, receipt)
}
