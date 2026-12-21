// Package readers converts supported offline exports into Lite JSON lines.
// Conversion is atomic. The caller supplies the workspace and source to ingest.Read.
package readers

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"bluesoc/internal/ingest"
)

const maxSize = 16 << 20

type record = map[string]any

// Keep input values and unknown key names out of import errors. Use the
// exporter's field name so the operator can fix a missing or malformed row.
type fieldCheck struct {
	name  string
	valid bool
}

func checkFields(fields ...fieldCheck) error {
	for _, f := range fields {
		if !f.valid {
			return fmt.Errorf("missing or invalid field %s", f.name)
		}
	}
	return nil
}

func Convert(format, data string) (string, error) {
	var reader profile
	for _, p := range profiles {
		if p.ID == format {
			reader = p
			break
		}
	}
	if reader.parse == nil || len(reader.Permissions) != 1 || reader.Permissions[0] != ReadInput {
		return "", errors.New("unsupported local reader")
	}
	if data == "" || len(data) > maxSize {
		return "", errors.New("expected a non-empty export up to 16 MiB")
	}
	var out strings.Builder
	lines := bufio.NewScanner(strings.NewReader(data))
	lines.Buffer(make([]byte, 4096), ingest.MaxRowBytes+2)
	n := 0
	for lines.Scan() {
		n++
		raw := lines.Text()
		if n > 10000 {
			return "", errors.New("export exceeds 10,000 rows")
		}
		if !utf8.ValidString(raw) || len(raw) > ingest.MaxRowBytes {
			return "", fmt.Errorf("line %d: expected UTF-8 up to 256 KiB", n)
		}
		if format != "auth" {
			// encoding/json binds struct fields case-insensitively. Inspect keys
			// before decoding so duplicate or case-ambiguous values cannot win.
			d := json.NewDecoder(strings.NewReader(raw))
			d.UseNumber()
			if err := uniqueKeys(d, 0); err != nil {
				return "", fmt.Errorf("%s line %d: expected JSON with unique keys and depth at most 32", format, n)
			}
		}
		e, err := reader.parse(raw)
		if err != nil {
			return "", fmt.Errorf("%s line %d: %w", format, n, err)
		}
		e["reader"] = format + "/" + strconv.Itoa(reader.Version)
		e["original"] = raw
		e["original_sha256"] = fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))
		b, err := json.Marshal(e)
		if err != nil || len(b) > ingest.MaxRowBytes {
			return "", fmt.Errorf("line %d: converted row exceeds 256 KiB", n)
		}
		if out.Len()+len(b)+1 > maxSize {
			return "", errors.New("converted export exceeds 16 MiB")
		}
		out.Write(b)
		out.WriteByte('\n')
	}
	if lines.Err() != nil {
		return "", fmt.Errorf("line %d: exceeds 256 KiB", n+1)
	}
	return out.String(), nil
}

// Reject missing zones, out-of-range offsets and sub-nanosecond input before
// time.Parse can normalize or truncate the supplied values.
var stamp = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)

func validTime(s string) bool {
	t, err := time.Parse(time.RFC3339Nano, s)
	return err == nil && stamp.MatchString(s) && t.UTC().Year() >= 0 && t.UTC().Year() <= 9999
}

func expandZone(s string) string {
	if compactZone.MatchString(s) {
		i := len(s) - 2
		return s[:i] + ":" + s[i:]
	}
	return s
}

var ssh = regexp.MustCompile(`^(\S+) ([A-Za-z0-9._-]{1,255}) sshd(?:-session)?\[([1-9][0-9]{0,8})\]: (Accepted|Failed) (password|publickey) for (invalid user )?([^[:space:][:cntrl:]]{1,128}) from ([0-9a-fA-F.:]+) port ([0-9]{1,5}) ssh2(?:: [^[:cntrl:]]+)?$`)

func auth(raw string) (record, error) {
	m := ssh.FindStringSubmatch(raw)
	if m == nil || !validTime(m[1]) || !validField(m[7]) || (m[4] == "Accepted" && m[6] != "") {
		return nil, errors.New("expected RFC3339 time, host and an sshd Accepted or Failed login")
	}
	ip, err := netip.ParseAddr(m[8])
	port, _ := strconv.Atoi(m[9])
	if err != nil || port < 1 || port > 65535 {
		return nil, errors.New("invalid peer address or port")
	}
	result := "failure"
	if m[4] == "Accepted" {
		result = "success"
	}
	pid, _ := strconv.Atoi(m[3])
	return record{
		"id": fmt.Sprintf("auth-%x", sha256.Sum256([]byte(raw))),
		"ts": m[1], "host": m[2], "product": "linux", "user": m[7], "kind": "login",
		"result": result, "method": m[5], "invalid_user": m[6] != "", "sshd_pid": pid,
		"src_ip": ip.String(), "src_port": port,
	}, nil
}
