package wincollector

import (
	"bluesoc/internal/privatefs"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type Process struct {
	PID           uint32
	StartedMicros int64
	Name          string
}

// A probe retains one handle. An access error must never imply an exit.
type Probe interface {
	Poll() (*Process, error)
	Close()
}
type Metrics struct {
	UserMS, KernelMS, PeakBytes                                   uint64
	TotalTicks, IdleTicks, RAM, AvailableRAM, Disk, AvailableDisk uint64
	LogicalCPUs                                                   int
}
type Host interface {
	Open(uint32) (Probe, error)
	Metrics(bool, string) Metrics
}
type config struct {
	state, profile string
	identity
	init, verify, run bool
	pid               uint32
	interval          time.Duration
	maxBytes          int
	watched           []string
}

func parse(args []string) (config, error) {
	var c config
	f := flag.NewFlagSet("bluesoc-endpoint", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.StringVar(&c.state, "state", "", "")
	f.StringVar(&c.ID, "device-id", "", "")
	f.StringVar(&c.Alias, "device-alias", "", "")
	f.StringVar(&c.profile, "profile", "", "")
	f.BoolVar(&c.init, "init", false, "")
	f.BoolVar(&c.verify, "verify", false, "")
	f.BoolVar(&c.run, "run", false, "")
	reliable := f.Bool("reliable", false, "")
	maximum := f.Int("max-bytes", limit, "")
	interval := f.Int("interval-ms", 5000, "")
	scope := f.String("process-scope", "", "")
	var tooManyFiles bool
	f.Func("watch-file", "absolute regular file, advanced profile only", func(path string) error {
		if len(c.watched) >= maxWatchedFiles {
			tooManyFiles = true
			return errWatch
		}
		c.watched = append(c.watched, path)
		return nil
	})
	invalid := errors.New("use the paired Windows agent with an enrolled profile and explicit single:PID for process sampling")
	parseErr := f.Parse(args)
	if tooManyFiles {
		return config{}, errWatch
	}
	if parseErr != nil || f.NArg() != 0 || c.state == "" || *maximum < 4096 || *maximum > 64<<20 || *interval < 500 || *interval > 60000 {
		return config{}, invalid
	}
	c.maxBytes = *maximum
	if len(c.watched) != 0 && (!c.run || c.profile != "advanced" || !validSelections(c)) {
		return config{}, errWatch
	}
	if c.init {
		if c.run || c.verify || *scope != "" || c.profile != "" || !c.valid() {
			return config{}, invalid
		}
	} else if !*reliable || c.run == c.verify || c.ID != "" || c.Alias != "" {
		return config{}, invalid
	}
	if !c.run {
		if *scope != "" || c.profile != "" {
			return config{}, invalid
		}
		return c, nil
	}
	if *scope != "" {
		s, ok := strings.CutPrefix(*scope, "single:")
		pid, err := strconv.ParseUint(s, 10, 32)
		if !ok || err != nil || pid == 0 || strconv.FormatUint(pid, 10) != s {
			return config{}, invalid
		}
		c.pid = uint32(pid)
	}
	switch c.profile {
	case "minimal":
		if c.pid != 0 {
			return config{}, invalid
		}
	case "standard", "advanced":
		if c.pid == 0 {
			return config{}, invalid
		}
	case "custom":
	default:
		return config{}, invalid
	}
	c.interval = time.Duration(*interval) * time.Millisecond
	return c, nil
}

type processState struct {
	last    *Process
	retired bool
}

func (c config) sample(host Host, probe Probe, selected *processState, since time.Time) []record {
	r := platform("endpoint_health")
	system := c.profile == "standard" || c.profile == "advanced"
	stats := host.Metrics(system, c.state)
	r["collector_uptime_ms"] = time.Since(since).Milliseconds()
	if stats.LogicalCPUs <= 0 {
		stats.LogicalCPUs = runtime.NumCPU()
	}
	r["logical_cpus"] = stats.LogicalCPUs
	r["collector_resource_visibility"] = "unavailable"
	if stats.PeakBytes > 0 {
		r["collector_resource_visibility"] = "available"
	}
	r["collector_cpu_user_ms"], r["collector_cpu_system_ms"], r["collector_max_rss_bytes"] = stats.UserMS, stats.KernelMS, stats.PeakBytes
	r["collection_profile"] = c.profile
	for _, k := range []string{"metrics", "network", "security_event", "software", "process"} {
		r[k+"_visibility"] = "disabled"
	}
	if system {
		n := 0
		for _, p := range []struct {
			a, b string
			x, y uint64
		}{
			{"cpu_total_ticks", "cpu_idle_ticks", stats.TotalTicks, stats.IdleTicks},
			{"memory_total_bytes", "memory_available_bytes", stats.RAM, stats.AvailableRAM},
			{"disk_total_bytes", "disk_available_bytes", stats.Disk, stats.AvailableDisk},
		} {
			if p.x > 0 && p.y <= p.x {
				r[p.a], r[p.b] = p.x, p.y
				n++
			}
		}
		r["metrics_visibility"] = []string{"unavailable", "partial", "partial", "available"}[n]
	}
	r["process_count"], r["process_scope"], r["process_error"] = 0, "none", nil
	records := []record{r}
	if probe == nil {
		return records
	}
	r["process_scope"] = "single"
	if selected.retired {
		r["process_visibility"], r["process_error"] = "error", "Selected process retired. Restart with a new explicit scope"
		return records
	}
	p, err := probe.Poll()
	if err != nil || (p != nil && (p.PID != c.pid || p.StartedMicros <= 0 || p.Name == "" || len(p.Name) > 512 || strings.ContainsAny(p.Name, "/\\\x00"))) {
		selected.retired = selected.last == nil
		r["process_visibility"], r["process_error"] = "error", "Selected process unavailable"
		return records
	}
	r["process_visibility"] = "polling_permission_limited"
	var event *Process
	kind := "process_observed"
	// The native probe already holds a Windows process handle. Also retain
	// a value snapshot and independently check identity at the record boundary.
	if p == nil || selected.last != nil && selected.last.StartedMicros != p.StartedMicros {
		selected.retired = true
		kind, event = "process_exit", selected.last
	} else {
		r["process_count"] = 1
		if selected.last == nil {
			event = p
			first := *p
			selected.last = &first
		}
	}
	if event != nil {
		records = append(records, record{"kind": kind, "name": event.Name, "proc": fmt.Sprintf("%s:%d:%d", c.ID, event.PID, event.StartedMicros), "pid": event.PID, "process_start_marker": event.StartedMicros, "process_start_clock": "unix_us", "parent": "", "ppid": 0})
	}
	return records
}

func Run(ctx context.Context, args []string, host Host) error {
	c, err := parse(args)
	if err != nil {
		return err
	}
	if c.init {
		err = privatefs.MkdirAll(c.state)
	} else {
		err = privatefs.CheckDir(c.state)
	}
	if err != nil {
		return err
	}
	lock, err := privatefs.TryLock(c.path("collector.lock"))
	if err != nil {
		return err
	}
	defer lock.Close()
	if c.init {
		return c.initialize()
	}
	b, err := privatefs.ReadFile(c.path("identity"), 1024)
	if err != nil || json.Unmarshal(b, &c.identity) != nil || !c.valid() {
		return errors.New("invalid Windows collector identity")
	}
	if c.verify {
		return c.append([]record{{"kind": "connection_test"}}, time.Now())
	}
	if ctx.Err() != nil {
		return nil
	}
	files, err := prepareFiles(c)
	if err != nil {
		return err
	}
	var probe Probe
	if c.pid != 0 {
		probe, err = host.Open(c.pid)
		if err != nil {
			return errors.New("cannot open selected PID, verify access and scope")
		}
		defer probe.Close()
	}
	since := time.Now()
	var prev processState
	for ctx.Err() == nil {
		at := time.Now()
		batch := c.sample(host, probe, &prev, since)
		batch = append(batch, files.poll(ctx, at)...)
		if ctx.Err() != nil {
			return nil
		}
		var waiting bool
		for {
			ack, err := c.counter("ack")
			if err != nil {
				return err
			}
			err = c.append(batch, at)
			if !errors.Is(err, errFull) {
				if err != nil {
					return err
				}
				if waiting {
					fmt.Fprintln(os.Stderr, "Sampling resumed after delivery freed queue space.")
				}
				break
			}
			if !waiting {
				fmt.Fprintln(os.Stderr, "Reliable spool full. Sampling paused until delivery resumes.")
				waiting = true
			}
			// Keep this exact batch in memory. Avoid repeatedly reading a
			// full spool while its acknowledgement is unchanged.
			for {
				select {
				case <-ctx.Done():
					fmt.Fprintln(os.Stderr, "Stopped before the in-memory sample could be queued.")
					return nil
				case <-time.After(time.Second):
				}
				current, err := c.counter("ack")
				if err != nil || current < ack {
					return errQueue
				}
				if current > ack {
					break
				}
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(c.interval):
		}
	}
	return nil
}
