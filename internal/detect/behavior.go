package detect

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/netip"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"bluesoc/internal/model"
)

// Behavior evaluates a caller-authorized endpoint history. Rebuilding state
// in observation order makes late arrivals reproducible without learning
// from future events. The caller owns the durable evidence and dispositions.
func Behavior(events []model.Event) []model.Alert {
	type row struct {
		event *model.Event
		at    time.Time
		scope string
		seq   uint64
	}
	ordered := make([]row, 0, len(events))
	for i := range events {
		e := &events[i]
		device := attribute(e, "device_id")
		if e.Product != "bluesoc-endpoint" || device == "" || e.Workspace == "" || e.Source == "" || e.Host == "" || e.ID == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, e.TS)
		if err != nil {
			continue
		}
		scope := encodeParts(e.Workspace, e.Source, device, e.Host, e.User)
		ordered = append(ordered, row{e, at.UTC(), scope, collectorSequence(e)})
	}
	slices.SortFunc(ordered, func(a, b row) int {
		if c := a.at.Compare(b.at); c != 0 {
			return c
		}
		if a.scope != b.scope {
			return strings.Compare(a.scope, b.scope)
		}
		return comparePoll(a.seq, a.event.ID, b.seq, b.event.ID)
	})
	alerts := []model.Alert{}
	history := map[string]*deviceHistory{}
	seen := map[[2]string]bool{}
	for order, r := range ordered {
		e := r.event
		key := [2]string{r.scope, e.ID}
		if seen[key] {
			continue
		}
		seen[key] = true
		h := history[r.scope]
		if h == nil {
			h = &deviceHistory{
				failures: map[string]observations{}, processes: map[string]observation{},
				files: map[string]observation{}, units: map[string]unitActivity{},
			}
			history[r.scope] = h
		}
		emit := func(rule string, weight int, confidence, what, next string, prior observations) {
			const revision = "behavior/1"
			ids := make([]string, 0, len(prior)+1)
			for _, record := range prior {
				ids = append(ids, record.id)
			}
			ids = append(ids, e.ID)
			sum := sha256.Sum256([]byte(encodeParts(r.scope, rule, revision, e.ID)))
			alerts = append(alerts, model.Alert{
				ID: "behavior-" + hex.EncodeToString(sum[:]), EventID: e.ID, RuleID: rule, Revision: revision,
				EvidenceIDs: ids, Confidence: confidence, Weight: weight, Recommended: next,
				Reason: fmt.Sprintf("Observed on %s at %s. %s Review weight +%d for %s.",
					e.Host, r.at.Format(time.RFC3339Nano), what, weight, weightBasis[weight]),
			})
		}
		h.observe(e, observation{id: e.ID, at: r.at, order: order}, emit)
	}
	return alerts
}

// Fixed triage contributions are separate from confidence in the evidence.
// Neither value represents a probability of compromise.
const (
	deviation = 10
	pattern   = 20
	sensitive = 30
)

var weightBasis = map[int]string{
	deviation: "a baseline deviation",
	pattern:   "a reviewable activity pattern",
	sensitive: "a security-sensitive change or sequence",
}

type report func(rule string, weight int, confidence, what, next string, prior observations)

type observation struct {
	id, value string
	at        time.Time
	order     int // event time, then numeric collector sequence for a shared poll
}

type observations []observation

func (w observations) since(start time.Time) observations {
	for len(w) != 0 && w[0].at.Before(start) {
		w = w[1:]
	}
	return w
}

func (w observations) last(n int) observations { return w[max(0, len(w)-n):] }

type deviceHistory struct {
	failures  map[string]observations
	access    accessActivity
	denials   observations
	peers     observations
	launches  observations
	processes map[string]observation
	files     map[string]observation
	units     map[string]unitActivity
	nextSweep time.Time
	metrics   metricHistory
}

func attribute(e *model.Event, key string) string {
	value, _ := e.Attrs[key].(string)
	return value
}

func counter(e *model.Event, key string) (uint64, bool) {
	switch v := e.Attrs[key].(type) {
	case json.Number:
		n, err := strconv.ParseUint(string(v), 10, 64)
		return n, err == nil
	case float64:
		return uint64(v), v >= 0 && v < math.MaxUint64 && v == math.Trunc(v)
	case int:
		return uint64(v), v >= 0
	case uint64:
		return v, true
	}
	return 0, false
}

func collectorSequence(e *model.Event) uint64 {
	if seq, ok := counter(e, "sequence"); ok {
		return seq
	}
	return 0
}

// A single collector poll can project several ordered log records with
// the same timestamp. Sequence 10 must follow sequence 9.
func comparePoll(seqA uint64, idA string, seqB uint64, idB string) int {
	if c := cmp.Compare(seqA, seqB); c != 0 {
		return c
	}
	return strings.Compare(idA, idB)
}

func (h *deviceHistory) observe(e *model.Event, now observation, emit report) {
	if e.Kind == "login" || e.Kind == "service_change" || e.Kind == "file_integrity_change" {
		h.expireActivity(now.at)
	}
	switch e.Kind {
	case "login":
		h.login(e, now, emit)
	case "network_connection":
		h.network(e, now, emit)
	case "process_observed", "process_start", "process_exit":
		h.process(e, now, emit)
	case "security_event":
		switch attribute(e, "action") {
		case "audit_config_changed":
			emit("fleet-audit-policy", sensitive, "medium",
				"The audit subsystem reported a configuration change. Collection coverage may have changed. Authorization is unknown.",
				"Compare the active audit policy with the approved baseline and check the change record.", nil)
		case "apparmor_denied", "selinux_denied":
			h.denials = h.denials.since(now.at.Add(-time.Minute))
			if len(h.denials) == 2 {
				emit("fleet-policy-denials", pattern, "medium",
					"Three mandatory access control denials were observed within one minute. The requests were denied.",
					"Check the policy journal and recent application deployments for a permissions mismatch.", h.denials)
			}
			h.denials = append(h.denials, now).last(3)
		}
	case "file_integrity_observation", "file_integrity_change", "file_integrity_error":
		h.file(e, now, emit)
	case "service_change":
		h.service(e, now, emit)
	case "endpoint_health":
		// A restart or a change of collection scope invalidates the
		// comparison population for process activity as well as metrics.
		hadSample := !h.metrics.previous.at.IsZero()
		reset := h.metrics.sample(e, now, emit)
		if reset || attribute(e, "process_visibility") == "error" {
			h.launches = nil
			clear(h.processes)
		}
		// Peer counts describe a continuous window. A restarted or disabled
		// observer cannot distinguish a new peer from a pre-existing one.
		if (hadSample && reset) || attribute(e, "network_visibility") != "polling" {
			h.peers = nil
		}
		visibility := attribute(e, "security_event_visibility")
		if (hadSample && reset) || visibility == "error" || visibility == "disabled" || visibility == "unsupported" {
			// Do not bridge interrupted SSH or service logs. The bounded
			// health-only path never emits a temporal alert by itself.
			clear(h.failures)
			clear(h.units)
			h.denials = nil
			h.access = accessActivity{}
		}
		if attribute(e, "process_visibility") == "error" {
			h.access = accessActivity{}
		}
	}
}

func (h *deviceHistory) login(e *model.Event, now observation, emit report) {
	addr, err := netip.ParseAddr(attribute(e, "src_ip"))
	if err != nil || attribute(e, "service") != "sshd" {
		return
	}
	ip := addr.Unmap().String()
	recent := h.failures[ip].since(now.at.Add(-activityWindow))
	switch attribute(e, "result") {
	case "failure":
		if len(recent) == 4 {
			emit("fleet-ssh-failures", pattern, "medium",
				fmt.Sprintf("Five SSH failures from %s were observed within five minutes. Source records may have arrived together.", ip),
				"Review SSH log timestamps, account names and authorized maintenance for this source.", recent)
		}
		h.failures[ip] = append(recent, now).last(5)
	case "success":
		// A second success can belong to an unrelated session even on the
		// same host. Never carry an older trail across that boundary.
		h.access = accessActivity{}
		if len(recent) >= 3 {
			emit("fleet-ssh-success-after-failures", sensitive, "medium",
				fmt.Sprintf("An SSH success followed at least three failures from %s in five minutes of observations. The address may be shared and account linkage is unknown.", ip),
				"Confirm the successful login with the account owner and check the source log times and authentication method.", recent)
			h.access.login = append(recent, now)
		}
		delete(h.failures, ip)
	}
}

func (h *deviceHistory) network(e *model.Event, now observation, emit report) {
	addr, err := netip.ParseAddr(attribute(e, "dst_ip"))
	if err != nil || !addr.Unmap().IsGlobalUnicast() || attribute(e, "protocol") != "tcp" || attribute(e, "change") != "opened" {
		return
	}
	now.value = addr.Unmap().String()
	// Only the latest observation per peer counts. A repeated connection
	// refreshes its window position without incrementing the peer count.
	recent := h.peers.since(now.at.Add(-time.Minute))
	for i, p := range recent {
		if p.value == now.value {
			h.peers = append(slices.Delete(recent, i, i+1), now)
			return
		}
	}
	if len(recent) == 7 {
		emit("fleet-tcp-peer-burst", pattern, "medium",
			"Newly visible established TCP connections included eight distinct peers within a minute. The initiator and transferred data are unknown.",
			"Compare peer addresses and ports with expected workloads, proxy records and scheduled jobs.", recent)
	}
	h.peers = append(recent, now).last(8)
}

func (h *deviceHistory) process(e *model.Event, now observation, emit report) {
	if e.Kind == "process_exit" {
		delete(h.processes, e.Proc)
		return
	}
	now.value = attribute(e, "name")
	if now.value == "" || now.value == "<unavailable>" {
		return
	}
	if e.Proc != "" {
		h.processes[e.Proc] = now
	}
	if e.Kind != "process_start" {
		return
	}
	switch now.value {
	case "bash", "sh", "dash", "zsh":
		if parent, ok := h.processes[e.Parent]; ok {
			switch parent.value {
			case "nginx", "httpd", "apache2":
				emit("fleet-web-shell-child", sensitive, "medium",
					fmt.Sprintf("A %s process appeared with a %s web service parent. This interpreter relationship needs review.", now.value, parent.value),
					"Check the service deployment, approved scripts and matching application log entries.", observations{parent})
			}
		}
	case "usermod", "groupmod", "gpasswd", "visudo", "pkexec", "sudo", "su":
		h.access.process(now, emit)
	}
	// Compare launches only, excluding initial inventories and restarts.
	h.launches = h.launches.since(now.at.Add(-time.Hour))
	if len(h.launches) == 12 {
		names := map[string]bool{}
		for _, p := range h.launches {
			names[p.value] = true
		}
		if len(names) <= 3 && !names[now.value] {
			emit("fleet-novel-process", deviation, "low",
				fmt.Sprintf("Process %q was absent from the previous 12 starts within one hour. Those starts had only %d distinct names.", now.value, len(names)),
				"Verify the executable origin, parent process and recent deployment history. Names can be reused.", h.launches)
		}
	}
	h.launches = append(h.launches, now).last(12)
}

func (h *deviceHistory) file(e *model.Event, now observation, emit report) {
	name := attribute(e, "path")
	if name == "" {
		return
	}
	unit := systemdUnit(name)
	if pending, ok := h.units[unit]; ok && pending.update.value == name {
		// A fresh baseline, another update or an unavailable file ends
		// any candidate tied to the previous contents of this path.
		h.units[unit] = unitActivity{stop: pending.stop}
	}
	now.value = attribute(e, "sha256")
	if e.Kind == "file_integrity_error" || now.value == "" {
		delete(h.files, name)
		return
	}
	before, exists := h.files[name]
	h.files[name] = now
	if e.Kind != "file_integrity_change" {
		return
	}
	var prior observations
	compared := exists && fileDigest.MatchString(before.value) && fileDigest.MatchString(now.value)
	detail := "The collector reported a change without a retained prior digest."
	if exists {
		prior = observations{before}
		detail = "The SHA-256 digest differs from the preceding observation."
		if !compared {
			detail = "The samples do not contain two valid SHA-256 digests for comparison."
		} else if before.value == now.value {
			detail = "The metadata changed while the SHA-256 digest stayed the same."
		}
	}
	// Use the basename in the reason. The complete path stays in evidence.
	leaf := path.Base(name)
	if unit != "" && (!exists || before.value != now.value) {
		pending := unitActivity{stop: h.units[unit].stop, update: now}
		if compared {
			pending.before = before
		}
		pending.update.value = name
		h.units[unit] = pending
	}
	if name == "/etc/passwd" || name == "/etc/shadow" || name == "/etc/group" || name == "/etc/gshadow" ||
		name == "/etc/sudoers" || path.Dir(name) == "/etc/sudoers.d" || leaf == "authorized_keys" {
		if compared && before.value != now.value && h.access.policy(name, before, now, emit) {
			return
		}
		emit("fleet-access-policy-file", sensitive, "medium",
			fmt.Sprintf("Watched access policy file %q changed. %s Actual permission changes and authorization are unknown.", leaf, detail),
			"Compare access policy and group membership with the approved versions and confirm the change owner.", prior)
		return
	}
	confidence := "medium"
	if compared {
		confidence = "high"
	}
	emit("fleet-file-integrity", pattern, confidence,
		fmt.Sprintf("The explicitly watched file %q changed. %s", leaf, detail),
		"Review the file history against the approved digest and maintenance window.", prior)
}

func (h *deviceHistory) service(e *model.Event, now observation, emit report) {
	unit := attribute(e, "service")
	change := attribute(e, "change")
	var critical bool
	switch unit {
	case "auditd.service", "rsyslog.service", "systemd-journald.service", "firewalld.service", "ufw.service", "apparmor.service":
		critical = true
	}
	if h.transition(unit, change, now, critical, emit) {
		return
	}
	if critical && (change == "stopped" || change == "failed") {
		emit("fleet-security-service", sensitive, "medium",
			fmt.Sprintf("Security or logging unit %q reported %s. This could interrupt protection or visibility.", unit, change),
			"Check current unit status, the service journal and the approved maintenance window.", nil)
	}
}

type measurement struct {
	observation
	value  float64
	anchor observation // CPU intervals also require their starting counter.
}

type baseline struct {
	points []measurement
	active bool
}

type metricHistory struct {
	previous          observation
	profile           string
	processVisibility string
	uptime            uint64
	cpuTotal          uint64
	cpuIdle           uint64
	cpu, ram, count   baseline
}

const (
	metricSamples = 8
	metricMaxGap  = 2 * time.Minute

	// HealthLookback is the prior sample count needed to evaluate the
	// next health observation in isolation. CPU needs one extra counter
	// to form eight intervals and one more to recover whether the previous
	// interval was already anomalous. A larger gap resets all baselines.
	HealthLookback    = metricSamples + 2
	HealthLookbackAge = HealthLookback * metricMaxGap
)

// sample returns whether a new comparison population was started.
func (m *metricHistory) sample(e *model.Event, now observation, emit report) bool {
	profile := encodeParts(attribute(e, "collection_profile"), attribute(e, "process_scope"))
	uptime, _ := counter(e, "collector_uptime_ms")
	gap := now.at.Sub(m.previous.at)
	reset := gap <= 0 || gap > metricMaxGap || m.profile != profile || uptime < m.uptime
	if reset {
		*m = metricHistory{}
	}
	visibility := attribute(e, "process_visibility")
	if visibility != m.processVisibility {
		// A newly visible process population invalidates only this count.
		// CPU counters and memory measurements remain comparable.
		m.count = baseline{}
		m.processVisibility = visibility
	}
	if v, ok := counter(e, "process_count"); ok &&
		(visibility == "polling" || visibility == "polling_permission_limited") {
		m.count.observe(measurement{observation: now, value: float64(v)}, "process-count", "Visible process count", emit)
	} else {
		m.count = baseline{}
	}
	total, hasTotal := counter(e, "memory_total_bytes")
	free, hasFree := counter(e, "memory_available_bytes")
	if hasTotal && hasFree && total > 0 && free <= total {
		used := 100 * float64(total-free) / float64(total)
		m.ram.observe(measurement{observation: now, value: used}, "memory", "Used memory", emit)
	} else {
		m.ram = baseline{}
	}
	ticks, hasTicks := counter(e, "cpu_total_ticks")
	idle, hasIdle := counter(e, "cpu_idle_ticks")
	if !hasTicks || !hasIdle || idle > ticks {
		ticks, idle = 0, 0
	}
	if m.cpuTotal > 0 && ticks > m.cpuTotal && idle >= m.cpuIdle && idle-m.cpuIdle <= ticks-m.cpuTotal {
		busy := 100 * (1 - float64(idle-m.cpuIdle)/float64(ticks-m.cpuTotal))
		m.cpu.observe(measurement{observation: now, value: busy, anchor: m.previous}, "cpu", "Busy CPU", emit)
	} else {
		m.cpu = baseline{}
	}
	m.previous, m.profile, m.uptime = now, profile, uptime
	m.cpuTotal, m.cpuIdle = ticks, idle
	return reset
}

// Compare against the previous eight comparable measurements, excluding
// this sample. A minimum practical change prevents noise on flat baselines.
func (b *baseline) observe(x measurement, rule, name string, emit report) {
	const n = metricSamples
	if len(b.points) == n {
		var mean, variance float64
		for _, p := range b.points {
			mean += p.value / n
		}
		for _, p := range b.points {
			variance += (p.value - mean) * (p.value - mean) / n
		}
		sd := math.Sqrt(variance)
		unit, minimum := "%", math.Max(90, mean+20)
		if rule == "process-count" {
			unit, minimum = "", mean+math.Max(10, mean*0.5)
		}
		unusual := x.value >= minimum && x.value > mean+3*sd
		if unusual && !b.active {
			var prior observations
			if start := b.points[0].anchor; start.id != "" {
				prior = append(prior, start)
			}
			for _, p := range b.points {
				prior = append(prior, p.observation)
			}
			emit("fleet-"+rule+"-deviation", deviation, "low",
				fmt.Sprintf("%s reached %.1f%s, above the prior eight-sample mean of %.1f%s by more than three standard deviations (SD %.1f, minimum %.1f%s).",
					name, x.value, unit, mean, unit, sd, minimum, unit),
				"Compare capacity, scheduled jobs and workload changes. A short baseline cannot establish malicious activity.", prior)
		}
		b.active = unusual
		b.points = b.points[1:]
	}
	b.points = append(b.points, x)
}
