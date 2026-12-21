package main

import "fmt"

// Pinned to the reviewed configuration in tests/capacity/profiles.yaml.
// The test checks this digest. The official 600-second workload has no
// execution path here, including in a capacity build.
const (
	profileDigest    = "34a18c0b7cb9c21498ae203ee322e0ef0b439cace2e776010c6f35256171072a"
	spaces           = 20
	usersPerSpace    = 50
	devicesPerSpace  = 25
	sessionsPerSpace = 5
	streamsPerSpace  = 3
	shortSeconds     = 30
	shortName        = "team_short"
	probeName        = "team_probe"
	networkName      = "team_network"
	soakName         = "team_soak"
)

func reducedTeam() stage { return stage{500, 120, 256 << 20, 16 << 20} }
func probeTeam() stage   { return stage{500, 150, 336 << 20, 32 << 20} }
func networkTeam() stage { return stage{500, 780, 1536 << 20, 256 << 20} }

// The one-hour soak has a separate explicit opt-in. Shorter profiles keep
// their original disk, time, rate and memory limits.
func soakTeam() stage { return stage{500, 3870, 3840 << 20, 896 << 20} }

func (p stage) rssLimit() int64 {
	if p == soakTeam() {
		return 512 << 20
	}
	return maxRSS
}
func (p stage) heapLimit() int64 {
	if p == soakTeam() {
		return 288 << 20
	}
	return 112 << 20
}
func spaceName(i int) string { return fmt.Sprintf("fleet-load-%02d", i) }

func (p stage) networkSeconds() int {
	switch p {
	case probeTeam():
		return 60
	case networkTeam():
		return 600
	case soakTeam():
		return 3600
	}
	return 0
}

// Interleave four hot events with six round-robin events in every group
// of ten. A single continuous counter avoids favoring the first spaces.
func target(index int) int {
	if index%10 < 4 {
		return 0
	}
	return 1 + (index/10*6+index%10-4)%(spaces-1)
}
func interaction(slot int) string {
	switch v := (slot * 37) % 100; {
	case v < 35:
		return "search"
	case v < 60:
		return "dashboard"
	case v < 80:
		return "open_evidence"
	case v < 95:
		return "list_cases"
	default:
		return "edit_case"
	}
}

func deployment(seconds int) object {
	var events [spaces]int
	for i := range seconds * rate {
		events[target(i)]++
	}
	mix := map[string]int{}
	for i := range seconds / 30 * 100 {
		mix[interaction(i)]++
	}
	var allocation []object
	for i, n := range events {
		allocation = append(allocation, object{"workspace": spaceName(i), "events": n, "accounts": usersPerSpace, "devices": devicesPerSpace, "logical_sessions": sessionsPerSpace, "streams": streamsPerSpace})
	}
	heartbeats := 500 * ((seconds + 59) / 60)
	return object{
		"profile_document_sha256": profileDigest, "steady_seconds_target": seconds,
		"workspaces": spaces, "accounts": 1000, "logical_sessions": 100, "sse_subscribers": 60, "devices": 500,
		"target_events_per_second": rate, "events": rate * seconds, "heartbeats": heartbeats, "heartbeat_interval_seconds": 60,
		"event_payload_bytes": 1024, "hot_workspace_percent": 40, "interaction_mix_counts": mix, "session_interval_seconds": 30,
		"expected_stream_frames": (rate*seconds + heartbeats) * streamsPerSpace,
		"assignment":             allocation, "cluster_layout": "One temporary PostgreSQL cluster and database. Seed all distinct grants together before starting one isolated receiver and projection per workspace. No shared registry files.",
		"network": "Private PostgreSQL Unix socket and loopback HTTP and mTLS. No physical hosts or browser sessions.",
	}
}
func teamPlan() object {
	plan := deployment(600)
	plan["status"] = "DRY_RUN"
	plan["profile"] = "team"
	plan["official_team_profile"] = "NOT_RUN"
	plan["execution_enabled"] = false
	plan["external_inference"] = "disabled"
	plan["disk_bytes_estimate_lite_formula"] = 530456576
	plan["limitations"] = "The Lite sizing model excludes PostgreSQL, backups, retained snapshots and replicas. Recheck disk, client and server resources on a dedicated isolated host before a full-duration run."
	return plan
}
