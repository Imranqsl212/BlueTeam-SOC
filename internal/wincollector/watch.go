package wincollector

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"bluesoc/internal/privatefs"
	"bluesoc/internal/readers"
)

const (
	maxWatchedFiles = 8
	maxWatchedBytes = 2 << 20
	// A fast process poll cannot trigger repeated full reads of all files.
	minFileInterval = 30 * time.Second
)

var errWatch = errors.New("advanced accepts up to eight distinct absolute local regular files of at most 2 MiB outside device state and credential storage")

type fileSample struct {
	bytes, modified int64
	digest          string
}

type watchTarget struct {
	path, resolved string
	previous       fileSample
	unavailable    bool
}

type fileWatch struct {
	targets []watchTarget
	next    time.Time
}

func validSelections(c config) bool {
	state, err := filepath.Abs(c.state)
	if err != nil || len(c.watched) > maxWatchedFiles {
		return false
	}
	for i, path := range c.watched {
		if !filepath.IsAbs(path) || filepath.Clean(path) != filepath.FromSlash(path) ||
			len(path) > 4096 || !utf8.ValidString(path) || strings.IndexFunc(path, unicode.IsControl) >= 0 ||
			privatefs.RestrictedSource(filepath.Dir(state), path) {
			return false
		}
		for _, other := range c.watched[:i] {
			if strings.EqualFold(filepath.FromSlash(path), filepath.FromSlash(other)) {
				return false
			}
		}
	}
	return true
}

func prepareFiles(c config) (fileWatch, error) {
	var w fileWatch
	if len(c.watched) == 0 {
		return w, nil
	}
	if c.profile != "advanced" || c.pid == 0 || !validSelections(c) {
		return w, errWatch
	}
	state, err := os.Open(c.state)
	if err != nil {
		return w, errWatch
	}
	resolvedState, err := finalName(state)
	state.Close()
	if err != nil {
		return w, errWatch
	}
	// Validate the entire selection before asking the host for a process or
	// hashing anything. Keep only the explicit name and its resolved spelling.
	for _, path := range c.watched {
		f, err := readers.OpenLocalSource(path)
		if err != nil {
			return fileWatch{}, errWatch
		}
		resolved, err := finalName(f.File)
		f.Close()
		if err != nil || f.InitialSize() > maxWatchedBytes || privatefs.RestrictedSource(filepath.Dir(resolvedState), resolved) {
			return fileWatch{}, errWatch
		}
		for _, prior := range w.targets {
			if strings.EqualFold(prior.resolved, resolved) {
				return fileWatch{}, errWatch
			}
		}
		w.targets = append(w.targets, watchTarget{path: path, resolved: resolved})
	}
	return w, nil
}

func (target watchTarget) sample() (fileSample, error) {
	f, err := readers.OpenLocalSource(target.path)
	if err != nil {
		return fileSample{}, errWatch
	}
	defer f.Close()
	name, err := finalName(f.File)
	if err != nil || name != target.resolved {
		return fileSample{}, errWatch
	}
	return hashStableFile(f)
}

func hashStableFile(f *readers.LocalSource) (fileSample, error) {
	size := f.InitialSize()
	before, err := f.Stat()
	if err != nil || size > maxWatchedBytes || before.Size() != size {
		return fileSample{}, errWatch
	}
	modified := before.ModTime().UnixMilli()
	if modified < 0 || modified > 253402300799999 {
		return fileSample{}, errWatch
	}
	h := sha256.New()
	// CopyN caps the read even when the producer appends during hashing.
	if _, err := io.CopyN(h, f, size); err != nil || f.Verify(size) != nil {
		return fileSample{}, errWatch
	}
	after, err := f.Stat()
	if err != nil || after.Size() != size || !before.ModTime().Equal(after.ModTime()) {
		return fileSample{}, errWatch
	}
	return fileSample{bytes: size, modified: modified, digest: hex.EncodeToString(h.Sum(nil))}, nil
}

func (w *fileWatch) poll(ctx context.Context, at time.Time) []record {
	if len(w.targets) == 0 || at.Before(w.next) {
		return nil
	}
	w.next = at.Add(minFileInterval)
	var rows []record
	for i := range w.targets {
		if ctx.Err() != nil {
			break
		}
		target := &w.targets[i]
		s, err := target.sample()
		if err != nil {
			if !target.unavailable {
				rows = append(rows, record{"kind": "file_integrity_error", "path": target.path, "error": "Selected file unavailable or unstable"})
			}
			target.previous = fileSample{}
			target.unavailable = true
			continue
		}
		target.unavailable = false
		if target.previous == s {
			continue
		}
		kind := "file_integrity_change"
		if target.previous.digest == "" {
			kind = "file_integrity_observation"
		}
		rows = append(rows, record{"kind": kind, "path": target.path, "bytes": s.bytes, "modified_unix_ms": s.modified, "sha256": s.digest})
		target.previous = s
	}
	return rows
}
