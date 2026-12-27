package cloudflare_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cf "bluesoc/internal/servicegateway/cloudflare"
)

func observed(t *testing.T, d document) cf.Readback {
	t.Helper()
	op, err := binding().Read()
	if err != nil {
		t.Fatal(err)
	}
	return cf.Readback{Request: op, StatusCode: 200, Body: d.read(t, op)}
}

func unrelatedRule(t *testing.T, r cf.Readback) []byte {
	t.Helper()
	var envelope struct {
		Result struct {
			Rules []json.RawMessage `json:"rules"`
		} `json:"result"`
	}
	if json.Unmarshal(r.Body, &envelope) != nil || len(envelope.Result.Rules) != 2 {
		t.Fatal("broken fixture")
	}
	return envelope.Result.Rules[0]
}

func checkpointFile(t *testing.T, change cf.PlannedChange) []byte {
	t.Helper()
	if len(change.ID) != 64 || len(change.Record) > 512 || len(change.Edit.Body) == 0 {
		t.Fatal("missing restart data")
	}
	for _, field := range []string{"shop.test", binding().ZoneID, binding().RuleID, binding().Workspace, "/api/login", "/zones/", "Other service"} {
		if bytes.Contains(change.Record, []byte(field)) {
			t.Fatal("unexpected content in restart record")
		}
	}
	path := filepath.Join(t.TempDir(), "change.json")
	if err := os.WriteFile(path, change.Record, 0600); err != nil {
		t.Fatal(err)
	}
	record, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func TestOfflineRestartResolvesBothLostReplies(t *testing.T) {
	doc := document{}
	initial := observed(t, doc)
	original := unrelatedRule(t, initial)
	plan, err := binding().PreviewRead(initial)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = plan.PrepareEnable("wrong", initial); !errors.Is(err, cf.ErrConflict) {
		t.Fatal(err)
	}
	change, err := plan.PrepareEnable(plan.Digest(), observed(t, doc))
	if err != nil {
		t.Fatal(err)
	}
	raw := checkpointFile(t, change)
	// The journal can precede the edit. An unchanged revision never implies success.
	before, err := binding().Resolve(change.ID, raw, observed(t, doc))
	if !errors.Is(err, cf.ErrUnknown) || before.State != cf.Unconfirmed {
		t.Fatal(before, err)
	}
	doc.patch(t, change.Edit)
	live := observed(t, doc)
	for _, code := range []int{0, 202, 204, 403, 404, 429, 503} {
		stale := live
		stale.StatusCode = code
		reply, err := binding().Resolve(change.ID, raw, stale)
		if !errors.Is(err, cf.ErrUnknown) || reply.State != cf.Unconfirmed {
			t.Fatal(code, err)
		}
	}
	// Restart with just the separately retained ID, record, binding and
	// fresh phase GET. There is no replayed edit in Resolve.
	out, err := binding().Resolve(change.ID, raw, live)
	if err != nil || out.State != cf.EnabledInFixture || !bytes.Equal(unrelatedRule(t, live), original) {
		t.Fatal(out.State, err)
	}
	again, err := binding().Resolve(change.ID, raw, observed(t, doc))
	if err != nil || again != out || doc.revision != 1 {
		t.Fatal("readback repeated a change")
	}
	back, err := out.Receipt.PrepareRestore(observed(t, doc))
	if err != nil || back.ID == change.ID || bytes.Equal(back.Record, raw) {
		t.Fatal("missing distinct restoration checkpoint", err)
	}
	backRaw := checkpointFile(t, back)
	uncertain, err := binding().Resolve(back.ID, backRaw, live)
	if !errors.Is(err, cf.ErrUnknown) || uncertain.State != cf.Unconfirmed {
		t.Fatal(uncertain, err)
	}
	doc.patch(t, back.Edit)
	restored := observed(t, doc)
	done, err := binding().Resolve(back.ID, backRaw, restored)
	if err != nil || done.State != cf.RestoredInFixture || !bytes.Equal(unrelatedRule(t, restored), original) ||
		doc.enabled || doc.revision != 2 {
		t.Fatal(done.State, err)
	}
	if _, err = done.Receipt.PrepareRestore(restored); err == nil {
		t.Fatal("restoration became another change capability")
	}
	if _, err = out.Receipt.PrepareRestore(restored); !errors.Is(err, cf.ErrConflict) {
		t.Fatal("stale undo", err)
	}
	if _, err = plan.PrepareEnable(plan.Digest(), restored); !errors.Is(err, cf.ErrConflict) {
		t.Fatal("stale approval", err)
	}
}

func TestOfflineRestartSeparatesUnknownConflictAndUnsupported(t *testing.T) {
	doc := document{}
	initial := observed(t, doc)
	plan, err := binding().PreviewRead(initial)
	if err != nil {
		t.Fatal(err)
	}
	change, err := plan.PrepareEnable(plan.Digest(), initial)
	if err != nil {
		t.Fatal(err)
	}
	doc.patch(t, change.Edit)
	live := observed(t, doc)
	check := func(b cf.Binding, id string, record []byte, r cf.Readback, want string, why error) {
		t.Helper()
		got, err := b.Resolve(id, record, r)
		if got.State != want || !errors.Is(err, why) {
			t.Fatal(got.State, want, err)
		}
		if _, err = got.Receipt.PrepareRestore(live); err == nil {
			t.Fatal("non-confirmation allowed restoration")
		}
	}
	alternate := binding()
	alternate.Plan = "free"
	check(alternate, change.ID, change.Record, live, cf.Unsupported, cf.ErrScope)
	alternate = binding()
	alternate.Workspace = "svc-other"
	check(alternate, change.ID, change.Record, live, cf.Conflict, cf.ErrConflict)
	check(binding(), "", change.Record, live, cf.Conflict, cf.ErrConflict)
	check(binding(), change.ID, append(bytes.Clone(change.Record), ' '), live, cf.Conflict, cf.ErrConflict)
	check(binding(), change.ID, change.Record[:16], live, cf.Unconfirmed, cf.ErrUnknown)
	check(binding(), change.ID, bytes.Repeat([]byte("0"), 513), live, cf.Unconfirmed, cf.ErrUnknown)
	for _, op := range []cf.Operation{
		change.Edit, {Method: "GET", Resource: strings.Replace(live.Request.Resource, binding().ZoneID, strings.Repeat("9", 32), 1)},
		{Method: "GET", Resource: live.Request.Resource, Body: []byte("{}")},
	} {
		wrong := live
		wrong.Request = op
		check(binding(), change.ID, change.Record, wrong, cf.Conflict, cf.ErrConflict)
		if _, err = binding().PreviewRead(wrong); !errors.Is(err, cf.ErrConflict) {
			t.Fatal("wrong operation supplied readback")
		}
	}
	changed := live
	changed.Body = bytes.Replace(live.Body, []byte("Other service"), []byte("Late unrelated edit"), 1)
	check(binding(), change.ID, change.Record, changed, cf.Conflict, cf.ErrConflict)
	confirmed, err := binding().Resolve(change.ID, change.Record, live)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = confirmed.Receipt.PrepareRestore(changed); !errors.Is(err, cf.ErrConflict) {
		t.Fatal("later operator change ignored")
	}
}

func TestOfflineReadRejectsAmbiguousOrMisplacedDefinitions(t *testing.T) {
	r := observed(t, document{})
	for _, replacement := range [][2]string{
		{`"success":true`, `"success":false,"success":true`},
		{`"errors":[],`, ""},
		{`"errors":[]`, `"errors":null`},
		{`"enabled":false`, `"enabled":true,"enabled":false`},
		{`"period":10`, `"period":30,"\u0070eriod":10`},
		{`"version":"10"`, `"version":"010"`},
	} {
		current := r
		current.Body = bytes.Replace(r.Body, []byte(replacement[0]), []byte(replacement[1]), 1)
		if bytes.Equal(current.Body, r.Body) {
			t.Fatal("fixture edit missing")
		}
		if _, err := binding().PreviewRead(current); !errors.Is(err, cf.ErrUnknown) {
			t.Fatal("ambiguous observation", err)
		}
	}
	var outer map[string]any
	if json.Unmarshal(r.Body, &outer) != nil {
		t.Fatal("bad fixture")
	}
	rules := outer["result"].(map[string]any)["rules"].([]any)
	rules[0], rules[1] = rules[1], rules[0]
	current := r
	current.Body, _ = json.Marshal(outer)
	if _, err := binding().PreviewRead(current); !errors.Is(err, cf.ErrConflict) {
		t.Fatal("rate rule outside phase tail", err)
	}
	// Another rate rule may follow. Its own identifier, parameters,
	// version and position remain covered by the review.
	rules[1].(map[string]any)["ratelimit"] = map[string]any{"period": 10, "requests_per_period": 55}
	current.Body, _ = json.Marshal(outer)
	preview, err := binding().PreviewRead(current)
	if err != nil {
		t.Fatal(err)
	}
	changed := current
	changed.Body = bytes.Replace(current.Body, []byte(`"requests_per_period":55`), []byte(`"requests_per_period":56`), 1)
	if _, err = preview.PrepareEnable(preview.Digest(), changed); !errors.Is(err, cf.ErrConflict) {
		t.Fatal("changed trailing rule", err)
	}
}
