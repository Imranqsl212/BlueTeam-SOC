// Command bluesoc-vps manages one private Linux Lite installation. It does
// not install system services or run a collector. Review is a local step.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"bluesoc/internal/privatefs"
)

var usage = errors.New(`usage:
  bluesoc-vps init /absolute/new-site [--port 8123] [--inbox] [--local-agent PORT]
  bluesoc-vps review|status|diagnose|stop /absolute/site
  bluesoc-vps start|run|restart /absolute/site --approve DIGEST
  bluesoc-vps replace-source /absolute/site nginx|app|linux NEW_ID
  bluesoc-vps bind-check /absolute/site SOURCE --port PORT
  bluesoc-vps unbind-check /absolute/site SOURCE
  bluesoc-agent status -state DIR | bluesoc-vps bind-agent /absolute/site NEW_ID [--unit NAME] [--process NAME] [--login-outcomes]
  bluesoc-vps rotate-owner /absolute/site
  bluesoc-vps backup /absolute/site /private/new.db
  bluesoc-vps restore /absolute/fresh-site /private/backup.db
  bluesoc-vps backup-site /absolute/site /private/new-snapshot
  bluesoc-vps restore-site /absolute/fresh-site /private/snapshot --sha256 DIGEST`)

func main() {
	syscall.Umask(0077)
	if err := command(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func command(args []string) error {
	if len(args) < 2 {
		return usage
	}
	action, path := args[0], args[1]
	args = args[2:]
	s, err := selectSite(path)
	if err != nil {
		return err
	}
	if action == "init" {
		f := flag.NewFlagSet("init", flag.ContinueOnError)
		f.SetOutput(io.Discard)
		p := profile{Schema: 1}
		f.IntVar(&p.Port, "port", 8123, "loopback management port")
		f.BoolVar(&p.Inbox, "inbox", false, "offer the local duty inbox")
		f.IntVar(&p.LocalAgent, "local-agent", 0, "enable an additional loopback Fleet receiver")
		if f.Parse(args) != nil || f.NArg() != 0 {
			return usage
		}
		explicit := false
		f.Visit(func(option *flag.Flag) { explicit = explicit || option.Name == "local-agent" })
		if explicit && p.LocalAgent == 0 {
			return usage
		}
		if err := s.init(p); err != nil {
			return err
		}
		fmt.Println("Created a private site. Secure owner.token and review the scope before starting. Nothing is running.")
		return nil
	}
	if err := s.layout(); err != nil {
		return err
	}
	switch action {
	case "diagnose":
		if len(args) != 0 {
			return usage
		}
		return s.diagnose()
	case "stop", "status":
		if len(args) != 0 {
			return usage
		}
		if action == "stop" {
			if err := s.stop(); err != nil {
				return err
			}
		}
		return s.status()
	case "backup", "restore":
		if len(args) != 1 {
			return usage
		}
		return s.snapshot(action, args[0])
	case "backup-site":
		if len(args) != 1 {
			return usage
		}
		return s.pairedSnapshot(args[0], "")
	case "restore-site":
		if len(args) != 3 || args[1] != "--sha256" || !hexDigest.MatchString(args[2]) {
			return usage
		}
		return s.pairedSnapshot(args[0], args[2])
	case "bind-agent":
		return s.bindAgent(args)
	case "bind-check", "unbind-check":
		return s.changeCheck(action, args)
	case "replace-source":
		if len(args) != 2 {
			return usage
		}
		return s.replaceSource(args[0], args[1])
	case "rotate-owner":
		if len(args) != 0 {
			return usage
		}
		return s.rotateOwner()
	case "review":
		if len(args) != 0 {
			return usage
		}
		v, err := s.scope()
		if err != nil {
			return err
		}
		fmt.Printf("Lite on http://127.0.0.1:%d, workspace svc-site, site in production, owner access only.\n", v.Port)
		fmt.Println("Stores private evidence in evidence/site.db. Registered live sources resume without a browser.")
		for _, item := range v.inputs {
			fmt.Printf("%s (%s) reads inputs/%s after approval in the panel.\n", item.Name, item.Resource, item.File)
		}
		v.describeCheck()
		if v.Inbox {
			fmt.Println("Local duty inbox on 127.0.0.1:19120 is available for configured notifications and retries.")
		}
		if v.LocalAgent != 0 {
			v.describeReceiver()
		} else {
			fmt.Println("No Fleet listener, host collector or gateway control. Review private permissions and pending delivery.")
		}
		fmt.Println("approval", v.digest)
		return nil
	case "run", "start", "restart":
		if len(args) != 2 || args[0] != "--approve" || !hexDigest.MatchString(args[1]) {
			return errApproval
		}
		if action == "run" {
			return s.run(args[1])
		}
		v, err := s.scope()
		if err != nil {
			return err
		}
		if args[1] != v.digest {
			return errApproval
		}
		if action == "restart" {
			if !s.busy() {
				return errors.New("site is stopped, review and start it explicitly")
			}
			if err := s.stop(); err != nil {
				return err
			}
		}
		if s.busy() {
			return errOffline
		}
		return s.start(v.digest)
	default:
		return usage
	}
}

// Delegate SQLite snapshots and verification to the same CLI as the service.
// Restore is allowed only into an unused database under a fresh profile.
func (s site) snapshot(action, path string) error {
	if _, err := s.kitDigest(); err != nil {
		return err
	}
	lock, err := privatefs.TryLock(s.file(managerLock))
	if err != nil {
		return errOffline
	}
	defer lock.Close()
	p, err := s.readProfile()
	if err != nil {
		return err
	}
	if p.LocalAgent != 0 || !missing(s.file(receiverDir)) || !missing(s.file(restorePending)) {
		return errors.New("a local receiver requires backup-site and restore-site for paired evidence and authority")
	}
	if action == "restore" {
		if filepath.Base(path) == snapshotDB && !missing(filepath.Join(filepath.Dir(path), snapshotName)) {
			return errPair
		}
		v, err := s.configured(p)
		if err != nil {
			return err
		}
		if v.check != nil {
			return errRestoreCheck
		}
	}
	if err := s.snapshotDatabase(action, path, lock); err != nil {
		return err
	}
	fmt.Println("Private evidence snapshot complete. Keep policy, credentials and authorized exports separate.")
	return nil
}

func (s site) snapshotDatabase(action, path string, locks ...*os.File) error {
	invalid := errors.New("select a private absolute .db path and leave the destination unused")
	parent := filepath.Dir(path)
	resolved, err := filepath.EvalSymlinks(parent)
	if err != nil || !filepath.IsAbs(path) || filepath.Clean(path) != path || parent != resolved ||
		filepath.Ext(path) != ".db" || privatefs.CheckDir(parent) != nil || s.checkDatabase() != nil {
		return invalid
	}
	if action == "backup" {
		if privatefs.CheckDatabaseFile(s.file(database)) != nil {
			return invalid
		}
	} else if privatefs.CheckDatabaseFile(path) != nil {
		return invalid
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.panel(), action, "-db", database, "-file", path)
	cmd.Dir = s.Root
	cmd.ExtraFiles = locks
	if cmd.Run() != nil {
		return errors.New("snapshot failed, check ownership, free space and that the destination is new")
	}
	return nil
}
