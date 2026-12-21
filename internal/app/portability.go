package app

import (
	"bluesoc/internal/access"
	"bluesoc/internal/bundle"
	"bluesoc/internal/ingest"
	"database/sql"
	"errors"
	"net/http"
	"strings"
)

func portability(tx *sql.Tx, w, path string, r *http.Request) (any, error) {
	var p struct{ ID, Data string }
	if err := body(r, &p); err != nil {
		return nil, err
	}
	if path == "bundles/open" && !access.MayCreate(r.Context()) {
		return nil, createDenied
	}
	if path == "bundles/preview" {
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
		data, err := bundle.Export(bundle.Case{Events: events, A: a, B: t.Rule, Positive: t.Positive, Negative: t.Negative})
		if err != nil {
			return nil, err
		}
		return obj{"data": string(data)}, nil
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
