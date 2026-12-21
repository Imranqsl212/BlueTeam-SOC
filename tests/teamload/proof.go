package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	stdhash "hash"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/lib/pq"
)

// Never include driver text, identities or raw evidence. Zero denotes a
// workspace-level operation. Record positions are one-based.
type verificationError struct {
	category, operation, message, state string
	position                            int
}

func (e *verificationError) Error() string { return e.message }

func mismatch(category, operation string, position int, message string) error {
	return &verificationError{category: category, operation: operation, position: position, message: message}
}

func readError(source string, position int, err error) error {
	e := &verificationError{category: "read_error", operation: source, position: position,
		message: fmt.Sprintf("%s failed at position %d", source, position)}
	var pg *pq.Error
	if errors.As(err, &pg) {
		code := string(pg.Code)
		if len(code) == 5 && strings.Trim(code, "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ") == "" {
			e.state = code
			e.message = fmt.Sprintf("%s at position %d (SQLSTATE %s)", source, position, code)
		}
		if code == "57014" {
			e.category = "query_cancelled"
			if strings.Contains(pg.Message, "statement timeout") {
				e.category = "statement_timeout"
			}
		}
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		e.category = "deadline"
		e.message = fmt.Sprintf("%s at position %d (deadline)", source, position)
	case errors.Is(err, context.Canceled):
		e.category = "cancelled"
		e.message = fmt.Sprintf("%s at position %d (cancelled)", source, position)
	case err == nil:
		e.category = "early_end"
		e.message = fmt.Sprintf("%s ended before position %d", source, position)
	}
	return e
}

// Each field is newline-delimited. IDs are scoped device and sequence
// numbers, and digests are fixed-length lowercase hexadecimal.
func appendSource(h stdhash.Hash, id, digest string) {
	io.WriteString(h, id)
	io.WriteString(h, "\n")
	io.WriteString(h, digest)
	io.WriteString(h, "\n")
}

type prefixProof struct {
	verified, originals int
	byKind              map[string]int
	sources             stdhash.Hash
	clocks              clockGaps
}

func newProof() *prefixProof {
	return &prefixProof{byKind: map[string]int{}, sources: sha256.New()}
}

func (p *prefixProof) finish(out object, started time.Time, err error) {
	out["elapsed_ms"] = milliseconds(time.Since(started))
	out["verified_prefix_lower_bound"] = p.verified
	out["original_hashes_verified"] = p.originals
	out["event_kinds_verified"] = p.byKind
	out["original_sequence_sha256"] = hex.EncodeToString(p.sources.Sum(nil))
	if err != nil {
		_ = p.clocks.finish(out)
	}
	if err == nil {
		out["status"] = "PASS"
		return
	}
	out["status"] = "FAIL"
	out["reason"] = "verification failed"
	var detail *verificationError
	if errors.As(err, &detail) {
		out["reason"] = detail.message
		out["failure_kind"] = detail.category
		out["operation"] = detail.operation
		out["position"] = detail.position
		if detail.state != "" {
			out["sqlstate"] = detail.state
		}
	}
}

// Check the source inside the stored envelope independently of SSE. Both
// stores must also agree on the event time and private journal clock.
func (p *prefixProof) checkOriginal(r *journalRow, planned, stamp, ingested string) error {
	var envelope struct {
		ID, Kind, Original, TS, Observed, Reader string
		Digest                                   string `json:"original_sha256"`
		ObservedMS                               *int64 `json:"observed_unix_ms"`
	}
	if json.Unmarshal(r.raw, &envelope) != nil || envelope.Reader != "endpoint/1" ||
		envelope.Original == "" || len(envelope.Digest) != 2*sha256.Size || strings.Trim(envelope.Digest, "0123456789abcdef") != "" {
		return mismatch("envelope", "journal envelope", r.position, "invalid persisted envelope")
	}
	if envelope.Digest != planned || hash([]byte(envelope.Original)) != planned {
		return mismatch("source_digest", "original", r.position, "original differs from sender plan")
	}
	var source struct {
		Device     string `json:"device_id"`
		Sequence   int
		Kind       string
		ObservedMS *int64 `json:"observed_unix_ms"`
	}
	if json.Unmarshal([]byte(envelope.Original), &source) != nil || source.Device+":"+strconv.Itoa(source.Sequence) != r.id ||
		envelope.ID != r.id || source.Kind != envelope.Kind {
		return mismatch("identity", "original", r.position, "source identity differs from journal")
	}
	switch source.Kind {
	case "endpoint_health", "process_start", "connection_test":
	default:
		return mismatch("event_kind", "original", r.position, "unplanned source kind")
	}
	if source.ObservedMS == nil || envelope.ObservedMS == nil || *source.ObservedMS != *envelope.ObservedMS {
		return mismatch("event_time", "original", r.position, "observed time differs from original")
	}
	at := time.UnixMilli(*source.ObservedMS).UTC()
	if envelope.TS != at.Format("2006-01-02T15:04:05.000Z") || envelope.Observed != envelope.TS ||
		stamp != at.Format("2006-01-02T15:04:05.000000000Z") {
		return mismatch("event_time", "projection", r.position, "projected event time differs from original")
	}
	if r.ingested.IsZero() || ingested != r.ingested.UTC().Format(time.RFC3339Nano) {
		return mismatch("ingest_time", "projection", r.position, "projected ingestion time differs from journal")
	}
	p.byKind[source.Kind]++
	p.originals++
	appendSource(p.sources, r.id, planned)
	return nil
}
