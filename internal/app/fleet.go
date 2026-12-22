package app

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/detect"
	"bluesoc/internal/fleet"
	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
	"bluesoc/internal/readers"
	"bluesoc/internal/team"
)

const fleetSource = "authenticated-endpoint"
const eventTimeLayout = "2006-01-02T15:04:05.000000000Z"
const defaultFleetRule = `title: Review interactive privilege utility launches
id: endpoint-privilege-tool
logsource:
  product: bluesoc-endpoint
  category: process_creation
detection:
  selection:
    name: su
  condition: selection
level: low
`

type Fleet struct {
	manager           *fleet.Manager
	origin, workspace string
}

// EnableFleet preserves the Lite JSON receiver. Team live requires the indexed receiver.
func (s *Store) EnableFleet(ctx context.Context, dir, workspace, host, origin, rule string) (*fleet.Manager, error) {
	return s.enableFleet(ctx, dir, workspace, host, origin, rule, false)
}
func (s *Store) EnableIndexedFleet(ctx context.Context, dir, workspace, host, origin, rule string) (*fleet.Manager, error) {
	return s.enableFleet(ctx, dir, workspace, host, origin, rule, true)
}
func (s *Store) enableFleet(ctx context.Context, dir, workspace, host, origin, rule string, indexed bool) (*fleet.Manager, error) {
	if s.teamDB != nil || s.liveWorkspace != "" && (!indexed || workspace != s.liveWorkspace) || !regexp.MustCompile(`^fleet-[A-Za-z0-9_.-]{1,56}$`).MatchString(workspace) {
		return nil, errors.New("fleet requires a dedicated fleet- workspace and explicit mode")
	}
	initial := rule == ""
	if initial {
		rule = defaultFleetRule
	}
	if _, err := detect.Parse(rule); err != nil {
		return nil, err
	}
	open := fleet.Open
	if indexed {
		open = fleet.OpenIndexed
	}
	m, err := open(dir, []string{host}, s.receiveFleet)
	if err != nil {
		return nil, err
	}
	err = m.Pair(workspace, func(authority, known string, occupied bool, revoked []string) (string, []string, error) {
		var link string
		var deny []string
		err := s.transaction(ctx, func(tx *sql.Tx) error {
			created, err := tx.Exec("INSERT OR IGNORE INTO spaces VALUES(?,?,?,?,?)", workspace, fleetSource, rule, rule, encode(ingest.Summary{Issues: []ingest.Issue{}}))
			if err != nil {
				return err
			}
			n, err := created.RowsAffected()
			if err != nil {
				return err
			}
			if n != 0 && (known != "" || occupied) {
				return errFleetPair
			}
			var source, active string
			if err := tx.QueryRow("SELECT source,a FROM spaces WHERE w=?", workspace).Scan(&source, &active); err != nil {
				return err
			}
			if source != fleetSource || (!initial && active != rule) {
				return errors.New("receiver workspace already uses another source or rule, select a fresh fleet- workspace")
			}
			if _, err = recordRule(tx, workspace, active); err != nil {
				return err
			}
			if s.liveWorkspace != "" {
				if err := installProjection(tx, workspace, n != 0); err != nil {
					return err
				}
			}
			link, deny, err = pairFleet(tx, workspace, authority, known, revoked)
			if err == nil {
				err = installFleetAggregates(tx, workspace)
			}
			if err == nil && (s.liveWorkspace == "" || n != 0) {
				err = reconcileLegacyFleet(tx, workspace)
			}
			return err
		})
		return link, deny, err
	})
	if err != nil {
		return nil, err
	}
	s.fleet = &Fleet{m, origin, workspace}
	return m, nil
}

// A failed batch rolls back all events, correlation results and the receipt.
// Repeat delivery after a lost response uses the original device:sequence.
func (s *Store) receiveFleet(ctx context.Context, d fleet.Device, rows []json.RawMessage) (fleet.Receipt, error) {
	var receipt fleet.Receipt
	if s.fleet == nil || s.fleet.workspace != d.Workspace || d.Revoked {
		return receipt, fleet.ErrRevoked
	}
	if len(rows) == 0 {
		return receipt, nil
	}
	var raw bytes.Buffer
	for _, row := range rows {
		var scope struct {
			Device  string `json:"device_id"`
			Alias   string `json:"host_alias"`
			Profile string `json:"collection_profile"`
		}
		if json.Unmarshal(row, &scope) != nil || scope.Device != d.ID || scope.Alias != d.Alias || scope.Profile != "" && scope.Profile != d.Profile || bytes.ContainsAny(row, "\r\n") {
			return receipt, fleet.ErrInvalid
		}
		raw.Write(row)
		raw.WriteByte('\n')
	}
	data, err := readers.Convert("endpoint", raw.String())
	if err != nil {
		return receipt, fleet.ErrInvalid
	}
	if d.Workspace == s.liveWorkspace {
		return s.receiveTeamFleet(ctx, d, data, len(rows))
	}
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		var offset int
		if e := tx.QueryRow("SELECT events FROM fleet_totals WHERE w=?", d.Workspace).Scan(&offset); e != nil {
			return e
		}
		sum, e := load(tx, ingest.Settings{Workspace: d.Workspace, Source: fleetSource, LineOffset: offset}, strings.NewReader(data), "", "")
		if e != nil {
			return e
		}
		if sum.Conflicts != 0 {
			return fleet.ErrConflict
		}
		if sum.Accepted+sum.Duplicates != len(rows) || sum.Invalid != 0 {
			return fleet.ErrInvalid
		}
		receipt = fleet.Receipt{Accepted: sum.Accepted, Duplicates: sum.Duplicates}
		if sum.Accepted > 0 {
			_, e = tx.Exec("INSERT INTO audit(stamp,w,actor,action) VALUES(?,?,?,'fleet ingest')", now(), d.Workspace, d.ID)
		}
		return e
	})
	if err != nil {
		if !errors.Is(err, fleet.ErrConflict) && !errors.Is(err, fleet.ErrInvalid) {
			err = fleet.ErrUnavailable
		}
		return fleet.Receipt{}, err
	}
	return receipt, nil
}

type fleetDevice struct {
	fleet.Device
	TargetVersion    string `json:"target_version"`
	VersionState     string `json:"version_state"`
	Status           string `json:"status"`
	Events           int    `json:"events"`
	LastEvent        string `json:"last_event"`
	LastProcessStart string `json:"last_process_start"`
	VerifiedAt       string `json:"verified_at"`
	Readings         []obj  `json:"readings"`
	Alerts           int    `json:"alerts"`
	Risk             int    `json:"risk"`
}

func fleetEndpointStatus(d fleet.Device, at time.Time) string {
	seen, _ := time.Parse(time.RFC3339Nano, d.LastSeen)
	expire, _ := time.Parse(time.RFC3339Nano, d.ExpiresAt)
	switch {
	case d.Revoked:
		return "revoked"
	case !expire.After(at):
		return "expired"
	case d.LastSeen == "":
		return "enrolled"
	case at.Sub(seen) < 45*time.Second:
		return "online"
	default:
		return "offline"
	}
}

func mergeFleetDevices(previous map[string]*fleetDevice, devices []fleet.Device, targets []fleetTarget) []*fleetDevice {
	list := make([]*fleetDevice, 0, len(devices))
	for _, d := range devices {
		v := previous[d.ID]
		if v == nil {
			v = &fleetDevice{Readings: []obj{}}
		}
		// Refresh registry metadata while keeping the SQL projection already
		// read for this device ID.
		v.Device = d
		v.TargetVersion = ""
		for _, target := range targets {
			if target.OS == v.OS && target.Arch == v.Arch {
				v.TargetVersion = target.Version
				break
			}
		}
		v.VersionState = fleetVersionState(v.Version, v.TargetVersion)
		list = append(list, v)
	}
	return list
}

type fleetTarget struct {
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	Version string `json:"version"`
}

var (
	agentSemver   = regexp.MustCompile(`^([0-9]+)\.([0-9]+)\.([0-9]+)(?:-([a-zA-Z0-9-]+(?:\.[a-zA-Z0-9-]+)*))?(?:\+[a-zA-Z0-9-]+(?:\.[a-zA-Z0-9-]+)*)?$`)
	versionNumber = regexp.MustCompile(`^[0-9]+$`)
)

// Only complete semantic versions have a known ordering. Build metadata
// does not affect precedence. The receiver bounds version labels to 64 bytes.
func agentVersionParts(v string) []string {
	if len(v) > 64 {
		return nil
	}
	m := agentSemver.FindStringSubmatch(v)
	if m == nil {
		return nil
	}
	parts := m[1:4]
	if m[4] != "" {
		parts = append(parts, strings.Split(m[4], ".")...)
	}
	for _, p := range parts {
		if len(p) > 1 && p[0] == '0' && versionNumber.MatchString(p) {
			return nil
		}
	}
	return parts
}

func compareVersionPart(a, b string) int {
	an, bn := versionNumber.MatchString(a), versionNumber.MatchString(b)
	switch {
	case an && bn && len(a) != len(b):
		// Compare decimal lengths without converting untrusted labels to ints.
		return cmp.Compare(len(a), len(b))
	case an && !bn:
		return -1
	case !an && bn:
		return 1
	default:
		return strings.Compare(a, b)
	}
}

func fleetVersionState(reported, target string) string {
	if target == "" {
		return "unmanaged"
	}
	a, b := agentVersionParts(reported), agentVersionParts(target)
	if a == nil || b == nil {
		return "unknown"
	}
	order := slices.CompareFunc(a[:3], b[:3], compareVersionPart)
	if order == 0 {
		switch {
		case len(a) == 3 && len(b) > 3:
			return "newer"
		case len(b) == 3 && len(a) > 3:
			return "upgrade"
		default:
			order = slices.CompareFunc(a[3:], b[3:], compareVersionPart)
		}
	}
	if order < 0 {
		return "upgrade"
	}
	if order > 0 {
		return "newer"
	}
	return "current"
}

// Keep the change history, including explicit removals. Only the newest
// entry for each platform is effective. The target never reaches the agent.
func fleetTargets(tx *sql.Tx, w string) ([]fleetTarget, error) {
	targets, err := readRows[fleetTarget](tx, `SELECT data FROM history WHERE rowid IN (
		SELECT max(rowid) FROM history WHERE w=? AND case_id GLOB '@fleet-version:*' GROUP BY case_id
	) ORDER BY case_id`, w)
	return slices.DeleteFunc(targets, func(t fleetTarget) bool { return t.Version == "" }), err
}

// A Fleet operation failure must never include a grant, local path or raw
// database error. Preserve the underlying cause for storage-full handling.
type fleetFailure struct {
	status  int
	code    string
	message string
	cause   error
}

func (f *fleetFailure) Error() string { return f.message }
func (f *fleetFailure) Unwrap() error { return f.cause }

func registryFailure(err error) error {
	switch {
	case errors.Is(err, fleet.ErrInvalid):
		return &fleetFailure{http.StatusBadRequest, "device_invalid", fleet.ErrInvalid.Error(), err}
	case errors.Is(err, fleet.ErrRevoked):
		return &fleetFailure{http.StatusBadRequest, "device_revoked", fleet.ErrRevoked.Error(), err}
	default:
		return &fleetFailure{http.StatusServiceUnavailable, "registry_unavailable", fleet.ErrUnavailable.Error(), err}
	}
}

// Changes are committed by the device registry before SQLite records the audit.
// A failure here must not invite the client to assume the registry rolled back.
func recordDeviceChange(err error) error {
	if err == nil {
		return nil
	}
	return &fleetFailure{http.StatusServiceUnavailable, "device_audit_unavailable", "registry changed but the local record could not be saved", err}
}

func (s *Store) fleetAPI(r *http.Request, w, path string) (any, error) {
	f := s.fleet
	if f == nil || f.workspace != w {
		return nil, sql.ErrNoRows
	}
	ctx := r.Context()
	user, restricted := access.From(ctx)
	if r.Method == "GET" && path == "fleet" {
		var devices []fleet.Device
		var more bool
		var grantPending *bool
		var statusAlias, statusHash string
		hashes := r.Header.Values("X-Fleet-Grant-SHA256")
		if len(hashes) != 0 {
			if restricted && user.Role != "admin" {
				return nil, team.ErrDenied
			}
			q, err := url.ParseQuery(r.URL.RawQuery)
			if len(hashes) != 1 || err != nil || len(q) != 1 || len(q["active_alias"]) != 1 {
				return nil, registryFailure(fleet.ErrInvalid)
			}
			list, pending, err := f.manager.EnrollmentStatus(w, q.Get("active_alias"), hashes[0])
			if err != nil {
				return nil, registryFailure(err)
			}
			statusAlias, statusHash = q.Get("active_alias"), hashes[0]
			devices, grantPending = list, &pending
		} else {
			var err error
			devices, more, err = f.devicePage(r.URL.RawQuery)
			if err != nil {
				return nil, registryFailure(err)
			}
		}
		list := make([]*fleetDevice, 0, len(devices))
		byID := map[string]*fleetDevice{}
		for _, d := range devices {
			v := &fleetDevice{Device: d, Status: fleetEndpointStatus(d, time.Now()), Readings: []obj{}}
			list = append(list, v)
			byID[d.ID] = v
		}
		var targets []fleetTarget
		err := s.transaction(ctx, func(tx *sql.Tx) error {
			var err error
			targets, err = fleetTargets(tx, w)
			if err != nil {
				return err
			}
			for _, v := range list {
				for _, target := range targets {
					if target.OS == v.OS && target.Arch == v.Arch {
						v.TargetVersion = target.Version
						break
					}
				}
				v.VersionState = fleetVersionState(v.Version, v.TargetVersion)
			}
			return readFleetPage(ctx, tx, w, byID)
		})
		if err != nil {
			return nil, err
		}
		// The SQL projection can wait behind other work. Recheck the grant
		// after that wait and use the same registry snapshot for the alias so
		// a replaced invitation is not returned as pending with a newer clock.
		if statusHash != "" {
			latest, pending, err := f.manager.EnrollmentStatus(w, statusAlias, statusHash)
			if err != nil {
				return nil, registryFailure(err)
			}
			if !sameFleetDevices(devices, latest) {
				list = mergeFleetDevices(byID, latest, targets)
				newDevices := map[string]*fleetDevice{}
				for _, v := range list {
					if byID[v.ID] == nil {
						newDevices[v.ID] = v
					}
				}
				if len(newDevices) != 0 {
					if err := s.transaction(ctx, func(tx *sql.Tx) error {
						return readFleetPage(ctx, tx, w, newDevices)
					}); err != nil {
						return nil, err
					}
				}
			}
			// A supplemental projection read can wait behind another SQL
			// transaction too. Recheck registry state after that wait so a
			// revocation or replacement during the read is reflected now.
			current := make([]fleet.Device, 0, len(list))
			projection := make(map[string]*fleetDevice, len(byID)+len(list))
			for _, v := range byID {
				projection[v.ID] = v
			}
			for _, v := range list {
				current = append(current, v.Device)
				projection[v.ID] = v
			}
			latest, pending, err = f.manager.EnrollmentStatus(w, statusAlias, statusHash)
			if err != nil {
				return nil, registryFailure(err)
			}
			if !sameFleetDevices(current, latest) {
				list = mergeFleetDevices(projection, latest, targets)
			}
			grantPending = &pending
		}
		responseAt := time.Now().UTC()
		for _, v := range list {
			v.Status = fleetEndpointStatus(v.Device, responseAt)
		}
		out := obj{"devices": list, "targets": targets, "origin": f.origin, "workspace": w, "at": responseAt.Format(time.RFC3339Nano)}
		if grantPending != nil {
			out["grant_pending"] = *grantPending
		}
		if r.URL.RawQuery != "" {
			out["has_more"] = more
			if more {
				last := list[len(list)-1]
				out["next_alias"], out["next_id"] = last.Alias, last.ID
			}
		}
		return out, nil
	}
	if restricted && user.Role != "admin" {
		return nil, team.ErrDenied
	}
	if r.Method != "POST" {
		return nil, sql.ErrNoRows
	}
	r.Body = http.MaxBytesReader(nil, r.Body, 4096)
	var out any = obj{"ok": true}
	switch path {
	case "fleet/version":
		var target fleetTarget
		fields := map[string]any{"os": &target.OS, "arch": &target.Arch, "version": &target.Version}
		if adminBody(r, fields) != nil || len(fields) != 0 ||
			(target.OS != "linux" && target.OS != "macos" && target.OS != "windows") || (target.Arch != "amd64" && target.Arch != "arm64") ||
			(target.Version != "" && agentVersionParts(target.Version) == nil) {
			return nil, errors.New("provide a supported OS and architecture, and a semantic version or an empty string to remove the target")
		}
		key := "@fleet-version:" + target.OS + "/" + target.Arch
		entry := struct {
			fleetTarget
			Actor string `json:"actor"`
		}{target, "local"}
		if restricted {
			entry.Actor = user.ID
		}
		err := s.transaction(ctx, func(tx *sql.Tx) error {
			if _, err := tx.Exec("INSERT INTO history VALUES(?,?,?,?)", w, key, now(), encode(entry)); err != nil {
				return err
			}
			return writeAudit(tx, r, w, path)
		})
		return out, err
	case "fleet/grants":
		var spec fleet.Spec
		if err := body(r, &spec); err != nil {
			return nil, &fleetFailure{http.StatusBadRequest, "grant_invalid", fleet.ErrInvalid.Error(), err}
		}
		grant, err := f.manager.Grant(w, spec)
		if err != nil {
			switch {
			case errors.Is(err, fleet.ErrInvalid):
				return nil, &fleetFailure{http.StatusBadRequest, "grant_invalid", fleet.ErrInvalid.Error(), err}
			case errors.Is(err, fleet.ErrConflict):
				return nil, &fleetFailure{http.StatusBadRequest, "alias_conflict", fleet.ErrConflict.Error(), err}
			default:
				return nil, &fleetFailure{http.StatusServiceUnavailable, "registry_unavailable", fleet.ErrUnavailable.Error(), err}
			}
		}
		out = obj{"origin": f.origin, "ca_pem": f.manager.CAPEM(), "token": grant.Token, "expected_device_id": grant.ExpectedDeviceID(), "expires_at": grant.ExpiresAt, "os": spec.OS, "arch": spec.Arch, "alias": spec.Alias, "profile": spec.Profile}
	case "fleet/revoke":
		var p struct{ ID string }
		if err := body(r, &p); err != nil {
			return nil, registryFailure(fleet.ErrInvalid)
		}
		if err := f.manager.Revoke(w, p.ID); err != nil {
			return nil, registryFailure(err)
		}
		// A denied credential must never be reactivated if the local
		// evidence write fails. Pair reconciles from the registry on restart.
		err := s.transaction(ctx, func(tx *sql.Tx) error {
			if _, err := tx.Exec("INSERT OR IGNORE INTO fleet_denied VALUES(?,?)", w, p.ID); err != nil {
				return err
			}
			return writeAudit(tx, r, w, path)
		})
		return out, recordDeviceChange(err)
	case "fleet/update":
		var p struct {
			ID, Group string
			Tags      []string
		}
		if err := body(r, &p); err != nil {
			return nil, registryFailure(fleet.ErrInvalid)
		}
		if err := f.manager.Update(w, p.ID, p.Group, p.Tags); err != nil {
			return nil, registryFailure(err)
		}
	default:
		return nil, sql.ErrNoRows
	}
	err := s.transaction(ctx, func(tx *sql.Tx) error { return writeAudit(tx, r, w, path) })
	if err != nil && path == "fleet/grants" {
		return nil, &fleetFailure{http.StatusServiceUnavailable, "grant_audit_unavailable", "grant audit could not be saved", err}
	}
	return out, recordDeviceChange(err)
}

func sameFleetDevices(left, right []fleet.Device) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		a, b := left[i], right[i]
		if a.ID != b.ID || a.Workspace != b.Workspace || a.Alias != b.Alias || a.OS != b.OS ||
			a.Arch != b.Arch || a.Profile != b.Profile || a.Group != b.Group || !slices.Equal(a.Tags, b.Tags) ||
			a.Version != b.Version || a.LastSeen != b.LastSeen || a.ExpiresAt != b.ExpiresAt || a.Revoked != b.Revoked {
			return false
		}
	}
	return true
}

// A committed batch contributes to detection once. Passive registration,
// verification and inventory records never enter incident evidence. Other
// new observations may require a complete replay for just that device.
type fleetBatch struct {
	first           string
	from, until     time.Time
	count, health   int
	starts          []model.Event
	lifecycle       []model.Event
	context, replay bool
}

func (b fleetBatch) append(e model.Event, stamp string, at time.Time) fleetBatch {
	if b.count == 0 || stamp < b.first {
		b.first, b.from = stamp, at
	}
	if b.count == 0 || at.After(b.until) {
		b.until = at
	}
	b.count++
	switch e.Kind {
	case "endpoint_registration", "connection_test", "software_inventory":
	case "endpoint_health":
		b.health++
	case "process_observed", "process_exit":
		b.context = true
		b.lifecycle = append(b.lifecycle, e)
	case "process_start":
		b.context = true
		// Parent lifetimes are unbounded. A privilege process can also
		// enrich prior login evidence. Both need the full device history.
		name, _ := e.Attrs["name"].(string)
		switch name {
		case "", "<unavailable>", "usermod", "groupmod", "gpasswd", "visudo", "pkexec", "sudo", "su":
			b.replay = true
		case "bash", "sh", "dash", "zsh":
			b.replay = b.replay || e.Parent != ""
		}
		b.starts = append(b.starts, e)
	default:
		b.replay = true
	}
	return b
}

func (b fleetBatch) needsReplay(tx *sql.Tx, w, rule, device string) (bool, error) {
	if b.replay {
		return true, nil
	}
	if b.health == 0 && !b.context {
		return false, nil
	}
	// The transaction already contains all accepted rows. Any additional
	// row at or after the first timestamp is a late or tied delivery.
	var late bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM events INDEXED BY fleet_timeline
		WHERE w GLOB 'fleet-*' AND w=? AND substr(id,1,32)=? AND ts>=? LIMIT 1 OFFSET ?)`,
		w, device, b.first, b.count).Scan(&late)
	if err != nil {
		return false, err
	}
	if late {
		return true, nil
	}
	if b.context {
		// A quiet process observation can still change an earlier case
		// within the same UTC bucket, including one an analyst has closed.
		var overlaps bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM fleet_case_risk
			WHERE w=? AND device=? AND end>? AND start<=?)`, w, device, b.from.Unix(), b.until.Unix()).Scan(&overlaps); err != nil {
			return false, err
		}
		if overlaps {
			return true, nil
		}
	}
	if len(b.lifecycle) > 0 {
		active, err := detect.Parse(rule)
		if err != nil {
			return false, err
		}
		for _, e := range b.lifecycle {
			if active.EventKind() == e.Kind && active.Eval(e).Match {
				return true, nil
			}
		}
	}
	if len(b.starts) > 0 {
		replay, err := b.checkStarts(tx, w, rule, device)
		if err != nil {
			return false, err
		}
		if replay {
			return true, nil
		}
	}
	if b.health == 0 {
		return false, nil
	}
	// Equal timestamps within a poll use numeric sequence order.
	recent, err := readRows[model.Event](tx, `SELECT data FROM events INDEXED BY fleet_timeline
		WHERE w GLOB 'fleet-*' AND w=? AND substr(id,1,32)=? AND ts>=? AND json_extract(data,'$.kind')='endpoint_health'
		ORDER BY ts DESC,length(id) DESC,id DESC LIMIT ?`,
		w, device, b.from.Add(-detect.HealthLookbackAge).Format(eventTimeLayout), b.health+detect.HealthLookback)
	if err != nil {
		return false, err
	}
	return batchAlert(recent, b.health), nil
}

// The only remaining behavioral rule on ordinary starts is novelty against
// the previous 12 named starts within one hour. A health reset may remove
// some of those starts, never add one. A possible match always replays the
// complete history, including resets, before persisting any alert.
func (b fleetBatch) checkStarts(tx *sql.Tx, w, rule, device string) (bool, error) {
	r, err := detect.Parse(rule)
	if err != nil {
		return false, err
	}
	for _, e := range b.starts {
		if r.Eval(e).Match {
			return true, nil
		}
	}
	recent, err := readRows[model.Event](tx, `SELECT data FROM events INDEXED BY fleet_starts
		WHERE w GLOB 'fleet-*' AND w=? AND substr(id,1,32)=? AND ts>=? AND json_extract(data,'$.kind')='process_start'
		  AND json_extract(data,'$.attrs.name') NOT IN ('','<unavailable>')
		ORDER BY ts DESC,length(id) DESC,id DESC LIMIT ?`, w, device, b.from.Add(-time.Hour).Format(eventTimeLayout), len(b.starts)+12)
	if err != nil {
		return false, err
	}
	for _, e := range recent {
		if e.Host != b.starts[0].Host || e.User != b.starts[0].User || e.Attrs["device_id"] != device {
			return true, nil
		}
	}
	return batchAlert(recent, len(b.starts)), nil
}

func batchAlert(recent []model.Event, count int) bool {
	if len(recent) < count {
		return true
	}
	for _, a := range detect.Behavior(recent) {
		if slices.ContainsFunc(recent[:count], func(e model.Event) bool { return e.ID == a.EventID }) {
			return true
		}
	}
	return false
}

// Scope replay by certificate identity. Keep health samples for baselines, but
// don't invalidate an investigation just because a heartbeat arrived.
func correlateDevice(tx *sql.Tx, w, rule, device string) error {
	r, err := detect.Parse(rule)
	if err != nil {
		return err
	}
	events, err := readRows[model.Event](tx, "SELECT data FROM events WHERE w=? AND id>=? AND id<? ORDER BY ts,id", w, device+":", device+";")
	if err != nil {
		return err
	}
	alerts := detect.Behavior(events)
	referenced := map[string]bool{}
	for _, a := range alerts {
		referenced[a.EventID] = true
		for _, id := range a.EvidenceIDs {
			referenced[id] = true
		}
	}
	evidence := events[:0]
	for _, e := range events {
		if !referenced[e.ID] && (e.Kind == "endpoint_health" || e.Kind == "endpoint_registration" || e.Kind == "connection_test" || e.Kind == "software_inventory") {
			continue
		}
		evidence = append(evidence, e)
		if t := r.Eval(e); t.Match {
			description := "A configured process rule matched."
			next := "Check the parent process, approved maintenance window and corresponding service activity before classifying."
			if e.Kind != "process_start" {
				description = "A configured rule matched " + e.Kind + "."
				next = "Compare the original record with adjacent events, authorized changes and normal activity on this device."
			}
			alerts = append(alerts, model.Alert{
				ID: hash(encode([]string{w, e.ID, r.Digest})), EventID: e.ID, RuleID: r.ID, Revision: "A",
				Reason: r.Title + " · " + e.Host + " · " + e.TS + ". " + t.Reason + " " + description + " Review weight +10 for a single match.",
				Weight: 10, Confidence: "rule match", EvidenceIDs: []string{e.ID},
				Recommended: next,
			})
		}
	}
	return groupSince(tx, w, evidence, alerts, 0, device)
}
