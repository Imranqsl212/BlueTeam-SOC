package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"bluesoc/internal/model"
)

type restartTransport struct{ state restartState }

func (r *restartTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path != "/api/v1/state" || req.Header.Get("X-Workspace") != spaceName(0) || req.Header.Get("Authorization") != "Bearer original" {
		return nil, errors.New("expected the original workspace and login")
	}
	data, err := json.Marshal(r.state)
	return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data))}, err
}

func TestRestartReadiness(t *testing.T) {
	reply := &restartTransport{}
	n := &partition{orderedIDs: []string{"synthetic:1", "synthetic:2"}}
	n.scope, n.devices[0].Device.ID = spaceName(0), "synthetic"
	n.tokens = map[string]string{"one": "original"}
	n.client = &http.Client{Transport: reply}
	n.ui = &httptest.Server{URL: "http://127.0.0.1"}
	reply.state = restartState{Actor: n.grant(1).Actor, Workspace: n.scope, Profile: "team", Source: "authenticated-endpoint", TeamLive: true}
	if _, err := n.readRestartState(t.Context(), 0); err != nil {
		t.Fatal("unused workspace could not reopen", err)
	}
	if _, err := n.readRestartState(t.Context(), 1); err == nil {
		t.Fatal("fresh database replaced acknowledged evidence")
	}
	reply.state.Count = 2
	if _, err := n.readRestartState(t.Context(), 2); err == nil {
		t.Fatal("missing rule hit after restart")
	}
	reply.state.Cases = []model.Case{{Workspace: n.scope, Alerts: []model.Alert{{RuleID: "lab-load-sleep", EventID: "synthetic:1"}}}}
	if _, err := n.readRestartState(t.Context(), 2); err != nil {
		t.Fatal("expected populated workspace", err)
	}
	reply.state.Cases[0].Alerts[0].EventID = "synthetic:2"
	if _, err := n.readRestartState(t.Context(), 2); err == nil {
		t.Fatal("wrong event accepted")
	}
	reply.state.Cases[0].Alerts[0].EventID = "synthetic:1"
	reply.state.Actor = "other"
	if _, err := n.readRestartState(t.Context(), 2); err == nil {
		t.Fatal("wrong analyst accepted")
	}
}

func TestRestartCancellationPreservesDeliveryFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	out := object{"delivery_queues": [spaces]deliveryQueue{}, "status": "FAIL", "receipt_prefix": "initial"}
	err := restartPartialTeam(ctx, probeTeam(), make([]*partition, spaces), nil, out)
	report := out["restart"].(object)
	if !errors.Is(err, context.Canceled) || report["status"] != "INCOMPLETE" || report["workspaces_verified"] != 0 ||
		report["partial_delivery"] != true || out["receipt_prefix"] != "initial" || out["status"] != "FAIL" {
		t.Fatal("cancelled restart changed original result")
	}
}
