package app

import (
	"database/sql"
	"errors"

	"bluesoc/internal/detect"
	"bluesoc/internal/model"
	"go.yaml.in/yaml/v3"
)

type coverageField struct {
	Name      string `json:"name"`
	Text      int    `json:"text"`
	Missing   int    `json:"missing"`
	OtherType int    `json:"other_type"`
}

type techniqueRef struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// Enterprise ATT&CK technique names checked against the corresponding
// https://attack.mitre.org/techniques/ pages. A known ID does not establish
// that a given rule detects the technique. Keep unlisted references visible.
var localTechniques = map[string]string{
	"T1021": "Remote Services", "T1053": "Scheduled Task/Job",
	"T1059": "Command and Scripting Interpreter", "T1059.001": "PowerShell",
	"T1059.004": "Unix Shell", "T1078": "Valid Accounts", "T1098": "Account Manipulation",
	"T1110": "Brute Force", "T1543": "Create or Modify System Process",
	"T1543.002": "Systemd Service", "T1543.003": "Windows Service",
}

type coverageReport struct {
	Techniques          []techniqueRef  `json:"techniques"`
	Workspace           string          `json:"workspace"`
	Source              string          `json:"source"`
	AsOf                string          `json:"as_of"`
	Engine              string          `json:"engine"`
	Mapping             string          `json:"mapping"`
	ExecutableRevisions int             `json:"executable_revisions"`
	SkippedRevisions    int             `json:"skipped_revisions"`
	RuleIDs             int             `json:"rule_ids"`
	ActiveID            string          `json:"active_id"`
	ActiveDigest        string          `json:"active_digest"`
	ActiveRecorded      string          `json:"active_recorded"`
	Product             string          `json:"product"`
	Category            string          `json:"category"`
	Events              int             `json:"events"`
	Sources             int             `json:"sources"`
	Kinds               int             `json:"kinds"`
	FirstEvent          string          `json:"first_event"`
	LastEvent           string          `json:"last_event"`
	Eligible            int             `json:"eligible"`
	Matches             int             `json:"matches"`
	Fields              []coverageField `json:"fields"`
	Tests               int             `json:"tests"`
	ActiveTests         int             `json:"active_tests"`
	AttackReferences    int             `json:"attack_references"`
	VerifiedTechniques  int             `json:"verified_techniques"`
}

// The inventory, event projection and saved-test counts share a single scoped
// transaction. Only tags on the active revision contribute to the report.
func coverage(tx *sql.Tx, w string) (any, error) {
	out := coverageReport{Workspace: w, AsOf: now(), Engine: detect.EngineVersion, Mapping: detect.MappingVersion}
	var text string
	if err := tx.QueryRow("SELECT source,a FROM spaces WHERE w=?", w).Scan(&out.Source, &text); err != nil {
		return nil, err
	}
	active, err := detect.Parse(text)
	if err != nil {
		return nil, errors.New("active revision is unsupported")
	}
	// Read labels only after validation. The evaluator owns all source matching.
	var labels struct {
		Logsource struct{ Product, Category string }
	}
	if err = yaml.Unmarshal([]byte(text), &labels); err != nil {
		return nil, errors.New("cannot read the active log source")
	}
	out.Product, out.Category = labels.Logsource.Product, labels.Logsource.Category
	out.ActiveID, out.ActiveDigest = active.ID, active.Digest
	out.Techniques = make([]techniqueRef, 0, len(active.Techniques))
	for _, id := range active.Techniques {
		name, known := localTechniques[id]
		out.Techniques = append(out.Techniques, techniqueRef{id, name})
		if known {
			out.VerifiedTechniques++
		}
	}
	out.AttackReferences = len(out.Techniques)
	for _, name := range active.Fields() {
		out.Fields = append(out.Fields, coverageField{Name: name})
	}
	if err = out.countRevisions(tx); err != nil {
		return nil, err
	}
	if err = out.countEvents(tx, active); err != nil {
		return nil, err
	}
	// A saved regression records expectations for exact YAML bytes. It does
	// not record a run date, and counting it must not trigger a replay.
	if err = tx.QueryRow(`SELECT count(*), count(*) FILTER (WHERE json_extract(data,'$.rule')=?)
		FROM tests WHERE w=?`, text, w).Scan(&out.Tests, &out.ActiveTests); err != nil {
		return nil, err
	}
	return out, nil
}

func (out *coverageReport) countRevisions(tx *sql.Tx) error {
	rows, err := tx.Query("SELECT digest,stamp,rule FROM revisions WHERE w=?", out.Workspace)
	if err != nil {
		return err
	}
	defer rows.Close()
	ids := make(map[string]struct{})
	for rows.Next() {
		var digest, stamp, text string
		if err = rows.Scan(&digest, &stamp, &text); err != nil {
			return err
		}
		rule, parseErr := detect.Parse(text)
		if parseErr != nil || rule.Digest != digest {
			out.SkippedRevisions++
			continue
		}
		out.ExecutableRevisions++
		ids[rule.ID] = struct{}{}
		if rule.Digest == out.ActiveDigest {
			out.ActiveRecorded = stamp
		}
	}
	out.RuleIDs = len(ids)
	return rows.Err()
}

func (out *coverageReport) countEvents(tx *sql.Tx, active *detect.Rule) error {
	rows, err := tx.Query("SELECT data FROM events WHERE w=? ORDER BY ts,id", out.Workspace)
	if err != nil {
		return err
	}
	defer rows.Close()
	kinds := make(map[string]struct{})
	for rows.Next() {
		var data string
		var event model.Event
		if err = rows.Scan(&data); err != nil {
			return err
		}
		if decode(data, &event) != nil || event.Workspace != out.Workspace || event.Source != out.Source {
			return errors.New("stored event does not match the coverage scope")
		}
		// Lite enforces one configured source. Empty workspaces have no observed source.
		if out.Events == 0 {
			out.Sources = 1
			out.FirstEvent = event.TS
		}
		out.Events++
		out.LastEvent = event.TS
		kinds[event.Kind] = struct{}{}
		trace := active.Eval(event)
		if len(trace.Predicates) == 0 {
			continue
		}
		out.Eligible++
		if trace.Match {
			out.Matches++
		}
		// Fields() deduplicates attributes used by multiple predicates.
		for i := range out.Fields {
			field := &out.Fields[i]
			switch event.Attrs[field.Name].(type) {
			case nil:
				field.Missing++
			case string:
				field.Text++
			default:
				field.OtherType++
			}
		}
	}
	out.Kinds = len(kinds)
	return rows.Err()
}
