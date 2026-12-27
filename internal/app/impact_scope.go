package app

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"bluesoc/internal/detect"
	"bluesoc/internal/ingest"
	"bluesoc/internal/ruleimpact"
	"bluesoc/internal/serviceid"
	"bluesoc/internal/team"
)

// The high-water rowid is internal. It pins an append-only prefix without
// keeping the single SQLite connection checked out during evaluation.
// A service expiry is monotonic and invalidates an in-flight history check.
func (s *Store) prepareImpact(ctx context.Context, tx *sql.Tx, w, actor, role string, in impactRequest, p *impactPlan, load bool) error {
	c := &p.record.Check
	c.impactSummary = impactSummary{Workspace: w, Author: actor, Role: role, CaseID: in.CaseID, Scope: in.Scope, Action: "inspect"}
	c.Input = in
	var summary string
	if err := tx.QueryRowContext(ctx, "SELECT source,a,summary FROM spaces WHERE w=?", w).Scan(&p.source, &c.Active, &summary); err != nil {
		return err
	}
	original, err := scopedCase(ctx, tx, w, in.CaseID)
	if err != nil {
		return err
	}
	if original.Workspace != w || original.Source != p.source {
		return team.ErrDenied
	}
	c.CaseVersion = original.Version
	if original.Superseded {
		p.limit("superseded_case")
	}
	c.Version = hash(c.Active)
	var guard any
	if serviceid.Workspace(w) && p.source == serviceid.Source {
		issue, e := serviceIssue(ctx, tx, w, original.Host, in.CaseID)
		if e != nil {
			return e
		}
		if issue.Truncated || issue.Confidence == "limited" {
			p.limit("partial_case")
		}
		c.Training = issue.Example
		c.Service = original.Host
		item, e := s.serviceItemBase(ctx, tx, w, c.Service)
		if e != nil {
			return e
		}
		c.Environment = item.Environment
		c.Active, e = caseRule(tx, w, original)
		if e != nil {
			return e
		}
		base, e := detect.Parse(c.Active)
		if e != nil {
			return e
		}
		c.Version = "initial-" + base.Digest
		var rule, revision string
		e = tx.QueryRow("SELECT rule,revision FROM service_filters WHERE w=? AND sid=? AND rule_id=?", w, c.Service, base.ID).Scan(&rule, &revision)
		if e == nil && !c.Training {
			c.Active, c.Version = rule, revision
		} else if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		// A case or test has explicit membership. A history scan additionally
		// needs intact source coverage and retention for this specific site.
		if in.Scope == "history" {
			var retired bool
			if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM service_expired WHERE w=? AND sid=?)", w, c.Service).Scan(&retired); err != nil {
				return err
			}
			if retired {
				p.limit("history_expired")
			}
			present := map[string]bool{}
			for _, src := range item.Sources {
				if reservedExample(src.ID) != c.Training || (src.Format != "nginx" && src.Format != "app") {
					continue
				}
				if src.Accepted > 0 {
					present[src.Format] = true
				}
				switch src.Status {
				case "waiting", "offline", "error", "paused", "revoked", "delayed":
					p.limit("source_unavailable")
				}
				if src.Gap != "" || src.Invalid > 0 || src.Conflicts > 0 {
					p.limit("source_gap")
				}
			}
			if !present["nginx"] || !present["app"] {
				p.limit("source_missing")
			}
		}
		if load {
			if err = tx.QueryRow("SELECT coalesce(max(rowid),0) FROM service_events WHERE w=? AND sid=?", w, c.Service).Scan(&p.ceiling); err != nil {
				return err
			}
			if err = tx.QueryRow("SELECT position FROM service_spaces WHERE w=?", w).Scan(&c.HighWater); err != nil {
				return err
			}
		}
		guard = []any{item.serviceDefinition, issue.Rule, issue.Status, issue.Route, issue.Example, issue.EvidenceAt}
		if !c.Training {
			if s.teamDB == nil && (role == "admin" || role == "local" && s.serviceAuth == nil) {
				c.Action = "monitor"
			}
			if role == "analyst" && s.teamDB != nil {
				c.Action = "submit"
			}
		}
	} else {
		if err = tx.QueryRow("SELECT coalesce(max(rowid),0) FROM events WHERE w=?", w).Scan(&p.ceiling); err != nil {
			return err
		}
		if err = tx.QueryRow("SELECT count(*) FROM events WHERE w=? AND rowid<=?", w, p.ceiling).Scan(&c.HighWater); err != nil {
			return err
		}
		var sum ingest.Summary
		if err = decode(summary, &sum); err != nil {
			return err
		}
		var gap bool
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM history WHERE w=? AND case_id='@impact-gap')", w).Scan(&gap); err != nil {
			return err
		}
		if (gap || sum.Invalid > 0 || sum.Conflicts > 0) && in.Scope == "history" {
			p.limit("source_gap")
		}
		if p.source == fleetSource {
			p.limit("unsupported_live_source")
		}
		if c.HighWater > maxRows {
			p.limit("event_limit")
		}
		guard = []any{p.ceiling, c.HighWater}
		if s.teamDB == nil && (role == "local" || role == "admin") && p.source != fleetSource {
			c.Action = "copy"
		}
		if strings.HasPrefix(w, "stream-") {
			f, e := latestFileRule(tx, w)
			if e != nil {
				return e
			}
			if f.Change != "" {
				c.Version = f.Change
			}
			var raw string
			if err = tx.QueryRow("SELECT data FROM history WHERE w=? AND case_id='@file' ORDER BY rowid DESC LIMIT 1", w).Scan(&raw); err != nil {
				return err
			}
			var cursor fileCursor
			if decode(raw, &cursor) != nil || cursor.Lines < 1 {
				return impactStale
			}
			c.HighWater = int64(cursor.Lines)
			guard = cursor
			if c.Action == "copy" {
				c.Action = "stream"
			}
		}
	}
	base, err := detect.Parse(c.Active)
	if err != nil {
		return err
	}
	candidate, err := detect.Parse(in.Rule)
	if err != nil {
		return err
	}
	if base.ID != candidate.ID {
		return errors.New("keep the same rule ID when comparing revisions")
	}
	c.RuleID = base.ID
	tests, limited, err := impactInventory(ctx, tx, w, c.Service, c.Training, base.ID)
	if err != nil {
		return err
	}
	p.tests = tests
	if limited {
		p.limit("test_limit")
	}
	c.TestDigest = hash(encode(tests))
	if err = p.applyLabels(); err != nil {
		return err
	}
	// A different incident can veto a site-wide replacement. It cannot be
	// the only justification for authorizing a change on this incident.
	required := make(map[string]bool, len(c.Positive))
	for _, id := range c.Positive {
		required[id] = true
	}
	for _, id := range original.EventIDs {
		if required[id] {
			c.RequiredHere = true
			break
		}
	}
	if load && in.Scope == "test" {
		t, events, e := frozen(tx, w, in.TestID)
		if e != nil {
			return e
		}
		if t.CaseID != original.ID || t.Snapshot != hash(encode(events)) {
			return impactStale
		}
		p.evidence = events
	} else if load && in.Scope == "case" {
		if len(original.EventIDs) > maxRows {
			p.limit("event_limit")
		} else {
			p.evidence, err = evidence(tx, original)
			if err != nil {
				return err
			}
			if len(p.evidence) != len(original.EventIDs) {
				p.limit("partial_case")
			}
		}
	}
	for _, e := range p.evidence {
		if c.Service != "" && (e.Host != c.Service || trainingEvent(e) != c.Training || e.Attrs["environment"] != c.Environment) {
			return team.ErrDenied
		}
	}
	p.record.Binding = hash(encode([]any{w, actor, role, p.source, guard, c.Version, base.Digest, original.Version, original.EventIDs, c.TestDigest, p.limitations, detect.EngineVersion, detect.MappingVersion, ruleimpact.CoverageVersion}))
	return nil
}

// Saved tests are scoped to a single rule and, for the service journal, a
// single site and data class. Never let a selected test hide a second one.
func impactInventory(ctx context.Context, tx *sql.Tx, w, sid string, example bool, ruleID string) ([]Test, bool, error) {
	query := "SELECT data,length(cast(events AS blob)) FROM tests WHERE w=?"
	args := []any{w}
	if sid != "" {
		query += " AND json_extract(events,'$[0].host')=? AND (json_extract(events,'$[0].attrs.source_id') IN ('example-nginx','example-app'))=?"
		args = append(args, sid, example)
	}
	rows, err := tx.QueryContext(ctx, query+" ORDER BY id LIMIT 129", args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	tests := []Test{}
	var bytes, n int
	for rows.Next() {
		var raw string
		var size int
		if err = rows.Scan(&raw, &size); err != nil {
			return nil, false, err
		}
		n++
		bytes += len(raw) + size
		if n > impactTests || bytes > impactEvidenceBytes {
			return tests, true, nil
		}
		var t Test
		if decode(raw, &t) != nil || len(t.Positive) == 0 || size < 2 {
			return nil, false, impactStale
		}
		rule, e := detect.Parse(t.Rule)
		if e != nil {
			return nil, false, e
		}
		if rule.ID == ruleID {
			tests = append(tests, t)
		}
	}
	return tests, false, rows.Err()
}

func (p *impactPlan) applyLabels() error {
	c := &p.record.Check
	c.Positive, c.Negative = []string{}, []string{}
	seen := map[string]bool{}
	add := func(ids []string, value bool) error {
		for _, id := range ids {
			if prior, ok := seen[id]; ok {
				if prior != value {
					return errors.New("a required event cannot also be excluded")
				}
				continue
			}
			seen[id] = value
			if value {
				c.Positive = append(c.Positive, id)
			} else {
				c.Negative = append(c.Negative, id)
			}
		}
		return nil
	}
	found := c.Input.TestID == ""
	for _, t := range p.tests {
		if t.CaseID != c.CaseID || (c.Input.TestID != "" && t.ID != c.Input.TestID) {
			continue
		}
		found = true
		if err := add(t.Positive, true); err != nil {
			return err
		}
		if err := add(t.Negative, false); err != nil {
			return err
		}
	}
	if !found {
		return sql.ErrNoRows
	}
	if err := add(c.Input.Positive, true); err != nil {
		return err
	}
	return add(c.Input.Negative, false)
}
