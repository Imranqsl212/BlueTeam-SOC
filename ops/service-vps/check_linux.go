package main

import (
	"errors"
	"fmt"
	"slices"
	"strconv"

	"bluesoc/internal/privatefs"
)

// A local application check is an operator selection. It is kept out of
// snapshots so a restored service cannot silently start querying a port.
type checkBinding struct {
	Source string
	Port   int
}

var errRestoreCheck = errors.New("restore into a new profile without a local check, then explicitly bind and review the intended application")

func (b *checkBinding) uses(id string) bool {
	return b != nil && b.Source == id
}

func (b checkBinding) valid(v selection) bool {
	return replacement(b.Source) && b.Port >= 1024 && b.Port <= 65535 && b.Port != v.Port &&
		b.Port != v.LocalAgent && !(v.Inbox && b.Port == 19120) &&
		(v.agent == nil || b.Source != v.agent.Source) &&
		!slices.ContainsFunc(v.inputs, func(item source) bool { return b.Source == item.Name })
}

func (b checkBinding) row() map[string]any {
	return map[string]any{
		"workspace": workspace, "service": "site", "environment": "production",
		"source": b.Source, "resource": "app-vps", "format": "availability",
		"local_check": map[string]int{"port": b.Port},
	}
}

func (v selection) describeCheck() {
	if c := v.check; c != nil {
		fmt.Printf("Local check %s for app-vps. The svc-site owner can approve periodic GET /healthz over HTTP on 127.0.0.1:%d.\n", c.Source, c.Port)
		fmt.Println("Expected X-Blue-SOC-Service: svc-site/site/production. Two-second timeout, 30 seconds after each attempt.")
		fmt.Println("New checks require confirmation in Services. A previously approved, active, identical check resumes on startup without another prompt.")
		fmt.Println("Stores event and source IDs, scope, times, outcome, HTTP status and latency. Response bodies and headers are discarded.")
	} else {
		fmt.Println("No local application check is configured.")
	}
	fmt.Println("After unbinding, earlier observations cannot confirm current readiness.")
}

// Change a single operator file under the manager lock. Registration,
// pausing and revocation remain separate actions in the authenticated UI.
func (s site) changeCheck(action string, args []string) error {
	var next *checkBinding
	switch action {
	case "bind-check":
		if len(args) != 3 || args[1] != "--port" {
			return usage
		}
		port, err := strconv.Atoi(args[2])
		if err != nil || strconv.Itoa(port) != args[2] {
			return usage
		}
		next = &checkBinding{Source: args[0], Port: port}
	case "unbind-check":
		if len(args) != 1 {
			return usage
		}
	default:
		return usage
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
	if next == nil {
		if !v.check.uses(args[0]) {
			return errors.New("specify the current local check source ID from review")
		}
	} else {
		if v.check != nil {
			return errors.New("a local check is already configured, revoke the prior source in Services and unbind it before choosing another")
		}
		if !next.valid(v) {
			return errors.New("select a separate source ID and the approved local application port between 1024 and 65535")
		}
	}
	v.check = next
	if privatefs.WriteFile(s.file(configName), s.config(v)) != nil {
		return errProfile
	}
	if next == nil {
		fmt.Println("Removed the local check binding. Retain historical evidence. Revoke the source in Services to retire its permission.")
	} else {
		fmt.Println("Prepared a local application check. Review the port and any earlier consent before starting.")
	}
	return nil
}
