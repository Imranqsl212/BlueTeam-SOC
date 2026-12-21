//go:build darwin || linux || windows

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"bluesoc/internal/privatefs"
)

const maxRows = 256
const maxBytes = 128 << 10

type record struct {
	ID      string `json:"id,omitempty"`
	TS      string `json:"ts"`
	Kind    string `json:"kind"`
	Product string `json:"product"`
	Host    string `json:"host"`
	metrics
}

type report struct {
	Records   int    `json:"records"`
	Limit     int    `json:"limit"`
	Last      string `json:"last_queued_utc,omitempty"`
	Appended  bool   `json:"appended"`
	Duplicate bool   `json:"duplicate"`
}

func line(alias string, at time.Time, m metrics) ([]byte, error) {
	if !aliasPattern.MatchString(alias) || at.IsZero() || (m.OS != "darwin" && m.OS != "linux" && m.OS != "windows") || m.Arch == "" || len(m.Arch) > 32 || m.CPUs < 1 || m.Goroutines < 1 {
		return nil, errors.New("invalid runtime sample")
	}
	r := record{TS: at.UTC().Format(time.RFC3339Nano), Kind: "collector_health", Product: "soc-observe", Host: alias, metrics: m}
	raw, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	r.ID = fmt.Sprintf("observe-%x", sha256.Sum256(raw))
	raw, err = json.Marshal(r)
	return append(raw, '\n'), err
}

// Keep the queue canonical. Reject malformed or unrelated content rather
// than treating it as a new queue or discarding a partial last line.
func readQueue(path string) ([]byte, report, error) {
	info := report{Limit: maxRows}
	// On Unix, reject special files by metadata before attempting an open.
	// ReadFile checks the actual handle again to cover concurrent replacement.
	err := privatefs.CheckFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, info, nil
	}
	if err != nil {
		return nil, info, err
	}
	data, err := privatefs.ReadFile(path, maxBytes)
	if err != nil {
		return nil, info, err
	}
	for rest := data; len(rest) > 0; {
		row, tail, ok := bytes.Cut(rest, []byte{'\n'})
		var r record
		if !ok || json.Unmarshal(row, &r) != nil || info.Records >= maxRows {
			return nil, info, errors.New("invalid or oversized queue")
		}
		ts, err := time.Parse(time.RFC3339Nano, r.TS)
		if err != nil {
			return nil, info, errors.New("invalid queue timestamp")
		}
		wanted, err := line(r.Host, ts, r.metrics)
		if err != nil || !bytes.Equal(wanted, rest[:len(row)+1]) {
			return nil, info, errors.New("unexpected or changed queue record")
		}
		info.Records++
		info.Last = r.TS
		rest = tail
	}
	return data, info, nil
}

func enqueue(path, alias string, observe func() (time.Time, metrics)) (report, error) {
	// Hold a nonblocking lock on a separate file because publication swaps
	// the JSONL file. Process termination releases the lock automatically.
	lock, err := lockQueue(path)
	if err != nil {
		return report{}, fmt.Errorf("cannot lock queue: %w", err)
	}
	defer lock.Close()
	data, info, err := readQueue(path)
	if err != nil {
		return info, err
	}
	at, m := observe()
	row, err := line(alias, at, m)
	if err != nil {
		return info, err
	}
	if bytes.Contains(data, row) {
		info.Duplicate = true
		return info, nil
	}
	if info.Records >= maxRows || len(data)+len(row) > maxBytes {
		return info, errors.New("queue full, import it and choose a new queue path")
	}
	if err = publishQueue(path, append(data, row...)); err != nil {
		return info, err
	}
	info.Appended = true
	info.Records++
	info.Last = at.UTC().Format(time.RFC3339Nano)
	return info, nil
}
