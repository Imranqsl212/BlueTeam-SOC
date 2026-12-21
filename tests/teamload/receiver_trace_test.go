package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptrace"
	"testing"
	"time"

	"bluesoc/internal/ingesttrace"
)

func TestReceiverTraceCutoffAndBoundaries(t *testing.T) {
	start := time.Now().Add(-time.Minute)
	w := &receiverWindow{start: start}
	n := &partition{lab: lab{observer: &receiverObserver{window: w, space: 3}}}
	ctx := markDelivery(t.Context(), n, 115112)
	r := n.observer.current.Load()
	if r == nil || httptrace.ContextClientTrace(ctx) == nil {
		t.Fatal("observer missing")
	}
	finish := ingesttrace.Start(ingesttrace.With(ctx, r), ingesttrace.Append)
	first := w.snapshot(time.Minute)
	if len(first) != 1 || first[0].Batch != 115112 || first[0].Workspace != 3 || first[0].Spans[ingesttrace.Append][1] != 0 {
		t.Fatal("active request lost")
	}
	finish()
	if w.snapshot(time.Minute)[0].Spans[ingesttrace.Append][1] == 0 || len(w.snapshot(3*time.Minute)) != 0 {
		t.Fatal("incorrect time window")
	}
	for i, label := range phaseNames {
		if label == "" {
			t.Fatalf("unlabeled phase %d", i)
		}
	}
}

func TestReceiverTraceDoesNotBypassCheckoutDeadline(t *testing.T) {
	db := receiptFixture(t)
	r := &observedRequest{start: time.Now()}
	ctx := ingesttrace.With(t.Context(), r)
	tx, release, err := ingesttrace.Begin(ctx, db, nil, ingesttrace.LocalCheckout, ingesttrace.LocalBegin)
	if err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := ingesttrace.Begin(canceled, db, nil, ingesttrace.LocalCheckout, ingesttrace.LocalBegin); err == nil {
		t.Fatal("canceled checkout succeeded")
	}
	release()
	if db.Stats().InUse != 0 {
		t.Fatal("held connection after commit")
	}
}

func TestReceiverTraceDistinguishesPublicationTransaction(t *testing.T) {
	r := &observedRequest{start: time.Now()}
	for _, p := range []ingesttrace.Phase{ingesttrace.SharedCheckout, ingesttrace.SharedBegin, ingesttrace.SharedCommit} {
		r.Mark(p, true)
		r.Mark(p, false)
	}
	before := r.sample.Spans
	r.Mark(ingesttrace.Publish, true)
	for _, p := range []ingesttrace.Phase{ingesttrace.SharedCheckout, ingesttrace.SharedBegin, ingesttrace.SharedCommit} {
		r.Mark(p, true)
		r.Mark(p, false)
	}
	r.Mark(ingesttrace.Publish, false)
	for a, b := range map[ingesttrace.Phase]ingesttrace.Phase{
		ingesttrace.SharedCheckout: ingesttrace.PublishCheckout, ingesttrace.SharedBegin: ingesttrace.PublishBegin, ingesttrace.SharedCommit: ingesttrace.PublishCommit,
	} {
		if before[a] != r.sample.Spans[a] || r.sample.Spans[b][0] == 0 || r.sample.Spans[b][1] < r.sample.Spans[b][0] {
			t.Fatalf("merged transactions for phase %d", a)
		}
	}
}

func TestCheckpointLogOnlyKeepsMarkers(t *testing.T) {
	log := new(checkpointLog)
	log.reset(time.Now())
	for range 40 {
		log.Write([]byte("unrelated information\nLOG: checkpoint star"))
		log.Write([]byte("ting: time\nLOG: checkpoint complete: unrelated information\n"))
	}
	raw, err := json.Marshal(log)
	if err != nil || bytes.Contains(raw, []byte("unrelated")) || bytes.Count(raw, []byte(`"checkpoint"`)) != 64 || bytes.Count(raw, []byte(`"start"`)) != 32 {
		t.Fatal("incorrect checkpoint redaction or ring")
	}
}
