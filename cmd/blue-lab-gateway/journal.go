//go:build unix

package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"bluesoc/internal/privatefs"
	gw "bluesoc/internal/servicegateway"
)

const (
	configName    = "nginx.conf"
	journalName   = "policy.json"
	absent        = "absent"
	maxOperations = 4096
)

var (
	errElapsed   = errors.New("lease elapsed during validation")
	validID      = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,96}$`)
	validVersion = regexp.MustCompile(`^[a-f0-9]{64}$`)
	errJournal   = errors.New("private gateway state could not be reconciled")
)

// The only mutable policy file is fully rendered by the executor. An intent
// records both its previous and desired digest before the file changes. A
// different digest belongs to a later editor and must never be overwritten.
type journal struct {
	State       gw.State   `json:"state"`
	Request     gw.Request `json:"request"`
	Digest      string     `json:"digest"`
	PendingFrom string     `json:"pending_from,omitempty"`
	Used        []string   `json:"used"`
}

func (j journal) valid(p ports) bool {
	s := j.State
	if !validVersion.MatchString(s.Version) || j.Digest != digest(p.config(s)) || len(j.Used) > maxOperations {
		return false
	}
	if s.OperationID == "" {
		return s.Mode == gw.Observe && len(j.Used) == 0 && j.Request == (gw.Request{})
	}
	if !validID.MatchString(s.OperationID) || s.OperationID != j.Request.OperationID ||
		!slices.Contains(j.Used, s.OperationID) || !validVersion.MatchString(j.Request.ExpectedVersion) ||
		j.Request.DurationSeconds < 1 || j.Request.DurationSeconds > gw.DefaultSeconds ||
		s.StartedAt.IsZero() || s.ExpiresAt.Sub(s.StartedAt) != time.Duration(j.Request.DurationSeconds)*time.Second {
		return false
	}
	switch s.Mode {
	case gw.Active:
		return s.EndReason == "" && s.EndedAt.IsZero()
	case gw.Observe:
		return s.EndReason == "manual" || s.EndReason == "expired"
	}
	return false
}

func (e *engine) currentDigest() (string, error) {
	data, err := privatefs.ReadFile(filepath.Join(e.dir, configName), 64<<10)
	if os.IsNotExist(err) {
		return absent, nil
	}
	if err != nil {
		return "", gw.ErrConflict
	}
	return digest(data), nil
}

func (e *engine) ownsConfig() bool {
	actual, err := e.currentDigest()
	return err == nil && actual == e.j.Digest
}

func (e *engine) save(next journal) error {
	data, err := json.Marshal(next)
	if err != nil {
		return errJournal
	}
	if err := privatefs.WriteFile(filepath.Join(e.dir, journalName), data); err != nil {
		return errJournal
	}
	e.j = next
	return nil
}

func (e *engine) reconcile() error {
	actual, err := e.currentDigest()
	if err != nil {
		return err
	}
	if actual != e.j.Digest {
		if e.j.PendingFrom == "" || e.j.PendingFrom != actual {
			return gw.ErrConflict
		}
		if err := privatefs.WriteFile(filepath.Join(e.dir, configName), e.ports.config(e.j.State)); err != nil {
			return errJournal
		}
	}
	if e.j.PendingFrom != "" {
		committed := e.j
		committed.PendingFrom = ""
		return e.save(committed)
	}
	return nil
}

func (e *engine) install(next journal) error {
	next.State.Version = digest([]byte(rand.Text()))
	next.State.Verified = false
	next.State.Controls = gw.Controls{}
	next.State.LastVerifiedAt = time.Time{}
	next.PendingFrom = e.j.Digest
	data := e.ports.config(next.State)
	next.Digest = digest(data)
	if !next.valid(e.ports) {
		return errJournal
	}
	if err := e.proc.check(data); err != nil {
		return err
	}
	if e.elapsed(next.State) {
		return errElapsed
	}
	// Repeat the comparison after nginx -t and before committing the intent.
	if actual, err := e.currentDigest(); err != nil || actual != next.PendingFrom {
		return gw.ErrConflict
	}
	if err := e.save(next); err != nil {
		return err
	}
	return e.reconcile()
}

func (e *engine) open() error {
	// A new process starts nginx directly with the desired revision. It
	// cannot prove what the former process had loaded from a saved receipt.
	e.review = restoreReview{next: e.now().Add(time.Second)}
	data, err := privatefs.ReadFile(filepath.Join(e.dir, journalName), 1<<20)
	if os.IsNotExist(err) {
		e.j.Digest = absent
		return e.install(journal{State: gw.State{Mode: gw.Observe}})
	}
	if err != nil || json.Unmarshal(data, &e.j) != nil || !e.j.valid(e.ports) {
		return errJournal
	}
	if err := e.reconcile(); err != nil {
		return err
	}
	// Reconstruct only the remaining UTC duration, never a fresh lease.
	e.deadline = time.Time{}
	if e.j.State.Mode == gw.Active {
		now := e.now()
		e.deadline = now.Add(e.j.State.ExpiresAt.Sub(now))
	}
	// Never bring an expired active revision online after a restart.
	if e.due() {
		return e.install(e.ending("expired"))
	}
	e.j.State.Verified = false
	if err := e.proc.check(e.ports.config(e.j.State)); err != nil {
		return err
	}
	return e.readyToStart()
}

// Socket setup separates validation from spawning the worker. Check again
// at the process boundary, before asking nginx to open the policy file.
func (e *engine) readyToStart() error {
	if !e.ownsConfig() {
		return gw.ErrConflict
	}
	if e.due() {
		return e.install(e.ending("expired"))
	}
	return nil
}

func (e *engine) ending(reason string) journal {
	next := e.j
	next.State.Mode = gw.Observe
	next.State.EndReason = reason
	return next
}
