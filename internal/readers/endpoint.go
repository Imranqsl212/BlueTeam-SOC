package readers

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	endpointMaxUnixMS   uint64 = 253402300799999
	endpointMaxFileSize uint64 = 16 << 20
)

var (
	endpointDevice       = regexp.MustCompile(`^[0-9a-f]{32}$`)
	endpointAlias        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)
	endpointDigest       = regexp.MustCompile(`^[0-9a-f]{64}$`)
	endpointUnit         = regexp.MustCompile(`^[A-Za-z0-9@._:-]+\.service$`)
	endpointPackageField = regexp.MustCompile(`^[A-Za-z0-9.+:~_-]+$`)
)

// endpoint converts one registered schema-1 spool record. Workspace and
// source remain server-owned import settings and are never accepted here.
func endpoint(raw string) (record, error) {
	return readEndpoint(raw, endpointMaxFileSize)
}

// ValidateWindowsFileRecord applies the Windows limit only when the caller
// has a verified platform. A schema-1 file row carries no OS of its own.
func ValidateWindowsFileRecord(row json.RawMessage) error {
	const maxWindowsFileSize = 2 << 20
	e, err := readEndpoint(string(row), maxWindowsFileSize)
	if err != nil {
		return err
	}
	switch e["kind"] {
	case "file_integrity_observation", "file_integrity_change", "file_integrity_error":
		return nil
	default:
		return errors.New("expected a Windows file integrity record")
	}
}

func readEndpoint(raw string, maxFileSize uint64) (record, error) {
	keys := json.NewDecoder(strings.NewReader(raw))
	keys.UseNumber()
	if err := uniqueKeys(keys, 0); err != nil {
		return nil, errors.New("expected one endpoint object with unique keys")
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	fields := map[string]any{}
	if err := decoder.Decode(&fields); err != nil {
		return nil, errors.New("expected one endpoint JSON object")
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("expected exactly one endpoint JSON object")
	}
	evidence := make(record, len(fields)+6)
	for key, value := range fields {
		evidence[key] = value
	}

	schema, err := endpointUint(fields, "schema", false, 1)
	if err != nil || schema != 1 {
		return nil, errors.New("schema must be canonical integer 1")
	}
	sequence, err := endpointUint(fields, "sequence", true, math.MaxUint64)
	if err != nil {
		return nil, err
	}
	observed, err := endpointUint(fields, "observed_unix_ms", false, endpointMaxUnixMS)
	if err != nil {
		return nil, err
	}
	deviceID, err := endpointString(fields, "device_id", false, 32)
	if err != nil || !endpointDevice.MatchString(deviceID) {
		return nil, errors.New("device_id must be 32 lowercase hexadecimal characters")
	}
	host, err := endpointString(fields, "host_alias", false, 63)
	if err != nil || !endpointAlias.MatchString(host) {
		return nil, errors.New("host_alias must be a canonical endpoint alias")
	}
	kind, err := endpointString(fields, "kind", false, 64)
	if err != nil {
		return nil, err
	}

	var processID, parentID string
	switch kind {
	case "connection_test":
	case "network_connection", "login", "service_change", "security_event", "software_inventory":
		err = endpointActivity(kind, fields)
	case "endpoint_registration":
		err = endpointRegistration(fields)
	case "endpoint_health":
		err = endpointHealth(fields)
	case "process_observed", "process_start", "process_exit":
		processID, parentID, err = endpointProcess(fields, deviceID)
	case "file_integrity_observation", "file_integrity_change":
		err = endpointFile(fields, maxFileSize)
	case "file_integrity_error":
		err = endpointFileError(fields)
	default:
		return nil, errors.New("unsupported endpoint schema-1 kind")
	}
	if err != nil {
		return nil, err
	}
	if len(fields) != 0 {
		return nil, errors.New("endpoint record contains unsupported or client-owned fields")
	}

	timestamp := time.UnixMilli(int64(observed)).UTC().Format("2006-01-02T15:04:05.000Z")
	evidence["id"] = deviceID + ":" + strconv.FormatUint(sequence, 10)
	evidence["ts"] = timestamp
	evidence["observed"] = timestamp
	evidence["host"] = host
	evidence["product"] = "bluesoc-endpoint"
	evidence["kind"] = kind
	if processID != "" {
		evidence["proc"] = processID
		evidence["parent"] = parentID
	}
	return evidence, nil
}

func endpointRegistration(fields map[string]any) error {
	for _, item := range []struct {
		name string
		max  int
	}{
		{"os", 64}, {"arch", 64}, {"collector_version", 128},
	} {
		if _, err := endpointString(fields, item.name, false, item.max); err != nil {
			return err
		}
	}
	return nil
}

func endpointHealth(fields map[string]any) error {
	os := fields["os"]
	if err := endpointRegistration(fields); err != nil {
		return err
	}
	logicalCPUs, err := endpointUint(fields, "logical_cpus", true, 1<<20)
	if err != nil || logicalCPUs == 0 {
		return errors.New("logical_cpus must be a positive canonical integer")
	}
	for _, name := range []string{
		"collector_uptime_ms", "collector_cpu_user_ms", "collector_cpu_system_ms", "collector_max_rss_bytes",
	} {
		if _, err := endpointUint(fields, name, false, math.MaxUint64); err != nil {
			return err
		}
	}
	processCount, err := endpointUint(fields, "process_count", false, 4096)
	if err != nil {
		return err
	}
	resourceVisibility, err := endpointString(fields, "collector_resource_visibility", false, 32)
	if err != nil || (resourceVisibility != "available" && resourceVisibility != "unavailable") {
		return errors.New("collector_resource_visibility is unsupported")
	}
	processVisibility, err := endpointString(fields, "process_visibility", false, 64)
	if err != nil || !oneOf(processVisibility, "polling", "polling_permission_limited", "unsupported", "error", "disabled") {
		return errors.New("process_visibility is unsupported")
	}
	processError, err := endpointNullableString(fields, "process_error", 2048)
	if err != nil {
		return err
	}
	if (processVisibility == "error") != (processError != nil) {
		return errors.New("process_error must agree with process_visibility")
	}
	if oneOf(processVisibility, "disabled", "unsupported") && processCount != 0 {
		return errors.New("a disabled or unsupported process source cannot report a process inventory")
	}
	// Pre-profile schema 1 rows have exactly the two unsupported flags.
	// Unknown fields (including partial upgrades) remain rejected by endpoint.
	if _, ok := fields["collection_profile"]; !ok {
		if fields["network_visibility"] != "unsupported" || fields["security_event_visibility"] != "unsupported" || processVisibility == "disabled" {
			return errors.New("extended health requires a collection profile")
		}
		delete(fields, "network_visibility")
		delete(fields, "security_event_visibility")
		return nil
	}
	profile, err := endpointString(fields, "collection_profile", false, 16)
	if err != nil || !oneOf(profile, "minimal", "standard", "advanced", "custom") {
		return errors.New("invalid collection profile")
	}
	scope, err := endpointString(fields, "process_scope", false, 8)
	if err != nil || !oneOf(scope, "none", "tree", "single", "all") || (scope == "tree" && os != "linux") {
		return errors.New("invalid process scope for this platform")
	}
	if scope == "single" && ((os != "linux" && os != "macos" && os != "windows") || processCount > 1) {
		return errors.New("single PID scope supports at most one process on Linux, macOS or Windows")
	}
	if os == "windows" && scope == "all" {
		return errors.New("Windows supports a single authorized PID or health only")
	}
	if (scope == "none") != (processVisibility == "disabled") {
		return errors.New("process visibility does not agree with the selected scope")
	}
	metrics, err := endpointString(fields, "metrics_visibility", false, 16)
	if err != nil || !oneOf(metrics, "available", "partial", "unavailable", "disabled") {
		return errors.New("invalid system metrics visibility")
	}
	if profile == "minimal" && (scope != "none" || metrics != "disabled") {
		return errors.New("minimal excludes process inventory and system metrics")
	}
	if os == "windows" && profile == "custom" && metrics != "disabled" {
		return errors.New("Windows custom excludes system metrics")
	}
	if oneOf(profile, "standard", "advanced") && (scope == "none" || metrics == "disabled") {
		return errors.New("the selected profile requires process scope and system metrics status")
	}
	for _, name := range []string{"network_visibility", "security_event_visibility", "software_visibility"} {
		value, err := endpointString(fields, name, false, 32)
		if err != nil || !oneOf(value, "unsupported", "disabled", "polling", "error") {
			return fmt.Errorf("%s is unsupported", name)
		}
		if oneOf(value, "polling", "error") && (oneOf(profile, "minimal", "standard") || os == "windows" || (name == "network_visibility" && os != "linux")) {
			return fmt.Errorf("%s exceeds the selected profile or platform", name)
		}
	}
	return endpointMetrics(fields, metrics)
}

func endpointMetrics(fields map[string]any, visibility string) error {
	counters := 0
	for _, pair := range [][2]string{
		{"cpu_total_ticks", "cpu_idle_ticks"},
		{"memory_total_bytes", "memory_available_bytes"},
		{"disk_total_bytes", "disk_available_bytes"},
	} {
		_, hasTotal := fields[pair[0]]
		_, hasValue := fields[pair[1]]
		if !hasTotal && !hasValue {
			continue
		}
		total, e := endpointUint(fields, pair[0], true, math.MaxUint64)
		available, f := endpointUint(fields, pair[1], false, math.MaxUint64)
		if e != nil || f != nil || available > total {
			return fmt.Errorf("invalid counters for %s", pair[0])
		}
		counters++
	}
	if (visibility == "available" && counters != 3) ||
		(visibility == "partial" && (counters == 0 || counters == 3)) ||
		(oneOf(visibility, "disabled", "unavailable") && counters != 0) {
		return errors.New("system metric counters disagree with visibility")
	}
	return nil
}

func endpointActivity(kind string, fields map[string]any) error {
	valid := func(k string, choices ...string) bool {
		value, err := endpointString(fields, k, false, 256)
		return err == nil && oneOf(value, choices...)
	}
	token := func(k string, pattern *regexp.Regexp) bool {
		value, err := endpointString(fields, k, false, 256)
		return err == nil && pattern.MatchString(value)
	}
	ip := func(k string) bool {
		value, err := endpointString(fields, k, false, 64)
		addr, e := netip.ParseAddr(value)
		return err == nil && e == nil && addr.Zone() == ""
	}
	switch kind {
	case "network_connection":
		_, e := endpointUint(fields, "src_port", true, 65535)
		_, f := endpointUint(fields, "dst_port", true, 65535)
		if e == nil && f == nil && ip("src_ip") && ip("dst_ip") && valid("protocol", "tcp") && valid("change", "observed", "opened", "closed") {
			return nil
		}
	case "login":
		if valid("service", "sshd") && valid("result", "success", "failure") && ip("src_ip") {
			return nil
		}
	case "service_change":
		if token("service", endpointUnit) && valid("change", "started", "stopped", "failed") {
			return nil
		}
	case "security_event":
		if valid("action", "apparmor_denied", "selinux_denied", "audit_config_changed") {
			return nil
		}
	case "software_inventory":
		if token("package", endpointPackageField) && token("version", endpointPackageField) && token("architecture", endpointPackageField) && valid("change", "observed", "installed", "updated", "removed") {
			return nil
		}
	}
	return fmt.Errorf("invalid fields for %s", kind)
}

func endpointProcess(fields map[string]any, deviceID string) (string, string, error) {
	processID, err := endpointString(fields, "proc", false, 128)
	if err != nil {
		return "", "", err
	}
	parentID, err := endpointString(fields, "parent", true, 128)
	if err != nil {
		return "", "", err
	}
	pid, err := endpointUint(fields, "pid", true, math.MaxUint32)
	if err != nil {
		return "", "", err
	}
	ppid, err := endpointUint(fields, "ppid", false, math.MaxUint32)
	if err != nil {
		return "", "", err
	}
	start, err := endpointUint(fields, "process_start_marker", true, math.MaxUint64)
	if err != nil {
		return "", "", err
	}
	clock, err := endpointString(fields, "process_start_clock", false, 32)
	if err != nil || (clock != "unix_us" && clock != "boot_ticks") {
		return "", "", errors.New("process_start_clock must be unix_us or boot_ticks")
	}
	if _, err := endpointString(fields, "name", false, 512); err != nil {
		return "", "", err
	}
	expected := endpointProcessIdentity(deviceID, pid, start)
	if processID != expected {
		return "", "", errors.New("proc does not match explicit device, pid, and start marker")
	}
	if parentID != "" {
		parentPID, _, ok := parseEndpointProcessIdentity(parentID, deviceID)
		if !ok || parentPID != ppid || ppid == 0 {
			return "", "", errors.New("parent does not match the explicit device and ppid")
		}
	}
	return processID, parentID, nil
}

func endpointFile(fields map[string]any, maxFileSize uint64) error {
	if _, err := endpointString(fields, "path", false, 4096); err != nil {
		return err
	}
	if _, err := endpointUint(fields, "bytes", false, maxFileSize); err != nil {
		return err
	}
	if _, err := endpointUint(fields, "modified_unix_ms", false, endpointMaxUnixMS); err != nil {
		return err
	}
	digest, err := endpointString(fields, "sha256", false, 64)
	if err != nil || !endpointDigest.MatchString(digest) {
		return errors.New("sha256 must be 64 lowercase hexadecimal characters")
	}
	return nil
}

func endpointFileError(fields map[string]any) error {
	if _, err := endpointString(fields, "path", false, 4096); err != nil {
		return err
	}
	_, err := endpointString(fields, "error", false, 2048)
	return err
}

func endpointUint(fields map[string]any, name string, positive bool, maximum uint64) (uint64, error) {
	raw, ok := fields[name]
	if !ok {
		return 0, fmt.Errorf("%s is required", name)
	}
	delete(fields, name)
	number, ok := raw.(json.Number)
	if !ok {
		return 0, fmt.Errorf("%s must be a canonical unsigned integer", name)
	}
	text := number.String()
	if text == "" || (len(text) > 1 && text[0] == '0') {
		return 0, fmt.Errorf("%s must be a canonical unsigned integer", name)
	}
	for _, character := range text {
		if character < '0' || character > '9' {
			return 0, fmt.Errorf("%s must be a canonical unsigned integer", name)
		}
	}
	value, err := strconv.ParseUint(text, 10, 64)
	if err != nil || value > maximum || (positive && value == 0) {
		return 0, fmt.Errorf("%s is outside its supported range", name)
	}
	return value, nil
}

func endpointString(fields map[string]any, name string, allowEmpty bool, maximum int) (string, error) {
	raw, ok := fields[name]
	if !ok {
		return "", fmt.Errorf("%s is required", name)
	}
	delete(fields, name)
	value, ok := raw.(string)
	if !ok || len(value) > maximum || !utf8.ValidString(value) {
		return "", fmt.Errorf("%s must be a bounded UTF-8 string", name)
	}
	if value == "" && allowEmpty {
		return value, nil
	}
	if strings.TrimSpace(value) == "" || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return "", fmt.Errorf("%s must contain visible text without control characters", name)
	}
	return value, nil
}

func endpointNullableString(fields map[string]any, name string, maximum int) (*string, error) {
	raw, ok := fields[name]
	if !ok {
		return nil, fmt.Errorf("%s is required", name)
	}
	if raw == nil {
		delete(fields, name)
		return nil, nil
	}
	value, err := endpointString(fields, name, false, maximum)
	if err != nil {
		return nil, err
	}
	return &value, nil
}

func endpointProcessIdentity(deviceID string, pid, start uint64) string {
	return deviceID + ":" + strconv.FormatUint(pid, 10) + ":" + strconv.FormatUint(start, 10)
}

func parseEndpointProcessIdentity(value, deviceID string) (uint64, uint64, bool) {
	prefix := deviceID + ":"
	if !strings.HasPrefix(value, prefix) {
		return 0, 0, false
	}
	parts := strings.Split(strings.TrimPrefix(value, prefix), ":")
	if len(parts) != 2 {
		return 0, 0, false
	}
	pid, errPID := canonicalEndpointUint(parts[0], true, math.MaxUint32)
	start, errStart := canonicalEndpointUint(parts[1], true, math.MaxUint64)
	return pid, start, errPID == nil && errStart == nil
}

func canonicalEndpointUint(text string, positive bool, maximum uint64) (uint64, error) {
	fields := map[string]any{"value": json.Number(text)}
	return endpointUint(fields, "value", positive, maximum)
}

func oneOf(value string, choices ...string) bool {
	for _, choice := range choices {
		if value == choice {
			return true
		}
	}
	return false
}
