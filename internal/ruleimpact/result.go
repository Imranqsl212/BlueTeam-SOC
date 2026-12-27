package ruleimpact

import (
	"encoding/json"
	"strings"
	"time"

	"bluesoc/internal/detect"
	"bluesoc/internal/model"
)

// CoverageVersion is part of the approval binding. A previously positive
// comparison must be rerun when the required evidence changes.
const CoverageVersion = "rule-coverage/3"

type revision struct {
	rule             *detect.Rule
	matchedSource    bool
	selectorExcluded bool
	fields           map[string]bool
	nonString        bool
}

func newRevision(rule *detect.Rule) revision {
	fields := make(map[string]bool)
	for _, name := range rule.Fields() {
		fields[name] = false
	}
	return revision{rule: rule, fields: fields}
}

func (r *revision) eval(e model.Event) detect.Trace {
	t := r.rule.Eval(e)
	// Sigma Lite evaluates every predicate of a matching logsource even
	// after a failure. An empty trace therefore means a source mismatch.
	if len(t.Predicates) == 0 {
		return t
	}

	// Several sources can share a logsource and even a reader. A single
	// record must satisfy all source selectors to prove field coverage.
	// Use the engine's predicate results, including OR lists and modifiers.
	// Other observations still contribute to counts, exclusions and traces.
	selected := true
	if e.Kind == "http_request" && strings.EqualFold(e.Product, "bluesoc-service") {
		for _, p := range t.Predicates {
			if (p.Field == "reader" || p.Field == "source_id") && p.State != "pass" {
				r.selectorExcluded = true
				selected = false
				break
			}
		}
	}
	r.matchedSource = r.matchedSource || selected
	for _, p := range t.Predicates {
		if selected && p.State != "missing" {
			r.fields[p.Field] = true
		}
		r.nonString = r.nonString || p.NonString
	}
	return t
}

func (r *revision) coverage(c *Comparison, side string) {
	if !r.matchedSource {
		if !r.selectorExcluded {
			c.limit(side + "_source_missing")
		} else if _, byID := r.fields["source_id"]; byID {
			c.limit(side + "_source_id_missing")
		} else {
			c.limit(side + "_reader_missing")
		}
		return
	}
	for _, present := range r.fields {
		if !present {
			c.limit(side + "_field_missing")
			break
		}
	}
	if r.nonString {
		c.limit(side + "_field_not_string")
	}
}

func conditions(trace detect.Trace) []Condition {
	out := make([]Condition, 0, len(trace.Predicates))
	for _, p := range trace.Predicates {
		out = append(out, Condition{Field: p.Field, Op: p.Op, Expected: p.Expected, State: p.State})
	}
	return out
}

func (c *Comparison) record(e model.Event, at time.Time, before, after detect.Trace) {
	r := &c.report
	if before.Match {
		r.BaseMatches++
	}
	if after.Match {
		r.CandidateMatches++
	}
	service, _ := e.Attrs["service"].(string)
	if service != "" && !validID(service) {
		c.limit("bucket_limit")
	} else {
		c.bucket(service, at, before.Match, after.Match)
	}
	expected, labeled := c.labels[e.ID]
	delete(c.labels, e.ID)
	violation := labeled && expected != after.Match
	if !before.Match && !after.Match && !violation || c.remaining < 0 {
		return
	}
	// Account for the actual JSON representation, including any escapes.
	// Never return a partial change or silently drop an expectation.
	idJSON, _ := json.Marshal(e.ID)
	cost := len(idJSON) + 1
	var group *[]string
	var kind string
	switch {
	case before.Match && after.Match:
		group = &r.Retained
	case before.Match:
		group, kind = &r.Removed, "removed"
	case after.Match:
		group, kind = &r.Added, "added"
	}
	if violation {
		cost += len(idJSON) + 1
		if kind == "" {
			kind = "unexpected"
			if expected {
				kind = "missed"
			}
		}
	}
	var change Change
	if kind != "" {
		reason := after.Reason
		if kind == "added" {
			reason = before.Reason
		}
		change = Change{ID: e.ID, Kind: kind, Reason: reason, Before: conditions(before), After: conditions(after)}
		detail, _ := json.Marshal(change)
		cost += len(detail) + 1
	}
	if cost > c.remaining {
		c.remaining = -1
		c.limit("detail_limit")
		return
	}
	c.remaining -= cost
	if group != nil {
		*group = append(*group, e.ID)
	}
	if violation {
		if expected {
			r.Missed = append(r.Missed, e.ID)
		} else {
			r.Unexpected = append(r.Unexpected, e.ID)
		}
	}
	if kind != "" {
		r.Changes = append(r.Changes, change)
	}
}

func (c *Comparison) bucket(service string, at time.Time, base, candidate bool) {
	key := bucketKey{service, at.Truncate(time.Hour).Format(time.RFC3339)}
	i, ok := c.buckets[key]
	if !ok {
		i = len(c.report.Buckets)
		if i >= maxBuckets {
			c.limit("bucket_limit")
			return
		}
		c.buckets[key] = i
		c.report.Buckets = append(c.report.Buckets, Bucket{Service: key.service, Hour: key.hour})
	}
	b := &c.report.Buckets[i]
	if base {
		b.Base++
	}
	if candidate {
		b.Candidate++
	}
}
