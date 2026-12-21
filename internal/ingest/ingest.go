// Package ingest reads the Lite JSONL format. The caller owns the transaction,
// the raw evidence store and deduplication by (workspace, source, ID).
package ingest

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"bluesoc/internal/model"
)

const (
	MaxRowBytes = 256 << 10
	MaxIssues   = 100
)

type Settings struct {
	Workspace, Source, Host, Product, User string
	LineOffset                             int // Physical lines consumed before the current file page.
}

type Summary struct {
	Accepted   int     `json:"accepted"`
	Duplicates int     `json:"duplicates"`
	Conflicts  int     `json:"conflicts"`
	Invalid    int     `json:"invalid"`
	Issues     []Issue `json:"issues"`
}

type Issue struct {
	Line    int    `json:"line"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

func (s *Summary) issue(line int, kind, message string) {
	if len(s.Issues) < MaxIssues {
		s.Issues = append(s.Issues, Issue{line, kind, message})
	}
}

// Read processes rows in arrival order. The callback must keep the original
// bytes unchanged on conflicts. Invalid lines count toward the summary. I/O
// or callback errors stop the import so callers can roll back the transaction.
func Read(r io.Reader, s Settings, now time.Time, put func(model.Event, []byte) (string, error)) (Summary, error) {
	out := Summary{Issues: []Issue{}}
	if !validID(s.Workspace) || !validID(s.Source) {
		return out, errors.New("ingest requires a workspace and source")
	}
	reader := bufio.NewReaderSize(r, MaxRowBytes+2)
	stamp := now.UTC().Format(time.RFC3339Nano)
	for line := 1 + s.LineOffset; ; line++ {
		raw, err := reader.ReadSlice('\n')
		oversized := err == bufio.ErrBufferFull
		for err == bufio.ErrBufferFull {
			// Discard the rest of this physical record using bounded memory.
			_, err = reader.ReadSlice('\n')
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return out, fmt.Errorf("read line %d: %w", line, err)
		}
		if len(raw) == 0 && err == io.EOF {
			return out, nil
		}
		if err == nil {
			raw = bytes.TrimSuffix(raw, []byte("\r\n"))
			raw = bytes.TrimSuffix(raw, []byte("\n"))
		}
		if oversized || len(raw) > MaxRowBytes {
			out.Invalid++
			out.issue(line, "invalid", "row exceeds 256 KiB")
			continue
		}
		e, err := normalize(raw, s, stamp, line)
		if err != nil {
			out.Invalid++
			out.issue(line, "invalid", err.Error())
			continue
		}
		result, err := put(e, bytes.Clone(raw))
		if err != nil {
			return out, fmt.Errorf("store line %d: %w", line, err)
		}
		switch result {
		case "accepted":
			out.Accepted++
		case "duplicate":
			out.Duplicates++
		case "conflict":
			out.Conflicts++
			out.issue(line, "conflict", "event ID already exists with different bytes, original retained")
		default:
			return out, fmt.Errorf("unknown store result at line %d", line)
		}
	}
}

// Go's time parser otherwise accepts a comma, an hour without zero padding,
// offsets outside RFC3339, and silently truncates fractions past nanoseconds.
var timestamp = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)

func utc(s string) (string, error) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || !timestamp.MatchString(s) || t.UTC().Year() < 0 || t.UTC().Year() > 9999 {
		return "", errors.New("expected an RFC3339 timestamp with timezone and up to 9 fractional digits")
	}
	return t.UTC().Format(time.RFC3339Nano), nil
}

func validID(s string) bool {
	return len(s) <= 512 && utf8.ValidString(s) && strings.TrimSpace(s) != "" && strings.IndexFunc(s, unicode.IsControl) < 0
}

func normalize(raw []byte, s Settings, stamp string, line int) (model.Event, error) {
	var e model.Event
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return e, errors.New("expected one UTF-8 JSON object")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	value, err := readValue(d, 0)
	if err != nil {
		return e, err
	}
	attrs, ok := value.(map[string]any)
	if !ok {
		return e, errors.New("expected an object")
	}
	digest := sha256.Sum256(raw)
	e.Hash = hex.EncodeToString(digest[:])
	e.ID = "sha256-" + e.Hash
	e.Workspace, e.Source = s.Workspace, s.Source
	e.Host, e.Product, e.User = s.Host, s.Product, s.User
	e.Schema = 1
	e.Locator = "line:" + strconv.Itoa(line)
	e.Ingested, e.Observed = stamp, stamp
	for _, f := range []struct {
		name     string
		dst      *string
		optional bool
	}{
		{"workspace", &e.Workspace, false}, {"source", &e.Source, false},
		{"id", &e.ID, false}, {"host", &e.Host, false}, {"product", &e.Product, true},
		{"user", &e.User, true}, {"proc", &e.Proc, true}, {"parent", &e.Parent, true},
		{"kind", &e.Kind, false}, {"ts", &e.OriginalTS, false}, {"observed", &e.Observed, false},
	} {
		if v, present := attrs[f.name]; present {
			str, isString := v.(string)
			if !isString && !(f.optional && v == nil) {
				return e, fmt.Errorf("%s must be a string", f.name)
			}
			*f.dst = str
			delete(attrs, f.name)
		}
		if !(f.optional && *f.dst == "") && !validID(*f.dst) {
			return e, fmt.Errorf("%s must be a non-empty string of at most 512 bytes without control characters", f.name)
		}
	}
	if e.Workspace != s.Workspace || e.Source != s.Source {
		return e, errors.New("workspace and source must match import scope")
	}
	if e.ID == "." || e.ID == ".." || strings.ContainsAny(e.ID, "/\\") {
		return e, errors.New("id must be a single path segment")
	}
	if e.TS, err = utc(e.OriginalTS); err != nil {
		return e, fmt.Errorf("ts: %w", err)
	}
	if e.Observed, err = utc(e.Observed); err != nil {
		return e, fmt.Errorf("observed: %w", err)
	}
	e.Attrs = attrs
	return e, nil
}

// readValue keeps JSON numbers lossless and rejects ambiguous objects.
// The decoder reads a single syntactically valid document checked above.
func readValue(d *json.Decoder, depth int) (any, error) {
	if depth > 32 {
		return nil, errors.New("JSON depth exceeds 32")
	}
	token, err := d.Token()
	if err != nil {
		return nil, errors.New("invalid JSON value")
	}
	switch token {
	case json.Delim('{'):
		obj := map[string]any{}
		for d.More() {
			k, err := d.Token()
			key, ok := k.(string)
			if err != nil || !ok {
				return nil, errors.New("invalid object key")
			}
			if _, exists := obj[key]; exists {
				return nil, errors.New("duplicate object key")
			}
			item, err := readValue(d, depth+1)
			if err != nil {
				return nil, err
			}
			obj[key] = item
		}
		_, err = d.Token()
		return obj, err
	case json.Delim('['):
		list := []any{}
		for d.More() {
			item, err := readValue(d, depth+1)
			if err != nil {
				return nil, err
			}
			list = append(list, item)
		}
		_, err = d.Token()
		return list, err
	default:
		return token, nil
	}
}
