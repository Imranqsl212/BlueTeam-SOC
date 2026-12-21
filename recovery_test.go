//go:build unix

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestInterruptedRecoveryStaysOffline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "evidence.db")
	digest := strings.Repeat("a", 64)
	if blocked, err := pendingReview(path); blocked || err != nil {
		t.Fatal("ordinary database marked for review")
	}
	marker := path + reviewSuffix
	if err := os.WriteFile(marker, []byte(`{"database":"fresh","manifest_sha256":"`+digest+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if blocked, err := pendingReview(path); !blocked || err != nil {
		t.Fatal("missing lock")
	}
	review := func() error {
		return validateApproval(context.Background(), profiles{profile: "team", database: "fresh"}, "", "", path, digest, true)
	}
	if !errors.Is(review(), errReview) {
		t.Fatal("incomplete restore accepted")
	}
	ready := filepath.Join(filepath.Dir(path), "ready.json")
	if err := os.WriteFile(ready, []byte(`{"manifest_sha256":"another"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(review(), errReview) {
		t.Fatal("unrelated restore accepted")
	}
	if err := os.WriteFile(ready, []byte(`{"manifest_sha256":"`+digest+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(review(), errCold) {
		t.Fatal("missing authoritative source")
	}
	if err := os.WriteFile(path+".reviewed", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(review(), errReview) {
		t.Fatal("existing review history would be lost")
	}
	if err := os.Chmod(marker, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := pendingReview(path); !errors.Is(err, errReview) {
		t.Fatal("unsafe marker ignored")
	}
}

func TestColdReceiverIncludesIndexAndRejectsOpenTransactions(t *testing.T) {
	d := t.TempDir()
	if err := os.Chmod(d, 0700); err != nil {
		t.Fatal(err)
	}
	var previous []string
	for i, name := range []string{"authority.pem", "registry.json", "links.json", "registry.db", "registry.db-wal"} {
		if err := os.WriteFile(filepath.Join(d, name), []byte("synthetic"), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := receiverCheckpoint(d)
		if i == 0 || i == 4 {
			if !errors.Is(err, errCold) {
				t.Fatal("incomplete or open receiver accepted")
			}
			continue
		}
		if err != nil || len(got) != 2*(i+1) || reflect.DeepEqual(got, previous) {
			t.Fatalf("missing %s", name)
		}
		previous = got
	}
}
