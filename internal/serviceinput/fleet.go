package serviceinput

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"bluesoc/internal/model"
)

var (
	fleetWorkspace = regexp.MustCompile(`^fleet-[A-Za-z0-9_.-]{1,56}$`)
	fleetAlias     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)
)

// FleetLinux permits a narrow projection from an enrolled Linux device.
// Empty lists select no unit or process names. The caller must verify the
// active enrollment and both workspace grants independently.
type FleetLinux struct {
	Workspace, DeviceID, Alias string
	Units, Processes           []string
	LoginOutcomes              bool
	FileCheck                  *FileCheck
}

func (f FleetLinux) HealthOnly() bool {
	return len(f.Units) == 0 && len(f.Processes) == 0 && !f.LoginOutcomes && f.FileCheck == nil
}

func (f FleetLinux) Valid() bool {
	if !fleetWorkspace.MatchString(f.Workspace) || !identifier.MatchString(f.DeviceID) ||
		!fleetAlias.MatchString(f.Alias) || len(f.Units) > 64 || len(f.Processes) > 64 ||
		(f.FileCheck != nil && !f.FileCheck.Valid()) {
		return false
	}
	for i, unit := range f.Units {
		if !serviceUnit.MatchString(unit) || slices.Contains(f.Units[:i], unit) {
			return false
		}
	}
	for i, process := range f.Processes {
		if !executable.MatchString(process) || slices.Contains(f.Processes[:i], process) {
			return false
		}
	}
	return true
}

// Project returns a Linux input row or nil when the event is out of scope.
// A degraded heartbeat indicates that an approved source is not polling.
// It must not be replaced by successful receipt of unrelated events.
func (f FleetLinux) Project(e model.Event) (line []byte, degraded bool, err error) {
	bad := errors.New("unexpected Fleet observation for this Linux source")
	seq, ok := strings.CutPrefix(e.ID, f.DeviceID+":")
	n, parseErr := strconv.ParseUint(seq, 10, 64)
	if !ok || parseErr != nil || n == 0 || strconv.FormatUint(n, 10) != seq ||
		e.Workspace != f.Workspace || e.Host != f.Alias || e.Source != "authenticated-endpoint" ||
		e.Product != "bluesoc-endpoint" || attribute(e, "device_id") != f.DeviceID || attribute(e, "host_alias") != f.Alias {
		return nil, false, bad
	}
	out := map[string]string{"ts": e.TS, "kind": e.Kind}
	switch e.Kind {
	case "endpoint_health":
		if attribute(e, "os") != "linux" {
			return nil, false, bad
		}
		if len(f.Processes) > 0 && (attribute(e, "process_scope") != "single" || attribute(e, "process_visibility") != "polling") {
			degraded = true
		}
		if (len(f.Units) > 0 || f.LoginOutcomes) && attribute(e, "security_event_visibility") != "polling" {
			degraded = true
		}
		out["kind"] = "heartbeat"
	case "file_integrity_observation", "file_integrity_change", "file_integrity_error":
		if f.FileCheck == nil {
			return nil, false, nil
		}
		integrity, valid := f.FileCheck.integrity(e)
		if !valid {
			return nil, false, bad
		}
		if integrity == "" {
			return nil, false, nil
		}
		out["kind"], out["file_label"], out["integrity"] = "file_check", f.FileCheck.Label, integrity
	case "process_observed", "process_start", "process_exit":
		process := attribute(e, "name")
		if !slices.Contains(f.Processes, process) {
			return nil, false, nil
		}
		out["process"] = process
	case "service_change":
		unit := attribute(e, "service")
		if !slices.Contains(f.Units, unit) {
			return nil, false, nil
		}
		out["unit"] = unit
		switch attribute(e, "change") {
		case "started":
			out["kind"] = "service_start"
		case "stopped":
			out["kind"] = "service_stop"
		case "failed":
			out["kind"] = "service_failed"
		default:
			return nil, false, bad
		}
	case "login":
		if !f.LoginOutcomes || attribute(e, "service") != "sshd" {
			return nil, false, nil
		}
		switch attribute(e, "result") {
		case "success":
			out["auth"] = "success"
		case "failure":
			out["auth"] = "denied"
		default:
			return nil, false, bad
		}
	default:
		return nil, false, nil
	}
	// Preserve stable retry identity without copying any device fields.
	digest := sha256.Sum256([]byte(e.ID))
	out["id"] = "fleet-" + hex.EncodeToString(digest[:])
	line, err = json.Marshal(out)
	return line, degraded, err
}
