package detect

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"bluesoc/internal/model"
)

var (
	// ErrIncrementalBudget indicates that MaxEvents attempts were consumed.
	ErrIncrementalBudget = errors.New("incremental detection evaluation budget exhausted")
	// ErrIncrementalCapacity indicates that a matching event could not be
	// retained without exceeding MaxTracked. The caller may retry it later.
	ErrIncrementalCapacity = errors.New("incremental detection state capacity exhausted")
	// ErrIncrementalConflict indicates that a retained scoped ID was reused
	// with a different normalized event hash.
	ErrIncrementalConflict = errors.New("same scoped event ID arrived with conflicting content")
)

// WindowCorrelation raises one alert when a group reaches Threshold matching
// events inside Window. A group becomes eligible again after eviction takes it
// below Threshold.
type WindowCorrelation struct {
	Threshold int
	Window    time.Duration
	GroupBy   []string
}

// IncrementalConfig bounds evaluation attempts, duplicate history, and live
// correlation state. MaxEvents zero means unlimited attempts.
type IncrementalConfig struct {
	Revision    string
	MaxEvents   uint64
	MaxTracked  int
	MaxSeen     int
	Correlation *WindowCorrelation
}

// IncrementalAlert augments the persisted alert shape with immutable rule and
// supporting-event evidence. DedupKey is the deterministic Alert.ID.
type IncrementalAlert struct {
	Alert       model.Alert       `json:"alert"`
	DedupKey    string            `json:"dedup_key"`
	RuleDigest  string            `json:"rule_digest"`
	Revision    string            `json:"revision"`
	EvidenceIDs []string          `json:"evidence_ids"`
	Group       map[string]string `json:"group"`
	WindowStart string            `json:"window_start"`
	WindowEnd   string            `json:"window_end"`
	Explanation string            `json:"explanation"`
}

// IncrementalResult describes one event evaluation.
type IncrementalResult struct {
	Trace     Trace             `json:"trace"`
	Alert     *IncrementalAlert `json:"alert,omitempty"`
	Duplicate bool              `json:"duplicate"`
	Late      bool              `json:"late"`
}

// IncrementalStats contains actual in-process counters. Durations include
// lock wait and evaluation time and are reported in nanoseconds.
type IncrementalStats struct {
	Attempts         uint64 `json:"attempts"`
	Evaluated        uint64 `json:"evaluated"`
	Matched          uint64 `json:"matched"`
	Alerts           uint64 `json:"alerts"`
	Duplicates       uint64 `json:"duplicates"`
	Conflicts        uint64 `json:"conflicts"`
	SourceMismatches uint64 `json:"source_mismatches"`
	MissingTelemetry uint64 `json:"missing_telemetry"`
	Late             uint64 `json:"late"`
	Evicted          uint64 `json:"evicted"`
	DedupEvicted     uint64 `json:"dedup_evicted"`
	Suppressed       uint64 `json:"suppressed"`
	Rejected         uint64 `json:"rejected"`
	Tracked          int    `json:"tracked"`
	TotalDurationNS  int64  `json:"total_duration_ns"`
	MaxDurationNS    int64  `json:"max_duration_ns"`
}

type matchRecord struct {
	id       string
	identity string
	at       time.Time
	seq      uint64
}

type correlationState struct {
	items  []matchRecord
	active bool
}

// Each source advances its own event time. Endpoint clocks also belong
// to one device, even when a replacement reuses the same host alias.
// Keep a clock only while its source has remembered or tracked events,
// bounding the total by MaxSeen + MaxTracked.
type clockScope struct{ workspace, source, device string }
type sourceClock struct {
	scope      clockScope
	watermark  time.Time
	remembered int
	groups     map[string]*correlationState
}
type seenRecord struct {
	identity string
	clock    *sourceClock
}

type IncrementalEvaluator struct {
	mu        sync.Mutex
	rule      *Rule
	config    IncrementalConfig
	revision  string
	seen      map[string]string
	seenOrder []seenRecord
	seenNext  int
	trackedID map[string]string
	clocks    map[clockScope]*sourceClock
	tracked   int
	stats     IncrementalStats
}

// NewIncrementalEvaluator snapshots a parsed rule and validates all bounds.
func NewIncrementalEvaluator(rule *Rule, config IncrementalConfig) (*IncrementalEvaluator, error) {
	if rule == nil || rule.ID == "" || rule.Digest == "" {
		return nil, errors.New("parse a supported rule before incremental evaluation")
	}
	if config.Revision == "" {
		config.Revision = rule.Digest
	}
	if len(config.Revision) > 128 || strings.TrimSpace(config.Revision) == "" {
		return nil, errors.New("use a non-empty rule revision of at most 128 bytes")
	}
	if config.MaxTracked == 0 {
		config.MaxTracked = 4096
	}
	if config.MaxTracked < 1 || config.MaxTracked > 100000 {
		return nil, errors.New("incremental state limit must be between 1 and 100000")
	}
	if config.MaxSeen == 0 {
		config.MaxSeen = 8192
	}
	if config.MaxSeen < 1 || config.MaxSeen > 100000 {
		return nil, errors.New("incremental duplicate history limit must be between 1 and 100000")
	}
	if c := config.Correlation; c != nil {
		clone := *c
		clone.GroupBy = append([]string(nil), c.GroupBy...)
		config.Correlation = &clone
		c = &clone
		if c.Threshold < 2 || c.Threshold > 128 || c.Window < time.Second || c.Window > 24*time.Hour || config.MaxTracked < c.Threshold {
			return nil, errors.New("correlation requires threshold 2–128, window 1s–24h and enough state capacity")
		}
		if len(c.GroupBy) == 0 {
			c.GroupBy = []string{"host", "user"}
		}
		if len(c.GroupBy) > 4 {
			return nil, errors.New("correlation supports up to four grouping fields")
		}
		seen := map[string]bool{}
		for _, field := range c.GroupBy {
			if seen[field] || !allowedGroupField(field) {
				return nil, fmt.Errorf("unsupported or duplicate correlation field %q", field)
			}
			seen[field] = true
		}
	}
	ruleCopy := *rule
	ruleCopy.predicates = slices.Clone(rule.predicates)
	ruleCopy.Techniques = slices.Clone(rule.Techniques)
	return &IncrementalEvaluator{
		rule: &ruleCopy, config: config, revision: config.Revision,
		seen: map[string]string{}, trackedID: map[string]string{}, clocks: map[clockScope]*sourceClock{},
	}, nil
}

// Evaluate applies the rule and, when configured, updates correlation state.
// It never starts background work; callers control ordering and persistence.
func (e *IncrementalEvaluator) Evaluate(ctx context.Context, event model.Event) (result IncrementalResult, err error) {
	started := time.Now()
	if err := ctx.Err(); err != nil {
		return result, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	defer func() {
		duration := time.Since(started).Nanoseconds()
		e.stats.TotalDurationNS += duration
		if duration > e.stats.MaxDurationNS {
			e.stats.MaxDurationNS = duration
		}
		e.stats.Tracked = e.tracked
	}()
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if e.config.MaxEvents > 0 && e.stats.Attempts >= e.config.MaxEvents {
		e.stats.Rejected++
		return result, ErrIncrementalBudget
	}
	e.stats.Attempts++
	identity, fingerprint, err := incrementalIdentity(event)
	if err != nil {
		e.stats.Rejected++
		return result, err
	}
	if previous, ok := e.seen[identity]; ok {
		if previous != fingerprint {
			e.stats.Conflicts++
			return result, ErrIncrementalConflict
		}
		e.stats.Duplicates++
		result.Duplicate = true
		return result, nil
	}
	if previous, ok := e.trackedID[identity]; ok {
		if previous != fingerprint {
			e.stats.Conflicts++
			return result, ErrIncrementalConflict
		}
		e.stats.Duplicates++
		result.Duplicate = true
		return result, nil
	}

	var eventTime time.Time
	if e.config.Correlation != nil {
		if strings.EqualFold(event.Product, "bluesoc-endpoint") && strings.EqualFold(e.rule.product, event.Product) &&
			event.Kind == e.rule.kind && (event.Host == "" || attribute(&event, "device_id") == "") {
			e.stats.Rejected++
			return result, errors.New("correlated endpoint events require a host and device ID")
		}
		eventTime, err = time.Parse(time.RFC3339Nano, event.TS)
		if err != nil {
			e.stats.Rejected++
			return result, errors.New("correlated events require an RFC3339 event timestamp")
		}
	}
	result.Trace = e.rule.Eval(event)
	if err := ctx.Err(); err != nil {
		return IncrementalResult{}, err
	}
	e.stats.Evaluated++
	if strings.HasPrefix(result.Trace.Reason, "Source mismatch") {
		e.stats.SourceMismatches++
	}
	if strings.Contains(result.Trace.Reason, "Missing telemetry") {
		e.stats.MissingTelemetry++
	}
	var cutoff time.Time
	var clock *sourceClock
	if c := e.config.Correlation; c != nil {
		scope := clockScope{workspace: event.Workspace, source: event.Source}
		if strings.EqualFold(event.Product, "bluesoc-endpoint") {
			scope.device = attribute(&event, "device_id")
		}
		clock = e.clocks[scope]
		if clock == nil {
			// Hold a new clock locally until the event is accepted. A
			// capacity rejection must not allocate a persistent entry.
			clock = &sourceClock{scope: scope, watermark: eventTime, groups: map[string]*correlationState{}}
		} else if eventTime.After(clock.watermark) {
			clock.watermark = eventTime
		}
		cutoff = clock.watermark.Add(-c.Window)
		e.evictBefore(clock, cutoff, c.Threshold)
	}
	if !result.Trace.Match {
		e.remember(identity, fingerprint, clock)
		return result, nil
	}
	e.stats.Matched++

	if e.config.Correlation == nil {
		e.remember(identity, fingerprint, nil)
		alert := e.makeAlert(event, []matchRecord{{id: event.ID}}, nil, time.Time{}, time.Time{}, result.Trace.Reason)
		e.stats.Alerts++
		result.Alert = &alert
		return result, nil
	}

	c := e.config.Correlation
	if eventTime.Before(cutoff) {
		e.remember(identity, fingerprint, clock)
		result.Late = true
		e.stats.Late++
		return result, nil
	}
	if e.tracked >= e.config.MaxTracked {
		e.stats.Rejected++
		return result, ErrIncrementalCapacity
	}
	e.remember(identity, fingerprint, clock)
	key, group := correlationKey(event, c.GroupBy)
	state := clock.groups[key]
	if state == nil {
		state = &correlationState{}
		clock.groups[key] = state
	}
	record := matchRecord{id: event.ID, identity: identity, at: eventTime}
	if clock.scope.device != "" {
		record.seq = collectorSequence(&event)
	}
	state.items = append(state.items, record)
	e.trackedID[identity] = fingerprint
	sort.Slice(state.items, func(i, j int) bool {
		if state.items[i].at.Equal(state.items[j].at) {
			a, b := state.items[i], state.items[j]
			return comparePoll(a.seq, a.id, b.seq, b.id) < 0
		}
		return state.items[i].at.Before(state.items[j].at)
	})
	e.tracked++
	if len(state.items) < c.Threshold || state.active {
		if state.active {
			e.stats.Suppressed++
		}
		return result, nil
	}
	state.active = true
	start, end := state.items[0].at, state.items[len(state.items)-1].at
	explanation := fmt.Sprintf("%s Correlation threshold %d reached with %d matching events in %s from %s to %s.", result.Trace.Reason, c.Threshold, len(state.items), describeGroup(group), start.UTC().Format(time.RFC3339Nano), end.UTC().Format(time.RFC3339Nano))
	alert := e.makeAlert(event, state.items, group, start, end, explanation)
	e.stats.Alerts++
	result.Alert = &alert
	return result, nil
}

func (e *IncrementalEvaluator) remember(identity, fingerprint string, clock *sourceClock) {
	if clock != nil {
		clock.remembered++
		e.clocks[clock.scope] = clock
	}
	entry := seenRecord{identity, clock}
	if len(e.seenOrder) < e.config.MaxSeen {
		e.seenOrder = append(e.seenOrder, entry)
	} else {
		oldest := e.seenOrder[e.seenNext]
		delete(e.seen, oldest.identity)
		if old := oldest.clock; old != nil {
			old.remembered--
			if old.remembered == 0 && len(old.groups) == 0 {
				delete(e.clocks, old.scope)
			}
		}
		e.seenOrder[e.seenNext] = entry
		e.seenNext = (e.seenNext + 1) % e.config.MaxSeen
		e.stats.DedupEvicted++
	}
	e.seen[identity] = fingerprint
}

// Stats returns a consistent snapshot without exposing evaluator state.
func (e *IncrementalEvaluator) Stats() IncrementalStats {
	e.mu.Lock()
	defer e.mu.Unlock()
	stats := e.stats
	stats.Tracked = e.tracked
	return stats
}

func (e *IncrementalEvaluator) evictBefore(clock *sourceClock, cutoff time.Time, threshold int) {
	for key, state := range clock.groups {
		first := sort.Search(len(state.items), func(i int) bool { return !state.items[i].at.Before(cutoff) })
		if first > 0 {
			e.stats.Evicted += uint64(first)
			e.tracked -= first
			for _, record := range state.items[:first] {
				delete(e.trackedID, record.identity)
			}
			state.items = append([]matchRecord(nil), state.items[first:]...)
		}
		if len(state.items) < threshold {
			state.active = false
		}
		if len(state.items) == 0 {
			delete(clock.groups, key)
		}
	}
}

func (e *IncrementalEvaluator) makeAlert(event model.Event, records []matchRecord, group map[string]string, start, end time.Time, explanation string) IncrementalAlert {
	evidence := make([]string, len(records))
	for i, record := range records {
		evidence[i] = record.id
	}
	// Keep the original timestamp/ID order for the deduplication key so a
	// replay of an earlier endpoint alert retains its downstream identity.
	keyParts := append([]string{event.Workspace, event.Source, e.rule.ID, e.revision, e.rule.Digest}, evidence...)
	if len(records) > 1 && strings.EqualFold(event.Product, "bluesoc-endpoint") {
		ids := keyParts[len(keyParts)-len(records):]
		for first := 0; first < len(records); {
			end := first + 1
			for end < len(records) && records[first].at.Equal(records[end].at) {
				end++
			}
			slices.Sort(ids[first:end])
			first = end
		}
	}
	key := encodeParts(keyParts...)
	sum := sha256.Sum256([]byte(key))
	id := "inc-" + hex.EncodeToString(sum[:])
	primary := event.ID
	if len(records) > 0 {
		primary = records[len(records)-1].id
	}
	alert := IncrementalAlert{
		Alert:    model.Alert{ID: id, EventID: primary, RuleID: e.rule.ID, Revision: e.revision, Reason: explanation, EvidenceIDs: append([]string(nil), evidence...)},
		DedupKey: id, RuleDigest: e.rule.Digest, Revision: e.revision, EvidenceIDs: evidence, Group: group, Explanation: explanation,
	}
	if !start.IsZero() {
		alert.WindowStart = start.UTC().Format(time.RFC3339Nano)
		alert.WindowEnd = end.UTC().Format(time.RFC3339Nano)
	}
	return alert
}

func incrementalIdentity(event model.Event) (string, string, error) {
	if event.Workspace == "" || event.Source == "" || event.ID == "" {
		return "", "", errors.New("incremental event requires workspace, source and ID")
	}
	identity := encodeParts(event.Workspace, event.Source, event.ID)
	if event.Hash != "" {
		return identity, event.Hash, nil
	}
	raw, err := json.Marshal(event)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256(raw)
	return identity, hex.EncodeToString(sum[:]), nil
}

func correlationKey(event model.Event, fields []string) (string, map[string]string) {
	values := []string{event.Workspace, event.Source}
	group := make(map[string]string, len(fields))
	// A Fleet alias may be reused by a replacement device. Even a custom
	// Sigma grouping cannot merge endpoint identities or known accounts.
	if strings.EqualFold(event.Product, "bluesoc-endpoint") {
		group["device_id"], group["host"], group["user"] = attribute(&event, "device_id"), event.Host, event.User
		values = append(values, "endpoint", group["device_id"], event.Host, event.User)
	}
	for _, field := range fields {
		value := groupValue(event, field)
		values = append(values, field, value)
		group[field] = value
	}
	return encodeParts(values...), group
}

func groupValue(event model.Event, field string) string {
	switch field {
	case "workspace":
		return event.Workspace
	case "source":
		return event.Source
	case "host":
		return event.Host
	case "user":
		return event.User
	case "proc":
		return event.Proc
	case "kind":
		return event.Kind
	case "product":
		return event.Product
	}
	return ""
}

func allowedGroupField(field string) bool {
	switch field {
	case "workspace", "source", "host", "user", "proc", "kind", "product":
		return true
	}
	return false
}

func encodeParts(parts ...string) string {
	var out strings.Builder
	for _, part := range parts {
		out.WriteString(strconv.Itoa(len(part)))
		out.WriteByte(':')
		out.WriteString(part)
	}
	return out.String()
}

func describeGroup(group map[string]string) string {
	keys := make([]string, 0, len(group))
	for key := range group {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		value := group[key]
		if value == "" {
			value = "<missing>"
		}
		parts = append(parts, key+"="+value)
	}
	return strings.Join(parts, ", ")
}
