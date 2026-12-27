//go:build unix

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"bluesoc/internal/privatefs"
)

var errProcess = errors.New("the private nginx process could not be managed")

type process struct {
	dir, binary string
	pipe        io.WriteCloser
	done        chan error
}

func nginx(dir, binary, config string, check bool) *exec.Cmd {
	args := []string{"-p", dir + string(os.PathSeparator), "-e", "stderr", "-c", config}
	if check {
		args = append(args, "-t", "-q")
	}
	cmd := exec.Command(binary, args...)
	cmd.Dir = dir
	cmd.Env = []string{"LC_ALL=C", "TZ=UTC"}
	return cmd
}

// Validate candidate bytes in a fresh file before touching the live config.
func (p *process) check(config []byte) error {
	f, err := os.CreateTemp(p.dir, "check-*.conf")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(config)
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return errProcess
	}
	cmd := nginx(p.dir, p.binary, filepath.Base(f.Name()), true)
	if err = cmd.Start(); err != nil {
		return errProcess
	}
	timer := time.AfterFunc(3*time.Second, func() { _ = cmd.Process.Kill() })
	defer timer.Stop()
	if err = cmd.Wait(); err != nil {
		return errProcess
	}
	return nil
}

// A small child owns the nginx master. Its only input is a pipe held by this
// executor. Even an abrupt loss of the executor closes that pipe. No signals
// are ever sent to PIDs copied out of files.
func (p *process) start() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "guard", "-lab", p.dir, p.binary)
	cmd.Dir = p.dir
	cmd.Env = []string{"LC_ALL=C", "TZ=UTC"}
	p.pipe, err = cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		p.pipe.Close()
		return err
	}
	p.done = make(chan error, 1)
	go func() { p.done <- cmd.Wait(); close(p.done) }()
	return nil
}

func (p *process) stop() error {
	_ = p.pipe.Close()
	select {
	case err := <-p.done:
		return err
	case <-time.After(5 * time.Second):
		return errProcess
	}
}

func (p *process) reload() error {
	_, err := p.pipe.Write([]byte{'R'})
	return err
}

func guard(ctx context.Context, dir, binary string) error {
	if !filepath.IsAbs(dir) || !filepath.IsAbs(binary) || privatefs.CheckDir(dir) != nil ||
		privatefs.CheckFile(filepath.Join(dir, configName)) != nil {
		return errProcess
	}
	cmd := nginx(dir, binary, configName, false)
	if err := cmd.Start(); err != nil {
		return errProcess
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	requests := make(chan byte)
	go func() {
		defer close(requests)
		var c [1]byte
		for {
			if _, err := io.ReadFull(os.Stdin, c[:]); err != nil {
				return
			}
			select {
			case requests <- c[0]:
			case <-ctx.Done():
				return
			}
		}
	}()
	for {
		select {
		case <-done:
			return errProcess
		case <-ctx.Done():
		case c, open := <-requests:
			if open && c == 'R' && cmd.Process.Signal(syscall.SIGHUP) == nil {
				continue
			}
		}
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
			return nil
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
			<-done
			return errProcess
		}
	}
}
