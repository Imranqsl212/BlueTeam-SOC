package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"
	"unicode/utf8"

	"bluesoc/internal/privatefs"
)

type queueReport struct {
	Bytes        int     `json:"spool_bytes"`
	Limit        int     `json:"spool_cap_bytes"`
	Records      int     `json:"spool_records"`
	Pending      int     `json:"pending_records"`
	PendingBytes int     `json:"pending_bytes"`
	Ack          uint64  `json:"acknowledged_through"`
	Oldest       *string `json:"oldest_pending_at"`
	Pressure     string  `json:"pressure"`
	Approximate  bool    `json:"approximate"`
	Paused       bool    `json:"paused"`
	Reserved     uint64  `json:"reserved_through"`
	Unpublished  uint64  `json:"unpublished_sequences"`
}

func reportQueue(args []string, output io.Writer) error {
	f := flag.NewFlagSet("queue", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	dir := f.String("state", "", "private agent directory")
	if err := f.Parse(args); err != nil || f.NArg() != 0 || *dir == "" {
		return errors.New("use queue -state DIR")
	}
	report, err := inspectQueue(filepath.Clean(*dir))
	if err != nil {
		return err
	}
	if json.NewEncoder(output).Encode(report) != nil {
		return errors.New("could not write queue report")
	}
	return nil
}

func queueCounter(state, name string) (uint64, error) {
	b, err := privatefs.ReadFile(filepath.Join(state, name), 32)
	if name == "ack" && os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, errors.New("cannot read the private " + name + " counter")
	}
	n, err := strconv.ParseUint(string(bytes.TrimSuffix(b, []byte("\n"))), 10, 64)
	if err != nil || string(b) != strconv.FormatUint(n, 10)+"\n" {
		return 0, errors.New("invalid " + name + " counter, expected a complete decimal line")
	}
	return n, nil
}

func inspectQueue(root string) (queueReport, error) {
	state := filepath.Join(root, "collector")
	for _, path := range []string{root, state} {
		if err := privatefs.CheckDir(path); err != nil {
			return queueReport{}, errors.New("expected private agent and collector directories owned by this account")
		}
	}
	limit, err := readQueueLimit(root)
	if err != nil {
		return queueReport{}, err
	}
	isPaused, err := paused(root)
	if err != nil {
		return queueReport{}, err
	}
	approx := privatefs.WriterBusy(filepath.Join(root, "agent.lock")) || privatefs.WriterBusy(filepath.Join(state, "collector.lock"))
	// The agent and collector replace separate files atomically. Sample the
	// receipt before the spool and the reservation after it. Retry once if
	// a counter changed during the read.
	for attempt := 0; ; attempt++ {
		ack, err := queueCounter(state, "ack")
		if err != nil {
			return queueReport{}, err
		}
		before, err := queueCounter(state, "sequence")
		if err != nil {
			return queueReport{}, err
		}
		raw, err := privatefs.ReadFile(filepath.Join(state, "spool.jsonl"), int64(limit))
		if err != nil {
			return queueReport{}, errors.New("cannot read private spool, check enrollment, ownership and the configured queue limit")
		}
		reserved, err := queueCounter(state, "sequence")
		if err != nil {
			return queueReport{}, err
		}
		after, err := queueCounter(state, "ack")
		if err != nil {
			return queueReport{}, err
		}
		if after != ack || reserved != before {
			approx = true
			if attempt == 0 {
				continue
			}
		}
		report, err := scanQueue(raw, ack, reserved, nil)
		report.Approximate = approx
		report.Paused = isPaused
		report.Limit = limit
		report.Pressure = queuePressure(report.PendingBytes, limit)
		return report, err
	}
}

// An ambiguous counter must not hide waiting records. Only decode the
// metadata needed for the report. Never quote a row or a decoder error.
type queueNumber struct {
	value uint64
	seen  bool
}

func (q *queueNumber) UnmarshalJSON(raw []byte) error {
	n, err := strconv.ParseUint(string(raw), 10, 64)
	if err != nil || q.seen {
		return errors.New("invalid or repeated queue field")
	}
	q.value, q.seen = n, true
	return nil
}

// Inspection and delivery must agree on which records are still pending.
// The callback can stage batches, but delivery must wait for the entire
// snapshot (including the receipt boundary) to pass validation.
func scanQueue(raw []byte, ack, reserved uint64, onPending func([]byte, uint64)) (queueReport, error) {
	r := queueReport{Bytes: len(raw), Ack: ack, Reserved: reserved}
	if bytes.Contains(raw, []byte{'\r'}) {
		return queueReport{}, errors.New("invalid spool line ending, expected LF records")
	}
	if ack > reserved {
		return queueReport{}, errors.New("invalid ack counter, exceeds the reserved sequence")
	}
	if len(raw) == 0 && ack < reserved {
		return queueReport{}, errors.New("empty spool with unacknowledged reserved sequences")
	}
	var last uint64
	var oldest uint64
	ackValid := len(raw) == 0
	for len(raw) > 0 {
		row, rest, complete := bytes.Cut(raw, []byte("\n"))
		if !complete {
			return queueReport{}, errors.New("incomplete spool record, expected a final newline")
		}
		var item struct {
			Sequence queueNumber `json:"sequence"`
			Observed queueNumber `json:"observed_unix_ms"`
		}
		if len(row) > 256<<10 || !utf8.Valid(row) || json.Unmarshal(row, &item) != nil {
			return queueReport{}, errors.New("invalid or oversized JSON spool record")
		}
		seq, observed := item.Sequence.value, item.Observed.value
		if seq <= last || seq > reserved {
			return queueReport{}, errors.New("invalid spool sequence, expected increasing reserved numbers")
		}
		if !item.Observed.seen || observed > 253402300799999 {
			return queueReport{}, errors.New("invalid or missing spool observation time")
		}
		// Acknowledged rows may remain until the next sample. Crash recovery
		// can skip reserved numbers. Count actual rows, never sequence gaps.
		if seq == ack || last == 0 && ack < seq {
			ackValid = true
		}
		if seq > ack {
			if onPending != nil {
				onPending(row, seq)
			}
			if r.Pending == 0 || observed < oldest {
				oldest = observed
			}
			r.Pending++
			r.PendingBytes += len(row) + 1
		}
		r.Records++
		last, raw = seq, rest
	}
	if !ackValid {
		return queueReport{}, errors.New("ack counter does not match the retained spool")
	}
	if r.Pending > 0 {
		at := time.UnixMilli(int64(oldest)).UTC().Format("2006-01-02T15:04:05.000Z")
		r.Oldest = &at
	}
	// Reservations precede publication. A gap may reflect a crash or an
	// in-flight append, so it is not evidence that an event was lost.
	r.Unpublished = reserved - ack - uint64(r.Pending)
	return r, nil
}

// Only the unacknowledged suffix consumes non-reclaimable capacity.
// A large individual sample may pause collection below these thresholds.
func queuePressure(pendingBytes, limit int) string {
	switch {
	case pendingBytes >= limit:
		return "full"
	case int64(pendingBytes)*100 >= int64(limit)*90:
		return "high"
	case int64(pendingBytes)*100 >= int64(limit)*75:
		return "elevated"
	}
	return "normal"
}
