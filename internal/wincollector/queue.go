// Package wincollector implements the Windows side of the private schema-1 queue.
package wincollector

import (
	"bluesoc/internal/privatefs"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type record map[string]any
type identity struct{ ID, Alias string }

var (
	validID    = regexp.MustCompile("^[0-9a-f]{32}$")
	validAlias = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$")
	errQueue   = errors.New("invalid Windows collector queue, preserve state for recovery")
	errFull    = errors.New("collector queue full, flush pending records")
)

const limit = 8 << 20

func (d identity) valid() bool           { return validID.MatchString(d.ID) && validAlias.MatchString(d.Alias) }
func (c config) path(file string) string { return filepath.Join(c.state, file) }
func platform(kind string) record {
	return record{"os": "windows", "arch": runtime.GOARCH, "collector_version": "0.2.0", "kind": kind}
}
func (c config) counter(name string) (uint64, error) {
	b, err := privatefs.ReadFile(c.path(name), 32)
	if name == "ack" && os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseUint(strings.TrimSuffix(string(b), "\n"), 10, 64)
	if err != nil || string(b) != fmt.Sprintf("%d\n", n) {
		return 0, errQueue
	}
	return n, nil
}

func (c config) append(rows []record, at time.Time) error {
	seq, err := c.counter("sequence")
	if err != nil {
		return err
	}
	spool, err := privatefs.ReadFile(c.path("spool.jsonl"), int64(c.maxBytes))
	if err != nil {
		return err
	}
	ack, err := c.counter("ack")
	if err != nil || ack > seq || len(spool) == 0 && ack != seq {
		return errQueue
	}
	var last uint64
	pending := spool
	for len(spool) > 0 {
		line, rest, ok := bytes.Cut(spool, []byte{'\n'})
		var entry struct {
			Sequence uint64
			ID       string `json:"device_id"`
		}
		if !ok || len(line) > 256<<10 || json.Unmarshal(line, &entry) != nil || entry.ID != c.ID || entry.Sequence <= last || entry.Sequence > seq {
			return errQueue
		}
		if last != 0 && last < ack && ack < entry.Sequence {
			return errQueue
		}
		last = entry.Sequence
		if last <= ack {
			pending = rest
		}
		spool = rest
	}
	if last > 0 && last < ack {
		return errQueue
	}
	var data bytes.Buffer
	data.Write(pending)
	for _, r := range rows {
		seq++
		if seq == 0 {
			return errQueue
		}
		r["sequence"], r["schema"], r["observed_unix_ms"] = seq, 1, at.UnixMilli()
		r["device_id"], r["host_alias"] = c.ID, c.Alias
		b, err := json.Marshal(r)
		if err != nil || len(b) > 256<<10 {
			return errQueue
		}
		data.Write(b)
		data.WriteByte('\n')
	}
	if data.Len()-len(pending) > c.maxBytes {
		return errors.New("one sample exceeds the configured queue limit. Pending records are unchanged")
	}
	if data.Len() > c.maxBytes {
		return errFull
	}
	// Reserve before the atomic replacement. A crash can skip numbers but
	// cannot reuse one already published by the transport.
	if err := privatefs.WriteFile(c.path("sequence"), []byte(fmt.Sprintf("%d\n", seq))); err != nil {
		return err
	}
	return privatefs.WriteFile(c.path("spool.jsonl"), data.Bytes())
}
func (c config) initialize() error {
	for _, file := range []string{"identity", "sequence", "ack", "spool.jsonl"} {
		if _, err := os.Lstat(c.path(file)); !os.IsNotExist(err) {
			return errors.New("collector state exists")
		}
	}
	raw, _ := json.Marshal(c.identity)
	for _, x := range []struct {
		name string
		b    []byte
	}{{"identity", raw}, {"sequence", []byte("0\n")}, {"spool.jsonl", nil}} {
		if err := privatefs.WriteFile(c.path(x.name), x.b); err != nil {
			return err
		}
	}
	return c.append([]record{platform("endpoint_registration")}, time.Now())
}
