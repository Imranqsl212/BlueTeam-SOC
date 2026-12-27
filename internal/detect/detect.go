// Package detect implements the small Sigma subset documented in MATRIX.md.
package detect

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"bluesoc/internal/model"
)

const (
	EngineVersion  = "sigma-lite/1"
	MappingVersion = "event-attrs/2"
)

type Rule struct {
	ID, Title, Digest string
	// Techniques lists ATT&CK IDs declared by the author, in source order.
	// These are syntactic references, without catalog verification.
	Techniques               []string
	product, kind, selection string
	predicates               []criterion
}

// A criterion contains one field operation and its immutable OR alternatives.
// Compiled literal searches never become part of a public trace.
type criterion struct {
	Predicate
	options []literal
	list    bool
}

type literal struct {
	text   string
	search *regexp.Regexp
}

type Predicate struct {
	Field     string `json:"field"`
	Op        string `json:"op"`
	Expected  string `json:"expected"`
	Actual    string `json:"actual"`
	State     string `json:"state"`
	NonString bool   `json:"non_string,omitempty"`
	// For a list, Expected is a JSON array string. MatchedIndex names the
	// first matching alternative (zero-based), or -1 when none matched.
	MatchedIndex *int `json:"matched_index,omitempty"`
}

type Trace struct {
	Match      bool        `json:"match"`
	Reason     string      `json:"reason"`
	Predicates []Predicate `json:"predicates"`
}

// EventKind is the normalized kind selected by the rule's logsource.
func (r *Rule) EventKind() string { return r.kind }

// Fields lists the attribute keys read by this rule in declaration order.
func (r *Rule) Fields() []string {
	fields := make([]string, 0, len(r.predicates))
	seen := map[string]bool{}
	for _, p := range r.predicates {
		if !seen[p.Field] {
			fields = append(fields, p.Field)
			seen[p.Field] = true
		}
	}
	return fields
}

// Keep the original numeric observation intact. Only the service reader's
// bounded HTTP status has a derived class. User-supplied text under the same
// name cannot override a measured result.
func httpClass(value any) any {
	var code int64
	switch v := value.(type) {
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return nil
		}
		code = n
	case float64:
		if v != float64(int64(v)) {
			return nil
		}
		code = int64(v)
	case int:
		code = int64(v)
	case int64:
		code = v
	default:
		return nil
	}
	if code < 100 || code > 599 {
		return nil
	}
	return strconv.FormatInt(code/100, 10) + "xx"
}

// Eval always visits the entire selection after source filtering. Each call
// owns its traces, so different snapshots can share the same parsed rule.
func (r *Rule) Eval(e model.Event) Trace {
	if r == nil || len(r.predicates) == 0 {
		return Trace{Reason: "Rule unavailable. Parse a supported rule first.", Predicates: []Predicate{}}
	}
	if !strings.EqualFold(e.Product, r.product) || e.Kind != r.kind {
		return Trace{Reason: "Source mismatch. Requires " + r.product + " / " + r.kind + ".", Predicates: []Predicate{}}
	}

	t := Trace{Predicates: make([]Predicate, len(r.predicates))}
	var missing, failed []string
	for i, c := range r.predicates {
		p := c.Predicate
		value := e.Attrs[p.Field]
		if p.Field == "http_status_class" && strings.EqualFold(e.Product, "bluesoc-service") && e.Kind == "http_request" {
			value = httpClass(e.Attrs["status"])
		}
		actual, isString := value.(string)
		index := -1
		if isString {
			for j, option := range c.options {
				if option.matches(actual, p.Op) {
					index = j
					break
				}
			}
		}
		if c.list {
			p.MatchedIndex = new(int)
			*p.MatchedIndex = index
		}
		switch {
		case value == nil:
			p.State = "missing"
			missing = append(missing, p.Field)
		case !isString:
			p.NonString = true
			p.State = "fail"
			failed = append(failed, p.Field+" (expected string)")
		case index >= 0:
			p.State = "pass"
		default:
			p.State = "fail"
			failed = append(failed, p.Field)
		}
		p.Actual = actual
		t.Predicates[i] = p
	}
	if len(missing) > 0 {
		t.Reason = "Missing telemetry for " + strings.Join(missing, ", ") + "."
	}
	if len(failed) > 0 {
		t.Reason = strings.TrimSpace(t.Reason + " Failed predicate on " + strings.Join(failed, ", ") + ".")
	}
	if t.Reason == "" {
		t.Match = true
		t.Reason = "All predicates in " + r.selection + " passed for " + r.product + " / " + r.kind + "."
	}
	return t
}

func (l literal) matches(actual, op string) bool {
	if l.search != nil {
		return l.search.MatchString(actual)
	}
	if op == "endswith" {
		// EqualFold can compare runes of different byte lengths. Walk back by
		// runes so a short suffix never requires copying the full event value.
		start := len(actual)
		for range l.text {
			if start == 0 {
				return false
			}
			_, size := utf8.DecodeLastRuneInString(actual[:start])
			start -= size
		}
		actual = actual[start:]
	}
	return strings.EqualFold(actual, l.text)
}
