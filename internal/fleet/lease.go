package fleet

import (
	"errors"
	"os"
	"path/filepath"

	"bluesoc/internal/privatefs"
)

const receiverLock = "receiver.lock"

var ErrRegistryBusy = errors.New("fleet registry is busy: stop all receivers using this directory and wait for any fleet-export to finish")

// ReceiverLease guards the lifetime of a listening service. Multiple services
// may share one registry. Each still takes registry.lock for its transactions.
// Never remove a lock file on release: a competing process may already have
// opened the same inode. The OS releases the lock on close or process exit.
type ReceiverLease struct {
	dir  string
	file *os.File
}

// AcquireReceiver must precede opening or migrating the registry. Use Dir for
// the manager, then Close after the last TLS and management handlers return.
func AcquireReceiver(dir string) (*ReceiverLease, error) {
	path, err := registryDirectory(dir, true)
	if err != nil {
		return nil, err
	}
	file, err := lockReceiver(path, false)
	if err != nil {
		return nil, err
	}
	return &ReceiverLease{dir: path, file: file}, nil
}

func (l *ReceiverLease) Dir() string  { return l.dir }
func (l *ReceiverLease) Close() error { return l.file.Close() }

// Validate the original directory before resolving ancestor aliases. In
// particular, a symlink in place of the private registry must stay invalid.
func registryDirectory(dir string, create bool) (string, error) {
	if dir == "" {
		return "", ErrInvalid
	}
	path, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if create {
		err = privatefs.MkdirAll(path)
	} else {
		err = privatefs.CheckDir(path)
	}
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(path)
}

// Lock order: lifetime, registry transaction, individual device/enrollment.
// An offline export and a starting receiver must each fail fast if the other
// arrived first. No check-then-acquire probes or upgrades.
func lockReceiver(dir string, exclusive bool) (*os.File, error) {
	take := privatefs.TryLockShared
	if exclusive {
		take = privatefs.TryLock
	}
	file, err := take(filepath.Join(dir, receiverLock))
	if errors.Is(err, privatefs.ErrLockBusy) {
		return nil, ErrRegistryBusy
	}
	return file, err
}
