package main

import (
	"bluesoc/internal/access"
	"bluesoc/internal/app"
	"bluesoc/internal/fleet"
	"bluesoc/internal/ruleci"
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

//go:embed web/dist
var ui embed.FS

//go:embed testdata/third-export/events.jsonl
var data string

//go:embed testdata/third-export/rule-a.yml
var a string

//go:embed testdata/third-export/rule-b.yml
var b string

func main() { os.Exit(run()) }
func fail(err error) int {
	fmt.Fprintln(os.Stderr, err)
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		fmt.Fprintln(os.Stderr, "Storage is full. Stop ingestion, keep evidence and receiver state together and free space before restarting.")
	}
	return 2
}
func run() int {
	cmd, args := "start", os.Args[1:]
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	if cmd == "check-pair" {
		return checkPair(args)
	}
	if cmd == "rules" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		return ruleci.Run(ctx, args, os.Stdout, os.Stderr)
	}
	if cmd == "prepare-export" {
		return prepareExport(args)
	}
	guided := cmd == "start"
	f := flag.NewFlagSet(cmd, flag.ExitOnError)
	var options profiles
	options.flags(f)
	var receiver fleetOptions
	receiver.flags(f)
	var home, restore string
	if guided {
		f.StringVar(&home, "home", "", "private Lite data directory (defaults to the account configuration directory)")
		f.StringVar(&restore, "restore", "", "initialize an empty Lite home from a local evidence backup")
	}
	db := f.String("db", ".data/lite.db", "local SQLite database")
	file := f.String("file", "", "backup path, fleet-export destination directory, or append-only connector input")
	source := f.String("source", "", "stable source alias for sync")
	format := f.String("format", "", "local export profile for sync")
	batch := f.Int("batch", 250, "sync one page of up to 1–500 complete lines")
	apply := f.Bool("apply", false, "commit a connector page, default previews only")
	follow := f.Bool("follow", false, "continuously poll an append-only local export (requires -apply)")
	interval := f.Duration("interval", time.Second, "-follow polling interval from 100ms to 1m")
	defaultPort := 8123
	if guided {
		defaultPort = 0
	}
	port := f.Int("port", defaultPort, "local port, zero for ephemeral")
	w := f.String("workspace", app.Demo, "workspace ID")
	test := f.String("id", "", "saved test ID, default latest")
	rule := f.String("rule", "", "candidate YAML file")
	query := f.String("query", "", "URL-encoded filters")
	providerFile := f.String("ai-config", "", "private workspace provider JSON for serve")
	policyPath := f.String("access", "", "optional private access policy file for serve")
	serviceInputs := f.String("service-inputs", "", "operator-owned private service input configuration")
	protectionLab := f.Bool("protection-lab", false, "allow only the dedicated local protection lab adapter")
	approval := f.String("team-approval", "", "current access checkpoint for an offline Team restoration")
	confirm := f.String("confirm", "", "retention confirmation digest")
	socket := f.String("control", "", "project-local shutdown socket (optional)")
	if cmd == "fleet-export" {
		f.Usage = func() {
			fmt.Fprintln(f.Output(), "Usage: bluesoc fleet-export -fleet-dir EXISTING_INDEXED_RECEIVER -file NEW_DIRECTORY")
			fmt.Fprintln(f.Output(), "Stop all receivers first. Export fails above the 16 MiB legacy registry limit without truncating data.")
			f.PrintDefaults()
		}
	}
	f.Parse(args)
	if f.NArg() != 0 {
		return fail(fmt.Errorf("unexpected positional argument"))
	}
	if *approval != "" && (cmd != "serve" || options.profile != "team") {
		return fail(errReview)
	}
	if cmd == "team-checkpoint" && (options.profile != "team" || receiver.listen != "" || receiver.indexed || receiver.teamLive) {
		return fail(errCold)
	}
	if cmd == "fleet-export" {
		if receiver.dir == "" || *file == "" || receiver.listen != "" || options.profile != "lite" || receiver.teamLive {
			return fail(errors.New("fleet-export requires -fleet-dir and -file NEW_DIRECTORY; stop all receivers first"))
		}
		if err := fleet.ExportLegacy(receiver.dir, *file); err != nil {
			return fail(err)
		}
		return 0
	}
	if receiver.teamLive && (cmd != "serve" || options.profile != "team" || *db == ".data/lite.db" || receiver.listen == "" && (receiver.dir != "" || receiver.rule != "" || receiver.host != "")) {
		return fail(errors.New("use serve -profile team -team-fleet with an explicit separate -db and -fleet-workspace. Configure the receiver only on the primary"))
	}
	if receiver.indexed && receiver.listen == "" {
		return fail(errors.New("-fleet-indexed requires -fleet-listen"))
	}
	if guided {
		if options.profile != "lite" || receiver.dir != "" || *db != ".data/lite.db" || *policyPath != "" {
			return fail(errors.New("start uses a private Lite -home. Use serve for explicit -db, -access, -fleet-dir or Team settings"))
		}
		path, e := liteHome(home, &receiver)
		if e != nil {
			return fail(e)
		}
		lock, e := lockLiteHome(path)
		if e != nil {
			return fail(e)
		}
		defer lock.Close()
		*db = path
		cmd = "serve"
	}
	if (*serviceInputs != "" || *protectionLab) && (cmd != "serve" || *db == ".data/lite.db") {
		return fail(errors.New("service inputs require serve with a dedicated -db or private start -home"))
	}
	if *providerFile != "" && (cmd != "serve" || options.endpoint != "") {
		return fail(errors.New("use -ai-config on serve without -ollama"))
	}
	if receiver.listen != "" && (cmd != "serve" || (options.profile != "lite" && !receiver.teamLive) || *db == ".data/lite.db") {
		return fail(errors.New("use serve with -profile lite and an explicit separate -db for fleet telemetry"))
	}
	var policy *access.Policy
	if *policyPath != "" {
		if cmd != "serve" && cmd != "team-checkpoint" {
			return fail(fmt.Errorf("-access applies to serve or team-checkpoint only"))
		}
		var err error
		policy, err = access.Load(*policyPath)
		if err != nil {
			return fail(err)
		}
	}
	if err := options.validate(cmd, policy); err != nil {
		return fail(err)
	}
	if options.profile == "team" && *db == ".data/lite.db" {
		*db = ".data/team/evidence.db"
	}
	if cmd == "stop" {
		conn, err := net.DialTimeout("unix", *socket, time.Second)
		if err != nil {
			return fail(err)
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(20 * time.Second))
		if _, err = conn.Write([]byte("stop")); err != nil {
			return fail(err)
		}
		var ok [1]byte
		if _, err = conn.Read(ok[:]); err != nil {
			return fail(err)
		}
		return 0
	}
	// Acquire the receiver directory before any restore or initialization can
	// create files in a home whose receiver is still exporting its registry.
	var lease *fleet.ReceiverLease
	if receiver.listen != "" {
		var e error
		lease, e = fleet.AcquireReceiver(receiver.dir)
		if e != nil {
			return fail(e)
		}
		defer func() {
			if lease != nil {
				_ = lease.Close()
			}
		}()
		receiver.dir = lease.Dir()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if cmd == "team-checkpoint" {
		digest, e := teamCheckpoint(ctx, options, *policyPath, receiver.dir)
		if e != nil {
			return fail(e)
		}
		fmt.Println(digest)
		return 0
	}
	var reviewing bool
	if cmd != "restore" {
		pending, e := pendingReview(*db)
		if e != nil {
			return fail(e)
		}
		if pending && *approval == "" {
			return fail(errReview)
		}
		if *approval != "" {
			if e := validateApproval(ctx, options, *policyPath, receiver.dir, *db, *approval, pending); e != nil {
				return fail(e)
			}
			reviewing = pending
		}
	}
	if restore != "" {
		if err := app.Restore(ctx, restore, *db); err != nil {
			return fail(fmt.Errorf("restore into a new private home: %w", err))
		}
	}
	if cmd == "backup" || cmd == "restore" {
		if *file == "" {
			return fail(fmt.Errorf("specify -file"))
		}
		if cmd == "restore" {
			if err := app.Restore(ctx, *file, *db); err != nil {
				return fail(err)
			}
			return 0
		}
	}
	if guided {
		if err := prepareLiteDatabase(*db); err != nil {
			return fail(fmt.Errorf("cannot prepare private Lite evidence: %w", err))
		}
	}
	// Hold the shared registry lease until every management and receiver
	// handler has finished, including requests cancelled during shutdown.
	s, err := app.Open(*db, app.Seed{Data: data, A: a, B: b}, cmd != "serve" && cmd != "retention" && (cmd != "sync" || !*apply))
	if err != nil {
		return fail(err)
	}
	defer s.DB.Close()
	switch cmd {
	case "sync":
		if *w != app.Demo {
			return fail(fmt.Errorf("sync selects an isolated workspace by format and source"))
		}
		if *follow {
			if !*apply || *file == "" || *interval < 100*time.Millisecond || *interval > time.Minute {
				return fail(fmt.Errorf("-follow requires -apply, -file and -interval from 100ms to 1m"))
			}
			err := s.FollowFile(ctx, *file, *format, *source, *batch, *interval, func(status app.SyncFollowStatus) {
				_ = json.NewEncoder(os.Stdout).Encode(status)
			})
			if errors.Is(err, context.Canceled) {
				return 0
			}
			if err != nil {
				return fail(err)
			}
			return 0
		}
		limit, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		result, err := s.SyncFile(limit, *file, *format, *source, *batch, *apply)
		if result.Workspace != "" {
			json.NewEncoder(os.Stdout).Encode(result)
		}
		if err != nil {
			return fail(err)
		}
		return 0
	case "audit":
		result, err := s.Audit(ctx, *w)
		if err != nil {
			return fail(err)
		}
		json.NewEncoder(os.Stdout).Encode(result)
		return 0
	case "retention":
		result, err := s.Retention(ctx, *w, *confirm)
		if err != nil {
			return fail(err)
		}
		json.NewEncoder(os.Stdout).Encode(result)
		return 0
	case "backup":
		if err = s.Backup(ctx, *file); err != nil {
			return fail(err)
		}
		return 0
	case "search":
		result, err := s.Search(ctx, *w, *query)
		if err != nil {
			return fail(err)
		}
		json.NewEncoder(os.Stdout).Encode(result)
		return 0
	case "test":
		var text []byte
		if *rule != "" {
			text, err = os.ReadFile(*rule)
			if err != nil {
				return fail(err)
			}
			if len(text) == 0 {
				return fail(fmt.Errorf("empty rule"))
			}
		}
		result, err := s.Run(ctx, *w, *test, string(text))
		if err != nil {
			return fail(err)
		}
		json.NewEncoder(os.Stdout).Encode(result)
		if !result.Pass {
			return 1
		}
		return 0
	case "serve":
		if err = s.CheckFleetMode(ctx, receiver.workspace, receiver.teamLive, receiver.listen != "", policy); err != nil {
			return fail(err)
		}
		if err = s.ConfigureServices(ctx, *serviceInputs, options.profile, *protectionLab, policy); err != nil {
			return fail(err)
		}
		if err = s.Bootstrap(ctx); err != nil {
			return fail(err)
		}
	default:
		return fail(fmt.Errorf("unknown command"))
	}
	done := make(chan error, 2)
	requests := &requestTracker{}
	var pg *sql.DB
	shutdown, err := receiver.start(ctx, s, done, requests, func() error {
		if *providerFile != "" {
			if err := s.EnableProviders(ctx, *providerFile); err != nil {
				return err
			}
		}
		var e error
		pg, e = options.connect(ctx, s, policy)
		if e == nil && reviewing {
			if err := os.Rename(*db+reviewSuffix, *db+".reviewed"); err != nil {
				pg.Close()
				return errReview
			}
		}
		return e
	})
	if err != nil {
		return fail(err)
	}
	if pg != nil {
		defer pg.Close()
	}
	stopServiceWorkers := s.StartServiceWorkers(ctx)
	var cleaned bool
	var cleanupErr error
	cleanup := func() error {
		if cleaned {
			return cleanupErr
		}
		cleaned = true
		stop()
		stopServiceWorkers()
		shutdown()
		requests.closeAndWait()
		if lease != nil {
			cleanupErr = lease.Close()
			lease = nil
		}
		return cleanupErr
	}
	defer cleanup()
	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		return fail(fmt.Errorf("cannot start the management UI. Try -port 0 for a free port: %w", err))
	}
	defer ln.Close()
	root, _ := fs.Sub(ui, "web/dist")
	handler := s.Handler(ln.Addr().String(), http.FileServer(http.FS(root)))
	if policy != nil {
		handler = policy.Wrap(handler)
	}
	// Browser preconnects may remain in StateNew without sending a request.
	// Their header deadline must fit inside the graceful shutdown deadline.
	srv := http.Server{Handler: requests.wrap(handler), BaseContext: func(net.Listener) context.Context { return ctx }, ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: 50 * time.Second, IdleTimeout: 45 * time.Second, MaxHeaderBytes: 16384}
	defer srv.Close()
	halt := make(chan net.Conn, 1)
	if *socket != "" {
		ctl, err := net.Listen("unix", *socket)
		if err != nil {
			return fail(err)
		}
		defer ctl.Close()
		go func() {
			for {
				c, err := ctl.Accept()
				if err != nil {
					return
				}
				c.SetDeadline(time.Now().Add(20 * time.Second))
				var buf [4]byte
				if n, _ := c.Read(buf[:]); n == 4 && string(buf[:]) == "stop" {
					halt <- c
					return
				}
				c.Close()
			}
		}()
	}
	name := "Lite"
	if pg != nil {
		name = "Team"
	}
	suffix := ""
	if guided {
		suffix = "/#start"
	}
	fmt.Printf("Blue SOC %s · http://%s%s\n", name, ln.Addr(), suffix)

	go func() { done <- srv.Serve(ln) }()
	var caller net.Conn
	select {
	case <-ctx.Done():
	case caller = <-halt:
	case err = <-done:
		return fail(err)
	}
	stop() // cancel long-lived live streams and provider calls on control-socket shutdown too
	timeout, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err = srv.Shutdown(timeout); err != nil {
		return fail(err)
	}
	if err = cleanup(); err != nil {
		return fail(err)
	}
	if caller != nil {
		caller.Write([]byte("1"))
		caller.Close()
	}
	return 0
}
