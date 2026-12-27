// Package bundle exchanges a single reviewed Lite incident as bounded JSON.
// Digests detect changes relative to a trusted manifest. They do not authenticate the author.
package bundle

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"bluesoc/internal/detect"
	"bluesoc/internal/model"
	"bluesoc/internal/serviceinput"
)

const (
	currentVersion  = 2
	originalMapping = "event-attrs/1"
	MaxBytes        = 2 << 20
	maxEvents       = 2000
	source          = "source-1"
)

type Case struct {
	Events             []model.Event
	A, B               string
	Positive, Negative []string
}

// Keep the wire types separate from the internal model. Adding a local field
// must never make that field portable by default.
type envelope struct {
	Manifest manifest `json:"manifest"`
	Case     payload  `json:"case"`
}

type manifest struct {
	Version int    `json:"version"`
	Schema  int    `json:"schema"`
	Source  string `json:"source"`
	Engine  string `json:"engine"`
	Mapping string `json:"mapping"`
	Count   int    `json:"event_count"`
	Events  string `json:"events_sha256"`
	A       string `json:"rule_a_sha256"`
	B       string `json:"rule_b_sha256"`
	Payload string `json:"case_sha256"`
}

type payload struct {
	Events   bounded[row]    `json:"events"`
	User     string          `json:"user"`
	A        string          `json:"a"`
	B        string          `json:"b"`
	Positive bounded[string] `json:"positive"`
	Negative bounded[string] `json:"negative"`
}

type row struct {
	ID      string            `json:"id"`
	TS      string            `json:"ts"`
	Kind    string            `json:"kind"`
	Product string            `json:"product"`
	Proc    string            `json:"proc"`
	Parent  string            `json:"parent"`
	Attrs   map[string]string `json:"attributes"`
}

func (r row) event(user string) model.Event {
	attrs := make(map[string]any, len(r.Attrs))
	for k, v := range r.Attrs {
		if r.Product == serviceinput.Product && (k == "status" || k == "latency_ms") {
			attrs[k] = json.Number(v)
		} else {
			attrs[k] = v
		}
	}
	return model.Event{
		Schema: 1, Workspace: "portable", Source: source, Host: "host-1", User: user,
		ID: r.ID, TS: r.TS, Kind: r.Kind, Product: r.Product, Proc: r.Proc, Parent: r.Parent, Attrs: attrs,
	}
}

// Cap element count before a small JSON document packed with empty objects
// can cause a large allocation of rows.
type bounded[T any] []T

func (list *bounded[T]) UnmarshalJSON(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('[') {
		return errors.New("expected bundle array")
	}
	for d.More() {
		if len(*list) >= maxEvents {
			return errors.New("bundle array exceeds 2000 entries")
		}
		var value T
		if err := d.Decode(&value); err != nil {
			return err
		}
		*list = append(*list, value)
	}
	if *list == nil {
		*list = bounded[T]{}
	}
	return nil
}

func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func seal(p payload, version int) (manifest, error) {
	events, err := json.Marshal(p.Events)
	if err != nil {
		return manifest{}, err
	}
	data, err := json.Marshal(p)
	if err != nil {
		return manifest{}, err
	}
	// Bind the new replay contract to the checksum. A version-only edit
	// must not turn a legacy payload into a current one, or vice versa.
	if version == currentVersion {
		data = append([]byte("Blue SOC case v2\n"), data...)
	}
	return manifest{
		Version: version, Schema: 1, Source: source, Engine: detect.EngineVersion, Mapping: detect.MappingVersion,
		Count: len(p.Events), Events: digest(events), A: digest([]byte(p.A)), B: digest([]byte(p.B)), Payload: digest(data),
	}, nil
}

// Export accepts the frozen, reviewed evidence of one case. It fails if
// reducing that evidence changes either revision's matches.
func Export(c Case) ([]byte, error) {
	return encodeCase(c, currentVersion)
}

// ExportForRC3 writes a v2 copy for readers that require event-attrs/1.
// Only process and application authentication rules share that mapping.
func ExportForRC3(c Case) ([]byte, error) {
	return encodeMapped(c, currentVersion, originalMapping)
}

func encodeCase(c Case, version int) ([]byte, error) {
	return encodeMapped(c, version, detect.MappingVersion)
}

// Both exporters and the reader use the same checks for the target mapping.
// The rule, event and payload digests stay unchanged.
func encodeMapped(c Case, version int, mapping string) ([]byte, error) {
	if len(c.Events) == 0 || len(c.Events) > maxEvents || len(c.Positive) == 0 || len(c.Positive)+len(c.Negative) > len(c.Events) {
		return nil, errors.New("expected one reviewed case of 1–2000 events and at least one required positive")
	}
	names := aliases{}
	a, ruleA, err := names.sanitizeRule(c.A, false)
	if err != nil {
		return nil, err
	}
	b, ruleB, err := names.sanitizeRule(c.B, true)
	if err != nil {
		return nil, err
	}
	if a.ID != b.ID {
		return nil, errors.New("rule revisions must share a logical ID")
	}
	httpCase := a.EventKind() == "http_request"
	if httpCase != (b.EventKind() == "http_request") || httpCase && version != currentVersion {
		return nil, errHTTPCase
	}
	cleanA, errA := detect.Parse(ruleA)
	cleanB, errB := detect.Parse(ruleB)
	if errA != nil || errB != nil {
		return nil, errors.New("sanitized rules could not be verified")
	}
	if cleanA.ID != cleanB.ID {
		return nil, errHTTPRule
	}
	// The original service grammar allowed only the application filter.
	// In particular it had no virtual HTTP status class.
	if mapping == originalMapping && httpCase && cleanA.ID != "portable-service-auth" {
		return nil, errors.New("RC3 supports only process and application authentication cases. Gateway rules require event-attrs/2")
	}
	p := payload{A: ruleA, B: ruleB, Positive: bounded[string]{}, Negative: bounded[string]{}}
	first := c.Events[0]
	if first.User != "" {
		p.User = "user-1"
	}
	var bucket time.Time
	ids, err := eventAliases(c.Events, version)
	if err != nil {
		return nil, err
	}
	matches := map[string]bool{}
	cleanEvents := make([]model.Event, 0, len(c.Events))
	var triggers []model.Alert
	for i, e := range c.Events {
		stamp, err := time.Parse(time.RFC3339Nano, e.TS)
		if err != nil || stamp.UTC().Format(time.RFC3339Nano) != e.TS {
			return nil, errors.New("expected normalized UTC event times")
		}
		if i == 0 {
			bucket = stamp.Truncate(5 * time.Minute)
		}
		if e.Schema != 1 || e.Workspace == "" || e.Source == "" || e.Host == "" ||
			e.Workspace != first.Workspace || e.Source != first.Source || e.Host != first.Host || e.User != first.User {
			return nil, errors.New("events must share one incident scope and schema")
		}
		if !stamp.Truncate(5 * time.Minute).Equal(bucket) {
			return nil, errors.New("portable cases require one five-minute UTC bucket")
		}
		// Replay uses device_id even in offline endpoint imports. Dropping
		// that scope could join two unrelated process instances on rewind.
		if e.Product == "bluesoc-endpoint" {
			return nil, fmt.Errorf("portable cases cannot preserve device scope for record %d", i+1)
		}
		var safe row
		if httpCase {
			environment, _ := first.Attrs["environment"].(string)
			safe, err = names.serviceRow(e, ids[e.ID], environment)
			if err != nil {
				return nil, err
			}
		} else {
			safe = names.sanitize(e, ids[e.ID])
		}
		if safe.Kind == "" {
			return nil, fmt.Errorf("portable cases cannot preserve the event kind for record %d", i+1)
		}
		clean := safe.event(p.User)
		before, after := a.Eval(e).Match, b.Eval(e).Match
		if before != cleanA.Eval(clean).Match || after != cleanB.Eval(clean).Match {
			return nil, fmt.Errorf("sanitization changes rule matches for record %d", i+1)
		}
		if before {
			triggers = append(triggers, model.Alert{EventID: e.ID})
		}
		cleanEvents = append(cleanEvents, clean)
		matches[e.ID] = after
		p.Events = append(p.Events, safe)
	}
	if len(triggers) == 0 {
		return nil, errors.New("the active rule creates no incident")
	}
	if httpCase && !names.preservesHTTP(c.Events, cleanEvents, ids) {
		return nil, errors.New("sanitization changes request grouping or confidence")
	}
	if !preservesReplay(c.Events, cleanEvents, triggers, ids) {
		return nil, errors.New("sanitization changes the replay order, graph or evidence references")
	}
	for _, set := range []struct {
		required bool
		ids      []string
		out      *bounded[string]
	}{{true, c.Positive, &p.Positive}, {false, c.Negative, &p.Negative}} {
		for _, id := range set.ids {
			if ids[id] == "" || matches[id] != set.required {
				return nil, errors.New("duplicate, missing or contradictory test expectation")
			}
			*set.out = append(*set.out, ids[id])
			delete(ids, id)
		}
	}
	m, err := seal(p, version)
	if err != nil {
		return nil, err
	}
	m.Mapping = mapping
	data, err := json.Marshal(envelope{m, p})
	if err != nil {
		return nil, err
	}
	if len(data) > MaxBytes {
		return nil, errors.New("sanitized case exceeds 2 MiB")
	}
	return data, nil
}

// The original v1 writer collapsed exits and unrecognized event kinds to
// "other". It also lost device scope and could reorder anonymized ties.
// A digest cannot reconstruct those facts, even if both rules still pass.
func legacyReplayable(events []row) bool {
	counts := make(map[string]int)
	for _, e := range events {
		switch e.Kind {
		case "process_start", "file_create", "dns_query", "login":
		default:
			return false
		}
		if e.Product == "other" {
			return false
		}
		counts[e.TS]++
	}
	for _, e := range events {
		if counts[e.TS] > 1 && !exerciseID.MatchString(e.ID) {
			return false
		}
	}
	return true
}

// Open never extracts files or runs code. It rejects ambiguous, noncanonical
// documents and rechecks policy and expectations even with a recomputed hash.
func Open(data []byte) (Case, error) {
	if len(data) == 0 || len(data) > MaxBytes {
		return Case{}, errors.New("expected a JSON bundle up to 2 MiB")
	}
	var env envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return Case{}, errors.New("invalid or oversized bundle JSON")
	}
	p := env.Case
	version := env.Manifest.Version
	if version != 1 && version != currentVersion {
		return Case{}, errors.New("unsupported bundle version")
	}
	expected, err := seal(p, version)
	if env.Manifest.Mapping == originalMapping {
		expected.Mapping = originalMapping
	}
	if err != nil || expected != env.Manifest {
		return Case{}, errors.New("unsupported bundle manifest or digest mismatch")
	}
	if version == 1 && !legacyReplayable(p.Events) {
		return Case{}, errors.New("v1 cannot verify process exits, device scope or simultaneous event order in this case. Re-export from the original workspace")
	}

	c := Case{A: p.A, B: p.B, Positive: p.Positive, Negative: p.Negative}
	for _, r := range p.Events {
		c.Events = append(c.Events, r.event(p.User))
	}
	canonical, err := encodeMapped(c, version, expected.Mapping)
	if err != nil {
		return Case{}, err
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, data); err != nil || !bytes.Equal(canonical, compact.Bytes()) {
		return Case{}, errors.New("unexpected fields, unsafe values or noncanonical bundle")
	}
	return c, nil
}
