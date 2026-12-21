// Command capacity defaults to a cost estimate. Only the two fixed smoke
// fixtures can execute, in a dedicated build with an exact environment grant.
// There is intentionally no URL, database path or workload-file argument.
package main

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

//go:embed profiles.yaml
var targets []byte

const (
	approvedDigest = "34a18c0b7cb9c21498ae203ee322e0ef0b439cace2e776010c6f35256171072a"
	reduced        = "reduced_smoke"
	timeout        = 28 * time.Second
	diskReserve    = 64 << 20
	databaseLimit  = 16 << 20
	rssLimit       = 192 << 20
	seed           = 238051
)

type profile struct {
	Workspaces int `yaml:"workspaces" json:"workspaces"`
	Accounts   int `yaml:"accounts" json:"accounts"`
	Sessions   int `yaml:"concurrent_sessions" json:"concurrent_sessions"`
	Endpoints  int `yaml:"endpoints" json:"endpoints"`
	EPS        int `yaml:"events_per_second" json:"events_per_second"`
	Seconds    int `yaml:"steady_seconds" json:"steady_seconds"`
}

type workload struct {
	Period      int            `yaml:"active_session_period_seconds" json:"active_session_period_seconds"`
	Subscribers int            `yaml:"live_subscriber_percent" json:"live_subscriber_percent"`
	Mix         map[string]int `yaml:"interaction_mix_percent" json:"interaction_mix_percent"`
	Bytes       int            `yaml:"event_payload_bytes_average" json:"event_payload_bytes_average"`
	Heartbeat   int            `yaml:"device_heartbeat_seconds" json:"device_heartbeat_seconds"`
	Hot         int            `yaml:"fairness_hot_workspace_event_percent" json:"fairness_hot_workspace_event_percent"`
}

type config struct {
	Version   int                `yaml:"version"`
	Default   string             `yaml:"default_profile"`
	Scope     string             `yaml:"target_scope"`
	Inference string             `yaml:"external_inference"`
	Workload  workload           `yaml:"workload"`
	Profiles  map[string]profile `yaml:"profiles"`
}

type plan struct {
	Name     string   `json:"profile"`
	Profile  profile  `json:"parameters"`
	Work     workload `json:"base_workload"`
	PeriodMS int      `json:"effective_session_period_ms"`
	Execute  bool     `json:"execute"`
}

func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func parseTargets(data []byte) (config, error) {
	var c config
	d := yaml.NewDecoder(bytes.NewReader(data))
	d.KnownFields(true)
	// Pin the reviewed v1 document as well as checking its types. This rejects
	// renaming a reduced load to an official tier, aliases and silent defaults.
	if len(data) > 8192 || d.Decode(&c) != nil || d.Decode(new(any)) != io.EOF ||
		c.Version != 1 || c.Default != "smoke" || c.Scope != "isolated_test_deployment_only" ||
		c.Inference != "disabled" || len(c.Profiles) != 5 || digest(data) != approvedDigest {
		return config{}, errors.New("invalid or changed v1 target configuration")
	}
	return c, nil
}

func reducedProfile() profile {
	return profile{Workspaces: 4, Accounts: 8, Sessions: 5, Endpoints: 5, EPS: 5, Seconds: 10}
}

func options(c config, args []string) (plan, error) {
	p := plan{Name: c.Default, Work: c.Workload, PeriodMS: c.Workload.Period * 1000}
	set := false
	for _, arg := range args {
		switch {
		case arg == "-execute" && !p.Execute:
			p.Execute = true
		case strings.HasPrefix(arg, "-profile=") && !set:
			p.Name = strings.TrimPrefix(arg, "-profile=")
			set = true
		default:
			return plan{}, errors.New("use only -profile=NAME and optionally -execute")
		}
	}
	if p.Name == reduced {
		p.Profile = reducedProfile()
		p.PeriodMS = 2500 // Four interactions per session to exercise all five operations.
	} else {
		var ok bool
		if p.Profile, ok = c.Profiles[p.Name]; !ok {
			return plan{}, errors.New("unknown profile")
		}
	}
	return p, nil
}

type object = map[string]any

func (p plan) events() int64 { return int64(p.Profile.EPS) * int64(p.Profile.Seconds) }
func (p plan) live() int     { return p.Profile.Sessions * p.Work.Subscribers / 100 }
func (p plan) heartbeatCount() int64 {
	// One on arrival, followed by a heartbeat every interval before the end.
	return int64(p.Profile.Endpoints) * int64(1+(p.Profile.Seconds-1)/p.Work.Heartbeat)
}
func (p plan) rawBytes() int64 { return p.events()*int64(p.Work.Bytes) + p.heartbeatCount()*512 }
func (p plan) estimate() int64 {
	return 16<<20 + 8*p.rawBytes() + int64(p.Profile.Accounts)*1024 + int64(p.Profile.Workspaces)*32768
}
func (p plan) forecast() object {
	return object{"events": p.events(), "heartbeats": p.heartbeatCount(), "subscribers": p.live(),
		"interactions":       int64(p.Profile.Sessions) * int64(1+(p.Profile.Seconds*1000-1)/p.PeriodMS),
		"raw_bytes_estimate": p.rawBytes(), "disk_bytes_estimate": p.estimate(),
		"assumptions":                 "16 MiB startup + 8x unique telemetry including 512 B per heartbeat + 1 KiB/account + 32 KiB/workspace. Excludes backups, retries, replicas and retained analysis snapshots.",
		"external_inference_cost_usd": 0, "infrastructure_cost": "unpriced, no provisioning",
	}
}

func (p plan) permit(dedicated bool, grant string, freeBytes int64) error {
	c, err := parseTargets(targets)
	switch {
	case !p.Execute:
		return errors.New("dry run")
	case err != nil || checksum(p.Work) != checksum(c.Workload):
		return errors.New("workload differs from the reviewed configuration")
	case !(p.Name == reduced && p.Profile == reducedProfile() && p.PeriodMS == 2500 || p.Name == "smoke" && p.Profile == c.Profiles["smoke"] && p.PeriodMS == 30000):
		return errors.New("larger tiers are estimate-only pending dedicated infrastructure and lower-tier verification")
	case !dedicated || grant != p.Name:
		return errors.New("execution requires -tags capacity and an exact BLUE_SOC_CAPACITY_ALLOW profile name")
	case freeBytes < diskReserve+p.estimate():
		return errors.New("temporary storage preflight failed")
	}
	return nil
}

// Only bounded, typed fixtures and plans enter the checksum.
func checksum(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return digest(data)
}

func (p plan) deadline() time.Duration {
	if p.Name == "smoke" {
		return 150 * time.Second
	}
	return timeout
}
