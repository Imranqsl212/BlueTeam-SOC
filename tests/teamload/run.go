package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	_ "github.com/lib/pq"
)

func preflight() error {
	if os.Geteuid() == 0 {
		return errors.New("use an unprivileged account")
	}
	for _, name := range []string{"initdb", "postgres"} {
		if p, err := exec.LookPath(name); err != nil || !filepath.IsAbs(p) {
			return errors.New("compatible initdb and postgres required on a trusted PATH")
		}
	}
	if cpu, peak := process(); cpu < 0 || peak <= 0 || peak > maxRSS {
		return errors.New("resource preflight failed")
	}
	return nil
}

// The PostgreSQL client reads ambient PG* variables, even when the DSN
// explicitly names the private socket. Never load password or service files.
func isolatePostgres() error {
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(key, "PG") && os.Unsetenv(key) != nil {
			return errors.New("cannot isolate PostgreSQL environment")
		}
	}
	if os.Setenv("PGPASSFILE", os.DevNull) != nil {
		return errors.New("cannot isolate PostgreSQL password lookup")
	}
	return nil
}

type cluster struct {
	root string
	cmd  *exec.Cmd
	done chan struct{}
	db   *sql.DB
}

func (s *cluster) start(ctx context.Context, out object) error {
	if err := isolatePostgres(); err != nil {
		return err
	}
	// Only the trusted executable search path is inherited. initdb creates a
	// self-contained cluster. No external DSN or database directory is accepted.
	env := []string{"HOME=" + s.root, "TMPDIR=" + s.root, "PATH=" + os.Getenv("PATH"), "LC_ALL=C", "PGPASSFILE=" + os.DevNull}
	initCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	init := exec.CommandContext(initCtx, "initdb", "-D", "data", "-U", "lab_owner", "--auth-local=trust", "--auth-host=reject", "--encoding=UTF8", "--locale=C", "--no-instructions")
	init.Dir, init.Env = s.root, env
	if init.Run() != nil {
		return errors.New("private PostgreSQL initialization failed")
	}
	pg := exec.Command("postgres", "-D", "data", "-k", s.root, "-h", "", "-p", "15389", "-N", strconv.Itoa(postgresServerConnections),
		"-c", "superuser_reserved_connections="+strconv.Itoa(postgresReservedConnections), "-c", "shared_buffers=8MB",
		"-c", "max_wal_size=64MB", "-c", "min_wal_size=32MB", "-c", "work_mem=1MB", "-c", "temp_file_limit=8192", "-c", "jit=off", "-c", "track_commit_timestamp=on")
	pg.Dir, pg.Env = s.root, env
	if out != nil {
		log := &checkpointLog{}
		out["postgres_checkpoints"] = log
		pg.Args = append(pg.Args, "-c", "log_checkpoints=on")
		pg.Stderr = log
	}
	isolateDatabaseSignals(pg)
	if pg.Start() != nil {
		return errors.New("private PostgreSQL startup failed")
	}
	s.cmd, s.done = pg, make(chan struct{})
	go func() { _ = pg.Wait(); close(s.done) }()
	dsn := "host=" + s.root + " port=15389 sslmode=disable connect_timeout=2 statement_timeout=8000"
	owner, err := sql.Open("postgres", dsn+" dbname=postgres user=lab_owner")
	if err != nil {
		return errors.New("cannot open private maintenance connection")
	}
	defer owner.Close()
	ready, cancelReady := context.WithTimeout(ctx, 10*time.Second)
	defer cancelReady()
	for owner.PingContext(ready) != nil {
		select {
		case <-ready.Done():
			return errors.New("private PostgreSQL readiness timeout")
		case <-s.done:
			return errors.New("private PostgreSQL exited at startup")
		case <-time.After(50 * time.Millisecond):
		}
	}
	var pid, version, listen string
	if owner.QueryRowContext(ctx, "SELECT split_part(pg_read_file('postmaster.pid'),E'\\n',1),current_setting('server_version_num'),current_setting('listen_addresses')").Scan(&pid, &version, &listen) != nil ||
		pid != strconv.Itoa(pg.Process.Pid) || listen != "" {
		return errors.New("private cluster identity check failed")
	}
	out["postgres_version_num"] = version
	for _, q := range []string{"CREATE ROLE lab_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE", "CREATE DATABASE teamload OWNER lab_app"} {
		if _, err = owner.ExecContext(ctx, q); err != nil {
			return errors.New("private application database provisioning failed")
		}
	}
	s.db, err = sql.Open("postgres", dsn+" dbname=teamload user=lab_app")
	if err != nil {
		return errors.New("cannot open private application database")
	}
	configurePostgresPool(s.db)
	return nil
}

func configurePostgresPool(db *sql.DB) {
	db.SetMaxOpenConns(postgresAppConnections)
	db.SetMaxIdleConns(postgresAppConnections)
}

func (s *cluster) stop() error {
	if s.db != nil {
		_ = s.db.Close()
	}
	if s.cmd == nil {
		return nil
	}
	_ = s.cmd.Process.Signal(os.Interrupt)
	select {
	case <-s.done:
		if s.cmd.ProcessState.Success() {
			return nil
		}
	case <-time.After(8 * time.Second):
		_ = s.cmd.Process.Kill()
		<-s.done
	}
	return errors.New("private PostgreSQL shutdown failed")
}

type budget struct {
	maxDir        int64
	maxProjection int64
}

func (b *budget) sample(root string, p stage) error {
	_, peak := process()
	if peak <= 0 || peak > p.rssLimit() || available() < diskReserve {
		return errors.New("RSS or free disk safety limit reached")
	}
	var total int64
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			info, err := d.Info()
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			total += info.Size()
			if d.Name() == "projection.db" {
				b.maxProjection = max(b.maxProjection, info.Size())
			}
		}
		return nil
	})
	if err != nil {
		return errors.New("cannot account for temporary data")
	}
	b.maxDir = max(b.maxDir, total)
	if total > p.Disk || b.maxProjection > p.SQLite {
		return errors.New("temporary disk safety limit reached")
	}
	return nil
}

func run(parent context.Context, p stage, out object) (err error) {
	if err := p.permit(dedicated, os.Getenv("BLUE_SOC_TEAMLOAD_ALLOW"), available()); err != nil {
		return err
	}
	started := time.Now()
	out["start_utc"] = started.UTC().Format(time.RFC3339Nano)
	before, _ := process()
	restoreThreads := runtime.GOMAXPROCS(min(runtime.GOMAXPROCS(0), 2))
	defer runtime.GOMAXPROCS(restoreThreads)
	restoreHeap := debug.SetMemoryLimit(p.heapLimit())
	defer debug.SetMemoryLimit(restoreHeap)
	deadline, stop := context.WithTimeout(parent, time.Duration(p.Seconds)*time.Second)
	defer stop()
	ctx, cancel := context.WithCancelCause(deadline)
	defer cancel(nil)
	root, e := os.MkdirTemp("/tmp", "bluesoc-teamload-")
	if e != nil {
		return errors.New("cannot create private temporary data")
	}
	b := budget{}
	c := cluster{root: root}
	defer func() {
		if p.networkSeconds() > 0 && (err != nil || context.Cause(ctx) != nil || out["delivery_target_met"] == false) {
			out["diagnostic_checkpoint_written"] = writeCheckpoint(os.Stderr, out, started) == nil
		}
		shutdown := time.Now()
		out["temporary_data_removed"] = false
		// Stop only the owned postmaster. A failed shutdown preserves its private
		// directory rather than racing a potentially active child during deletion.
		if failure := c.stop(); failure != nil {
			err = failure
		}
		if failure := b.sample(root, p); failure != nil && err == nil {
			err = failure
		}
		if c.cmd == nil || c.cmd.ProcessState.Success() {
			if os.RemoveAll(root) != nil {
				err = errors.New("temporary cleanup failed")
			} else {
				out["temporary_data_removed"] = true
			}
		}
		out["shutdown_ms"] = milliseconds(time.Since(shutdown))
		out["end_utc"] = time.Now().UTC().Format(time.RFC3339Nano)
		cpu, peak := process()
		out["resources"] = object{"peak_sampled_directory_bytes": b.maxDir, "peak_sampled_projection_bytes": b.maxProjection,
			"combined_go_peak_rss_bytes": peak, "combined_go_cpu_ms": float64(cpu-before) / 1e6,
			"scope": "Go generator, Team application and SQLite share a process. CPU and RSS exclude PostgreSQL. File lengths sampled every 500 ms during load and at boundaries. Projection peak is the largest individual SQLite file."}
		out["elapsed_ms"] = milliseconds(time.Since(started))
		if cause := context.Cause(ctx); cause != nil {
			err = cause
		}
		if cpu < before || peak <= 0 || peak > p.rssLimit() {
			err = errors.New("resource accounting or RSS limit failed")
		}
	}()
	out["phase"] = "postgres"
	if err = c.start(ctx, out); err != nil {
		return err
	}
	out["postgres_startup_ms"] = milliseconds(time.Since(started))
	if err = b.sample(root, p); err != nil {
		return err
	}
	done := make(chan struct{})
	watch, halt := context.WithCancel(ctx)
	go func() {
		defer close(done)
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-watch.Done():
				return
			case <-c.done:
				cancel(errors.New("database exited early"))
				return
			case <-ticker.C:
				if failure := b.sample(root, p); failure != nil {
					cancel(failure)
					return
				}
			}
		}
	}()
	defer func() { halt(); <-done }()
	if p == reducedTeam() || p.networkSeconds() != 0 {
		return runTeam(ctx, root, c.db, p, out)
	}
	l := lab{dir: root, pg: c.db, scope: workspace, accounts: 3, streams: subscribers}
	defer l.close()
	out["phase"] = "team_start"
	if err = l.start(ctx, p); err != nil {
		return err
	}
	out["ready_ms"] = milliseconds(time.Since(started))
	return l.exercise(ctx, p, out)
}

func limitProjection(ctx context.Context, db *sql.DB, limit int64) error {
	var page, pages int64
	if db.QueryRowContext(ctx, "PRAGMA page_size").Scan(&page) != nil || page <= 0 ||
		db.QueryRowContext(ctx, fmt.Sprintf("PRAGMA max_page_count=%d", limit/page)).Scan(&pages) != nil || pages <= 0 || pages*page > limit {
		return errors.New("cannot cap the SQLite projection")
	}
	return nil
}
