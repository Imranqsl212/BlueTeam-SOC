package ingest

import (
	"bytes"
	"reflect"
	"testing"
	"time"

	"bluesoc/internal/model"
)

func TestReplayLineReconstructsImport(t *testing.T) {
	raw := []byte(`{"kind":"http_request","ts":"2025-01-02T03:04:05Z","host":"shop","latency_ms":0.312,"status":200}`)
	at := time.Date(2025, 1, 2, 3, 4, 6, 7, time.UTC)
	var first model.Event
	sum, err := Read(bytes.NewReader(raw), Settings{Workspace: "svc-shop", Source: "service-journal", LineOffset: 19}, at, func(e model.Event, _ []byte) (string, error) { first = e; return "accepted", nil })
	if err != nil || sum.Accepted != 1 {
		t.Fatal(err, sum)
	}
	again, err := ReplayLine(raw, first.Workspace, first.Source, first.Ingested, 20)
	if err != nil || !reflect.DeepEqual(again, first) {
		t.Fatal("changed original record", err)
	}
	for _, tc := range []struct {
		raw      []byte
		w, s, at string
		line     int
	}{
		{raw, "", "journal", first.Ingested, 1}, {raw, first.Workspace, "", first.Ingested, 1},
		{nil, first.Workspace, first.Source, first.Ingested, 1}, {make([]byte, MaxRowBytes+1), first.Workspace, first.Source, first.Ingested, 1},
		{raw, first.Workspace, first.Source, "bad", 1}, {raw, first.Workspace, first.Source, first.Ingested, 0},
		{[]byte(`{"id":"a","id":"b"}`), first.Workspace, first.Source, first.Ingested, 1},
	} {
		if _, err := ReplayLine(tc.raw, tc.w, tc.s, tc.at, tc.line); err == nil {
			t.Fatal("invalid coordinates or row")
		}
	}
}
