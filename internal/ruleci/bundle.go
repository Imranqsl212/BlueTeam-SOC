package ruleci

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"bluesoc/internal/bundle"
	"bluesoc/internal/ruleimpact"
)

// The reviewed case is already normalized. A fresh ingest would assign
// new receipt metadata and change the snapshot.
func compareBundle(ctx context.Context, raw []byte, override string) (ruleimpact.Report, []string, error) {
	var header struct{ Manifest struct{ Version int } }
	invalid := errors.New("select one canonical portable v2 case with intact checksums and reviewed expectations")
	if json.Unmarshal(raw, &header) != nil || header.Manifest.Version != 2 {
		return ruleimpact.Report{}, nil, invalid
	}
	c, err := bundle.Open(raw)
	if err != nil {
		return ruleimpact.Report{}, nil, invalid
	}
	if override != "" {
		c.B = override
	}
	// Open guarantees a nonempty collection of normalized UTC instants. The
	// frozen wire order need not be chronological.
	first := c.Events[0]
	start, _ := time.Parse(time.RFC3339Nano, first.TS)
	end := start
	for _, e := range c.Events[1:] {
		at, _ := time.Parse(time.RFC3339Nano, e.TS)
		if at.Before(start) {
			start = at
		}
		if at.After(end) {
			end = at
		}
	}
	report, err := ruleimpact.Compare(ctx, ruleimpact.Input{
		Workspace: first.Workspace, Source: first.Source, Base: c.A, Candidate: c.B,
		From: start.Format(time.RFC3339Nano), To: end.Format(time.RFC3339Nano),
		Events: c.Events, Positive: c.Positive, Negative: c.Negative,
	})
	if err != nil {
		return ruleimpact.Report{}, nil, safeComparisonError(err)
	}
	for i := range report.Changes {
		redactBundleChange(&report.Changes[i])
	}
	return report, c.Positive, nil
}

// External drafts can put arbitrary strings into field names, selections
// and logsource products. Never echo those strings through detector reasons.
func redactBundleChange(change *ruleimpact.Change) {
	for _, side := range [][]ruleimpact.Condition{change.Before, change.After} {
		for i := range side {
			side[i].Expected = ""
			switch side[i].Field {
			case "Image", "ParentImage", "reader", "auth", "route", "method", "http_status_class", "status", "latency_ms", "decision":
			default:
				side[i].Field = "redacted"
			}
		}
	}
	conditions := change.After
	if change.Kind == "added" {
		conditions = change.Before
	}
	if len(conditions) == 0 {
		change.Reason = "Source mismatch."
		return
	}
	for _, p := range conditions {
		switch p.State {
		case "missing":
			change.Reason = "Missing telemetry for " + p.Field + "."
			return
		case "fail":
			change.Reason = "Failed predicate on " + p.Field + "."
			return
		}
	}
	change.Reason = "All predicates passed."
}
