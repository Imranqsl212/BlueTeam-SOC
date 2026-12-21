// Command teamload measures a bounded, single-host Team Fleet exercise. It
// cannot target an existing deployment. The separate capacity tool retains
// exclusive ownership of the official profiles, including "team".
package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	workspace                   = "fleet-load"
	diskReserve                 = 256 << 20
	maxRSS                      = 192 << 20
	maxResponse                 = 256 << 10
	queueDrain                  = 10 * time.Second
	pageSize                    = 50
	workers                     = 3
	rate                        = 100
	subscribers                 = 2
	postgresServerConnections   = 12
	postgresReservedConnections = 3
	postgresAppConnections      = postgresServerConnections - postgresReservedConnections
)

type object = map[string]any
type stage struct {
	Devices int   `json:"synthetic_devices"`
	Seconds int   `json:"wall_seconds"`
	Disk    int64 `json:"directory_abort_bytes"`
	SQLite  int64 `json:"projection_page_limit_bytes"`
}

func profile(devices int) stage {
	switch devices {
	case 100:
		return stage{100, 45, 160 << 20, 16 << 20}
	case 1000:
		return stage{1000, 90, 224 << 20, 32 << 20}
	case 10000:
		return stage{10000, 360, 512 << 20, 160 << 20}
	}
	return stage{}
}

func options(args []string) (stage, bool, error) {
	var plan stage
	execute := false
	bad := errors.New("use -plan=team, or -profile=team_short|team_probe|team_network|team_soak or -devices=100|1000|10000 and optionally -execute")
	for _, arg := range args {
		switch {
		case arg == "-profile="+shortName && plan.Devices == 0:
			plan = reducedTeam()
		case arg == "-profile="+probeName && plan.Devices == 0:
			plan = probeTeam()
		case arg == "-profile="+networkName && plan.Devices == 0:
			plan = networkTeam()
		case arg == "-profile="+soakName && plan.Devices == 0:
			plan = soakTeam()
		case arg == "-execute" && !execute:
			execute = true
		case strings.HasPrefix(arg, "-devices=") && plan.Devices == 0:
			n, err := strconv.Atoi(strings.TrimPrefix(arg, "-devices="))
			if err != nil || arg != "-devices="+strconv.Itoa(n) || profile(n).Devices == 0 {
				return stage{}, false, bad
			}
			plan = profile(n)
		default:
			return stage{}, false, bad
		}
	}
	if plan.Devices == 0 {
		if execute {
			return stage{}, false, bad
		}
		plan = profile(100)
	}
	return plan, execute, nil
}

func (p stage) permit(enabled bool, grant string, free int64) error {
	allowed := p.Devices > 0 && p == profile(p.Devices) && grant == strconv.Itoa(p.Devices)
	if seconds := p.networkSeconds(); seconds != 0 {
		allowed = p == probeTeam() && grant == probeName || p == networkTeam() && grant == networkName || p == soakTeam() && grant == soakName
		if !enabled || !allowed || os.Getenv("BLUE_SOC_TEAMLOAD_SECONDS") != strconv.Itoa(seconds) {
			return errors.New("network exercises require -tags capacity, the exact BLUE_SOC_TEAMLOAD_ALLOW profile and matching BLUE_SOC_TEAMLOAD_SECONDS")
		}
	}
	if !enabled || !(allowed || p == reducedTeam() && grant == shortName) {
		return errors.New("execution requires -tags capacity and BLUE_SOC_TEAMLOAD_ALLOW equal to the exact device count or team_short profile")
	}
	if free < p.Disk+diskReserve {
		return errors.New("insufficient or unmeasurable temporary storage")
	}
	return nil
}

func build() object {
	out := object{"os": runtime.GOOS, "arch": runtime.GOARCH, "go": runtime.Version(), "capacity_tag": dedicated,
		"scope": "The measured driver includes the in-process Team application and receiver. It does not launch the separate desktop executable."}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" || s.Key == "vcs.modified" || s.Key == "vcs.time" || s.Key == "-trimpath" {
				out[s.Key] = s.Value
			}
		}
	}
	if path, err := os.Executable(); err == nil {
		if f, err := os.Open(path); err == nil {
			defer f.Close()
			h := sha256.New()
			if _, err := io.Copy(h, f); err == nil {
				out["executable_sha256"] = fmt.Sprintf("%x", h.Sum(nil))
			}
		}
	}
	return out
}

// A dry run can identify the exact driver before any service is started.
// Keep VCS data optional so a clean source export works without a checkout.
func checkDriver(info object, pin string, provided bool) error {
	digest, _ := info["executable_sha256"].(string)
	info["pin_supplied"] = provided
	if len(digest) != 2*sha256.Size || strings.Trim(digest, "0123456789abcdef") != "" {
		return errors.New("cannot identify running Team driver")
	}
	if provided {
		info["pin_matched"] = digest == pin
		if digest != pin {
			return errors.New("running Team driver does not match BLUE_SOC_TEAMLOAD_DRIVER_SHA256")
		}
	}
	return nil
}

func command(ctx context.Context, args []string) (object, int) {
	out := object{"schema_version": 1, "status": "BLOCKED", "exercise": "team_fleet_device_population",
		"official_team_profile": "NOT_RUN", "external_inference": "disabled", "verdict_scope": "Functional checks at the measured rate. Throughput is reported separately and is not a pass condition."}
	if len(args) == 1 && args[0] == "-plan=team" {
		return teamPlan(), 0
	}
	p, execute, err := options(args)
	if err != nil {
		out["reason"] = err.Error()
		return out, 2
	}
	out["stage"] = p
	out["workload"] = object{"live_workspaces": 1, "accounts": 3, "sse_subscribers": subscribers,
		"browsers": 0, "physical_devices": 0, "health_events": p.Devices, "process_events": p.Devices / 10,
		"duplicate_batches": p.Devices / 20, "case_edits": 1, "expected_edit_conflicts": 1,
		"expected_payload_conflicts": 1, "fleet_page_size": pageSize}
	out["limits"] = object{"device_workers": workers, "paced_device_starts_per_second": rate,
		"go_parallelism": 2, "go_process_rss_abort_bytes": p.rssLimit(), "go_heap_soft_limit_bytes": p.heapLimit(), "disk_reserve_bytes": diskReserve,
		"api_reply_bytes": maxResponse, "stream_drain_seconds": queueDrain.Seconds(),
		"postgres_connections": postgresServerConnections, "postgres_application_connections": postgresAppConnections,
		"postgres_shared_buffers_bytes": 8 << 20, "abort": "SIGINT or SIGTERM"}
	out["scope"] = "One disposable local Team application, indexed receiver, private PostgreSQL and SQLite. Synthetic clients use real enrollment, mTLS and authenticated HTTP. Enrollment and one delivery pass are paced separately. No agents, host monitoring, browser rendering or sustained account load."
	if p == reducedTeam() {
		out["exercise"] = shortName
		out["workload"] = deployment(shortSeconds)
		out["scope"] = "Reduced local Team exercise. Three SSE streams per workspace and five active synthetic analyst identities per workspace. One 30-second interaction cycle. Health setup precedes the timed event pass. Shared Go process and PostgreSQL pool. No browser, host monitoring or real endpoints."
	}
	if seconds := p.networkSeconds(); seconds != 0 {
		out["exercise"] = networkName
		if p == soakTeam() {
			out["exercise"] = soakName
		}
		if p == probeTeam() {
			out["exercise"] = probeName
		}
		out["workload"] = deployment(seconds)
		out["scope"] = "Single host, one disposable PostgreSQL cluster and 20 isolated Team receivers in the generator process. Authenticated analyst API sessions and persistent HTTP SSE clients. Paced mTLS event batches and separate health rows. No browser rendering, physical devices or external services."
		out["limits"].(object)["max_dispatch_lag_ms"] = milliseconds(dispatchLimit)
		out["limits"].(object)["max_batch_rows"] = hotBatch
	}
	if !execute {
		if p.networkSeconds() != 0 {
			out["build"] = build()
			out["required_free_bytes"] = p.Disk + diskReserve
			out["available_free_bytes"] = available()
		}
		out["status"] = "DRY_RUN"
		return out, 0
	}
	if err = p.permit(dedicated, os.Getenv("BLUE_SOC_TEAMLOAD_ALLOW"), available()); err != nil {
		out["reason"] = err.Error()
		return out, 2
	}
	if err = preflight(); err != nil {
		out["reason"] = err.Error()
		return out, 2
	}
	info := build()
	out["build"] = info
	pin, supplied := os.LookupEnv("BLUE_SOC_TEAMLOAD_DRIVER_SHA256")
	if err = checkDriver(info, pin, supplied); err != nil {
		out["reason"] = err.Error()
		return out, 2
	}
	if seconds := p.networkSeconds(); seconds > 0 {
		defer score(out, seconds)
		out["available_free_bytes"] = available()
		out["required_free_bytes"] = p.Disk + diskReserve
	}
	if err = run(ctx, p, out); err != nil {
		out["status"] = "FAIL"
		out["reason"] = err.Error()
		return out, 1
	}
	out["status"] = "PASS"
	return out, 0
}

// NotifyContext can use a signal-specific cause that does not wrap
// context.Canceled. Mark only operator stops as eligible for a bounded
// receipt check. Resource alarms retain their own non-cancellation causes.
func operatorContext(signals <-chan os.Signal) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(context.Background())
	go func() {
		select {
		case sig := <-signals:
			cancel(fmt.Errorf("%s signal received: %w", sig, context.Canceled))
		case <-ctx.Done():
		}
	}()
	return ctx, func() { cancel(nil) }
}

func main() {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	ctx, stop := operatorContext(signals)
	out, code := command(ctx, os.Args[1:])
	stop()
	signal.Stop(signals)
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if encoder.Encode(out) != nil {
		code = 1
	}
	os.Exit(code)
}
