package app

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	gw "bluesoc/internal/servicegateway"
	"bluesoc/internal/servicesignals"
	"bluesoc/internal/team"
)

// This journal belongs to the one explicitly configured lab writer. Team's
// shared grants and live case version are rechecked before dispatch. A second
// panel cannot write the same lab state or select an executor through HTTP.
type actionProposal struct {
	ID            string `json:"id"`
	Revision      string `json:"revision"`
	CaseID        string `json:"case_id"`
	Service       string `json:"service"`
	Environment   string `json:"environment"`
	Route         string `json:"route"`
	Profile       string `json:"profile"`
	Duration      int    `json:"duration_seconds"`
	PolicyVersion string `json:"policy_version"`
	Evidence      int    `json:"evidence_version"`
	Expires       string `json:"expires_at"`
	Created       string `json:"created_at"`
	Proposer      string `json:"proposer"`
	Approver      string `json:"approver"`
	Reason        string `json:"reason"`
	Approved      string `json:"approved_at"`
	Started       string `json:"started_at"`
	Ended         string `json:"ended_at"`
	EndReason     string `json:"end_reason"`
	Operation     string `json:"operation_id"`
	Status        string `json:"status"`
}

type actionRecord struct {
	Proposal      actionProposal `json:"proposal"`
	Epoch         string         `json:"epoch"`
	Binding       string         `json:"binding"`
	Forecast      servicePreview `json:"forecast"`
	ActiveVersion string         `json:"active_version"`
	SecondVersion string         `json:"second_version"`
	LastVersion   string         `json:"last_version"`
	StopRequested string         `json:"stop_requested"`
	Effect        serviceEffect  `json:"effect"`
}

type actionEntry struct {
	Actor     string `json:"actor"`
	Action    string `json:"action"`
	At        string `json:"at"`
	CaseID    string `json:"case_id"`
	Operation string `json:"operation_id"`
	Version   string `json:"version"`
	Reason    string `json:"reason"`
}

func (a *actionRecord) seal(w string) string {
	p := a.Proposal
	// Mutable status, receipt times and the actor who will confirm it do not
	// participate in the immutable contents of a pending proposal.
	return hash(encode([]any{"protection/1", w, p.ID, p.CaseID, p.Service, p.Environment, p.Route, p.Profile,
		p.Duration, p.PolicyVersion, p.Evidence, p.Expires, p.Created, p.Proposer, p.Reason, p.Operation, a.Epoch, a.Binding, a.Forecast}))
}
func (p actionProposal) live() bool {
	switch p.Status {
	case "pending", "applying", "active", "rolling_back", "unconfirmed":
		return true
	}
	return false
}
func (p actionProposal) timely(at time.Time) bool {
	begin, a := time.Parse(time.RFC3339Nano, p.Created)
	end, b := time.Parse(time.RFC3339Nano, p.Expires)
	return a == nil && b == nil && !at.Before(begin) && at.Before(end)
}

func (s *Store) labSignature(w, sid string) string {
	// Include operator-selected paths and actor lists without persisting
	// them in the proposal or sending them to the browser.
	nginx, _ := s.services.binding(w, sid, "nginx")
	app, _ := s.services.binding(w, sid, "app")
	return hash(encode([]any{s.services.Lab, nginx, app}))
}

func readAction(tx *sql.Tx, w, sid, caseID, id string) (*actionRecord, error) {
	sqlText := "SELECT plan,status,operation_id,case_id,id FROM service_actions WHERE w=? AND sid=?"
	args := []any{w, sid}
	if caseID != "" {
		sqlText += " AND case_id=?"
		args = append(args, caseID)
	}
	if id != "" {
		sqlText += " AND id=?"
		args = append(args, id)
	}
	var raw, status, operation, cid, key string
	err := tx.QueryRow(sqlText+" ORDER BY rowid DESC LIMIT 1", args...).Scan(&raw, &status, &operation, &cid, &key)
	if errors.Is(err, sql.ErrNoRows) && id == "" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeAction(w, sid, raw, status, operation, cid, key)
}

func decodeAction(w, sid, raw, status, operation, cid, key string) (*actionRecord, error) {
	var a actionRecord
	if decode(raw, &a) != nil || a.Proposal.Revision != a.seal(w) || a.Proposal.Service != sid || a.Proposal.ID != key ||
		a.Proposal.CaseID != cid || a.Proposal.Operation != operation || a.Proposal.Status != status {
		return nil, errServiceMode
	}
	return &a, nil
}

func actionHistory(tx *sql.Tx, w, sid, caseID string) ([]actionEntry, error) {
	where := "w=? AND sid=?"
	args := []any{w, sid}
	if caseID != "" {
		where += " AND case_id=?"
		args = append(args, caseID)
	}
	rows, err := tx.Query(`SELECT actor,action,stamp,case_id,details FROM service_history WHERE `+where+" ORDER BY seq DESC LIMIT 100", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	logs := []actionEntry{}
	for rows.Next() {
		var entry actionEntry
		var raw string
		var body struct {
			Reason    string `json:"reason"`
			Operation string `json:"operation_id"`
			Version   string `json:"version"`
		}
		if err = rows.Scan(&entry.Actor, &entry.Action, &entry.At, &entry.CaseID, &raw); err != nil {
			return nil, err
		}
		if decode(raw, &body) != nil {
			return nil, errServiceMode
		}
		entry.Reason, entry.Operation, entry.Version = body.Reason, body.Operation, body.Version
		logs = append(logs, entry)
	}
	return logs, rows.Err()
}

func logGateway(tx *sql.Tx, w, sid, caseID, actor, action, op, version, reason string) error {
	_, err := tx.Exec(`INSERT INTO service_history(w,sid,case_id,stamp,actor,action,details)
       VALUES(?,?,?,?,?,?,?)`, w, sid, caseID, now(), actor, action, encode(obj{"operation_id": op, "version": version, "reason": reason}))
	return err
}

// Every intent and transition is committed with its matching audit entry.
// A stable immutable revision protects retries and explicit confirmations.
func (a *actionRecord) save(tx *sql.Tx, w, actor, action, reason string) error {
	p := a.Proposal
	if p.Revision != a.seal(w) {
		return stale
	}
	if action == "proposed" {
		_, err := tx.Exec(`INSERT INTO service_actions(w,sid,id,case_id,operation_id,status,plan) VALUES(?,?,?,?,?,?,?)`,
			w, p.Service, p.ID, p.CaseID, p.Operation, p.Status, encode(a))
		if err != nil {
			return err
		}
	} else {
		res, err := tx.Exec(`UPDATE service_actions SET status=?,plan=? WHERE w=? AND sid=? AND id=? AND operation_id=?`, p.Status, encode(a), w, p.Service, p.ID, p.Operation)
		if err != nil {
			return err
		}
		if n, e := res.RowsAffected(); e != nil || n != 1 {
			return stale
		}
	}
	return logGateway(tx, w, p.Service, p.CaseID, actor, action, p.Operation, a.LastVersion, reason)
}

func serviceActionable(issue serviceIncident) bool {
	return issue.Rule == servicesignals.AuthDenials && issue.Status == "open" && issue.Route == gw.Route && issue.Confidence == "paired" &&
		issue.Case != nil && !issue.Case.Superseded && !issue.Truncated && issue.Case.Version >= 1
}

func (s *Store) checkReview(ctx context.Context, w string, a *actionRecord, approver string, dispatch func()) (string, error) {
	p := a.Proposal
	lab := s.services.Lab
	if lab == nil || w != lab.Workspace || p.Service != "shop" || p.Environment != "production" || p.Profile != gw.Profile || p.Route != gw.Route ||
		p.Duration != lab.Seconds || a.Binding != s.labSignature(w, p.Service) {
		return "", stale
	}
	if !p.timely(time.Now()) {
		return "", stale
	}
	if s.teamDB == nil {
		if p.Proposer != "local" || s.serviceAuth != nil || approver != "" && approver != "local" || a.Epoch != "" && a.Epoch != "local" {
			return "", team.ErrDenied
		}
		if dispatch != nil {
			dispatch()
		}
		return "local", nil
	}
	if !s.serviceAuth.ActiveGrant(p.Proposer, "analyst", w) {
		return "", team.ErrDenied
	}
	var reviewers []string
	for _, name := range lab.Approvers {
		if s.serviceAuth.ActiveGrant(name, "approver", w) {
			reviewers = append(reviewers, name)
		}
	}
	return team.ReviewService(ctx, s.teamDB, team.ServiceReview{Workspace: w, CaseID: p.CaseID, Version: p.Evidence, Proposer: p.Proposer,
		Approvers: reviewers, Approver: approver, Epoch: a.Epoch}, dispatch)
}

func oneCase(value string) bool {
	return len(value) == 29 && strings.HasPrefix(value, "case-") && strings.Trim(value[5:], "0123456789abcdef") == ""
}
