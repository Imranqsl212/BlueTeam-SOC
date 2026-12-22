package main

import (
	"testing"
	"time"

	"bluesoc/internal/ingesttrace"
)

func TestRoleWindowSeparatesWaitAndUse(t *testing.T) {
	w := new(roleWindow)
	w.add(time.Second, 0, 4*time.Millisecond, 6*time.Millisecond)
	w.add(61*time.Second, time.Millisecond, 2*time.Millisecond, 8*time.Millisecond)
	w.add(61*time.Second, 4*time.Millisecond, 3*time.Millisecond, 7*time.Millisecond)
	w.add(62*time.Second, 0, 10*time.Second, 10*time.Second)
	w.add(time.Second, 0, 10*time.Second, 10*time.Second)
	got := w.snapshot(62*time.Second + time.Millisecond)["seconds"].([]roleBucket)
	if len(got) != 1 || got[0] != (roleBucket{Second: 61, Reads: 2, Admission: 5000, PeakAdmission: 4000, Wait: 5000, Held: 15000, PeakWait: 3000, PeakHeld: 8000}) {
		t.Fatalf("wrong complete interval %+v", got)
	}
}

func TestRoleObserversIndependentWithinRequest(t *testing.T) {
	o := new(receiverObserver)
	w := &roleWindow{start: time.Now()}
	o.roles.Store(w)
	ctx := ingesttrace.WithRoleTiming(t.Context(), o.startRole)
	for range 2 {
		child, finish := ingesttrace.RoleTiming(ctx)
		end := ingesttrace.Start(child, ingesttrace.SharedCheckout)
		end()
		finish()
	}
	o.roles.Store(nil)
	_, done := ingesttrace.RoleTiming(ctx)
	done()
	got := w.snapshot(time.Second)["seconds"].([]roleBucket)
	if len(got) != 1 || got[0].Reads != 2 {
		t.Fatalf("incorrect number of observed grants %+v", got)
	}
}
