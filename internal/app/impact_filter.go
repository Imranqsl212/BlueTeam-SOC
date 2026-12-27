package app

import (
	"database/sql"
	"errors"

	"bluesoc/internal/detect"
	"bluesoc/internal/model"
	"bluesoc/internal/serviceid"
)

// A service filter records matches only. It never replaces rate detection,
// modifies an earlier case, sends a notification or changes traffic.
const filterSchema = `
CREATE TABLE IF NOT EXISTS service_filters(
 w TEXT, sid TEXT, rule_id TEXT, revision TEXT NOT NULL, rule TEXT NOT NULL,
 digest TEXT NOT NULL, through INTEGER NOT NULL, checked TEXT NOT NULL,
 author TEXT NOT NULL, reviewer TEXT NOT NULL,
 PRIMARY KEY(w,sid,rule_id), FOREIGN KEY(w,sid) REFERENCES services(w,sid)
);
CREATE TABLE IF NOT EXISTS service_filter_matches(
 w TEXT, sid TEXT NOT NULL, id TEXT, revision TEXT NOT NULL, position INTEGER NOT NULL, digest TEXT NOT NULL,
 PRIMARY KEY(w,id,revision), FOREIGN KEY(w,id) REFERENCES service_events(w,id) ON DELETE CASCADE,
 FOREIGN KEY(w,sid) REFERENCES services(w,sid)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS service_filter_recent ON service_filter_matches(w,sid,revision,position DESC);
`

type eventFilter struct {
	rule     *detect.Rule
	revision string
	through  int64
}

func activeFilters(tx *sql.Tx, w, sid string) ([]eventFilter, error) {
	rows, err := tx.Query("SELECT rule_id,revision,rule,digest,through FROM service_filters WHERE w=? AND sid=? ORDER BY rule_id", w, sid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []eventFilter
	for rows.Next() {
		var raw, digest, id string
		var f eventFilter
		if err = rows.Scan(&id, &f.revision, &raw, &digest, &f.through); err != nil {
			return nil, err
		}
		f.rule, err = detect.Parse(raw)
		if err != nil || f.rule.Digest != digest || f.rule.ID != id || f.through < 0 || len(f.revision) != 24 {
			return nil, errServiceMode
		}
		result = append(result, f)
	}
	return result, rows.Err()
}

func recordFilterMatches(tx *sql.Tx, e model.Event, position int64, filters []eventFilter) error {
	if trainingEvent(e) {
		return nil
	}
	for _, f := range filters {
		if position <= f.through || !f.rule.Eval(e).Match {
			continue
		}
		if _, err := tx.Exec("INSERT INTO service_filter_matches VALUES(?,?,?,?,?,?)", e.Workspace, e.Host, e.ID, f.revision, position, f.rule.Digest); err != nil {
			return err
		}
	}
	return nil
}

func installFilter(tx *sql.Tx, c *impactCheck) error {
	if !serviceid.Workspace(c.Workspace) || c.Training || c.Service == "" || c.Stage != "active" {
		return impactBlocked
	}
	candidate, err := recordRule(tx, c.Workspace, c.Input.Rule)
	if err != nil {
		return err
	}
	if err = tx.QueryRow("SELECT position FROM service_spaces WHERE w=?", c.Workspace).Scan(&c.Through); err != nil {
		return err
	}
	if c.Through < c.HighWater || candidate.Digest != c.Report.CandidateDigest {
		return impactStale
	}
	_, err = tx.Exec(`INSERT INTO service_filters VALUES(?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT(w,sid,rule_id) DO UPDATE SET revision=excluded.revision,rule=excluded.rule,digest=excluded.digest,
 through=excluded.through,checked=excluded.checked,author=excluded.author,reviewer=excluded.reviewer`,
		c.Workspace, c.Service, candidate.ID, c.ID, c.Input.Rule, candidate.Digest, c.Through, c.Decided, c.Author, c.Reviewer)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO service_history(w,sid,case_id,stamp,actor,action,details)
 VALUES(?,?,?,?,?,'filter_activated',?)`, c.Workspace, c.Service, c.CaseID, c.Decided, c.Reviewer,
		encode(obj{"report": c.ID, "digest": candidate.Digest, "through": c.Through, "author": c.Author, "snapshot": c.Report.Snapshot}))
	return err
}

type filterSummary struct {
	Service  string   `json:"service"`
	RuleID   string   `json:"rule_id"`
	Revision string   `json:"revision"`
	Title    string   `json:"title"`
	Rule     string   `json:"rule"`
	Digest   string   `json:"digest"`
	Through  int64    `json:"through"`
	At       string   `json:"at"`
	Author   string   `json:"author"`
	Reviewer string   `json:"reviewer"`
	Matches  int      `json:"matches"`
	Recent   []string `json:"recent"`
}

func filterSummaries(tx *sql.Tx, w string) ([]filterSummary, error) {
	result := []filterSummary{}
	if !serviceid.Workspace(w) {
		return result, nil
	}
	rows, err := tx.Query(`SELECT f.sid,f.rule_id,f.revision,f.rule,f.digest,f.through,f.checked,f.author,f.reviewer,
  (SELECT count(*) FROM service_filter_matches m WHERE m.w=f.w AND m.sid=f.sid AND m.revision=f.revision),
  (SELECT json_group_array(id) FROM (SELECT id FROM service_filter_matches m WHERE m.w=f.w AND m.sid=f.sid AND m.revision=f.revision ORDER BY position DESC LIMIT 10))
 FROM service_filters f WHERE w=? ORDER BY f.checked DESC,f.sid`, w)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var f filterSummary
		var recent string
		if err = rows.Scan(&f.Service, &f.RuleID, &f.Revision, &f.Rule, &f.Digest, &f.Through, &f.At, &f.Author, &f.Reviewer, &f.Matches, &recent); err != nil {
			return nil, err
		}
		rule, e := detect.Parse(f.Rule)
		if e != nil || rule.ID != f.RuleID || rule.Digest != f.Digest || decode(recent, &f.Recent) != nil {
			return nil, errors.New("invalid saved observation filter")
		}
		f.Title = rule.Title
		result = append(result, f)
	}
	return result, rows.Err()
}
