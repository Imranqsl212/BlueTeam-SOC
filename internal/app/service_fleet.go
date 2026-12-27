package app

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/model"
	"bluesoc/internal/serviceinput"
	"bluesoc/internal/team"
)

// serviceFleetBinding is private operator configuration. A device ID pins
// enrollment independently of its human-readable, potentially reused alias.
type serviceFleetBinding struct {
	Workspace     string                  `json:"workspace"`
	DeviceID      string                  `json:"device_id"`
	Admin         string                  `json:"admin,omitempty"`
	Units         []string                `json:"units,omitempty"`
	LoginOutcomes bool                    `json:"login_outcomes,omitempty"`
	FileCheck     *serviceinput.FileCheck `json:"file_check,omitempty"`
}

var (
	fleetBindingAdmin = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	errServiceFleet   = errors.New("check the Linux Fleet source, enrollment and workspace binding")
)

func (b fileBinding) selection() serviceinput.FleetLinux {
	return serviceinput.FleetLinux{
		Workspace: b.Fleet.Workspace, DeviceID: b.Fleet.DeviceID, Alias: b.Resource,
		Units: b.Fleet.Units, Processes: b.ExpectedProcesses, LoginOutcomes: b.Fleet.LoginOutcomes,
		FileCheck: b.Fleet.FileCheck,
	}
}

func (b fileBinding) validFleet() bool {
	return b.Fleet != nil && b.Path == "" && b.Format == "linux" &&
		(b.Fleet.Admin == "" || fleetBindingAdmin.MatchString(b.Fleet.Admin) && b.Fleet.Admin != "local") && b.selection().Valid()
}

func (cfg serviceConfig) validFleetPolicy(policy *access.Policy) error {
	type grant struct{ actor, workspace string }
	admin := map[grant]bool{}
	if err := policy.EachGrant(func(actor, role, w string) {
		if role == "admin" {
			admin[grant{actor, w}] = true
		}
	}); err != nil {
		return team.ErrDenied
	}
	for _, b := range cfg.Inputs {
		if f := b.Fleet; f != nil && (!admin[grant{f.Admin, f.Workspace}] || !admin[grant{f.Admin, b.Workspace}]) {
			return team.ErrDenied
		}
	}
	return nil
}

// A stable event ID anchors the next page even if SQLite rewrites rowids.
// A changed device or permission selection needs a fresh source ID.
type serviceFleetCursor struct {
	Binding    string
	Sequence   string
	Registered string
	Heartbeat  string
	Observed   string `json:",omitempty"`
	Degraded   bool
}

const serviceFleetRows = " FROM events WHERE w=? AND w GLOB 'fleet-*' AND substr(id,1,32)=?"

func (s *Store) startServiceFleet(tx *sql.Tx, b fileBinding) (string, error) {
	if !b.validFleet() || s.fleet == nil || s.fleet.workspace != b.Fleet.Workspace ||
		(s.teamDB != nil) != (b.Fleet.Admin != "") {
		return "", errServiceFleet
	}
	// Do not copy any history from before registration. A newly enrolled
	// agent has already submitted at least its registration record.
	f := b.Fleet
	var id, alias string
	err := tx.QueryRow("SELECT id,json_extract(data,'$.host')"+serviceFleetRows+
		" AND NOT EXISTS (SELECT 1 FROM fleet_denied WHERE w=? AND device=?) ORDER BY rowid DESC LIMIT 1",
		f.Workspace, f.DeviceID, f.Workspace, f.DeviceID).Scan(&id, &alias)
	seq, ok := strings.CutPrefix(id, f.DeviceID+":")
	if err != nil || !ok || seq == "" || alias != b.Resource {
		return "", errServiceFleet
	}
	return encode(serviceFleetCursor{Binding: hash(encode(b)), Sequence: seq, Registered: now()}), nil
}

// Do not hold the SQLite writer while calling the receiver registry. Receipt
// processing takes its locks in the opposite order. The transaction below
// rechecks the local revocation ledger and the source generation.
func (s *Store) serviceFleetAccess(ctx context.Context, b fileBinding) (context.Context, string) {
	if !b.validFleet() || s.fleet == nil || s.fleet.workspace != b.Fleet.Workspace {
		return ctx, "fleet_unavailable"
	}
	f := b.Fleet
	if s.teamDB != nil {
		if s.liveWorkspace != f.Workspace || s.teamPolicy[f.Workspace][f.Admin] != "admin" ||
			s.teamPolicy[b.Workspace][f.Admin] != "admin" {
			return ctx, "fleet_access_denied"
		}
		grants, err := team.List(ctx, s.teamDB, f.Admin, "admin")
		if err != nil {
			return ctx, "fleet_unavailable"
		}
		if !slices.Contains(grants, f.Workspace) || !slices.Contains(grants, b.Workspace) {
			return ctx, "fleet_access_denied"
		}
		ctx = team.WithServiceBinding(ctx, f.Admin, f.Workspace, b.Workspace)
	} else if f.Admin != "" {
		return ctx, "fleet_access_denied"
	}
	devices, err := s.fleet.manager.ActiveAlias(f.Workspace, b.Resource)
	if err != nil {
		return ctx, "fleet_unavailable"
	}
	if len(devices) != 1 {
		return ctx, "fleet_device_inactive"
	}
	device := devices[0]
	expiry, err := time.Parse(time.RFC3339Nano, device.ExpiresAt)
	if err != nil || !expiry.After(time.Now()) || device.Revoked || device.ID != f.DeviceID || device.OS != "linux" ||
		device.Profile != "custom" && (device.Profile != "minimal" || !b.selection().HealthOnly()) {
		return ctx, "fleet_device_inactive"
	}
	return ctx, ""
}

// Prior cursors held the last delivery's visibility and receipt, while the
// source held the newest observation time. They can describe different
// records. Recover that observation only if its exact minimized copy already
// belongs to this source. Missing evidence leaves the next heartbeat pending.
func (cursor *serviceFleetCursor) restoreHeartbeat(ctx context.Context, tx *sql.Tx, source serviceinput.FleetLinux, target serviceinput.Binding, stamp string, limit int64) error {
	cursor.Heartbeat, cursor.Degraded = "", false
	if stamp == "" {
		return nil
	}
	rows, err := readRowsContext[model.Event](ctx, tx, `SELECT data FROM events INDEXED BY fleet_timeline
		WHERE w=? AND w GLOB 'fleet-*' AND substr(id,1,32)=? AND ts=? AND rowid<=?
		AND json_extract(data,'$.kind')='endpoint_health' ORDER BY rowid DESC LIMIT 1`,
		source.Workspace, source.DeviceID, stamp, limit)
	if err != nil || len(rows) == 0 {
		return err
	}
	event := rows[0]
	line, degraded, err := source.Project(event)
	if err != nil {
		return errServiceFleet
	}
	raw, err := serviceinput.Normalize(target, line)
	if err != nil {
		return errServiceFleet
	}
	var matched bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM service_events s JOIN events e USING(w,id)
		WHERE s.w=? AND s.sid=? AND s.iid=? AND s.ts=? AND s.id=json_extract(?,'$.id') AND e.hash=?)`,
		target.Workspace, target.Service, target.Source, stamp, string(raw), hash(string(raw))).Scan(&matched)
	if err != nil || !matched {
		return err
	}
	cursor.Observed, cursor.Heartbeat, cursor.Degraded = stamp, event.Ingested, degraded
	return nil
}

func serviceFleetPage(ctx context.Context, tx *sql.Tx, b fileBinding, item serviceDefinition, current storedSource, cursor *serviceFleetCursor) ([][]byte, error) {
	f := b.Fleet
	var rowid int64
	err := tx.QueryRowContext(ctx, `SELECT rowid FROM events WHERE w=? AND id=?
		AND NOT EXISTS (SELECT 1 FROM fleet_denied WHERE w=? AND device=?)`,
		f.Workspace, f.DeviceID+":"+cursor.Sequence, f.Workspace, f.DeviceID).Scan(&rowid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errServiceFleet
	}
	if err != nil {
		return nil, err
	}
	selection := b.selection()
	if cursor.Observed == "" && cursor.Heartbeat != "" {
		target := item.bind(b.Workspace, current.sourceDefinition)
		if err := cursor.restoreHeartbeat(ctx, tx, selection, target, current.HeartbeatTime, rowid); err != nil {
			return nil, err
		}
	}
	observations, err := readRowsContext[model.Event](ctx, tx, "SELECT data"+serviceFleetRows+
		" AND rowid>? ORDER BY rowid LIMIT 128", f.Workspace, f.DeviceID, rowid)
	if err != nil {
		return nil, err
	}
	var lines [][]byte
	for _, event := range observations {
		line, degraded, err := selection.Project(event)
		if err != nil {
			return nil, errServiceFleet
		}
		cursor.Sequence = strings.TrimPrefix(event.ID, f.DeviceID+":")
		if event.Kind == "endpoint_health" {
			at, e1 := time.Parse(time.RFC3339Nano, event.TS)
			receipt, e2 := time.Parse(time.RFC3339Nano, event.Ingested)
			if e1 != nil || e2 != nil {
				return nil, errServiceFleet
			}
			// Keep visibility, observation time and the Fleet receipt together.
			// Later delivery of older samples still advances the source.
			if preferHeartbeat(cursor.Observed, cursor.Heartbeat, at, receipt) {
				cursor.Observed = serviceStamp(at)
				cursor.Heartbeat = event.Ingested
				cursor.Degraded = degraded
			}
		}
		if line != nil {
			lines = append(lines, line)
		}
	}
	return lines, nil
}

func (s *Store) pollServiceFleet(ctx context.Context, b fileBinding, initial storedSource) (int, error) {
	// Only the primary owns the receiver registry. A Team secondary sharing
	// its projection must leave this cursor and the reader status alone.
	if s.fleet == nil && s.teamDB != nil && s.liveWorkspace != "" {
		return 0, nil
	}
	var cursor serviceFleetCursor
	if decode(initial.checkpoint, &cursor) != nil || cursor.Binding != hash(encode(b)) || cursor.Sequence == "" {
		return 0, s.readerFailure(ctx, b, initial.generation, "fleet_source_changed")
	}
	ctx, reason := s.serviceFleetAccess(ctx, b)
	if reason != "" {
		return 0, s.readerFailure(ctx, b, initial.generation, reason)
	}
	accepted := 0
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		item, _, err := serviceByID(tx, b.Workspace, b.Service)
		if err != nil {
			return err
		}
		current, err := readSource(tx, b.Workspace, b.Service, b.Source)
		if err != nil {
			return err
		}
		if current.generation != initial.generation || !b.matches(item, current.sourceDefinition) || current.Status == "paused" || current.Status == "revoked" {
			return stale
		}
		lines, err := serviceFleetPage(ctx, tx, b, item, current, &cursor)
		if err != nil {
			return err
		}
		checkpoint := encode(cursor)
		checked, _ := time.Parse(time.RFC3339Nano, current.Checked)
		if checkpoint == initial.checkpoint && time.Since(checked) < 4*time.Second &&
			(current.Status != "offline" || current.Reason == "heartbeat_overdue" || current.Reason == "fleet_source_degraded") {
			return nil
		}
		sum, err := s.ingestService(ctx, tx, b.Workspace, item, current, lines, checkpoint)
		if err != nil {
			return err
		}
		if sum.Invalid+sum.Conflicts != 0 {
			return errServiceFleet
		}
		accepted = sum.Accepted
		current, err = readSource(tx, b.Workspace, b.Service, b.Source)
		if err != nil {
			return err
		}
		// The endpoint reached Fleet before the service reader copied it.
		// Projecting a historical page cannot renew the original receipt.
		current.HeartbeatTime, current.Heartbeat = cursor.Observed, cursor.Heartbeat
		if current.Registered == "" {
			current.Registered = cursor.Registered
		}
		if cursor.Degraded {
			current.Status, current.Reason = "offline", "fleet_source_degraded"
		}
		return s.finishRead(ctx, tx, b, item, current)
	})
	if errors.Is(err, team.ErrDenied) {
		return 0, s.readerFailure(ctx, b, initial.generation, "fleet_access_denied")
	}
	if errors.Is(err, errServiceFleet) {
		return 0, s.readerFailure(ctx, b, initial.generation, "fleet_source_changed")
	}
	if err != nil {
		return 0, err
	}
	return accepted, nil
}
