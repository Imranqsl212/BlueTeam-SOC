package app

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAssistPlaybookGrammar(t *testing.T) {
	brief := localBrief{
		Checks:   map[string]bool{"alert": true, "parent": true, "file": false, "multiple": true, "contrast": false},
		Findings: []localFinding{{Kind: "Correlation", Evidence: []string{"parent", "process"}}},
	}
	nodes := []playNode{"trigger", "condition:alert", "condition:parent", "enrichment:focus", "draft:process_review", "approval", "simulation"}
	plan, err := compilePlaybook(nodes, "alert", "process_review", brief)
	if err != nil || plan.checks != 2 || !slices.Equal(plan.attached, []string{"parent", "process"}) {
		t.Fatal(plan, err)
	}
	for _, tc := range []struct {
		name  string
		index int
		value playNode
	}{
		{"changed trigger", 0, "simulation"},
		{"first condition mismatch", 1, "condition:multiple"},
		{"unmet", 2, "condition:file"},
		{"duplicate", 2, "condition:alert"},
		{"unsupported check", 2, "condition:custom"},
		{"unsupported tool", 3, "enrichment:remote"},
		{"missing contrast", 3, "enrichment:context"},
		{"different ticket", 4, "draft:network_review"},
		{"skip approval", 5, "simulation"},
		{"loop", 6, "trigger"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := slices.Clone(nodes)
			changed[tc.index] = tc.value
			if _, err := compilePlaybook(changed, "alert", "process_review", brief); err == nil {
				t.Fatal("unexpectedly accepted", changed)
			}
		})
	}
	for _, broken := range [][]playNode{{}, nodes[:4], append(slices.Clone(nodes), "approval", "simulation")} {
		if _, err := compilePlaybook(broken, "alert", "process_review", brief); err == nil {
			t.Fatal("unbounded plan accepted")
		}
	}
	for _, action := range []string{"network_review", "launch_review", "remote"} {
		if _, err := compilePlaybook(nil, "alert", action, brief); err == nil {
			t.Fatal("unsafe or unsupported draft", action)
		}
	}
}

func TestAssistPlaybookHTTP(t *testing.T) {
	fixture := func(name string) string {
		raw, err := os.ReadFile("../../testdata/third-export/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	s, err := Open(filepath.Join(t.TempDir(), "playbook.db"), Seed{Data: fixture("events.jsonl"), A: fixture("rule-a.yml"), B: fixture("rule-b.yml")}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	if err = s.Bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	var id, host string
	var version int
	if err = s.DB.QueryRow("SELECT id,version,json_extract(data,'$.host') FROM incidents WHERE w=?", Demo).Scan(&id, &version, &host); err != nil {
		t.Fatal(err)
	}
	handler := s.Handler("127.0.0.1", nil)
	req := obj{"op": "inspect", "case_id": id, "version": version}
	call := func(op string, status int) localBrief {
		t.Helper()
		req["op"] = op
		r := httptest.NewRequest("POST", "http://127.0.0.1/api/v1/assist", strings.NewReader(encode(req)))
		r.Header.Set("X-Workspace", Demo)
		r.Header.Set("Origin", "http://127.0.0.1")
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		if rec.Code != status {
			t.Fatalf("%s expected %d got %d: %s", op, status, rec.Code, rec.Body)
		}
		var reply localBrief
		if status == 200 {
			if err := decode(rec.Body.String(), &reply); err != nil {
				t.Fatal(err)
			}
		}
		return reply
	}
	brief := call("inspect", 200)
	if !brief.Checks["linked"] || !brief.Checks["contrast"] || !brief.Checks["parent"] {
		t.Fatal(brief.Checks)
	}
	req["id"] = "check-playbook-001"
	req["target"] = host
	req["snapshot"] = brief.Snapshot
	req["condition"] = "linked"
	req["action"] = "launch_review"
	plan := []playNode{"trigger", "condition:linked", "condition:parent", "condition:contrast", "enrichment:context", "draft:launch_review", "approval", "simulation"}
	req["plan"] = plan[:6]
	call("prepare", 400)
	req["plan"] = plan
	pending := call("prepare", 200).Run
	if !slices.Equal(pending.Plan, plan) || !slices.Equal(pending.Attached, []string{"e05", "e06", "e07", "e08", "e03", "e04"}) || pending.Status != "pending" || !strings.Contains(pending.Draft, "schedule") {
		t.Fatal("wrong draft", pending)
	}
	if call("prepare", 200).Run.Revision != pending.Revision {
		t.Fatal("retry changed revision")
	}
	changed := slices.Clone(plan)
	changed[2] = "condition:multiple"
	req["plan"] = changed
	call("prepare", 409)
	req["revision"] = pending.Revision
	call("approve", 409)
	req["plan"] = plan
	if call("approve", 200).Run.Status != "approved" {
		t.Fatal("approval failed")
	}
	delete(req, "plan")
	call("simulate", 409)
	scopeChange := slices.Clone(plan)
	scopeChange[4] = "enrichment:focus"
	req["plan"] = scopeChange
	call("simulate", 409)
	req["plan"] = changed
	call("simulate", 409)
	copy := *pending
	copy.Plan = changed
	if copy.fingerprint() == pending.Revision {
		t.Fatal("revision omits plan")
	}
	copy = *pending
	copy.Attached = pending.Attached[:1]
	if copy.fingerprint() == pending.Revision {
		t.Fatal("revision omits attachments")
	}
	req["plan"] = plan
	result := call("simulate", 200).Run
	if result.Status != "simulated" || result.Revision != pending.Revision || encode(result) != encode(call("simulate", 200).Run) {
		t.Fatal("simulation was not idempotent")
	}
}
