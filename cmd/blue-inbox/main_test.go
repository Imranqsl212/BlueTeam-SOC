//go:build unix

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bluesoc/internal/serviceinbox"
)

func TestExplicitConfigurationAndLocalCommands(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "notifications")
	var out bytes.Buffer
	call := func(args ...string) error {
		out.Reset()
		return run(t.Context(), args, &out)
	}
	args := []string{"init", "-dir", dir, "-workspace", "svc-site", "-service", "site", "-receiver", "duty", "-port", "19120"}
	if err := call(args...); err != nil {
		t.Fatal(err)
	}
	var target serviceinbox.Target
	if err := json.Unmarshal(out.Bytes(), &target); err != nil || target.ID != "duty" || target.Port != 19120 || target.Channel != "webhook" {
		t.Fatal(target, err)
	}
	if err := call(args...); !errors.Is(err, serviceinbox.ErrConfig) {
		t.Fatal("overwrote configuration", err)
	}
	id := strings.Repeat("a", 64)
	if err := call("receipt", "-dir", filepath.Join(dir, "inaccessible"), "-id", id); !errors.Is(err, errReceiptRead) || out.Len() != 0 {
		t.Fatal("claimed an unreadable inbox was empty", err)
	}
	if err := call("receipt", "-dir", dir, "-id", id); !errors.Is(err, serviceinbox.ErrNoReceipt) || out.Len() != 0 {
		t.Fatal("new inbox reported a delivery", err)
	}
	if err := call("receipt", "-dir", dir, "-id", "short"); !errors.Is(err, serviceinbox.ErrReceiptID) || out.Len() != 0 {
		t.Fatal("accepted an abbreviated receipt ID", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "state.lock")); !os.IsNotExist(err) {
		t.Fatal("receipt command created a state lock")
	}
	if err := call("status", "-dir", dir); err != nil {
		t.Fatal(err)
	}
	var state serviceinbox.Status
	if err := json.Unmarshal(out.Bytes(), &state); err != nil || state.Target != target || state.Unread != 0 {
		t.Fatal(state, err)
	}
	if err := call("list", "-dir", dir); err != nil || !strings.Contains(out.String(), "0 unread") {
		t.Fatal(err, out.String())
	}
	if err := call("list", "-dir", dir, "-json"); err != nil || strings.TrimSpace(out.String()) != "[]" {
		t.Fatal(err, out.String())
	}
	if err := call("checkout", "-dir", dir, "-id", strings.Repeat("a", 64)); !errors.Is(err, serviceinbox.ErrUnknown) {
		t.Fatal(err)
	}
	if err := call("test", "-dir", dir); !errors.Is(err, serviceinbox.ErrNotRunning) || out.Len() != 0 {
		t.Fatal("test completed without the local listener", err)
	}
	tooMany := []string{"checkout", "-dir", dir}
	for i := 0; i < serviceinbox.MaxCheckout+1; i++ {
		tooMany = append(tooMany, "-id", strings.Repeat("a", 64))
	}
	for _, bad := range [][]string{{}, {"unknown"}, {"init", "-port", "19120"}, {"status", "-dir", dir, "extra"},
		{"serve", "-dir", dir, "-port", "19121"}, {"list", "-dir", dir, "-limit", "257"},
		{"receipt", "-dir", dir}, {"receipt", "-dir", dir, "-id", id, "-id", strings.Repeat("b", 64)},
		{"receipt", "-dir", dir, "-id", id, "-all"}, {"receipt", "-dir", dir, "-id", id, "extra"},
		{"test", "-dir", dir, "-port", "19121"}, {"checkout", "-dir", dir}, {"checkout", "-dir", dir, "-all"}, tooMany} {
		if err := call(bad...); !errors.Is(err, errUsage) {
			t.Fatal("unexpected argument handling", err)
		}
	}
}

func TestEmptyAndOutOfRangeRecipientFields(t *testing.T) {
	for _, fields := range [][]string{
		{"-workspace", "svc-site", "-service", "site", "-receiver", "duty", "-port", "80"},
		{"-workspace", "svc-site", "-service", "site", "-receiver", "duty", "-port", "65536"},
		{"-workspace", "svc-site", "-service", "site", "-port", "19120"},
		{"-workspace", "svc-site", "-receiver", "duty", "-port", "19120"},
		{"-service", "site", "-receiver", "duty", "-port", "19120"},
	} {
		dir := filepath.Join(t.TempDir(), "box")
		var out bytes.Buffer
		err := run(t.Context(), append([]string{"init", "-dir", dir}, fields...), &out)
		if !errors.Is(err, serviceinbox.ErrConfig) || out.Len() != 0 {
			t.Fatal(err)
		}
	}
}
