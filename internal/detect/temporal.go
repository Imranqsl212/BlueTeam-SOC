package detect

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
)

// These sequences use endpoint observation time. There is no session ID,
// effective UID or raw service journal in schema 1. Even ordered observations
// within a single poll cannot prove that an operation caused a later change.
const activityWindow = 5 * time.Minute

type accessActivity struct {
	login   observations // up to five failures and their following success
	utility observation
}

func (a *accessActivity) recent(now observation) bool {
	if n := len(a.login); n > 0 && now.at.Sub(a.login[n-1].at) <= activityWindow {
		return true
	}
	*a = accessActivity{}
	return false
}

func (a *accessActivity) process(now observation, emit report) {
	if a.recent(now) && a.utility.id == "" {
		a.utility = now
		// Keep the original utility incident when late login evidence arrives.
		// Existing decisions and risk must apply once to this same event.
		rule := "fleet-privilege-utility"
		if now.value == "sudo" || now.value == "su" {
			rule = "fleet-privilege-after-login"
		}
		emit(rule, sensitive, "low",
			fmt.Sprintf("A %s process appeared on this endpoint within five minutes of an SSH success following repeated failures. No shared session or privilege change is established.", now.value),
			"Check the session and privilege audit records for approved activity and a matching account.", a.login)
		return
	}
	if now.value != "sudo" && now.value != "su" {
		emit("fleet-privilege-utility", pattern, "low",
			fmt.Sprintf("The privilege management utility %s became visible. A name alone cannot establish whether privileges changed.", now.value),
			"Check account and group audit records against approved administration tasks.", nil)
	}
}

// Only connect an observed utility to an applicable policy file. Never infer
// an account identity from a pathname or include home directories in a reason.
func policyFor(utility, name string) bool {
	if !path.IsAbs(name) || path.Clean(name) != name {
		return false
	}
	sudoers := name == "/etc/sudoers" || path.Dir(name) == "/etc/sudoers.d"
	group := name == "/etc/group" || name == "/etc/gshadow"
	account := name == "/etc/passwd" || name == "/etc/shadow"
	switch utility {
	case "visudo":
		return sudoers
	case "groupmod", "gpasswd":
		return group
	case "usermod":
		return account || group
	case "sudo", "su", "pkexec":
		return sudoers || group || account || strings.HasSuffix(name, "/.ssh/authorized_keys")
	}
	return false
}

func (a *accessActivity) policy(name string, before, now observation, emit report) bool {
	if !a.recent(now) || !policyFor(a.utility.value, name) {
		return false
	}
	// Include both sides of the digest comparison, even across case windows.
	// Use a new slice because reordering the login trail would affect replay.
	prior := append(observations{before}, a.login...)
	prior = append(prior, a.utility)
	slices.SortFunc(prior, func(x, y observation) int { return x.order - y.order })
	// Enrich the original file alert instead of scoring the same event twice.
	emit("fleet-access-policy-file", sensitive, "low",
		fmt.Sprintf("At least three SSH failures and a success from one address were observed in five minutes. Within five minutes of that success, %s appeared and the watched %q digest differed from its earlier sample. These observations do not establish a shared account, session, exact edit time or effective privilege change.", a.utility.value, path.Base(name)),
		"Validate the SSH session, account audit and effective access policy against an approved change record. Check the source times because log records can arrive together.", prior)
	*a = accessActivity{}
	return true
}

var fileDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

type unitActivity struct {
	before  observation // retained only for a verified pair of differing digests
	update  observation // value holds the exact path that changed
	stop    observation
	started observation // one observed start following this digest change
}

// Reclaim inactive addresses and units even if an address or service name
// never appears again. Each actual match still checks its precise boundary.
func (h *deviceHistory) expireActivity(now time.Time) {
	if now.Before(h.nextSweep) {
		return
	}
	h.nextSweep = now.Add(activityWindow)
	start := now.Add(-activityWindow)
	for ip, failures := range h.failures {
		if len(failures) == 0 || failures[len(failures)-1].at.Before(start) {
			delete(h.failures, ip)
		}
	}
	for name, unit := range h.units {
		if unit.update.at.Before(start) && unit.stop.at.Before(start) {
			delete(h.units, name)
		}
	}
}

// Limit matches to a unit or one of its direct drop-ins. Unrelated files
// sharing a basename, links in *.wants and noncanonical paths are excluded.
func systemdUnit(name string) string {
	if path.Clean(name) != name {
		return ""
	}
	dir, leaf := path.Dir(name), path.Base(name)
	if strings.HasSuffix(leaf, ".conf") && strings.HasSuffix(dir, ".service.d") {
		leaf = strings.TrimSuffix(path.Base(dir), ".d")
		dir = path.Dir(dir)
	}
	switch dir {
	case "/etc/systemd/system", "/run/systemd/system", "/usr/lib/systemd/system", "/lib/systemd/system":
		if len(leaf) > len(".service") && strings.HasSuffix(leaf, ".service") {
			return leaf
		}
	}
	return ""
}

func (h *deviceHistory) transition(unit, change string, now observation, critical bool, emit report) bool {
	if unit == "" {
		return false
	}
	pending := h.units[unit]
	switch change {
	case "stopped":
		if pending.started.id != "" {
			// The previous run ended. A later failure cannot extend it.
			pending = unitActivity{}
		}
		pending.stop = now
		h.units[unit] = pending
		return false
	case "started", "failed":
		delete(h.units, unit)
	default:
		return false
	}
	file := pending.update
	if file.id == "" || now.at.Sub(file.at) > activityWindow {
		return false
	}
	if pending.started.id != "" {
		// A second start invalidates the run. A failure consumes it once.
		if change != "failed" {
			return false
		}
		rule, weight := "fleet-service-start-then-failure", pattern
		consequence := ""
		if critical {
			// Preserve the standalone failure's ID, risk and operator decisions.
			rule, weight = "fleet-security-service", sensitive
			consequence = " This could interrupt protection or visibility."
		}
		emit(rule, weight, "medium",
			fmt.Sprintf("The watched definition or drop-in for %q had a different SHA-256 digest from its previous sample. A start and then a failure were observed within five minutes of the change observation.%s An approved rollout could explain the sequence. The loaded definition and cause are unknown.", unit, consequence),
			"Check current service availability, compare the effective unit with the approved rollout and verify the start and failure times in the service journal.",
			observations{pending.before, file, pending.started})
		return true
	}
	prior := observations{file}
	context := ""
	if stop := pending.stop; stop.id != "" && now.at.Sub(stop.at) <= activityWindow {
		if stop.order < file.order {
			prior = observations{stop, file}
			context = " A stop preceded the file observation."
		} else {
			prior = observations{file, stop}
			context = " A stop followed the file observation."
		}
	}
	rule, result := "fleet-service-after-file-change", "start"
	if change == "failed" {
		rule, result = "fleet-service-failure-after-file-change", "failure"
		if critical {
			rule = "fleet-security-service"
			context += " This could interrupt protection or visibility."
		}
	} else if pending.before.id != "" {
		// Keep one candidate per unit. Its deadline stays anchored to the
		// file change, so a start cannot extend the correlation window.
		h.units[unit] = unitActivity{before: pending.before, update: file, started: now}
	}
	emit(rule, sensitive, "medium",
		fmt.Sprintf("A %s for %q was observed within five minutes of a change to its unit file or drop-in.%s The active configuration and cause are unknown.", result, unit, context),
		"Check the effective unit definition, service journal and approved deployment record.", prior)
	return true
}
