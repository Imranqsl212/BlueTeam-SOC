package app

import (
	"bluesoc/internal/model"
	"database/sql"
	"errors"
	"strings"
)

// SQLite serializes changes with SyncFile. Through includes duplicates.
type fileRule struct {
	Through int    `json:"through"`
	Prior   string `json:"prior"`
	Active  string `json:"active"`
	Initial string `json:"initial"`
	Change  string `json:"change"`
}

func latestFileRule(tx *sql.Tx, w string) (fileRule, error) {
	var f fileRule
	if !strings.HasPrefix(w, "stream-") {
		return f, nil
	}
	var raw string
	err := tx.QueryRow("SELECT data FROM history WHERE w=? AND case_id='@file-rule' ORDER BY rowid DESC LIMIT 1", w).Scan(&raw)
	if err == sql.ErrNoRows {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if decode(raw, &f) != nil || f.Through < 1 || f.Change == "" || len(f.Active) != 64 || len(f.Initial) != 64 {
		return f, errors.New("invalid file rule boundary")
	}
	return f, nil
}

func streamPlan(tx *sql.Tx, w, base, next, snapshot string) (fileRule, string, error) {
	last, err := latestFileRule(tx, w)
	if err != nil {
		return fileRule{}, "", err
	}
	var raw string
	err = tx.QueryRow("SELECT data FROM history WHERE w=? AND case_id='@file' ORDER BY rowid DESC LIMIT 1", w).Scan(&raw)
	if err != nil {
		return fileRule{}, "", err
	}
	var cursor fileCursor
	if decode(raw, &cursor) != nil || cursor.Lines < 1 || cursor.Bytes < 1 || len(cursor.Digest) != 64 || cursor.Lines < last.Through || last.Active != "" && last.Active != base {
		return fileRule{}, "", errors.New("invalid committed file state")
	}
	initial := last.Initial
	if initial == "" {
		initial = base
	}
	f := fileRule{Through: cursor.Lines, Prior: base, Active: next, Initial: initial}
	// A duplicate page advances the cursor without changing the event set.
	// Bind the last change to reject stale requests after A -> B -> A.
	token := hash(encode([]any{"file-rule", w, cursor, last.Change, base, next, snapshot}))
	return f, token, nil
}

func switchFileRule(tx *sql.Tx, w, rule string, f fileRule) error {
	f.Change = uid()
	if _, err := tx.Exec("UPDATE spaces SET b=a,a=? WHERE w=?", rule, w); err != nil {
		return err
	}
	_, err := tx.Exec("INSERT INTO history VALUES(?,'@file-rule',?,?)", w, now(), encode(f))
	return err
}

// Legacy alerts used the workspace label A. The first switch saves its
// original digest without rewriting any case, decision or saved evidence.
func caseRule(tx *sql.Tx, w string, c model.Case) (string, error) {
	if gatewayCase(c) {
		return serviceAPIRuleA, nil
	}
	var text, digest string
	if strings.HasPrefix(w, "stream-") {
		if len(c.Alerts) == 0 {
			return "", errors.New("missing file alert")
		}
		digest = c.Alerts[0].RuleDigest
		if digest == "" {
			f, err := latestFileRule(tx, w)
			if err != nil {
				return "", err
			}
			digest = f.Initial
		}
	}
	if digest == "" {
		err := tx.QueryRow("SELECT a FROM spaces WHERE w=?", w).Scan(&text)
		return text, err
	}
	if err := tx.QueryRow("SELECT rule FROM revisions WHERE w=? AND digest=?", w, digest).Scan(&text); err != nil {
		return "", err
	}
	if hash(text) != digest {
		return "", errors.New("stored file rule digest mismatch")
	}
	return text, nil
}
