// Package ruleimpact runs two Sigma Lite revisions against the same evidence.
// It never opens a store, creates an alert or changes the active revision.
package ruleimpact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"bluesoc/internal/detect"
	"bluesoc/internal/model"
)

const (
	Pass             = "pass"
	Regression       = "regression"
	InsufficientData = "insufficient_data"
	MaxEvents        = 100_000
	maxBuckets       = 4096
	maxDetailBytes   = 4 << 20
)

// Input is scoped by the caller. Empty Source allows multiple sources in one
// workspace. From and To are optional inclusive event-time boundaries. Callers
// must report known gaps (including retention and query limits) in Limitations.
type Input struct {
	Workspace, Source, Base, Candidate, From, To string
	Events                                       []model.Event
	Positive, Negative, Limitations              []string
}

// Report contains match volumes, not estimates of incidents or notifications.
// Snapshot is the SHA-256 of the ordered JSON event array, compatible with the
// investigation preview. Rules, permissions and labels are separate inputs.
type Report struct {
	Status           string   `json:"status"`
	Snapshot         string   `json:"snapshot"`
	BaseDigest       string   `json:"base_digest"`
	CandidateDigest  string   `json:"candidate_digest"`
	Engine           string   `json:"engine"`
	Mapping          string   `json:"mapping"`
	From             string   `json:"from"`
	To               string   `json:"to"`
	Total            int      `json:"total"`
	BaseMatches      int      `json:"base_matches"`
	CandidateMatches int      `json:"candidate_matches"`
	Retained         []string `json:"retained"`
	Removed          []string `json:"removed"`
	Added            []string `json:"added"`
	Missed           []string `json:"missed"`
	Unexpected       []string `json:"unexpected"`
	Limitations      []string `json:"limitations"`
	Changes          []Change `json:"changes"`
	Buckets          []Bucket `json:"buckets"`
}

// Condition intentionally omits the observed value. Opening the evidence
// itself requires a separate workspace-authorized lookup.
type Condition struct {
	Field    string `json:"field"`
	Op       string `json:"op"`
	State    string `json:"state"`
	Expected string `json:"expected"`
}

type Change struct {
	ID     string      `json:"id"`
	Kind   string      `json:"kind"`
	Reason string      `json:"reason"`
	Before []Condition `json:"before"`
	After  []Condition `json:"after"`
}

type Bucket struct {
	Service   string `json:"service"`
	Hour      string `json:"hour"`
	Base      int    `json:"base"`
	Candidate int    `json:"candidate"`
}

type bucketKey struct{ service, hour string }

// Comparison consumes one ordered stream on one goroutine. It retains no
// event pages. A failed Add invalidates the comparison until it is discarded.
type Comparison struct {
	ctx               context.Context
	workspace, source string
	from, to, last    time.Time
	lastID            string
	base, candidate   revision
	snapshot          hash.Hash
	seen              map[[sha256.Size]byte]struct{}
	labels            map[string]bool
	buckets           map[bucketKey]int
	remaining         int
	report            Report
	err               error
}

var stamp = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)

func instant(value string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, value)
	if err != nil || !stamp.MatchString(value) || t.UTC().Year() < 0 || t.UTC().Year() > 9999 {
		return time.Time{}, errors.New("use RFC3339 timestamps with a timezone and up to nine fractional digits")
	}
	return t.UTC(), nil
}

func validID(id string) bool {
	return len(id) <= 512 && strings.TrimSpace(id) != "" && utf8.ValidString(id) && strings.IndexFunc(id, unicode.IsControl) < 0
}

// New starts a paged comparison. Supply events through Add, or use Compare
// instead for an unordered in-memory slice.
func New(ctx context.Context, in Input) (*Comparison, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(in.Events) != 0 {
		return nil, errors.New("use Add for event pages or Compare for a slice")
	}
	if !validID(in.Workspace) || in.Source != "" && !validID(in.Source) {
		return nil, errors.New("provide a workspace and an optional source")
	}
	base, err := detect.Parse(in.Base)
	if err != nil {
		return nil, fmt.Errorf("base rule: %w", err)
	}
	candidate, err := detect.Parse(in.Candidate)
	if err != nil {
		return nil, fmt.Errorf("candidate rule: %w", err)
	}
	if base.ID != candidate.ID {
		return nil, errors.New("keep the same rule ID when comparing revisions")
	}
	c := &Comparison{
		ctx: ctx, workspace: in.Workspace, source: in.Source,
		base: newRevision(base), candidate: newRevision(candidate),
		snapshot: sha256.New(), seen: make(map[[sha256.Size]byte]struct{}),
		labels: make(map[string]bool), buckets: make(map[bucketKey]int), remaining: maxDetailBytes,
		report: Report{
			Engine: detect.EngineVersion, Mapping: detect.MappingVersion,
			BaseDigest: base.Digest, CandidateDigest: candidate.Digest,
			Retained: []string{}, Removed: []string{}, Added: []string{},
			Missed: []string{}, Unexpected: []string{}, Limitations: []string{},
			Changes: []Change{}, Buckets: []Bucket{},
		},
	}
	if in.From != "" {
		c.from, err = instant(in.From)
		if err != nil {
			return nil, err
		}
		c.report.From = c.from.Format(time.RFC3339Nano)
	}
	if in.To != "" {
		c.to, err = instant(in.To)
		if err != nil {
			return nil, err
		}
		c.report.To = c.to.Format(time.RFC3339Nano)
	}
	if in.From != "" && in.To != "" && c.from.After(c.to) {
		return nil, errors.New("start is after end")
	}
	if len(in.Positive)+len(in.Negative) > MaxEvents || len(in.Limitations) > 128 {
		return nil, errors.New("too many expectations or coverage notes")
	}
	for i, ids := range [][]string{in.Positive, in.Negative} {
		for _, id := range ids {
			if _, ok := c.labels[id]; ok || !validID(id) {
				return nil, errors.New("expected IDs must be nonempty and unique")
			}
			c.labels[id] = i == 0
		}
	}
	for _, note := range in.Limitations {
		if !validID(note) {
			return nil, errors.New("invalid coverage note")
		}
		c.limit(note)
	}
	c.snapshot.Write([]byte("["))
	return c, nil
}

func (c *Comparison) limit(reason string) {
	if !slices.Contains(c.report.Limitations, reason) {
		c.report.Limitations = append(c.report.Limitations, reason)
	}
}

// Compare mirrors Add and Finish, sorting a copy of the index by instant and
// then event ID. A slice larger than MaxEvents is refused before allocation.
func Compare(ctx context.Context, in Input) (Report, error) {
	events := in.Events
	in.Events = nil
	c, err := New(ctx, in)
	if err != nil {
		return Report{}, err
	}
	if len(events) > MaxEvents {
		c.limit("event_limit")
		return c.Finish()
	}
	type entry struct {
		at    time.Time
		index int
	}
	order := make([]entry, len(events))
	for i := range events {
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		at, err := instant(events[i].TS)
		if err != nil {
			return Report{}, err
		}
		order[i] = entry{at, i}
	}
	slices.SortFunc(order, func(a, b entry) int {
		if n := a.at.Compare(b.at); n != 0 {
			return n
		}
		return strings.Compare(events[a.index].ID, events[b.index].ID)
	})
	for _, row := range order {
		if err := c.add(events[row.index], row.at); err != nil {
			return Report{}, err
		}
	}
	return c.Finish()
}

// Add accepts chronological pages ordered by (event time, ID), including
// across page boundaries. Errors and cancellation prevent a later success.
func (c *Comparison) Add(events []model.Event) error {
	if c.err != nil {
		return c.err
	}
	if c.err = c.ctx.Err(); c.err != nil {
		return c.err
	}
	for _, e := range events {
		at, err := instant(e.TS)
		if err == nil {
			err = c.add(e, at)
		}
		if err != nil {
			c.err = err
			return err
		}
	}
	return nil
}

func (c *Comparison) add(e model.Event, at time.Time) error {
	if err := c.ctx.Err(); err != nil {
		return err
	}
	if e.Workspace != c.workspace || c.source != "" && e.Source != c.source || !validID(e.Source) || !validID(e.ID) {
		return errors.New("invalid event identity or scope")
	}
	if c.lastID != "" && (at.Before(c.last) || at.Equal(c.last) && e.ID <= c.lastID) {
		return errors.New("event pages must be ordered by event time and unique ID")
	}
	c.last, c.lastID = at, e.ID
	r := &c.report
	if r.From != "" && at.Before(c.from) || r.To != "" && at.After(c.to) {
		return nil
	}
	if r.Total >= MaxEvents {
		c.limit("event_limit")
		return nil
	}
	key := sha256.Sum256([]byte(e.ID))
	if _, ok := c.seen[key]; ok {
		return errors.New("duplicate event ID in comparison scope")
	}
	c.seen[key] = struct{}{}
	data, err := json.Marshal(e)
	if err != nil {
		return errors.New("cannot encode normalized event")
	}
	if r.Total > 0 {
		c.snapshot.Write([]byte(","))
	}
	c.snapshot.Write(data)
	r.Total++
	before := c.base.eval(e)
	after := c.candidate.eval(e)
	c.record(e, at, before, after)
	return nil
}

// Finish seals the result once. Incomplete evidence takes precedence over
// a passing or failing label check. A canceled operation returns no report.
func (c *Comparison) Finish() (Report, error) {
	if c.err != nil {
		return Report{}, c.err
	}
	if err := c.ctx.Err(); err != nil {
		c.err = err
		return Report{}, err
	}
	c.err = errors.New("rule comparison already finished")
	r := &c.report
	if r.Total == 0 {
		c.limit("no_events")
	}
	c.base.coverage(c, "base")
	c.candidate.coverage(c, "candidate")
	if len(c.labels) > 0 {
		c.limit("expectations_outside_range")
	}
	c.snapshot.Write([]byte("]"))
	r.Snapshot = hex.EncodeToString(c.snapshot.Sum(nil))
	switch {
	case len(r.Limitations) > 0:
		r.Status = InsufficientData
	case len(r.Missed)+len(r.Unexpected) > 0:
		r.Status = Regression
	default:
		r.Status = Pass
	}
	return *r, nil
}
