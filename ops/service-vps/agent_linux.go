package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"slices"
	"syscall"
	"time"

	"bluesoc/internal/fleet"
	"bluesoc/internal/privatefs"
	"bluesoc/internal/serviceinput"
)

const (
	receiverDir    = "receiver"
	receiverSpace  = "fleet-site"
	restorePending = "restore.pending"
)

var (
	errPair     = errors.New("keep the complete private evidence and receiver together, recover a verified pair in a fresh profile")
	errBinding  = errors.New("pipe current agent status for a verified local enrollment and select a fresh source with matching permissions")
	errPorts    = errors.New("a local panel or Fleet port is unavailable, check both loopback ports in review and retry start with --approve after they are free")
	errUnpaired = errors.New("evidence exists without a Fleet registry or authority, preserve the directory and restore a verified pair elsewhere or use a new directory for a new site")
)

func missing(path string) bool {
	_, err := os.Lstat(path)
	return os.IsNotExist(err)
}

// The CLI opens SQLite before binding Fleet. Check both loopback ports
// under the manager lock after approval, before the first database exists.
// This is a preflight only. The CLI still owns the actual listeners.
func (s site) initialPortsAvailable(v selection) bool {
	if v.LocalAgent == 0 || !missing(s.file(database)) {
		return true
	}
	for _, port := range []int{v.LocalAgent, v.Port} {
		listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			return false
		}
		defer listener.Close()
	}
	return true
}

// Another process can still claim a port after preflight. Never infer
// from missing files that an existing database is safe to initialize.
func (s site) missingReceiver() bool {
	return !missing(s.file(database)) && missing(s.file("receiver/registry.json")) &&
		missing(s.file("receiver/authority.pem")) && missing(s.file("receiver/links.json"))
}

// The receiver creates its authority and registry on first approved startup.
// A missing half thereafter must not become an empty replacement. The Lite
// CLI also verifies the workspace link and revocation ledger before serving.
func (s site) receiverScope(v selection, fields *[]string) error {
	if !missing(s.file(restorePending)) {
		return errPair
	}
	dir := s.file(receiverDir)
	if v.LocalAgent == 0 {
		if !missing(dir) {
			return errPair
		}
		return nil
	}
	if privatefs.CheckDir(dir) != nil || !missing(s.file("receiver/registry.db")) || !noSidecars(s.file("receiver/registry.db")) {
		return errPair
	}
	if s.missingReceiver() {
		return errUnpaired
	}
	empty := missing(s.file(database))
	if empty && (v.agent != nil || !noSidecars(s.file(database))) {
		return errPair
	}
	for _, part := range receiverParts {
		path := s.file(part.name)
		if empty && !missing(path) || !empty && privatefs.CheckFile(path) != nil {
			return errPair
		}
	}
	// Restore atomically replaces the input config even if the selected
	// names did not change. A pre-restore approval must never start it.
	for _, name := range []string{receiverDir, configName} {
		info, err := os.Lstat(s.file(name))
		if err != nil {
			return errPair
		}
		stat := info.Sys().(*syscall.Stat_t)
		*fields = append(*fields, fmt.Sprintf("%s:%d:%d", name, stat.Dev, stat.Ino))
	}
	return nil
}

type agentScope struct {
	Workspace string   `json:"workspace"`
	DeviceID  string   `json:"device_id"`
	Units     []string `json:"units,omitempty"`
	Login     bool     `json:"login_outcomes,omitempty"`
}

type agentBinding struct {
	Source    string     `json:"source"`
	Resource  string     `json:"resource"`
	Fleet     agentScope `json:"fleet"`
	Processes []string   `json:"expected_processes,omitempty"`
}

func (b agentBinding) row() map[string]any {
	item := map[string]any{
		"workspace": workspace, "service": "site", "environment": "production", "format": "linux",
		"source": b.Source, "resource": b.Resource, "fleet": b.Fleet,
	}
	if len(b.Processes) != 0 {
		item["expected_processes"] = b.Processes
	}
	return item
}

func (b agentBinding) selection() serviceinput.FleetLinux {
	return serviceinput.FleetLinux{Workspace: b.Fleet.Workspace, DeviceID: b.Fleet.DeviceID, Alias: b.Resource,
		Units: b.Fleet.Units, Processes: b.Processes, LoginOutcomes: b.Fleet.Login}
}

func (b agentBinding) valid(inputs []source) bool {
	return replacement(b.Source) && !slices.ContainsFunc(inputs, func(row source) bool { return row.Name == b.Source }) &&
		b.Fleet.Workspace == receiverSpace && len(b.Fleet.Units) <= 1 && len(b.Processes) <= 1 && b.selection().Valid()
}

func (v selection) describeReceiver() {
	fmt.Printf("Local Fleet on https://127.0.0.1:%d. The same owner administers fleet-site and svc-site. Use paired backups.\n", v.LocalAgent)
	fmt.Println("Fleet stores its own approved endpoint data. Collection requires a separate agent enrollment, review and start.")
	if b := v.agent; b != nil {
		fmt.Printf("Live Linux source %s for device %s ending %s. Projects new health records", b.Source, b.Resource, b.Fleet.DeviceID[24:])
		if !b.selection().HealthOnly() {
			fmt.Printf(" and selected Custom observations (units %v, process names %v, login outcomes %t)", b.Fleet.Units, b.Processes, b.Fleet.Login)
		}
		fmt.Println(" after registration in the panel.")
	} else {
		fmt.Println("No Fleet device is bound to the site yet.")
	}
}

// Status is only a selector. Require the exact non-secret agent output and
// verify it against the real, stopped receiver before accepting a binding.
func statusDevice() (fleet.Device, error) {
	var d fleet.Device
	info, err := os.Stdin.Stat()
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		return d, errBinding
	}
	data, err := io.ReadAll(io.LimitReader(os.Stdin, (16<<10)+1))
	if err != nil || len(data) > 16<<10 || json.Unmarshal(data, &d) != nil {
		return d, errBinding
	}
	canonical, err := json.Marshal(d)
	if err != nil || !bytes.Equal(data, append(canonical, '\n')) || d.Workspace != receiverSpace ||
		d.OS != "linux" || d.Arch != runtime.GOARCH || d.Revoked {
		return d, errBinding
	}
	return d, nil
}

// Keep other receivers out. Open validates the existing legacy registry
// under its own transaction lock. No TLS service or delivery callback runs.
func (s site) activeDevice(d fleet.Device, previous *agentBinding) bool {
	manager, err := fleet.Open(s.file(receiverDir), []string{"127.0.0.1"},
		func(context.Context, fleet.Device, []json.RawMessage) (fleet.Receipt, error) {
			return fleet.Receipt{}, fleet.ErrUnavailable
		})
	if err != nil {
		return false
	}
	previousRetired := previous == nil || previous.Fleet.DeviceID == d.ID
	current := false
	for _, stored := range manager.Devices(receiverSpace) {
		if previous != nil && stored.ID == previous.Fleet.DeviceID && stored.Revoked {
			previousRetired = true
		}
		if stored.ID != d.ID {
			continue
		}
		expires, err := time.Parse(time.RFC3339Nano, stored.ExpiresAt)
		current = err == nil && expires.After(time.Now()) && !stored.Revoked && stored.Alias == d.Alias &&
			stored.Profile == d.Profile && stored.Arch == d.Arch && stored.OS == d.OS &&
			stored.ExpiresAt == d.ExpiresAt && stored.LastSeen != ""
	}
	return current && previousRetired
}

func (s site) bindAgent(args []string) error {
	if len(args) == 0 {
		return usage
	}
	f := flag.NewFlagSet("bind-agent", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	unit := f.String("unit", "", "one selected service unit")
	process := f.String("process", "", "one selected process name")
	login := f.Bool("login-outcomes", false, "include login outcomes")
	if f.Parse(args[1:]) != nil || f.NArg() != 0 {
		return usage
	}
	d, err := statusDevice()
	if err != nil {
		return err
	}
	b := agentBinding{Source: args[0], Resource: d.Alias, Fleet: agentScope{Workspace: receiverSpace, DeviceID: d.ID, Login: *login}}
	if *unit != "" {
		b.Fleet.Units = []string{*unit}
	}
	if *process != "" {
		b.Processes = []string{*process}
	}
	expected := "custom"
	if b.selection().HealthOnly() {
		expected = "minimal"
	}
	if d.Profile != expected {
		return errBinding
	}
	lock, err := privatefs.TryLock(s.file(managerLock))
	if err != nil {
		return errOffline
	}
	defer lock.Close()
	v, err := s.scope()
	if err != nil {
		return err
	}
	if v.LocalAgent == 0 || missing(s.file(database)) || !b.valid(v.inputs) || v.check.uses(b.Source) ||
		v.agent != nil && v.agent.Source == b.Source {
		return errBinding
	}
	receiver, err := privatefs.TryLock(s.file("receiver/receiver.lock"))
	if err != nil {
		return errOffline
	}
	defer receiver.Close()
	if !s.activeDevice(d, v.agent) {
		return errors.New("verify an active device in this Fleet and revoke any previous device before replacing it")
	}
	v.agent = &b
	if privatefs.WriteFile(s.file(configName), s.config(v)) != nil {
		return errProfile
	}
	fmt.Printf("Prepared %s for %s. Review and start the panel, then register this Linux source. Collection remains separate.\n", b.Source, b.Resource)
	return nil
}
