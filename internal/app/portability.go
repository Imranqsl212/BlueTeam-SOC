package app

import (
	"bluesoc/internal/access"
	"bluesoc/internal/bundle"
	"bluesoc/internal/detect"
	"bluesoc/internal/ingest"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
)

func portability(tx *sql.Tx, w, path string, r *http.Request) (any, error) {
	if path == "bundles/preview" {
		var p struct {
			ID      string `json:"id"`
			Mapping string `json:"mapping"`
		}
		if err := body(r, &p); err != nil {
			return nil, err
		}
		export := bundle.Export
		switch p.Mapping {
		case "", detect.MappingVersion:
		case "event-attrs/1":
			export = bundle.ExportForRC3
		default:
			return nil, errors.New("unsupported export mapping")
		}
		t, events, err := frozen(tx, w, p.ID)
		if err != nil {
			return nil, err
		}
		c, err := caseByID(tx, w, t.CaseID)
		if err != nil {
			return nil, err
		}
		a, err := caseRule(tx, w, c)
		if err != nil {
			return nil, err
		}
		data, err := export(bundle.Case{Events: events, A: a, B: t.Rule, Positive: t.Positive, Negative: t.Negative})
		if err != nil {
			return nil, err
		}
		preview := obj{"data": string(data)}
		// Preserve the original single-field envelope for clients that
		// forward it to inspect or open without selecting a target.
		if p.Mapping != "" {
			rule, err := detect.Parse(t.Rule)
			if err != nil {
				return nil, err
			}
			preview["supports_rc3"] = !slices.Contains(rule.Fields(), "http_status_class")
		}
		return preview, nil
	}
	var p struct {
		Data string `json:"data"`
	}
	if err := body(r, &p); err != nil {
		return nil, err
	}
	if path == "bundles/open" && !access.MayCreate(r.Context()) {
		return nil, createDenied
	}
	b, err := bundle.Open([]byte(p.Data))
	if err != nil {
		return nil, err
	}
	if path == "bundles/inspect" {
		return obj{"count": len(b.Events), "positive": b.Positive, "negative": b.Negative}, nil
	}
	var lines strings.Builder
	for _, e := range b.Events {
		row := obj{"id": e.ID, "ts": e.TS, "kind": e.Kind, "host": e.Host, "user": e.User, "proc": e.Proc, "parent": e.Parent, "product": e.Product}
		for k, v := range e.Attrs {
			row[k] = v
		}
		lines.WriteString(encode(row) + "\n")
	}
	w = "review-" + uid()[:12]
	sum, err := load(tx, ingest.Settings{Workspace: w, Source: b.Events[0].Source}, strings.NewReader(lines.String()), b.A, b.B)
	if err != nil {
		return nil, err
	}
	cs, err := cases(tx, w)
	if err != nil {
		return nil, err
	}
	if len(cs) != 1 || sum.Accepted != len(b.Events) || len(cs[0].EventIDs) != len(b.Events) {
		return nil, errors.New("bundle does not reproduce a single incident")
	}
	pvw, _, err := preview(tx, w, cs[0].ID, b.B)
	if err != nil {
		return nil, err
	}
	t, err := saveTest(tx, w, Test{"", cs[0].ID, b.B, b.Positive, b.Negative, pvw.Candidate.Snapshot})
	return obj{"workspace": w, "test": t, "matches": pvw.Candidate.Matches}, err
}
