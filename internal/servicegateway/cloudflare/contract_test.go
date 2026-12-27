package cloudflare_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	cf "bluesoc/internal/servicegateway/cloudflare"
)

func binding() cf.Binding {
	return cf.Binding{
		Workspace: "svc-lab", Service: "shop", Environment: "production", Host: "shop.test", Plan: "pro",
		ZoneID: strings.Repeat("1", 32), RulesetID: strings.Repeat("2", 32), RuleID: strings.Repeat("3", 32),
	}
}

// A separate document fixture implements only the GET and exact-rule PATCH
// resources. It cannot create rules, replace a ruleset or contact a network.
type document struct {
	revision int
	enabled  bool
}

func (d document) definition() string {
	return fmt.Sprintf(`{
        "action":"block","description":"Blue SOC fixture login","ref":"blue_soc_lab_login",
        "expression":"(http.host eq \"shop.test\" and http.request.uri.path eq \"/api/login\")",
        "enabled":%t,
        "ratelimit":{"period":10,"requests_per_period":10,"mitigation_timeout":10,
            "characteristics":["cf.colo.id","ip.src"]}
    }`, d.enabled)
}
func (d document) read(t *testing.T, op cf.Operation) []byte {
	t.Helper()
	if op.Method != "GET" || op.Resource != "/zones/"+binding().ZoneID+"/rulesets/phases/http_ratelimit/entrypoint" || len(op.Body) != 0 {
		t.Fatal(op)
	}
	return []byte(fmt.Sprintf(`{"success":true,"errors":[],"messages":[],"result":{
        "id":"%s","name":"Synthetic rules","kind":"zone","phase":"http_ratelimit","version":"%d",
        "rules":[
            {"id":"44444444444444444444444444444444","version":"8","description":"Other service","enabled":true},
            {"id":"%s","version":"%d","last_updated":"2026-01-02T12:00:00Z",%s
        ]}}`, binding().RulesetID, 10+d.revision, binding().RuleID, 2+d.revision, d.definition()[1:]))
}
func (d *document) patch(t *testing.T, op cf.Operation) {
	t.Helper()
	b := binding()
	if op.Method != "PATCH" || op.Resource != "/zones/"+b.ZoneID+"/rulesets/"+b.RulesetID+"/rules/"+b.RuleID {
		t.Fatal(op)
	}
	next := document{d.revision + 1, !d.enabled}
	var want, got map[string]any
	if json.Unmarshal([]byte(next.definition()), &want) != nil || json.Unmarshal(op.Body, &got) != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected patch %s", op.Body)
	}
	*d = next
}

func TestOfflineReviewReadbackAndRestore(t *testing.T) {
	b, d := binding(), document{}
	read, err := b.Read()
	if err != nil {
		t.Fatal(err)
	}
	review, err := b.Preview(d.read(t, read))
	if err != nil {
		t.Fatal(err)
	}
	patch, err := review.Enable(review.Digest(), d.read(t, read))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := review.Reconcile(d.read(t, read)); !errors.Is(err, cf.ErrUnknown) {
		t.Fatal("premature success", err)
	}
	d.patch(t, patch)
	// No acknowledgement is supplied. Only a fresh fixture read confirms it.
	receipt, err := review.Reconcile(d.read(t, read))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := review.Enable(review.Digest(), d.read(t, read)); !errors.Is(err, cf.ErrConflict) {
		t.Fatal("replayed write", err)
	}
	if _, err := b.Preview(d.read(t, read)); !errors.Is(err, cf.ErrConflict) {
		t.Fatal("taking over enabled rule", err)
	}
	restore, err := receipt.Restore(d.read(t, read))
	if err != nil {
		t.Fatal(err)
	}
	d.patch(t, restore)
	if err := receipt.ConfirmRestore(d.read(t, read)); err != nil {
		t.Fatal(err)
	}
	if _, err := receipt.Restore(d.read(t, read)); !errors.Is(err, cf.ErrConflict) {
		t.Fatal("stale restore", err)
	}
}

func TestScopeEntitlementAndImmutableFields(t *testing.T) {
	b, d := binding(), document{}
	read, _ := b.Read()
	raw := d.read(t, read)
	for _, plan := range []struct {
		name    string
		slots   int
		allowed bool
	}{
		{"free", 0, false}, {"unknown", 0, false}, {"pro", 0, true}, {"business", 0, true},
		{"enterprise", 0, false}, {"enterprise", 1, false}, {"enterprise", 2, true},
	} {
		other := b
		other.Plan = plan.name
		other.EnterpriseSlots = plan.slots
		_, err := other.Preview(raw)
		if plan.allowed != (err == nil) {
			t.Fatal(plan, err)
		}
	}
	other := b
	other.Host = "shop.example"
	if _, err := other.Read(); !errors.Is(err, cf.ErrScope) {
		t.Fatal("unbound host", err)
	}
	for _, edit := range [][2]string{
		{"http_ratelimit", "other_phase"}, {"shop.test", "second.test"}, {"/api/login", "/api/orders"},
		{"cf.colo.id", "something_else"}, {` "ratelimit":`, ` "extra":true,"ratelimit":`},
		{`"period":10`, ` "period":30`}, {`"enabled":false,`, ""},
		{b.RuleID, strings.Repeat("4", 32)}, {b.RulesetID, strings.Repeat("9", 32)},
	} {
		changed := bytes.Replace(raw, []byte(edit[0]), []byte(edit[1]), 1)
		if bytes.Equal(raw, changed) {
			t.Fatal("bad test fixture", edit)
		}
		if _, err := b.Preview(changed); err == nil {
			t.Fatal("unexpected acceptance", edit)
		}
	}
}

func TestRevisionConflictAndSeparateTenant(t *testing.T) {
	b, d := binding(), document{}
	read, _ := b.Read()
	review, err := b.Preview(d.read(t, read))
	if err != nil {
		t.Fatal(err)
	}
	other := b
	other.Workspace = "svc-other"
	otherReview, err := other.Preview(d.read(t, read))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = review.Enable(otherReview.Digest(), d.read(t, read)); !errors.Is(err, cf.ErrConflict) {
		t.Fatal(err)
	}
	later := document{revision: 1, enabled: true}
	current := later.read(t, read)
	changed := bytes.Replace(current, []byte("Other service"), []byte("Operator change"), 1)
	if _, err = review.Reconcile(changed); !errors.Is(err, cf.ErrConflict) {
		t.Fatal("changed sibling", err)
	}
	accepted, err := review.Reconcile(current)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = accepted.Restore(changed); !errors.Is(err, cf.ErrConflict) {
		t.Fatal("overwrote sibling", err)
	}
	later.revision++
	if _, err = accepted.Restore(later.read(t, read)); !errors.Is(err, cf.ErrConflict) {
		t.Fatal("overwrote newer revision", err)
	}
	if _, err = review.Reconcile(later.read(t, read)); !errors.Is(err, cf.ErrConflict) {
		t.Fatal("unexplained version gap", err)
	}
	for _, raw := range [][]byte{nil, []byte(`{"success":false}`), []byte(`{"success":true,"errors":[{}]}`), bytes.Repeat([]byte(" "), 260<<10)} {
		if _, err = review.Reconcile(raw); !errors.Is(err, cf.ErrUnknown) {
			t.Fatal(err)
		}
	}
}
