package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/serviceexample"
)

const connectPath = "services/shop/connect"

func connectionRequest(create bool, sources ...any) obj {
	return obj{"create": create, "service": shopDefinition(), "sources": sources}
}

func connectionInput(id string) sourceDefinition {
	return sourceDefinition{ID: id, Mode: "import", Format: "app", Resource: "api"}
}

// Count both registrations and their audit rows. A failed attempt must
// leave neither a reader nor a misleading record of successful enrollment.
func checkConnectionState(t *testing.T, s *Store, w string, services, inputs int) {
	t.Helper()
	var n, m, creates, reads int
	err := s.DB.QueryRow(`SELECT
 (SELECT count(*) FROM services WHERE w=?1 AND sid='shop'),
 (SELECT count(*) FROM service_inputs WHERE w=?1 AND sid='shop'),
 (SELECT count(*) FROM audit WHERE w=?1 AND action='services/create/shop'),
 (SELECT count(*) FROM audit WHERE w=?1 AND action LIKE 'services/register/shop/%')`, w).Scan(&n, &m, &creates, &reads)
	if err != nil || n != services || creates != services || m != inputs || reads != inputs {
		t.Fatalf("catalog %d/%d, audit %d/%d, want %d/%d: %v", n, m, creates, reads, services, inputs, err)
	}
}

func TestServiceConnectCreatesAllOrNone(t *testing.T) {
	const w = serviceTestSpace
	f := serviceFixture(t)
	f.call(Demo, "services/workspaces", obj{"id": "lab"}, 200, nil)
	f.setup("svc-other", "app")
	var catalog struct {
		Atomic bool `json:"atomic_connect"`
	}
	f.call(w, "services", nil, http.StatusOK, &catalog)
	if !catalog.Atomic {
		t.Fatal("connection operation missing")
	}
	edge := sourceDefinition{ID: "edge", Mode: "import", Format: "nginx", Resource: "gateway", TrustedRequestID: true}
	api := connectionInput("api")
	api.Mode = "live" // no configured reader
	api.TrustedRequestID = true
	for _, bad := range []any{api, edge, obj{"id": "other", "format": "app", "mode": "import", "resource": "web", "confirm_local_check": false}} {
		f.call(w, connectPath, connectionRequest(true, edge, bad), 400, nil)
		checkConnectionState(t, f.s, w, 0, 0)
	}
	api.Mode = "import"
	var receipt connectionReceipt
	body := connectionRequest(true, edge, api)
	f.call(w, connectPath, body, 200, &receipt)
	if encode(receipt.serviceDefinition) != encode(shopDefinition()) || len(receipt.Sources) != 2 ||
		receipt.Sources[0].sourceDefinition != edge || receipt.Sources[1].sourceDefinition != api {
		t.Fatal("unexpected registration receipt")
	}
	// Repeating after a lost reply may not change a committed group.
	f.call(w, connectPath, body, 400, nil)
	f.call(w, connectPath, connectionRequest(false, edge, api), 400, nil)
	checkConnectionState(t, f.s, w, 1, 2)
	checkConnectionState(t, f.s, "svc-other", 1, 1)
}

func TestServiceConnectRejectsChangedSelectionAndKeepsPriorReview(t *testing.T) {
	const w = serviceTestSpace
	f := serviceFixture(t)
	f.setup(w, "nginx")
	review := f.reviewRoutes(newRoute)
	f.call(w, connectPath, connectionRequest(false, connectionInput("api"), connectionInput("nginx")), 400, nil)
	checkConnectionState(t, f.s, w, 1, 1)
	// The first new reader would have invalidated the route preview.
	// Rolling back the group must leave that original approval usable.
	f.call(w, routePath+"/apply", review.confirmation(), 200, nil)
	request := connectionRequest(false, connectionInput("api"))
	f.call(w, connectPath, request, 409, nil)
	checkConnectionState(t, f.s, w, 1, 1)
	updated := shopDefinition()
	updated.Routes = append(updated.Routes, newRoute)
	request["service"] = updated
	var receipt connectionReceipt
	f.call(w, connectPath, request, 200, &receipt)
	if len(receipt.Sources) != 1 || receipt.Sources[0].ID != "api" || encode(receipt.Routes) != encode(updated.Routes) {
		t.Fatal("wrong receipt after route update")
	}
	checkConnectionState(t, f.s, w, 1, 2)
}

func TestServiceConnectAtReaderCapacity(t *testing.T) {
	const w = serviceTestSpace
	f := serviceFixture(t)
	f.setup(w)
	var inputs []any
	for i := range maxServiceInputs + 1 {
		inputs = append(inputs, connectionInput(fmt.Sprintf("api%d", i)))
	}
	f.call(w, connectPath, connectionRequest(false, inputs...), 400, nil)
	checkConnectionState(t, f.s, w, 1, 0)
	f.call(w, connectPath, connectionRequest(false, inputs[:31]...), 200, nil)
	f.call(w, "services/shop/sources/api0/revoke", obj{}, 200, nil)
	f.call(w, connectPath, connectionRequest(false, inputs[31:]...), 400, nil)
	checkConnectionState(t, f.s, w, 1, 31)
	f.call(w, connectPath, connectionRequest(false, inputs[31]), 200, nil)
	checkConnectionState(t, f.s, w, 1, 32)
}

func TestServiceConnectStrictEnvelopeAndLocalConsent(t *testing.T) {
	const w = serviceTestSpace
	f := configuredReadiness(t, readinessBinding(49580))
	req := connectionRequest(false, connectionInput("api"), monitorConsent())
	body := encode(req)
	for _, bad := range []any{
		obj{"service": shopDefinition(), "sources": []any{connectionInput("api")}},
		connectionRequest(false), connectionRequest(false, nil), connectionRequest(false, "x"),
		json.RawMessage(strings.Replace(body, `"create":false`, `"create":false,"cre\u0061te":false`, 1)),
		json.RawMessage(strings.Replace(body, `"id":"shop"`, `"id":"shop","id":"shop"`, 1)),
		json.RawMessage(strings.Replace(body, `"id":"shop"`, `"ID":"shop"`, 1)),
		json.RawMessage(strings.Replace(body, `"id":"shop"`, `"id":"other"`, 1)),
		json.RawMessage(strings.Replace(body, `"id":"api"`, `"id":"api","url":"unconfigured"`, 1)),
		json.RawMessage(strings.Replace(body, `"confirm_local_check":true`, `"confirm_local_check":false`, 1)),
		json.RawMessage(strings.Replace(body, `"confirm_local_check":true`, `"confirm_local_check":null`, 1)),
		json.RawMessage(strings.Replace(body, `"confirm_local_check":true`, `"confirm_local_check":false,"confirm_local_check":true`, 1)),
	} {
		f.call(w, connectPath, bad, 400, nil)
		checkConnectionState(t, f.s, w, 1, 0)
	}
	f.call(w, connectPath+"?extra=true", req, 400, nil)
	checkConnectionState(t, f.s, w, 1, 0)
	raw := f.call(w, connectPath, req, 200, nil)
	if strings.Contains(raw, "49580") || strings.Contains(raw, "127.0.0.1") || strings.Contains(raw, "checkpoint") {
		t.Fatal("response disclosed local configuration")
	}
	checkConnectionState(t, f.s, w, 1, 2)
}

func TestServiceConnectNeedsCurrentTeamGrant(t *testing.T) {
	env := serviceReviewFixture(t)
	req := connectionRequest(false, connectionInput("one"), connectionInput("two"))
	for _, actor := range []string{"viewer", "approver", "analyst"} {
		env.request(actor, connectPath, req, 403)
	}
	env.grant("revoked")
	env.request("operator", connectPath, req, 403)
	checkConnectionState(t, env.store, serviceTestSpace, 1, 0)
	env.request("owner", connectPath, req, 200)
	checkConnectionState(t, env.store, serviceTestSpace, 1, 2)
}
func TestServiceConnectLivePairStartsOnlyOnCommit(t *testing.T) {
	const w = serviceTestSpace
	f := serviceFixture(t)
	root := t.TempDir()
	cfg := serviceConfig{Workspaces: []string{w}}
	var selected []any
	for _, format := range []string{"nginx", "app"} {
		file := filepath.Join(root, format+".jsonl")
		projectionCheck(t, os.WriteFile(file, nil, 0600))
		cfg.Inputs = append(cfg.Inputs, fileBinding{Workspace: w, Service: "shop", Environment: "production", Source: format, Format: format, Resource: format, Path: file})
		selected = append(selected, sourceDefinition{ID: format, Format: format, Mode: "live", Resource: format, TrustedRequestID: true})
	}
	config := filepath.Join(root, "site.json")
	projectionCheck(t, os.WriteFile(config, []byte(encode(cfg)), 0600))
	projectionCheck(t, f.s.ConfigureServices(t.Context(), config, "lite", false, nil))
	// The first live file is valid. The second reader's host binding is wrong.
	wrong := selected[1].(sourceDefinition)
	wrong.Resource = "different"
	f.call(w, connectPath, connectionRequest(true, selected[0], wrong), 400, nil)
	control := serviceexample.Control(time.Now().UTC().Add(-time.Second))
	f.follow("nginx", control, 0)
	f.follow("app", control, 0)
	checkConnectionState(t, f.s, w, 0, 0)
	f.call(w, connectPath, connectionRequest(true, selected...), 200, nil)
	for _, format := range []string{"nginx", "app"} {
		f.follow(format, nil, 20)
		f.follow(format, nil, 0)
	}
	var detail serviceDetail
	f.call(w, "services/shop?minutes=15", nil, 200, &detail)
	if detail.Traffic.Requests != 20 || detail.Traffic.Paired != 20 || len(detail.Cases) != 0 {
		t.Fatal("unexpected live pair after retry", detail.Traffic, len(detail.Cases))
	}
	checkConnectionState(t, f.s, w, 1, 2)
}

func TestServiceConnectConcurrentSelectionCannotSplit(t *testing.T) {
	const w = serviceTestSpace
	f := serviceFixture(t)
	f.setup(w)
	start := make(chan struct{})
	type outcome struct {
		id   string
		code int
	}
	done := make(chan outcome, 2)
	for _, id := range []string{"first", "second"} {
		go func() {
			<-start
			body := connectionRequest(false, connectionInput(id), connectionInput("common"))
			reply := inferenceRequest(t.Context(), f.h, w, http.MethodPost, connectPath, "", body)
			done <- outcome{id, reply.Code}
		}()
	}
	close(start)
	winner, other := <-done, <-done
	if winner.code != 200 {
		winner, other = other, winner
	}
	if winner.code != 200 || other.code != 400 {
		t.Fatal("overlapping registrations", winner, other)
	}
	checkConnectionState(t, f.s, w, 1, 2)
	var n int
	if err := f.s.DB.QueryRow("SELECT count(*) FROM service_inputs WHERE w=? AND sid='shop' AND iid IN ('common',?)", w, winner.id).Scan(&n); err != nil || n != 2 {
		t.Fatal("mixed sources", n, err)
	}
}
