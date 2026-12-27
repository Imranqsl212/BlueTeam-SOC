// Package serviceinput maps operator-bound, structured service records to
// minimized JSONL for ingest.Read. The original row must stay at the source.
package serviceinput

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"bluesoc/internal/serviceid"
)

const (
	// MaxRowBytes limits work on one untrusted record before decoding.
	MaxRowBytes = 64 << 10
	Product     = "bluesoc-service"
)

// Binding comes from the authorized source registry. The service ID is the
// logical host for case grouping. Host names an operator-selected resource.
// Routes contains literal, reviewed templates, never complete request URIs.
type Binding struct {
	Workspace        string   `json:"workspace"`
	Service          string   `json:"service"`
	Environment      string   `json:"environment"`
	Source           string   `json:"source"`
	Host             string   `json:"host"`
	Format           string   `json:"format"`
	TrustedRequestID bool     `json:"trusted_request_id"`
	Routes           []string `json:"routes"`
	// Only the verified, enrolled Fleet projection can supply this label.
	FileLabel string `json:"-"`
}

var (
	name        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	template    = regexp.MustCompile(`^/[A-Za-z0-9_./:{}-]{0,95}$`)
	stamp       = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)
	clock       = regexp.MustCompile(`^[0-9]{1,12}\.[0-9]{3}$`)
	identifier  = regexp.MustCompile(`^[0-9a-f]{32}$`)
	executable  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.+-]{0,63}$`)
	serviceUnit = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}\.service$`)
)

// ValidRoute checks an operator-supplied route template of up to 96 ASCII
// characters. The caller must still match observations to its allowlist.
func ValidRoute(route string) bool {
	return template.MatchString(route) && !strings.Contains(route, "//") && !strings.Contains(route, "..")
}

// Validate checks an explicit binding independently of receiving any rows.
func (b Binding) Validate() error {
	for _, s := range []string{b.Workspace, b.Service, b.Environment, b.Source, b.Host} {
		if !name.MatchString(s) {
			return errors.New("expected workspace, service, environment, source and resource identifiers")
		}
	}
	if b.FileLabel != "" && (b.Format != "linux" || !serviceid.Valid(b.FileLabel)) {
		return errors.New("invalid Fleet file label")
	}
	switch b.Format {
	case "nginx", "app":
		if len(b.Routes) == 0 || len(b.Routes) > 128 {
			return errors.New("expected 1 to 128 allowed route templates")
		}
	case "linux", "docker", "cloudtrail", "cloudflare":
		if b.TrustedRequestID {
			return errors.New("only HTTP sources can provide trusted request IDs")
		}
	default:
		return errors.New("expected a supported service source format")
	}
	for _, route := range b.Routes {
		if !ValidRoute(route) {
			return errors.New("expected route templates starting with a slash and without query strings")
		}
	}
	return nil
}

// Normalize returns one cleaned JSON object with no line terminator.
// Store only these bytes. Pass the authorized workspace and shared stream
// source to ingest.Read so related projections share a replay scope.
func Normalize(b Binding, row []byte) ([]byte, error) {
	if err := b.Validate(); err != nil {
		return nil, err
	}
	raw, err := readRow(row)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"host": b.Service, "product": Product, "service": b.Service,
		"environment": b.Environment, "source_id": b.Source, "resource": b.Host,
		"reader": b.Format + "/1",
	}
	var external string
	switch b.Format {
	case "docker":
		external, err = dockerRecord(b, raw, out)
	case "cloudtrail":
		external, err = cloudRecord(b, raw, out)
	case "cloudflare":
		external, err = edgeRecord(raw, out)
	default:
		external, err = serviceRecord(b, raw, out)
	}
	if err != nil {
		return nil, err
	}
	// An explicit ID identifies an event even when its contents change.
	// Otherwise hash the minimized representation. Unknown fields and JSON
	// layout must not leak into identity or create extra observations.
	if external == "" {
		projected, err := json.Marshal(out)
		if err != nil {
			return nil, err
		}
		external = string(projected)
	}
	scope, err := json.Marshal([]string{b.Workspace, b.Service, b.Environment, b.Source, external})
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(scope)
	out["id"] = serviceid.Prefix(b.Workspace, b.Service, b.Environment) + ":svc-" + hex.EncodeToString(digest[:])
	return json.Marshal(out)
}

func serviceRecord(b Binding, raw fields, out map[string]any) (string, error) {
	ts, err := timestamp(raw, b.Format)
	if err != nil {
		return "", err
	}
	out["ts"] = ts
	var id string
	if raw["id"] != nil {
		id = value(raw["id"])
		if !name.MatchString(id) {
			return "", errors.New("expected a short opaque event id")
		}
	}
	if b.Format == "linux" {
		if value(raw["kind"]) == "file_check" {
			if b.FileLabel == "" || value(raw["file_label"]) != b.FileLabel || id == "" {
				return "", errors.New("expected the approved Fleet file label and event ID")
			}
			result := value(raw["integrity"])
			if FileResultRank(result) == 0 {
				return "", errors.New("expected a Fleet file result")
			}
			out["kind"], out["file_label"], out["integrity"] = "file_check", b.FileLabel, result
			return id, nil
		}
		return id, linuxRecord(raw, out)
	}
	return id, httpRecord(b, raw, out)
}

type fields map[string]json.RawMessage

// Decode only the keys we use by exact spelling. Bound both the entire
// input and the number of top-level keys. Never include raw keys or values
// in an error that may leave the source.
func readRow(row []byte) (fields, error) {
	bad := errors.New("expected one UTF-8 JSON object up to 64 KiB with unique fields")
	if len(row) > MaxRowBytes || bytes.ContainsAny(row, "\r\n") || !utf8.Valid(row) || !json.Valid(row) {
		return nil, bad
	}
	d := json.NewDecoder(bytes.NewReader(row))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return nil, bad
	}
	seen := map[string]bool{}
	values := fields{}
	for d.More() {
		key, err := d.Token()
		k, ok := key.(string)
		if err != nil || !ok || len(seen) >= 64 || len(k) > 128 {
			return nil, bad
		}
		lower := strings.ToLower(k)
		if seen[lower] {
			return nil, bad
		}
		seen[lower] = true
		var v json.RawMessage
		if d.Decode(&v) != nil {
			return nil, bad
		}
		values[k] = v
	}
	return values, nil
}

func value(raw json.RawMessage) string {
	var s string
	if len(raw) > 1024 || json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

func timestamp(raw fields, format string) (string, error) {
	ts := value(raw["ts"])
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil || !stamp.MatchString(ts) || t.UTC().Year() < 1 || t.UTC().Year() > 9999 {
		return "", errors.New("expected ts with RFC3339 date, time and zone")
	}
	if format == "nginx" && raw["msec"] != nil {
		// $time_iso8601 fixes the zone. Optional $msec adds the fraction.
		ms := string(raw["msec"])
		if !clock.MatchString(ms) {
			return "", errors.New("expected numeric msec with three fractional digits")
		}
		seconds, fraction, _ := strings.Cut(ms, ".")
		unix, _ := strconv.ParseInt(seconds, 10, 64)
		millis, _ := strconv.Atoi(fraction)
		if unix != t.Unix() || t.Nanosecond() != 0 && t.Nanosecond() != millis*1e6 {
			return "", errors.New("msec does not agree with ts")
		}
		ts = time.Unix(unix, int64(millis)*1e6).In(t.Location()).Format(time.RFC3339Nano)
	}
	return ts, nil
}
