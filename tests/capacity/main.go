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
	"path/filepath"
	"runtime"
	"runtime/debug"
	"syscall"
	"time"

	"bluesoc/internal/app"
)

func buildInfo() object {
	b := object{"runtime": runtime.Version(), "os": runtime.GOOS, "arch": runtime.GOARCH, "capacity_tag": dedicatedBuild}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" || s.Key == "vcs.modified" {
				b[s.Key] = s.Value
			}
		}
	}
	if path, err := os.Executable(); err == nil {
		if exe, err := os.Open(path); err == nil {
			defer exe.Close()
			hash := sha256.New()
			if _, err := io.Copy(hash, exe); err == nil {
				b["executable_sha256"] = fmt.Sprintf("%x", hash.Sum(nil))
			}
		}
	}
	return b
}

func run(parent context.Context, p plan, result object) (err error) {
	if err := p.permit(dedicatedBuild, os.Getenv("BLUE_SOC_CAPACITY_ALLOW"), availableBytes()); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, p.deadline())
	defer cancel()
	start := time.Now()
	result["start_utc"] = start.UTC().Format(time.RFC3339Nano)
	before, rss := process()
	if before < 0 || rss <= 0 || rss > rssLimit {
		return errors.New("resource preflight failed")
	}
	oldLimit := debug.SetMemoryLimit(64 << 20)
	defer debug.SetMemoryLimit(oldLimit)
	l := lab{f: synthetic(p.Name == "smoke"), m: newMetrics(), profile: p.Profile}
	l.m.subscribers = p.live()
	defer func() {
		after, peak := process()
		result["combined_process"] = object{"cpu_ms": ms(time.Duration(after - before)), "peak_rss_bytes": peak,
			"scope": "Lite and generator share one process. No network transport. Separate CPU, memory and bandwidth unavailable."}
		result["elapsed_ms"] = ms(time.Since(start))
		result["observations"] = l.m.report()
		if err == nil && (peak <= 0 || peak > rssLimit || after < before) {
			err = errors.New("resource measurement or ceiling failed")
		}
		if err == nil && ctx.Err() != nil {
			err = context.Cause(ctx)
		}
	}()
	dir, e := os.MkdirTemp("/tmp", "bluesoc-capacity-")
	if e != nil {
		return errors.New("cannot create private temporary directory")
	}
	defer func() {
		if os.RemoveAll(dir) != nil {
			err = errors.New("private temporary directory cleanup failed")
		}
	}()
	path := filepath.Join(dir, "fixture.sqlite")
	store, e := app.Open(path, app.Seed{A: rule, B: rule}, false)
	if e != nil {
		return errors.New("cannot initialize temporary Lite database")
	}
	l.store = store
	defer store.DB.Close()
	defer func() {
		if err != nil {
			var pages, total int
			if store.DB.QueryRow("SELECT page_size*page_count,(SELECT coalesce(sum(length(data)),0) FROM runs) FROM pragma_page_size,pragma_page_count").Scan(&pages, &total) == nil {
				result["storage_at_failure"] = object{"sqlite_bytes": pages, "evaluation_json_bytes": total}
			}
		}
	}()
	var pageSize, maxPages int
	if store.DB.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize) != nil || pageSize <= 0 ||
		store.DB.QueryRowContext(ctx, fmt.Sprintf("PRAGMA max_page_count=%d", databaseLimit/pageSize)).Scan(&maxPages) != nil ||
		maxPages*pageSize > databaseLimit {
		return errors.New("cannot apply SQLite size ceiling")
	}
	if err := l.setup(ctx, dir); err != nil {
		return err
	}
	if err := l.steady(ctx, p, result); err != nil {
		return err
	}
	if err := l.checkActivity(p); err != nil {
		return err
	}
	var traceBytes int
	if store.DB.QueryRowContext(ctx, "SELECT coalesce(sum(length(data)),0) FROM runs").Scan(&traceBytes) != nil {
		return errors.New("cannot measure evaluation storage")
	}
	result["evaluation_json_bytes"] = traceBytes
	stats := store.DB.Stats()
	result["sqlite"] = object{"max_connections": stats.MaxOpenConnections, "connection_waits": stats.WaitCount, "wait_ms": ms(stats.WaitDuration)}
	if stats.MaxOpenConnections != 1 || store.DB.Close() != nil {
		return errors.New("database connection or close check failed")
	}
	info, e := os.Stat(path)
	if e != nil || info.Size() > databaseLimit {
		return errors.New("database budget exceeded")
	}
	result["database_bytes"] = info.Size()
	reader, e := app.Open(path, app.Seed{}, true)
	if e != nil {
		return errors.New("cannot reopen private SQLite database")
	}
	defer reader.DB.Close()
	return l.reconcile(ctx, reader.DB, result)
}

func command(ctx context.Context, args []string) (object, int) {
	result := object{"schema_version": 1, "status": "BLOCKED"}
	c, err := parseTargets(targets)
	if err != nil {
		result["reason"] = err.Error()
		return result, 2
	}
	p, err := options(c, args)
	if err != nil {
		result["reason"] = err.Error()
		return result, 2
	}
	status := map[string]string{}
	for tier := range c.Profiles {
		status[tier] = "UNVERIFIED"
	}
	result["official_profiles"] = status
	result["plan"] = p
	result["estimate"] = p.forecast()
	result["configuration_sha256"] = digest(targets)
	normalized := p
	normalized.Execute = false
	result["plan_sha256"] = checksum(normalized)
	result["target_scope"] = c.Scope
	result["external_inference"] = c.Inference
	result["seed"] = seed
	limit := p
	if p.Name != "smoke" && p.Name != reduced {
		limit, _ = options(c, nil)
	}
	result["execution_ceiling"] = object{"profile": limit.Name, "wall_seconds": limit.deadline().Seconds(), "sqlite_bytes": databaseLimit,
		"rss_abort_bytes": rssLimit, "http_response_bytes": replyLimit, "http_inflight": limit.Profile.Sessions + 1, "sse_subscribers": limit.live(),
		"temporary_disk_reserve_bytes": diskReserve, "abort": "SIGINT or SIGTERM"}
	if p.Name == reduced || p.Name == "smoke" {
		result["workload_sha256"] = synthetic(p.Name == "smoke").fingerprint()
		result["method"] = object{
			"real":      "Lite SQLite, access policy, JSONL API, Sigma, case edits, authenticated SSE with one reconnect and read-only database reopen",
			"synthetic": "In-process requests and sessions, five simulated devices. No sockets, browser, Fleet transport, real devices, Team, provider or service restart.",
			"dataset":   "Four fixed anchor events, five initial heartbeats, 50 events (896/1152 B), five retries and five delayed source timestamps. Hot tenant receives 40%.",
			"clock":     "Monotonic request timings. Synthetic source times in January 2026. Ingest stored by Lite. HTTP acknowledgement follows commit. Exact commit, alert and render times unavailable.",
			"search":    searchPath, "case_read": "GET state", "dashboard": "GET ingestion/health",
			"cache":  "Fresh private database. Setup populates caches. First and repeated searches included without flushing OS caches.",
			"pacing": "Five session workers, four actions each. One hot subscriber reconnects after a one-second pause. No ramp or soak.",
		}
	}
	if p.Name == "smoke" {
		method := result["method"].(object)
		method["synthetic"] = "In-process sessions, ten simulated devices. No sockets, browser, Fleet transport, physical endpoint, Team, provider or service restart."
		method["dataset"] = "Four anchor events, 20 heartbeats at setup and 60 seconds, 1200 events at 896/1152 bytes, ten retries, 120 delayed timestamps. Hot workspace receives 40%."
		method["pacing"] = "Ten logical sessions perform four operations each. Six SSE subscribers include one hot subscriber with a one-second reconnect. No ramp or soak."
	}
	if !p.Execute {
		result["status"] = "DRY_RUN"
		return result, 0
	}
	if err := p.permit(dedicatedBuild, os.Getenv("BLUE_SOC_CAPACITY_ALLOW"), availableBytes()); err != nil {
		result["reason"] = err.Error()
		return result, 2
	}
	result["build"] = buildInfo()
	if err := run(ctx, p, result); err != nil {
		result["status"] = "FAIL"
		result["reason"] = err.Error()
		return result, 1
	}
	result["status"] = "PASS"
	result["verdict_scope"] = "In-process Lite " + p.Name + " correctness only. Inspect measured objectives separately."
	if p.Name == "smoke" {
		status["smoke"] = "PASS_IN_PROCESS_LITE_ONLY"
	}
	return result, 0
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	out, code := command(ctx, os.Args[1:])
	stop()
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if enc.Encode(out) != nil {
		code = 1
	}
	os.Exit(code)
}
