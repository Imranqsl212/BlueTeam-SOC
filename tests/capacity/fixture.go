package main

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"bluesoc/internal/model"
)

const rule = `id: capacity-marker
title: Synthetic job marker
logsource:
  product: windows
  category: process_creation
detection:
  marker:
    Image: CapacityMarker.exe
  condition: marker
`

const (
	seedID = "case-anchor"
	note   = "Reviewed synthetic marker"
)

func workspace(i int) string { return fmt.Sprintf("local-capacity-%d", i) }
func source(i int) string    { return fmt.Sprintf("capacity-source-%d", i) }
func actor(i int) string     { return fmt.Sprintf("participant-%d", i) }

type row struct {
	Tenant        int
	ID, Host, Raw string
	Match, Retry  bool
}

func (r row) key() string { return workspace(r.Tenant) + "/" + r.ID }
func (r row) matches(e model.Event) bool {
	return e.Workspace == workspace(r.Tenant) && e.Source == source(r.Tenant) &&
		e.Host == r.Host && e.ID == r.ID && e.Hash == digest([]byte(r.Raw))
}

type fixture struct {
	Anchors, Heartbeats, Events []row
	Actions                     []string
}

func makeRow(tenant int, id, host, kind string, stamp time.Time, attrs object, size int) row {
	attrs["id"], attrs["host"], attrs["kind"] = id, host, kind
	attrs["ts"] = stamp.Format(time.RFC3339Nano)
	attrs["padding"] = ""
	data, _ := json.Marshal(attrs)
	if size != 0 {
		attrs["padding"] = strings.Repeat("x", size-len(data))
		data, _ = json.Marshal(attrs)
	}
	return row{Tenant: tenant, ID: id, Host: host, Raw: string(data), Match: attrs["Image"] == "CapacityMarker.exe"}
}

// Only this small literal workload is materialized. Dry runs of larger tiers
// use integer arithmetic and never allocate a tenant, account or event array.
func generateReduced() fixture { return synthetic(false) }
func synthetic(smoke bool) fixture {
	p := reducedProfile()
	if smoke {
		p = profile{4, 40, 10, 10, 10, 120}
	}
	rng := rand.New(rand.NewPCG(seed, 1))
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	var f fixture
	for tenant := range p.Workspaces {
		f.Anchors = append(f.Anchors, makeRow(tenant, seedID, fmt.Sprintf("fixture-%d", tenant),
			"process_start", base.Add(-24*time.Hour), object{"Image": "CapacityMarker.exe"}, 0))
	}
	tenants := []int{0, 1, 0, 2, 3}
	if smoke {
		tenants = append(tenants, tenants...)
	}
	for device, tenant := range tenants {
		f.Heartbeats = append(f.Heartbeats, makeRow(tenant, fmt.Sprintf("heartbeat-%d", device),
			fmt.Sprintf("sensor-%d", device), "heartbeat", base.Add(-time.Second), object{"status": "ready"}, 512))
	}
	if smoke {
		for device, tenant := range tenants {
			f.Heartbeats = append(f.Heartbeats, makeRow(tenant, fmt.Sprintf("pulse-%d", device), fmt.Sprintf("sensor-%d", device), "heartbeat", base.Add(60*time.Second), object{"status": "ready"}, 512))
		}
	}
	for i := range p.EPS * p.Seconds {
		device := i % p.Endpoints
		kind := []string{"process_start", "network_connect", "login_success", "process_exit"}[(i/p.Endpoints)%4]
		attrs := object{"sample": rng.Uint32(), "proc": fmt.Sprintf("synthetic-%d", device)}
		switch kind {
		case "process_start":
			attrs["Image"] = "CapacityWorker.exe"
			if i < p.Endpoints {
				attrs["Image"] = "CapacityMarker.exe"
			}
		case "network_connect":
			attrs["address"], attrs["port"] = "192.0.2.15", 443
		}
		stamp := base.Add(time.Second * time.Duration(i) / time.Duration(p.EPS))
		if i%10 == 9 {
			stamp = stamp.Add(-3 * time.Second)
		}
		stamp = stamp.In(time.FixedZone("", (i%3-1)*3600))
		r := makeRow(tenants[device], fmt.Sprintf("sample-%03d", i), f.Heartbeats[device].Host,
			kind, stamp, attrs, 896+(i%2)*256)
		r.Retry = i < p.Endpoints
		f.Events = append(f.Events, r)
	}
	// Each group of five runs concurrently, one action per session.
	f.Actions = []string{
		"search", "search", "dashboard", "search", "list_cases",
		"dashboard", "open_evidence", "search", "list_cases", "search",
		"open_evidence", "dashboard", "list_cases", "search", "open_evidence",
		"edit_case", "search", "open_evidence", "dashboard", "dashboard",
	}
	if smoke {
		f.Actions = append(f.Actions, f.Actions...)
		// Keep the two independent edits on distinct workspaces.
		f.Actions[35], f.Actions[36] = f.Actions[36], f.Actions[35]
	}
	return f
}

func (f fixture) fingerprint() string {
	return checksum(struct {
		Rule    string
		Fixture fixture
	}{rule, f})
}
