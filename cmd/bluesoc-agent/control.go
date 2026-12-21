package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"bluesoc/internal/fleet"
	"bluesoc/internal/privatefs"
)

const spoolLimit = 8 << 20 // Previous enrollments have no local override.

var (
	errQueueLimit = errors.New("use -queue-mib once at enrollment with an integer from 1 to 64")
	errPaused     = errors.New("device paused locally. Use resume -state DIR and explicitly restart run to collect again")
)

func parseQueueLimit(v string) (int, error) {
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 64 || strconv.Itoa(n) != v {
		return 0, errQueueLimit
	}
	return n << 20, nil
}

// Keep local controls separate from credentials so reading the queue requires
// neither a private key nor a connection to the receiver.
func readQueueLimit(dir string) (int, error) {
	b, err := privatefs.ReadFile(filepath.Join(dir, "queue-mib"), 4)
	if os.IsNotExist(err) {
		return spoolLimit, nil
	}
	if err == nil && len(b) > 1 && b[len(b)-1] == '\n' {
		if n, err := parseQueueLimit(string(b[:len(b)-1])); err == nil {
			return n, nil
		}
	}
	return 0, errors.New("invalid private queue limit. Preserve state and restore the original queue-mib file")
}

// Reserve the setting before exchanging a one-use grant. A failed exchange
// may be retried with the same option, without overwriting existing files.
func saveQueueLimit(dir string, limit int) error {
	path := filepath.Join(dir, "queue-mib")
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		if n, err := readQueueLimit(dir); err != nil || n != limit {
			return errors.New("existing queue limit differs. Retry with the same -queue-mib or choose a fresh directory")
		}
		return nil
	}
	return privatefs.WriteFile(path, []byte(strconv.Itoa(limit>>20)+"\n"))
}

func paused(dir string) (bool, error) {
	b, err := privatefs.ReadFile(filepath.Join(dir, "collection-state"), 16)
	if os.IsNotExist(err) || err == nil && string(b) == "ready\n" {
		return false, nil
	}
	if err == nil && string(b) == "paused\n" {
		return true, nil
	}
	return true, errors.New("cannot verify the private pause setting. Stop the agent and check collection-state")
}

func allowActivity(dir string) error {
	pause, err := paused(dir)
	if err != nil {
		return err
	}
	if pause {
		return errPaused
	}
	return nil
}

// Pause is persistent and local. It cancels a foreground run, including a
// blocked delivery. A successful pause confirms that both writers are idle.
// Resume only clears the gate. It never reuses a PID or launches a process.
func setPaused(ctx context.Context, dir string, pause bool) error {
	if privatefs.CheckDir(dir) != nil || privatefs.CheckFile(filepath.Join(dir, "identity.json")) != nil {
		return errors.New("choose the private state directory of an enrolled device")
	}
	control, err := privatefs.TryLock(filepath.Join(dir, "control.lock"))
	if err != nil {
		return errors.New("another local control operation is in progress or state is inaccessible")
	}
	defer control.Close()
	agent := filepath.Join(dir, "agent.lock")
	collector := filepath.Join(dir, "collector", "collector.lock")
	path := filepath.Join(dir, "collection-state")
	if pause {
		if _, err := paused(dir); err != nil {
			return err
		}
		if err := privatefs.WriteFile(path, []byte("paused\n")); err != nil {
			return errors.New("cannot save pause request. Stop the foreground agent with Ctrl+C")
		}
		timeout, stop := context.WithTimeout(ctx, 8*time.Second)
		defer stop()
		for privatefs.WriterBusy(agent) || privatefs.WriterBusy(collector) {
			select {
			case <-timeout.Done():
				return errors.New("pause request saved but stop is unconfirmed. Use Ctrl+C and retry pause")
			case <-time.After(100 * time.Millisecond):
			}
		}
		fmt.Println("Agent paused. Pending records remain local. Resume does not start collection.")
		return nil
	}
	lock, err := privatefs.TryLock(agent)
	if err != nil {
		return errors.New("agent still active or inaccessible. Stop it before resuming")
	}
	defer lock.Close()
	if privatefs.WriterBusy(collector) {
		return errors.New("collector still active or inaccessible. Stop it before resuming")
	}
	if p, err := paused(dir); err != nil {
		return err
	} else if p {
		if err := privatefs.WriteFile(path, []byte("ready\n")); err != nil {
			return errors.New("cannot clear pause request. Verify the private directory and retry")
		}
	}
	fmt.Println("Ready. No program started. Recheck the scope with run -dry-run before starting collection.")
	return nil
}

func watchPause(ctx context.Context, dir string, cancel context.CancelCauseFunc) {
	poll := time.NewTicker(250 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
			if err := allowActivity(dir); err != nil {
				cancel(err)
				return
			}
		}
	}
}

// Use only fixed recovery advice. Never print a token, origin or grant path.
func advice(err error) error {
	switch {
	case errors.Is(err, fleet.ErrDenied):
		return fmt.Errorf("%w. Request a new grant in Fleet and confirm it belongs to this installation", err)
	case errors.Is(err, fleet.ErrRevoked):
		return fmt.Errorf("%w. Keep the existing queue. Contact the Fleet administrator before re-enrolling", err)
	case errors.Is(err, fleet.ErrUnavailable):
		return fmt.Errorf("%w. Wake the receiver host, check private DNS and the TLS listener port, then retry", err)
	case errors.Is(err, fleet.ErrExpired):
		return fmt.Errorf("%w. Confirm device and receiver clocks and contact the Fleet administrator", err)
	case errors.Is(err, fleet.ErrInvalid):
		return fmt.Errorf("%w. Check the receiver certificate name and the original CA. Do not bypass TLS checks", err)
	default:
		return err
	}
}
