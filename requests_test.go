package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRequestTrackerDrainsBeforeClosing(t *testing.T) {
	tracker := &requestTracker{}
	started, release, ended := make(chan struct{}), make(chan struct{}), make(chan struct{})
	handler := tracker.wrap(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(started)
		<-release
	}))
	go func() { handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil)); close(ended) }()
	<-started
	drained := make(chan struct{})
	go func() { tracker.closeAndWait(); close(drained) }()
	// Wait for the tracker to close before testing admission. The active
	// request remains blocked until release, so draining cannot complete.
	deadline := time.Now().Add(time.Second)
	for {
		tracker.mu.Lock()
		closed := tracker.closed
		tracker.mu.Unlock()
		if closed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("tracker did not close")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case <-drained:
		t.Fatal("drained with active handler")
	default:
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest("GET", "/", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("late request: %d", recorder.Code)
	}
	close(release)
	select {
	case <-ended:
	case <-time.After(time.Second):
		t.Fatal("handler did not finish")
	}
	select {
	case <-drained:
	case <-time.After(time.Second):
		t.Fatal("tracker did not drain")
	}
}
