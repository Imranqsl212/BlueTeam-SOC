package team

import (
	"sort"
	"strconv"
)

// ReconciliationReport compares the effective grants in one restored store
// with its grant journal. It is advisory only: reconciliation never mutates
// grants or recommends granting access.
type ReconciliationReport struct {
	SchemaVersion int            `json:"schema_version"`
	Completeness  string         `json:"completeness"`
	GrantCount    int            `json:"grant_count"`
	JournalCount  int            `json:"journal_count"`
	Findings      []GrantFinding `json:"findings"`
}

// GrantFinding identifies a mismatch without changing the effective access.
// Actor and workspace are scoped to this report's already authorized target.
type GrantFinding struct {
	Kind      string `json:"kind"`
	Actor     string `json:"actor,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	GrantRole string `json:"grant_role,omitempty"`
	AuditRole string `json:"audit_role,omitempty"`
	AuditID   string `json:"audit_id,omitempty"`
	Detail    string `json:"detail"`
}

// GrantAuditRecord is the minimal grant-journal projection needed for a
// workspace-scoped consistency check.
type GrantAuditRecord struct {
	ID        string
	Workspace string
	Actor     string
	Action    string
	Old       string
	New       string
}

// ReconcileGrantSnapshot checks a consistent snapshot supplied by the caller.
// The caller must read the meta version, grants, and journal in one read-only
// transaction. V1 stores have no journal, so their historical baseline is
// explicitly reported as incomplete rather than inferred or repaired.
func ReconcileGrantSnapshot(version int, grants []Grant, journal []GrantAuditRecord) ReconciliationReport {
	r := ReconciliationReport{
		SchemaVersion: version,
		Completeness:  "complete",
		GrantCount:    len(grants),
		JournalCount:  len(journal),
		Findings:      []GrantFinding{},
	}
	active := make(map[string]Grant, len(grants))
	for _, g := range grants {
		key := grantKey(g.Workspace, g.Actor)
		if !actorID(g.Actor) || !name.MatchString(g.Workspace) || !validRole(g.Role) || active[key].Actor != "" {
			r.Findings = append(r.Findings, GrantFinding{Kind: "conflicting_grant", Actor: g.Actor, Workspace: g.Workspace, GrantRole: g.Role, Detail: "effective grant rows contain an invalid or duplicate subject"})
			continue
		}
		active[key] = g
	}
	if version == 1 {
		r.Completeness = "legacy_incomplete"
		if len(grants) == 0 {
			r.Findings = append(r.Findings, GrantFinding{Kind: "baseline_unavailable", Detail: "legacy store has no grant journal; historical access cannot be reconstructed"})
		} else {
			for _, g := range grants {
				r.Findings = append(r.Findings, GrantFinding{Kind: "baseline_unavailable", Actor: g.Actor, Workspace: g.Workspace, GrantRole: g.Role, Detail: "legacy grant has no historical journal baseline"})
			}
		}
		return r
	}
	if version != 2 {
		r.Completeness = "invalid"
		r.Findings = append(r.Findings, GrantFinding{Kind: "unsupported_schema", Detail: "grant reconciliation requires schema version 1 or 2"})
		return r
	}
	if len(grants) == 0 && len(journal) == 0 {
		r.Completeness = "inconsistent"
		r.Findings = append(r.Findings, GrantFinding{Kind: "missing_journal", Detail: "initialized Team store has no effective grants or grant journal"})
		return r
	}

	type history struct {
		entry GrantAuditRecord
		id    int64
	}
	bySubject := make(map[string][]history)
	seenID := make(map[string]bool, len(journal))
	for _, e := range journal {
		id, err := strconv.ParseInt(e.ID, 10, 64)
		if err != nil || id < 1 || strconv.FormatInt(id, 10) != e.ID || seenID[e.ID] || !actorID(e.Actor) || !name.MatchString(e.Workspace) {
			r.Findings = append(r.Findings, GrantFinding{Kind: "conflicting_journal", Actor: e.Actor, Workspace: e.Workspace, AuditID: e.ID, Detail: "journal contains an invalid, duplicate, or unscoped record"})
			continue
		}
		seenID[e.ID] = true
		bySubject[grantKey(e.Workspace, e.Actor)] = append(bySubject[grantKey(e.Workspace, e.Actor)], history{e, id})
	}

	for key, records := range bySubject {
		sort.Slice(records, func(i, j int) bool { return records[i].id < records[j].id })
		var prior string
		for i, rec := range records {
			e := rec.entry
			if e.Action == "baseline" && i == 0 {
				if r.Completeness == "complete" {
					r.Completeness = "baseline_incomplete"
				}
				r.Findings = append(r.Findings, GrantFinding{Kind: "baseline_incomplete", Actor: e.Actor, Workspace: e.Workspace, GrantRole: e.New, AuditID: e.ID, Detail: "migration baseline records current membership but cannot reconstruct earlier access history"})
			}
			valid := false
			switch e.Action {
			case "seed", "baseline", "grant":
				valid = e.Old == "" && validRole(e.New)
				if i > 0 {
					valid = false
				}
			case "change":
				valid = validRole(e.Old) && validRole(e.New) && e.Old != e.New && prior == e.Old
			case "revoke":
				valid = validRole(e.Old) && e.New == "" && prior == e.Old
			}
			if !valid {
				r.Findings = append(r.Findings, GrantFinding{Kind: "conflicting_journal", Actor: e.Actor, Workspace: e.Workspace, AuditID: e.ID, GrantRole: active[key].Role, AuditRole: e.New, Detail: "journal transition is invalid or does not follow the preceding role"})
			}
			prior = e.New
		}
		last := records[len(records)-1].entry
		g, exists := active[key]
		if exists && last.New == "" {
			r.Findings = append(r.Findings, GrantFinding{Kind: "conflicting_state", Actor: g.Actor, Workspace: g.Workspace, GrantRole: g.Role, AuditRole: last.New, AuditID: last.ID, Detail: "journal records revocation while an effective grant remains"})
		} else if exists && g.Role != last.New {
			r.Findings = append(r.Findings, GrantFinding{Kind: "conflicting_state", Actor: g.Actor, Workspace: g.Workspace, GrantRole: g.Role, AuditRole: last.New, AuditID: last.ID, Detail: "effective grant role differs from the latest journal role"})
		} else if !exists && last.New != "" {
			r.Findings = append(r.Findings, GrantFinding{Kind: "missing_grant", Actor: last.Actor, Workspace: last.Workspace, AuditRole: last.New, AuditID: last.ID, Detail: "journal records an active role but the effective grant row is absent"})
		}
		delete(active, key)
	}
	for _, g := range active {
		r.Findings = append(r.Findings, GrantFinding{Kind: "missing_journal", Actor: g.Actor, Workspace: g.Workspace, GrantRole: g.Role, Detail: "effective grant has no journal record"})
	}
	for _, finding := range r.Findings {
		if finding.Kind != "baseline_incomplete" {
			r.Completeness = "inconsistent"
			break
		}
	}
	sort.Slice(r.Findings, func(i, j int) bool {
		a, b := r.Findings[i], r.Findings[j]
		if a.Workspace != b.Workspace {
			return a.Workspace < b.Workspace
		}
		if a.Actor != b.Actor {
			return a.Actor < b.Actor
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.AuditID < b.AuditID
	})
	return r
}

func grantKey(workspace, actor string) string { return workspace + "\x00" + actor }
