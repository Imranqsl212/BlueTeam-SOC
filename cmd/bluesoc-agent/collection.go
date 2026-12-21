package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"bluesoc/internal/fleet"
	"bluesoc/internal/privatefs"
)

// A server grant limits the profile. Only local run arguments can select
// a process, file or other optional source.
type collection struct {
	limit            int
	interval         time.Duration
	scope            string
	metrics, network bool
	system, packages string
	watched          files
}

// flag accepts the next token as a string even if it is another option.
// A missing export name must never turn "-dry-run" into an active run.
// A relative name starting with a hyphen can be written as ./-name.
func validOptionPath(name, value string) bool {
	if name == "grant" && value == "-" {
		return true
	}
	return !strings.HasPrefix(value, "-") && strings.TrimSpace(value) != "" &&
		utf8.ValidString(value) && strings.IndexFunc(value, unicode.IsControl) < 0 &&
		(name == "state" || name == "grant" || len(value) <= 4096)
}

func bindPath(f *flag.FlagSet, dest *string, name, help string) {
	f.Func(name, help, func(value string) error {
		if *dest != "" || !validOptionPath(name, value) {
			return errors.New("select one unambiguous path")
		}
		*dest = value
		return nil
	})
}

func bindSourceSwitch(f *flag.FlagSet, dest *bool, name, help string) {
	seen := false
	f.BoolFunc(name, help, func(value string) error {
		on, err := strconv.ParseBool(value)
		if seen || err != nil {
			return errors.New("select this source at most once")
		}
		seen, *dest = true, on
		return nil
	})
}

// Register only local choices. Parsing does not open any files or start collection.
func (c *collection) bindFlags(f *flag.FlagSet, dryRun *bool) {
	f.DurationVar(&c.interval, "interval", 5*time.Second, "poll interval from 500ms to 1m")
	f.Func("process-scope", "single:PID, Linux pid:PID tree, or explicit all on Linux and macOS", func(v string) error {
		if c.scope != "" || v == "" || strings.HasPrefix(v, "-") {
			return errors.New("select a single explicit process scope")
		}
		c.scope = v
		return nil
	})
	f.BoolFunc("dry-run", "run only: explain the local selection without starting collection or contacting Fleet", func(value string) error {
		if *dryRun || value != "true" {
			return errors.New("use -dry-run once without a value")
		}
		*dryRun = true
		return nil
	})
	bindSourceSwitch(f, &c.metrics, "system-metrics", "include aggregate Linux CPU, memory and disk counters in custom mode")
	bindSourceSwitch(f, &c.network, "network", "Linux namespace-wide established TCP addresses, ports and changes, regardless of PID")
	bindPath(f, &c.system, "system-log", "selected log export for SSH outcomes and source IPs, systemd changes and security actions on Linux or macOS")
	bindPath(f, &c.packages, "package-db", "selected dpkg status export for packages, architectures, versions and changes on Linux or macOS")
	f.Var(&c.watched, "watch-file", "absolute path to a regular file for path, size, modification time, SHA-256 or error. Linux/macOS up to 64 files of 16 MiB each. Windows Advanced up to 8 local files of 2 MiB each")
}

// A dry run must not open selected inputs. Recheck resolved names before a
// real run, including files selected through a link to the agent directory.
func (c collection) validateSources(dir string, dryRun bool) error {
	invalid := errors.New("selected input must be outside device state and credential locations")
	root, err := filepath.Abs(dir)
	if err != nil {
		return invalid
	}
	for _, name := range append([]string{c.system, c.packages}, c.watched...) {
		if name == "" {
			continue
		}
		path, err := filepath.Abs(name)
		if err != nil || privatefs.RestrictedSource(root, path) {
			return invalid
		}
		if dryRun || runtime.GOOS == "windows" {
			continue
		}
		parent, err := filepath.EvalSymlinks(filepath.Dir(path))
		if err != nil {
			return errors.New("cannot resolve the directory of a selected source")
		}
		resolved, err := filepath.EvalSymlinks(root)
		if err != nil || privatefs.RestrictedSource(resolved, filepath.Join(parent, filepath.Base(path))) {
			return invalid
		}
	}
	return nil
}

func platform() string {
	if runtime.GOOS == "darwin" {
		return "macos"
	}
	return runtime.GOOS
}

func checkPlatform(device fleet.Device) error {
	if device.OS != platform() || device.Arch != runtime.GOARCH {
		return errors.New("device platform does not match this machine")
	}
	return nil
}

// Match the collector's parser and reject ambiguous forms, including
// negative, zero, leading plus, truncated and out-of-range PIDs.
func scopeAllowed(platform, scope string) bool {
	if scope == "" {
		return true
	}
	if scope == "all" {
		return platform == "linux" || platform == "macos"
	}
	mode, value, ok := strings.Cut(scope, ":")
	if !ok || (mode != "single" && !(mode == "pid" && platform == "linux")) {
		return false
	}
	bits := 31
	if platform == "windows" {
		bits = 32
	}
	pid, err := strconv.ParseUint(value, 10, bits)
	return err == nil && pid > 0 && strconv.FormatUint(pid, 10) == value
}

func (c collection) arguments(d fleet.Device) ([]string, error) {
	extended := len(c.watched) > 0 || c.network || c.system != "" || c.packages != ""
	if d.OS != "linux" && d.OS != "macos" && d.OS != "windows" {
		return nil, errors.New("unsupported collector platform")
	}
	if !scopeAllowed(d.OS, c.scope) {
		return nil, errors.New("invalid process scope for this platform, use single:PID for one process")
	}
	if d.OS == "windows" && (c.metrics || c.network || c.system != "" || c.packages != "" || len(c.watched) > 8 || len(c.watched) > 0 && d.Profile != "advanced") {
		return nil, errors.New("Windows file checks require advanced with up to eight files. Network, log and package options are unavailable")
	}
	if d.OS != "linux" && (c.network || c.metrics) {
		return nil, errors.New("TCP and explicit system metrics require Linux")
	}
	switch d.Profile {
	case "minimal":
		if c.scope != "" || c.metrics || extended {
			return nil, errors.New("minimal excludes processes and additional sources")
		}
	case "standard", "advanced":
		if c.scope == "" {
			return nil, errors.New("select an explicit process scope")
		}
		if d.Profile == "standard" && extended {
			return nil, errors.New("requested sources require advanced or custom")
		}
	case "custom":
	default:
		return nil, errors.New("unsupported enrollment profile")
	}
	if c.interval < 500*time.Millisecond || c.interval > time.Minute {
		return nil, errors.New("invalid collection interval")
	}
	if len(c.watched) > 64 {
		return nil, errors.New("at most 64 watched files are supported")
	}
	opts := []string{"--run", "--reliable", "--profile", d.Profile, "--interval-ms", strconv.FormatInt(c.interval.Milliseconds(), 10)}
	if c.scope != "" {
		opts = append(opts, "--process-scope", c.scope)
	}
	for _, p := range c.watched {
		opts = append(opts, "--watch-file", p)
	}
	if c.metrics {
		opts = append(opts, "--system-metrics")
	}
	if c.network {
		opts = append(opts, "--network")
	}
	if c.system != "" {
		opts = append(opts, "--system-log", c.system)
	}
	if c.packages != "" {
		opts = append(opts, "--package-db", c.packages)
	}
	return opts, nil
}

// Do not include paths, aliases, receiver URLs or credentials in diagnostics.
func (c collection) describe(w io.Writer, d fleet.Device) {
	fmt.Fprintf(w, "Profile %s on %s. Poll every %d ms. Records include device ID, alias, time and sequence.\n", d.Profile, d.OS, c.interval.Milliseconds())
	fmt.Fprintln(w, "Health reports OS, architecture, collector version, profile, source status, process scope, count and errors. It includes logical CPU count, collector uptime, user and system CPU time and peak memory when available.")
	fmt.Fprintln(w, "Fleet records the agent version and last successful contact. Use an ordinary account. Confirm permission for every source before running.")
	if c.scope == "" {
		fmt.Fprintln(w, "No process inventory.")
	} else {
		fmt.Fprintf(w, "Process scope %s. Short names, process IDs, start markers and sampled lifecycle. No command lines.\n", c.scope)
		clock := "Unix microseconds"
		if d.OS == "linux" {
			clock = "clock ticks since boot"
		}
		fmt.Fprintf(w, "Process identity combines the device ID, PID and start marker in %s.\n", clock)
		if d.OS == "macos" {
			fmt.Fprintln(w, "macOS also returns user and group IDs, terminal, scheduling and file-count fields locally. The collector discards these fields before queuing process records.")
		}
		if strings.HasPrefix(c.scope, "single:") {
			fmt.Fprintln(w, "No parent or descendant records. The selection retires on exit or detected PID reuse. Recheck the PID before every restart.")
			if d.OS == "windows" {
				fmt.Fprintln(w, "Windows holds the selected process handle and reads the executable path locally. Only its base name is sent as the process name.")
			} else {
				fmt.Fprintln(w, "The selected process lookup returns a parent PID locally. It is suppressed in the record.")
			}
		} else if strings.HasPrefix(c.scope, "pid:") {
			fmt.Fprintln(w, "The tree includes descendants and their parent IDs. The root's parent ID is suppressed. The tree retires on root exit or detected PID reuse. Recheck the PID before every restart.")
		} else {
			fmt.Fprintln(w, "All visible processes are in scope. Parent PIDs can appear even when the parent itself is missing. A parent identity requires a matching process in the poll.")
		}
		if c.scope != "all" {
			fmt.Fprintln(w, "After retirement, health, other enabled sources and delivery can continue until you stop the agent.")
		}
		if !strings.HasPrefix(c.scope, "single:") {
			fmt.Fprintln(w, "A poll exceeding 4096 processes or 1024 lifecycle events can omit process events and report a health error.")
		}
		fmt.Fprintln(w, "Polling can miss short-lived processes. The first poll reports observations. Later changes reflect visibility in scope.")
	}
	if c.metrics || ((d.OS == "linux" || d.OS == "windows") && (d.Profile == "standard" || d.Profile == "advanced")) {
		fmt.Fprintln(w, "Total and idle CPU ticks, total and available RAM and storage on the state volume may reflect the whole host.")
	} else if d.OS == "macos" && (d.Profile == "standard" || d.Profile == "advanced") {
		fmt.Fprintln(w, "Aggregate CPU, memory and disk metrics are unavailable on macOS.")
	}
	if c.system != "" || c.packages != "" || len(c.watched) > 0 {
		fmt.Fprintln(w, "Selected files are read locally. Exclude secrets and device state. Path checks cannot identify sensitive content.")
	}
	if c.network {
		fmt.Fprintln(w, "Established TCP addresses, ports and sampled transitions across the network namespace, independent of PID scope. No packets or process attribution.")
	}
	if c.system != "" {
		fmt.Fprintln(w, "The selected export starts at the beginning and resumes from a private cursor. Recognized lines yield SSH outcomes and source IPs, systemd unit names and changes, and audit or denial actions without raw lines or SSH usernames.")
		fmt.Fprintln(w, "The local cursor stores file identity, byte offset and a digest of up to 4096 preceding bytes. A changed file identity, shorter file or mismatched digest can stop log import.")
	}
	if c.packages != "" {
		fmt.Fprintln(w, "The selected dpkg status export reports package names, architectures, versions and changes for the system described by that export. Only packages marked installed are counted, up to 4096 entries in a 16 MiB export.")
	}
	if len(c.watched) > 0 {
		fmt.Fprintf(w, "%d selected files. Reports contain paths, sizes, modification times and SHA-256 digests, or paths and errors. File contents stay local.\n", len(c.watched))
		if d.OS == "windows" {
			fmt.Fprintln(w, "Windows checks up to eight local regular files of at most 2 MiB each, at most once every 30 seconds. The collector validates file access, links and exclusions at startup.")
		} else {
			fmt.Fprintln(w, "Each poll checks up to 64 regular files of at most 16 MiB each.")
		}
	}
	if c.limit == 0 {
		c.limit = spoolLimit
	}
	fmt.Fprintf(w, "Private queue: %d MiB. Pending records survive restarts without time expiry. A full queue pauses sampling. Stopping can lose the waiting in-memory sample. Gaps are possible. An oversized sample fails.\n", c.limit>>20)
	fmt.Fprintln(w, "These choices apply to new samples. A run also sends pending records from earlier selections, even if you narrow the scope. Check queue -state DIR first.")
	fmt.Fprintln(w, "Delivery uses the enrolled mTLS receiver. The next successful append removes acknowledged rows. Server events do not expire automatically. Team history cleanup retains them.")
	fmt.Fprintln(w, "Stop with Ctrl+C or pause -state DIR. Resume only unlocks collection. Uninstalling leaves private state and delivered records in place.")
}
