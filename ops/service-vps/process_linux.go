package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"bluesoc/internal/privatefs"
)

const sessionName = "session.json"

var (
	controlName = regexp.MustCompile(`^panel-[A-Za-z0-9]{26,64}\.sock$`)
	errStart    = errors.New("start unconfirmed, check status, private storage, export approvals and loopback port")
	errStop     = errors.New("stop unconfirmed, check status before changing the installation")
)

type session struct {
	Port     int    `json:"port"`
	Socket   string `json:"socket"`
	Approval string `json:"approval,omitempty"`
}

func (s site) busy() bool {
	return privatefs.WriterBusy(s.file(managerLock))
}

func (s site) current() (session, bool) {
	var state session
	data, err := privatefs.ReadFile(s.file(sessionName), 2048)
	if err != nil || json.Unmarshal(data, &state) != nil || !controlName.MatchString(state.Socket) ||
		state.Port < 1024 || state.Port > 65535 {
		return session{}, false
	}
	return state, state.present(s)
}

func (state session) present(s site) bool {
	info, err := os.Lstat(s.file(state.Socket))
	return err == nil && info.Mode()&os.ModeSocket != 0 && info.Mode().Perm()&0077 == 0 &&
		info.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid())
}

func (state session) origin() string {
	return "http://127.0.0.1:" + strconv.Itoa(state.Port)
}

func (state session) ready() bool {
	client := http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true},
		Timeout:       time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := client.Get(state.origin() + "/health")
	if err != nil {
		return false
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 256))
	return err == nil && res.StatusCode == 200 && bytes.Equal(data, []byte(`{"profile":"lite","status":"ready"}`))
}

// Stop only the running kit for this directory, via the CLI's own private
// Unix socket. Never signal a PID remembered in a file.
func (s site) stop() error {
	if _, err := s.kitDigest(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for s.busy() {
		if ctx.Err() != nil {
			return errStop
		}
		if state, ok := s.current(); ok {
			cmd := exec.CommandContext(ctx, s.panel(), "stop", "-control", state.Socket)
			cmd.Dir = s.Root
			_ = cmd.Run()
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil
}

func (s site) status() error {
	if !s.busy() {
		fmt.Println("stopped")
		return nil
	}
	if state, ok := s.current(); ok && state.ready() && s.busy() {
		fmt.Println("ready", state.origin(), workspace)
		return nil
	}
	return errors.New("site is busy, Lite readiness unconfirmed")
}

// A detached manager inherits no terminal. Its initial readiness message
// travels through a private pipe. No server log or credential is forwarded.
func (s site) start(approved string) error {
	reader, writer, err := os.Pipe()
	if err != nil {
		return errStart
	}
	defer reader.Close()
	cmd := exec.Command(filepath.Join(s.Kit, managerName), "run", s.Root, "--approve", approved)
	cmd.Stdout = writer
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = cmd.Start()
	writer.Close()
	if err != nil {
		return errStart
	}
	_ = reader.SetReadDeadline(time.Now().Add(35 * time.Second))
	line, err := bufio.NewReader(io.LimitReader(reader, 128)).ReadString('\n')
	if err != nil || line != "ready\n" {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		_ = cmd.Wait()
		if err == nil {
			switch line {
			case "ports unavailable\n":
				return errPorts
			case "unpaired evidence\n":
				return errUnpaired
			}
		}
		return errStart
	}
	_ = cmd.Process.Release()
	return s.status()
}

func (s site) run(approved string) error {
	lock, err := privatefs.TryLock(s.file(managerLock))
	if err != nil {
		return errOffline
	}
	defer lock.Close()
	ctx, halt := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer halt()
	// Pdeathsig applies to the creating thread, so keep it alive until Wait.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for attempt := 0; ; attempt++ {
		v, err := s.scope()
		if err != nil {
			return err
		}
		if approved != v.digest {
			return errApproval
		}
		if attempt == 0 && !s.initialPortsAvailable(v) {
			fmt.Println("ports unavailable")
			return errPorts
		}
		killed, err := s.child(ctx, lock, v, attempt == 0)
		if attempt == 0 && err != nil && v.LocalAgent != 0 && s.missingReceiver() {
			fmt.Println("unpaired evidence")
			return errUnpaired
		}
		if ctx.Err() != nil {
			return nil
		}
		if err == nil || !killed || attempt >= 2 {
			return err
		}
		// Recheck the original consent before each bounded crash recovery.
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(2 * time.Second):
		}
	}
}

func (s site) child(parent context.Context, lock *os.File, v selection, first bool) (bool, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	state := session{Port: v.Port, Socket: "panel-" + rand.Text() + ".sock", Approval: v.digest}
	if !controlName.MatchString(state.Socket) || privatefs.WriteFile(s.file(sessionName), encode(state)) != nil {
		return false, errStart
	}
	defer os.Remove(s.file(sessionName))
	args := []string{"serve", "-profile", "lite", "-db", database,
		"-access", policyName, "-service-inputs", configName, "-port", strconv.Itoa(v.Port), "-control", state.Socket}
	if v.LocalAgent != 0 {
		args = append(args, "-fleet-listen", "127.0.0.1:"+strconv.Itoa(v.LocalAgent), "-fleet-host", "127.0.0.1",
			"-fleet-dir", receiverDir, "-fleet-workspace", receiverSpace)
	}
	cmd := exec.CommandContext(ctx, s.panel(), args...)
	cmd.Dir = s.Root
	cmd.ExtraFiles = []*os.File{lock}
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 20 * time.Second
	if cmd.Start() != nil {
		return false, errStart
	}
	defer func() {
		// A killed child can leave only this invocation's socket behind.
		if state.present(s) {
			_ = os.Remove(s.file(state.Socket))
		}
	}()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	limit := time.NewTimer(25 * time.Second)
	defer limit.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return false, errStart
		case <-limit.C:
			cancel()
			<-done
			return false, errStart
		case <-tick.C:
			if !state.present(s) || !state.ready() {
				continue
			}
			tick.Stop()
			if first {
				fmt.Println("ready")
			}
			if err := <-done; err != nil {
				status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
				return ok && status.Signaled(), errors.New("Lite exited unexpectedly, keep the data directory for review")
			}
			return false, nil
		}
	}
}
