//go:build darwin || linux || windows

package readers

import (
	"errors"
	"os"
)

var ErrSourceType = errors.New("source must be a local regular file with a single link and stable identity")

type sourceID struct {
	device, inode, high uint64
}

// LocalSource is a read-only operator-selected export. It can be shared
// with its producer. Private queue and credential files use privatefs.
type LocalSource struct {
	*os.File
	id      sourceID
	initial os.FileInfo
}

// OpenLocalSource refuses links and special files before reading any bytes.
func OpenLocalSource(path string) (*LocalSource, error) {
	f, err := openSource(path)
	if err != nil {
		return nil, err
	}
	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Size() < 0 {
		f.Close()
		return nil, errors.Join(ErrSourceType, err)
	}
	id, err := sourceIdentity(f, stat)
	if err != nil {
		f.Close()
		if errors.Is(err, ErrSourceType) {
			return nil, err
		}
		return nil, errors.Join(ErrSourceType, err)
	}
	return &LocalSource{File: f, id: id, initial: stat}, nil
}

// InitialSize returns the file length when the selected handle was checked.
func (f *LocalSource) InitialSize() int64 { return f.initial.Size() }

// Verify allows concurrent appends but rejects replacement and truncation
// below the consumed offset. Reopen without following a newly inserted link.
func (f *LocalSource) Verify(through int64) error {
	final, err := f.Stat()
	if err != nil || !os.SameFile(f.initial, final) || final.Size() < through {
		return errors.Join(ErrTailReset, err)
	}
	current, err := OpenLocalSource(f.Name())
	if err != nil {
		return errors.Join(ErrTailReset, err)
	}
	defer current.Close()
	if current.id != f.id || current.InitialSize() < through {
		return ErrTailReset
	}
	return nil
}
