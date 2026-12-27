//go:build unix

// The gateway is built separately from the console and only for a disposable
// synthetic lab. The single control endpoint is a private Unix socket.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"bluesoc/internal/privatefs"
	gw "bluesoc/internal/servicegateway"
)

var errArgs = errors.New("use serve -lab with absolute private paths and loopback ports, or status -dir DIR")

func main() {
	syscall.Umask(0077)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 4 && args[0] == "guard" && args[1] == "-lab" {
		return guard(ctx, args[2], args[3])
	}
	if len(args) < 1 {
		return errArgs
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	dir := flags.String("dir", "", "private gateway state directory")
	if args[0] == "status" {
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || !filepath.IsAbs(*dir) {
			return errArgs
		}
		s, err := gw.NewClient(filepath.Join(*dir, gw.Socket)).Status(ctx)
		if json.NewEncoder(os.Stdout).Encode(s) != nil || err != nil || !s.Verified {
			return gw.ErrUnconfirmed
		}
		return nil
	}
	if args[0] != "serve" {
		return errArgs
	}
	lab := flags.Bool("lab", false, "run the fixed, synthetic two-service loopback lab")
	binary := flags.String("nginx", "", "absolute path of the private lab nginx build")
	var p ports
	flags.IntVar(&p.Shop, "shop-port", 0, "shop listener port")
	flags.IntVar(&p.Second, "second-port", 0, "second site listener port")
	flags.IntVar(&p.ShopUpstream, "shop-upstream", 0, "shop application port")
	flags.IntVar(&p.SecondUpstream, "second-upstream", 0, "second application port")
	if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || !*lab || !p.valid() ||
		!filepath.IsAbs(*dir) || !filepath.IsAbs(*binary) || os.Geteuid() == 0 {
		return errArgs
	}
	info, err := os.Lstat(*binary)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return errArgs
	}
	return serve(ctx, filepath.Clean(*dir), filepath.Clean(*binary), p)
}

func prepare(dir string) error {
	for _, name := range []string{"shop.jsonl", "second.jsonl", "nginx.pid"} {
		path := filepath.Join(dir, name)
		if err := privatefs.CheckFile(path); os.IsNotExist(err) {
			f, err := privatefs.OpenNew(path)
			if err != nil {
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	}
	for _, name := range []string{"client_body_temp", "proxy_temp"} {
		if err := privatefs.MkdirAll(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}

func listen(dir string) (*net.UnixListener, error) {
	socket := filepath.Join(dir, gw.Socket)
	if info, err := os.Lstat(socket); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, errJournal
		}
		if err := os.Remove(socket); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(socket, 0600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

func serve(parent context.Context, dir, binary string, p ports) (result error) {
	if err := privatefs.MkdirAll(dir); err != nil {
		return err
	}
	lock, err := privatefs.TryLock(filepath.Join(dir, "executor.lock"))
	if err != nil {
		return errors.New("gateway directory unavailable or in use")
	}
	defer lock.Close()
	if err := prepare(dir); err != nil {
		return err
	}
	proc := &process{dir: dir, binary: binary}
	e := &engine{proc: proc, observer: newObserver(p), dir: dir, ports: p, now: time.Now}
	if err := e.open(); err != nil {
		return err
	}
	l, err := listen(dir)
	if err != nil {
		return err
	}
	defer l.Close()
	if err := e.readyToStart(); err != nil {
		return err
	}
	if err := proc.start(); err != nil {
		return err
	}
	defer func() {
		if err := proc.stop(); err != nil && result == nil {
			result = errProcess
		}
	}()
	// The data plane can be healthy while an upstream is temporarily down.
	// Keep the local expiry loop alive even if the first controls fail.
	e.verify(true)
	ctx, cancel := context.WithCancel(parent)
	finished := make(chan struct{})
	defer func() { cancel(); <-finished }()
	go func() {
		defer close(finished)
		defer l.Close()
		tick := time.NewTicker(200 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-proc.done:
				return
			case <-tick.C:
				e.expire()
			}
		}
	}()
	for {
		conn, err := l.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return errProcess
		}
		handle(conn, e)
	}
}

func handle(conn net.Conn, e *engine) {
	defer conn.Close()
	if conn.SetReadDeadline(time.Now().Add(time.Second)) != nil {
		return
	}
	line, err := bufio.NewReaderSize(conn, gw.MaxFrame).ReadSlice('\n')
	reply := invalid()
	var c gw.Command
	if err == nil && json.Unmarshal(line, &c) == nil {
		// The private client has one wire representation. This also rejects
		// duplicate, case-changed and unknown fields before any operation.
		if canonical, err := json.Marshal(c); err == nil && bytes.Equal(canonical, line[:len(line)-1]) {
			reply = e.execute(c)
		}
	}
	if conn.SetWriteDeadline(time.Now().Add(time.Second)) == nil {
		_ = json.NewEncoder(conn).Encode(reply)
	}
}
