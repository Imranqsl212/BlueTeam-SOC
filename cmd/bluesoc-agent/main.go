// Command bluesoc-agent pairs a local opt-in collector with its receiver.
// No executable or collector arguments are accepted from the network.
package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"bluesoc/internal/fleet"
	"bluesoc/internal/privatefs"
)

const version = "0.2.0"

type credentials struct {
	Origin   string         `json:"origin"`
	CA       string         `json:"ca_pem"`
	Identity fleet.Identity `json:"identity"`
}
type files []string

func (f *files) String() string { return strings.Join(*f, ",") }
func (f *files) Set(v string) error {
	if !validOptionPath("watch-file", v) || !filepath.IsAbs(v) || filepath.Clean(v) != filepath.FromSlash(v) {
		return errors.New("use a clean absolute path")
	}
	for _, previous := range *f {
		if previous == v || runtime.GOOS == "windows" && strings.EqualFold(filepath.FromSlash(previous), filepath.FromSlash(v)) {
			return errors.New("select each file once")
		}
	}
	*f = append(*f, v)
	return nil
}
func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, advice(err))
		os.Exit(1)
	}
}

func (c credentials) persist(dir string) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return privatefs.WriteFile(filepath.Join(dir, "identity.json"), b)
}

func companion(exe string) (string, error) {
	if !filepath.IsAbs(exe) {
		return "", errors.New("cannot locate the agent installation")
	}
	name := "bluesoc-endpoint"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(filepath.Dir(exe), name)
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 || (runtime.GOOS != "windows" && st.Mode().Perm()&0111 == 0) {
		return "", errors.New("missing or unusable endpoint companion. Install and verify the matching pair with bluesoc-setup")
	}
	return path, nil
}

func collectorPath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", errors.New("cannot locate the agent installation")
	}
	return companion(exe)
}

func collector(ctx context.Context, state string, limit int, args ...string) (*exec.Cmd, error) {
	path, err := collectorPath()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, path, append(args, "--state", state, "--max-bytes", strconv.Itoa(limit))...)
	cmd.Stderr = os.Stderr
	if err := superviseCollector(cmd, len(args) > 0 && args[0] == "--run"); err != nil {
		return nil, err
	}
	return cmd, nil
}

// The foreground companion has a dedicated, empty stdin pipe. The kernel
// closes its only writer if the agent dies without running cancellation.
// No command, grant or terminal input passes through this pipe.
func superviseCollector(cmd *exec.Cmd, foreground bool) error {
	cmd.WaitDelay = 4 * time.Second
	var owner io.WriteCloser
	if foreground {
		pipe, err := cmd.StdinPipe()
		if err != nil {
			return err
		}
		owner = pipe
		if runtime.GOOS == "windows" {
			cmd.Cancel = pipe.Close
			return nil
		}
		// An older Unix companion must reject this option instead of
		// silently continuing to sample after its supervisor disappears.
		cmd.Args = append(cmd.Args, "--agent-pipe")
	}
	if runtime.GOOS != "windows" {
		cmd.Cancel = func() error {
			err := cmd.Process.Signal(syscall.SIGTERM)
			if owner != nil {
				_ = owner.Close()
			}
			return err
		}
	}
	return nil
}

type enrollmentFile struct {
	Origin    string `json:"origin"`
	CA        string `json:"ca_pem"`
	Token     string `json:"token"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

func readGrant(grant string) (enrollmentFile, error) {
	var g enrollmentFile
	var data []byte
	var err error
	if grant == "-" {
		if st, e := os.Stdin.Stat(); e != nil || st.Mode()&os.ModeCharDevice != 0 {
			return g, errors.New("pipe grant JSON securely or provide a private file")
		}
		data, err = io.ReadAll(io.LimitReader(os.Stdin, 32769))
	} else {
		data, err = privatefs.ReadFile(grant, 32768)
	}
	if err != nil {
		return g, errors.New("cannot read grant. Use the original private file or pipe its JSON through stdin with -grant -")
	}
	if len(data) > 32768 || json.Unmarshal(data, &g) != nil || g.Token == "" || g.CA == "" {
		return g, errors.New("invalid enrollment file")
	}
	origin, e := url.Parse(g.Origin)
	if e != nil || origin.Scheme != "https" || origin.Host == "" || origin.User != nil || origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" {
		return g, errors.New("expected a trusted HTTPS origin")
	}
	if g.OS != platform() || g.Arch != runtime.GOARCH {
		return g, fmt.Errorf("grant platform does not match this agent. Select OS %s and architecture %s in Fleet", platform(), runtime.GOARCH)
	}
	if g.ExpiresAt != "" {
		expiry, err := time.Parse(time.RFC3339, g.ExpiresAt)
		if err != nil || !time.Now().Before(expiry) {
			return g, errors.New("grant expired or invalid. Check the clock and request a new grant in Fleet")
		}
	}

	return g, nil
}

func run(ctx context.Context, args []string) error {
	if len(args) == 1 && args[0] == "version" {
		fmt.Printf("bluesoc-agent %s %s/%s\n", version, runtime.GOOS, runtime.GOARCH)
		return nil
	}
	if len(args) == 0 {
		return errors.New("use version, check, enroll, run, pause, resume, verify, flush, status, queue or rotate")
	}
	if args[0] == "queue" {
		// A local inspection must work while the agent holds its exclusive
		// lock, without opening credentials or creating any state.
		return reportQueue(args[1:], os.Stdout)
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	f.SetOutput(io.Discard)
	dir, grant := new(string), new(string)
	bindPath(f, dir, "state", "private agent directory")
	bindPath(f, grant, "grant", "private grant JSON file, or - for stdin")
	limit := 0
	f.Func("queue-mib", "enroll only: private queue capacity in MiB (1 to 64, default 8)", func(v string) error {
		if limit != 0 {
			return errQueueLimit
		}
		n, err := parseQueueLimit(v)
		limit = n
		return err
	})
	var policy collection
	var dryRun bool
	policy.bindFlags(f, &dryRun)
	if err := f.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			f.SetOutput(os.Stderr)
			if args[0] == "run" {
				fmt.Fprintln(os.Stderr, "Use an ordinary account. Review run -state DIR -dry-run with the same options before collection.")
				fmt.Fprintln(os.Stderr, "Minimal sends identity and health. Standard adds an explicit process scope and aggregate Linux or Windows metrics.")
				fmt.Fprintln(os.Stderr, "Advanced adds optional sources to Standard. Custom starts with Minimal and adds only selected sources. Windows Custom allows only an optional single PID.")
				fmt.Fprintln(os.Stderr, "Recheck the PID at every start. Health and delivery can continue after the selected process exits. A run also forwards pending records from earlier selections.")
				fmt.Fprintln(os.Stderr, "Review each selected file for sensitive content. Queue and server records have no automatic time expiry.")
			}
			f.PrintDefaults()
			return nil
		}
		if strings.Contains(err.Error(), "-queue-mib") {
			return errQueueLimit
		}
		return errors.New("invalid agent options. Use the command with -help for supported flags")
	}
	action := args[0]
	var invalidFlag bool
	f.Visit(func(option *flag.Flag) {
		switch option.Name {
		case "grant":
			invalidFlag = invalidFlag || (action != "check" && action != "enroll")
		case "state":
			invalidFlag = invalidFlag || action == "check"
		case "queue-mib":
			invalidFlag = invalidFlag || action != "enroll"
		default:
			invalidFlag = invalidFlag || action != "run"
		}
	})
	if invalidFlag {
		return errors.New("grant and collection flags must match the selected command")
	}
	if action == "check" {
		if f.NArg() != 0 || *grant == "" || *dir != "" {
			return errors.New("use check -grant FILE without -state")
		}
		g, err := readGrant(*grant)
		if err != nil {
			return err
		}
		if err = fleet.CheckReceiver(ctx, g.Origin, g.CA); err != nil {
			return err
		}
		fmt.Println("Receiver TLS verified. No grant was sent or consumed.")
		return nil
	}
	if f.NArg() != 0 || *dir == "" || policy.interval < 500*time.Millisecond || policy.interval > 60*time.Second {
		return errors.New("specify -state DIR and an interval between 500ms and 1m")
	}
	switch action {
	case "enroll":
		if limit == 0 {
			limit = spoolLimit
		}
		if *grant == "" {
			return errors.New("use enroll -state DIR -grant FILE")
		}
		if err := privatefs.MkdirAll(*dir); err != nil {
			return err
		}
	case "pause", "resume":
		return setPaused(ctx, *dir, action == "pause")
	case "status", "rotate", "verify", "flush", "run":
		if err := privatefs.CheckDir(*dir); err != nil {
			return errors.New("use a private state directory owned by this account")
		}
	default:
		return errors.New("unknown agent command")
	}
	if !dryRun {
		lock, err := privatefs.TryLock(filepath.Join(*dir, "agent.lock"))
		if err != nil {
			return errors.New("agent already running or private state lock unavailable")
		}
		defer lock.Close()
		if action != "status" {
			if err := allowActivity(*dir); err != nil {
				return err
			}
		}
	}
	file := filepath.Join(*dir, "identity.json")
	state := filepath.Join(*dir, "collector")
	var c credentials
	if action == "enroll" {
		for _, p := range []string{state, file} {
			if _, err := os.Lstat(p); !os.IsNotExist(err) {
				return errors.New("existing identity or collector state, use a fresh directory")
			}
		}
		g, err := readGrant(*grant)
		if err != nil {
			return err
		}
		// Fail before exchanging the grant if the installation is incomplete.
		if _, err := collectorPath(); err != nil {
			return err
		}
		if err := saveQueueLimit(*dir, limit); err != nil {
			return err
		}
		c.Origin, c.CA = g.Origin, g.CA
		c.Identity, err = fleet.Enroll(ctx, c.Origin, c.CA, g.Token)
		if err != nil {
			return err
		}
		if err = checkPlatform(c.Identity.Device); err != nil {
			return err
		}
		if err = c.persist(*dir); err != nil {
			return err
		}
		fmt.Println("Device enrolled. Remove the single-use file.")
	} else {
		var err error
		limit, err = readQueueLimit(*dir)
		if err != nil {
			return err
		}
		b, e := privatefs.ReadFile(file, 65536)
		if e != nil {
			return e
		}
		if json.Unmarshal(b, &c) != nil || c.Identity.Device.ID == "" {
			return errors.New("invalid private device state")
		}
	}
	d := c.Identity.Device
	if err := checkPlatform(d); err != nil {
		return err
	}
	if action == "status" {
		return json.NewEncoder(os.Stdout).Encode(d)
	}
	if action == "rotate" {
		return c.rotate(ctx, *dir)
	}
	var opts []string
	if action == "run" {
		policy.limit = limit
		var err error
		opts, err = policy.arguments(d)
		if err != nil {
			return err
		}
		if err := policy.validateSources(*dir, dryRun); err != nil {
			return err
		}
		if dryRun {
			policy.describe(os.Stdout, d)
			if err := allowActivity(*dir); err != nil {
				fmt.Fprintln(os.Stdout, err)
			}
			return nil
		}
		policy.describe(os.Stderr, d)
	}
	if err := privatefs.CheckDir(state); os.IsNotExist(err) {
		init, err := collector(ctx, state, limit, "--init", "--device-id", d.ID, "--device-alias", d.Alias)
		if err != nil {
			return err
		}
		if err = init.Run(); err != nil {
			return fmt.Errorf("collector initialization: %w", err)
		}
	} else if err != nil {
		return errors.New("collector state must be private and owned by this account")
	}
	if action == "verify" {
		verify, err := collector(ctx, state, limit, "--verify", "--reliable")
		if err != nil {
			return err
		}
		if err = verify.Run(); err != nil {
			return err
		}
	}
	if action != "run" {
		return c.drain(ctx, *dir, limit)
	}
	err := c.supervise(ctx, *dir, limit, opts)
	if errors.Is(err, errPaused) {
		fmt.Fprintln(os.Stderr, "Stopped on local pause request. Pending records remain on this device.")
		return nil
	}
	return err
}
func (c *credentials) rotate(ctx context.Context, dir string) error {
	// The last renewal may have stopped after saving its key, before the
	// receiver activated it. Only a successful delivery can promote that key.
	if _, err := fleet.Send(ctx, c.Origin, c.CA, c.Identity, nil, version); err != nil {
		return err
	}
	next, err := fleet.Rotate(ctx, c.Origin, c.CA, c.Identity)
	if err != nil {
		return err
	}
	updated := *c
	updated.Identity = next
	if err = updated.persist(dir); err != nil {
		return fmt.Errorf("save rotated identity: %w", err)
	}
	*c = updated
	if _, err = fleet.Send(ctx, c.Origin, c.CA, c.Identity, nil, version); err != nil {
		return err
	}
	fmt.Println("Client certificate rotated.")
	return nil
}

// renewIfDue reports whether it has already confirmed this key by heartbeat.
func (c *credentials) renewIfDue(ctx context.Context, dir string, now time.Time) (bool, error) {
	until, err := time.Parse(time.RFC3339, c.Identity.Device.ExpiresAt)
	if err != nil {
		return false, errors.New("invalid certificate expiry")
	}
	if !now.Before(until) {
		return false, fleet.ErrExpired
	}
	if until.Sub(now) >= 72*time.Hour {
		return false, nil
	}
	// At the authority limit a key change cannot extend validity. Confirm
	// the saved key independently of any pending rows and their validation.
	block, _ := pem.Decode([]byte(c.CA))
	if block == nil {
		return false, fleet.ErrInvalid
	}
	ca, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return false, fleet.ErrInvalid
	}
	if until.Equal(ca.NotAfter) {
		_, err = fleet.Send(ctx, c.Origin, c.CA, c.Identity, nil, version)
	} else {
		err = c.rotate(ctx, dir)
	}
	return err == nil, err
}

func (c *credentials) drain(ctx context.Context, dir string, limit int) error {
	state := filepath.Join(dir, "collector")
	if err := privatefs.CheckDir(state); err != nil {
		return errors.New("cannot access private collector state")
	}
	// Only the locked agent advances ack. The collector reserves sequence
	// numbers before replacing the spool, so read that bound afterwards.
	ack, err := queueCounter(state, "ack")
	if err != nil {
		return err
	}
	raw, err := privatefs.ReadFile(filepath.Join(state, "spool.jsonl"), int64(limit))
	if err != nil {
		return err
	}
	reserved, err := queueCounter(state, "sequence")
	if err != nil {
		return err
	}
	batches, err := pending(raw, ack, reserved)
	if err != nil {
		return err
	}
	// A local pause can arrive while a large spool is being validated.
	// One-shot deliveries do not have a foreground pause watcher.
	if err := allowActivity(dir); err != nil {
		return err
	}
	confirmed, err := c.renewIfDue(ctx, dir, time.Now())
	if err != nil {
		return err
	}
	if len(batches) == 0 && !confirmed {
		_, err = fleet.Send(ctx, c.Origin, c.CA, c.Identity, nil, version)
		return err
	}
	ackPath := filepath.Join(state, "ack")
	for _, batch := range batches {
		// Honor a pause between requests. Always persist a valid receipt
		// for a request already in flight before checking this gate again.
		if err := allowActivity(dir); err != nil {
			return err
		}
		receipt, err := fleet.Send(ctx, c.Origin, c.CA, c.Identity, batch.rows, version)
		if err != nil {
			return err
		}
		if receipt.Accepted+receipt.Duplicates != len(batch.rows) {
			return errors.New("incomplete acknowledgement")
		}
		if err = privatefs.WriteFile(ackPath, []byte(strconv.FormatUint(batch.through, 10)+"\n")); err != nil {
			return err
		}
		fmt.Printf("Committed through %d, %d new, %d duplicates\n", batch.through, receipt.Accepted, receipt.Duplicates)
	}
	return nil
}

type batch struct {
	rows    []json.RawMessage
	through uint64
}

func pending(raw []byte, ack, reserved uint64) ([]batch, error) {
	var batches []batch
	size := 0
	_, err := scanQueue(raw, ack, reserved, func(row []byte, seq uint64) {
		if len(batches) == 0 || size+len(row) > 512<<10 || len(batches[len(batches)-1].rows) >= 128 {
			batches = append(batches, batch{})
			size = 0
		}
		b := &batches[len(batches)-1]
		b.rows = append(b.rows, row)
		b.through = seq
		size += len(row)
	})
	if err != nil {
		return nil, err
	}
	return batches, nil
}
func (c *credentials) supervise(ctx context.Context, dir string, limit int, opts []string) error {
	if err := allowActivity(dir); err != nil {
		return err
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	done := make(chan error, 1)
	child, err := collector(ctx, filepath.Join(dir, "collector"), limit, opts...)
	if err != nil {
		return err
	}
	if err := child.Start(); err != nil {
		return err
	}
	defer func() { stop(nil); <-done }()
	go func() { done <- child.Wait(); close(done) }()
	go watchPause(ctx, dir, stop)
	delay := time.Second
	for {
		err := c.drain(ctx, dir, limit)
		pause := time.Second
		switch {
		case ctx.Err() != nil:
			return context.Cause(ctx)
		case errors.Is(err, errPaused):
			return err
		case err == nil:
			delay = time.Second
		case errors.Is(err, fleet.ErrDenied), errors.Is(err, fleet.ErrInvalid), errors.Is(err, fleet.ErrConflict), errors.Is(err, fleet.ErrRevoked), errors.Is(err, fleet.ErrExpired):
			return err
		default:
			fmt.Fprintln(os.Stderr, "Delivery paused. Pending records stay on this device.", advice(err))
			delay = min(30*time.Second, delay*2)
			// Spread reconnect attempts across the upper half of the backoff window.
			pause = delay/2 + rand.N(delay/2)
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case e := <-done:
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			if e == nil {
				return errors.New("collector stopped")
			}
			return fmt.Errorf("collector stopped, buffered data retained: %w", e)
		case <-time.After(pause):
		}
	}
}
