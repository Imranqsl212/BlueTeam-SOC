// Package investigate correlates normalized events within a caller-authorized
// source. All reconstruction uses event time, independently of ingestion order.
package investigate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"bluesoc/internal/model"
)

type entry struct {
	event model.Event
	at    time.Time
}

// ordered filters before indexing, so even an ambiguous identity in a later
// event cannot affect an earlier snapshot. The store supplies unique event IDs.
func ordered(events []model.Event, cutoff string) []entry {
	var until time.Time
	if cutoff != "" {
		t, err := time.Parse(time.RFC3339Nano, cutoff)
		if err != nil {
			return nil
		}
		until = t
	}
	rows := make([]entry, 0, len(events))
	for _, e := range events {
		t, err := time.Parse(time.RFC3339Nano, e.TS)
		if err != nil || (cutoff != "" && t.After(until)) {
			continue
		}
		rows = append(rows, entry{e, t.UTC()})
	}
	slices.SortFunc(rows, func(a, b entry) int {
		if c := a.at.Compare(b.at); c != 0 {
			return c
		}
		return strings.Compare(a.event.ID, b.event.ID)
	})
	return rows
}

// Alert references carry only event IDs. A mixed or incomplete input must
// not resolve an ambiguous ID to whichever row happened to arrive last.
func visibleIndex(rows []entry) map[string]int {
	visible := make(map[string]int, len(rows))
	for i, row := range rows {
		id := row.event.ID
		if _, exists := visible[id]; exists || id == "" {
			visible[id] = -1
		} else {
			visible[id] = i
		}
	}
	return visible
}

// An alert's explanation travels with all of its citations, including
// evidence from a previous bucket. Validate before deduplicating retries.
func visibleAlert(rows []entry, visible map[string]int, a model.Alert) bool {
	i, ok := visible[a.EventID]
	if !ok || i < 0 {
		return false
	}
	origin := replayScope(rows[i].event)
	for _, ref := range a.EvidenceIDs {
		j, ok := visible[ref]
		if !ok || j < 0 || replayScope(rows[j].event) != origin {
			return false
		}
	}
	return true
}

// A retry for a rule revision on the same event cannot create a new alert.
func alertsByEvent(rows []entry, visible map[string]int, alerts []model.Alert) map[string][]model.Alert {
	index := make(map[string][]model.Alert)
	seen := make(map[[3]string]bool)
	for _, a := range alerts {
		k := [3]string{a.EventID, a.RuleID, a.Revision}
		if !seen[k] && visibleAlert(rows, visible, a) {
			index[a.EventID] = append(index[a.EventID], a)
			seen[k] = true
		}
	}
	for _, matches := range index {
		slices.SortFunc(matches, func(a, b model.Alert) int {
			if c := strings.Compare(a.RuleID, b.RuleID); c != 0 {
				return c
			}
			return strings.Compare(a.Revision, b.Revision)
		})
	}
	return index
}

type scope struct {
	workspace, source, host, user, device string
}

func scopeOf(e model.Event) scope {
	var device string
	if e.Product == "bluesoc-endpoint" && e.Source == "authenticated-endpoint" {
		device, _ = e.Attrs["device_id"].(string)
	}
	return scope{e.Workspace, e.Source, e.Host, e.User, device}
}

type bucket struct {
	scope
	start time.Time
}
type groupKey struct {
	bucket
	rule, revision string
}

func (key groupKey) newCase(size time.Duration) model.Case {
	start := key.start.Format(time.RFC3339)
	// Framing with a JSON array avoids collisions between untrusted strings
	// containing delimiters. Late arrivals don't affect the group identity.
	identity := []string{key.workspace, key.source, key.host, key.user, start, key.rule, key.revision}
	if key.device != "" {
		identity = append(identity, "device", key.device)
	}
	// Preserve existing five-minute case IDs across upgrades.
	if size != 5*time.Minute {
		identity = append(identity, size.String())
	}
	data, _ := json.Marshal(identity)
	sum := sha256.Sum256(data)
	return model.Case{
		ID: "case-" + hex.EncodeToString(sum[:16]), Workspace: key.workspace, Source: key.source,
		Host: key.host, User: key.user, Start: start, End: key.start.Add(size).Format(time.RFC3339),
		Version: 1, Disposition: "open", Notes: []string{},
	}
}

// Group creates one incident per rule revision and host/user within each fixed
// five-minute UTC interval [start,end). Attach all events in the same context,
// including observations that precede the first alert or arrive out of order.
func Group(events []model.Event, alerts []model.Alert) []model.Case {
	return group(events, alerts, 5*time.Minute)
}

func ValidateWindow(minutes int) error {
	if minutes != 1 && minutes != 5 {
		return errors.New("choose a 1 or 5 minute UTC window")
	}
	return nil
}

// GroupMinutes uses the fixed UTC interval recorded for a workspace.
func GroupMinutes(events []model.Event, alerts []model.Alert, minutes int) ([]model.Case, error) {
	if err := ValidateWindow(minutes); err != nil {
		return nil, err
	}
	return group(events, alerts, time.Duration(minutes)*time.Minute), nil
}

func group(events []model.Event, alerts []model.Alert, bucketSize time.Duration) []model.Case {
	cases := []model.Case{}
	rows := ordered(events, "")
	visible := visibleIndex(rows)
	matches := alertsByEvent(rows, visible, alerts)
	context := make(map[bucket][]string)
	positions := make(map[groupKey]int)
	for _, row := range rows {
		id := row.event.ID
		if visible[id] < 0 {
			continue
		}
		b := bucket{scopeOf(row.event), row.at.Truncate(bucketSize)}
		context[b] = append(context[b], id)
		for _, a := range matches[id] {
			key := groupKey{b, a.RuleID, a.Revision}
			i, ok := positions[key]
			if !ok {
				i = len(cases)
				positions[key] = i
				cases = append(cases, key.newCase(bucketSize))
			}
			cases[i].Alerts = append(cases[i].Alerts, a)
		}
	}
	for key, i := range positions {
		ids := slices.Clone(context[key.bucket])
		seen := make(map[string]bool, len(ids))
		for _, id := range ids {
			seen[id] = true
		}
		for _, alert := range cases[i].Alerts {
			for _, id := range alert.EvidenceIDs {
				if !seen[id] {
					ids = append(ids, id)
					seen[id] = true
				}
			}
		}
		cases[i].EventIDs = ids
	}
	return cases
}
