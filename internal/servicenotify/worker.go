package servicenotify

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	leaseDuration = 10 * time.Second
	requestLimit  = 2 * time.Second
	maxAttempts   = 12
	pollInterval  = 250 * time.Millisecond
)

const availabilityRule = "availability_failed"
const fileRule = "file_review"

// Summaries are selected by rule ID. Event text is never interpolated.
var summaries = map[string]string{
	availabilityRule:     "Two consecutive local application checks did not confirm readiness. Public availability is unknown.",
	fileRule:             "A monitored file needs review. Check the release and file access with the service owner.",
	"auth_denials":       "Application records confirm refused sign-ins on this route. Review the related traffic. The cause remains unknown.",
	"admin_change":       "An application record describes administrative access or a role change. Check the approved changes.",
	"api_errors":         "The service recorded an availability or latency change. Check deployment and gateway evidence.",
	"service_stopped":    "The service reported a stop. Check maintenance and current availability.",
	"visibility_lost":    "Telemetry is incomplete. Check the source and the last successful read.",
	"unexpected_process": "A process needs review. Check the service owner and deployment history.",
	"cloud_change":       "The audit source recorded a request to change a resource. Its outcome is unknown. Check the approval and resulting state.",
	"container_restarts": "The container source recorded repeated restarts. Check the deployment and service health.",
}

func summaryFor(rule, kind string) string {
	if kind != "recovery" {
		return summaries[rule]
	}
	if rule == fileRule {
		return "A later file observation matched the approved digest. Review the case before closure."
	}
	if rule == availabilityRule {
		return "The local application confirmed readiness again. Public availability is unknown."
	}
	return "The observed condition has cleared. Review the case before closure."
}

// receipt contains no recipient address, tokens, URLs or action links.
type receipt struct {
	Version    int    `json:"version"`
	DeliveryID string `json:"delivery_id"`
	Workspace  string `json:"workspace"`
	Service    string `json:"service"`
	Receiver   string `json:"receiver"`
	Kind       string `json:"kind"`
	CaseID     string `json:"case_id"`
	Rule       string `json:"rule"`
	Route      string `json:"route"`
	Severity   string `json:"severity"`
	CreatedAt  string `json:"created_at"`
	Summary    string `json:"summary"`
}

type job struct {
	receipt
	target        Target
	lease         string
	attempts      int
	baseAttempts  int
	exhausted     bool
	priorAccepted bool
}

type worker struct {
	db           *sql.DB
	targets      map[string]Target
	bindings     []string
	selection    string
	afterBinding string
	transport    http.RoundTripper
	clock        func() time.Time
}

const attemptBase = `coalesce((SELECT base_attempts FROM service_notify_retries m
        WHERE m.w=o.w AND m.sid=o.sid AND m.id=o.id),0)`

const enabled = `(o.kind='test' OR EXISTS(
    SELECT 1 FROM service_notify_routes AS r
      WHERE r.w=o.w AND r.sid=o.sid AND r.receiver=o.receiver AND r.binding=o.binding AND r.enabled=1))`

func newWorker(db *sql.DB, targets []Target) *worker {
	d := &worker{db: db, clock: time.Now, targets: map[string]Target{},
		transport: &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 8192}}
	for _, t := range targets {
		d.targets[t.binding()] = t
		d.bindings = append(d.bindings, t.binding())
	}
	// Placeholders are derived from the bounded target count. The binding
	// includes workspace, service, receiver, protocol and local port.
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(targets)), ",")
	d.selection = `SELECT o.w,o.sid,o.receiver,o.binding,o.id,o.kind,o.case_id,o.rule,o.route,o.severity,
        o.created_ns,o.attempts,` + attemptBase + `,coalesce(link.proof,''),EXISTS(
            SELECT 1 FROM service_notify_outbox AS prior WHERE prior.w=o.w AND prior.sid=o.sid
             AND prior.receiver=o.receiver AND prior.binding=o.binding AND prior.case_id=o.case_id
             AND prior.rule=o.rule AND prior.route=o.route AND prior.kind='incident'
             AND prior.status='accepted' AND prior.accepted_ns>0 AND prior.seq<o.seq)
        FROM service_notify_outbox AS o
        LEFT JOIN service_notify_recovery link ON link.w=o.w AND link.sid=o.sid AND link.id=o.id
        WHERE o.status IN ('queued','sending','retrying') AND o.next_ns<=? AND o.binding IN (` + placeholders + `)
          AND ` + enabled + `
          AND NOT EXISTS(
            SELECT 1 FROM service_notify_outbox AS prior WHERE prior.w=o.w AND prior.sid=o.sid
             AND prior.receiver=o.receiver AND prior.binding=o.binding AND prior.case_id=o.case_id
             AND prior.status IN ('queued','sending','retrying') AND prior.seq<o.seq)
        ORDER BY o.binding,o.next_ns,o.seq LIMIT 1`
	return d
}

// Run processes committed messages even when no browser is connected.
// Cancellation leaves any uncertain POST leased until the next worker can
// retry the same idempotency key. An empty configuration starts no poller.
func Run(ctx context.Context, db *sql.DB, targets []Target) error {
	if err := validate(targets); err != nil {
		return err
	}
	if len(targets) == 0 {
		return nil
	}
	d := newWorker(db, targets)
	var sweep time.Time
	for ctx.Err() == nil {
		now := d.clock()
		if !now.Before(sweep) {
			seen := map[[2]string]bool{}
			for _, t := range targets {
				key := [2]string{t.Workspace, t.Service}
				if seen[key] {
					continue
				}
				seen[key] = true
				if err := prune(ctx, db, t.Workspace, t.Service, now); err != nil {
					if ctx.Err() != nil {
						return nil
					}
					return err
				}
			}
			sweep = now.Add(time.Hour)
		}
		sent, err := d.step(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		if !sent {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(pollInterval):
			}
		}
	}
	return nil
}

// The initial SELECT does not take a writer lock on an idle database.
// Acquire the chosen row with a single conditional UPDATE. No connection is
// retained while waiting on a recipient.
func (d *worker) claim(ctx context.Context) (*job, error) {
	now := d.clock()
	var j job
	var binding, proof string
	var created int64
	// A slow receiver gets one turn per round. Seek the next eligible
	// binding in index order and wrap once. Within a binding the earliest
	// due row wins, still gated by any earlier delivery for the same case.
	args := make([]any, 1+len(d.bindings))
	args[0] = now.UnixNano()
	read := func() error {
		// Select only bindings still ahead of the cursor. A separate SQL
		// range condition can visit every earlier ready row. Leave those
		// IN parameters NULL until the one permitted wrap.
		for i, id := range d.bindings {
			if id > d.afterBinding {
				args[1+i] = id
			}
		}
		return d.db.QueryRowContext(ctx, d.selection, args...).Scan(
			&j.Workspace, &j.Service, &j.Receiver, &binding, &j.DeliveryID, &j.Kind, &j.CaseID, &j.Rule, &j.Route,
			&j.Severity, &created, &j.attempts, &j.baseAttempts, &proof, &j.priorAccepted)
	}
	err := read()
	if errors.Is(err, sql.ErrNoRows) && d.afterBinding != "" {
		d.afterBinding = ""
		err = read()
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t, ok := d.targets[binding]
	if !ok || t.Workspace != j.Workspace || t.Service != j.Service || t.ID != j.Receiver {
		return nil, ErrConflict
	}
	if proof != "" {
		if j.Kind != "recovery" || proof != recoveryDigest(j.receipt, binding) {
			return nil, ErrConflict
		}
		j.priorAccepted = true
	}
	j.target = t
	j.Version = 1
	j.CreatedAt = stamp(created)
	j.lease = rand.Text()
	// An expired lease at the limit needs a terminal outcome but no extra POST.
	increment := 1
	if j.attempts-j.baseAttempts >= maxAttempts {
		increment = 0
		j.exhausted = true
	}
	result, err := d.db.ExecContext(ctx, `UPDATE service_notify_outbox AS o SET
        status='sending',attempts=attempts+?,lease=?,next_ns=?,reason=''
        WHERE w=? AND sid=? AND receiver=? AND binding=? AND id=? AND attempts=? AND next_ns<=?
          AND status IN ('queued','sending','retrying') AND `+attemptBase+`=? AND `+enabled,
		increment, j.lease, now.Add(leaseDuration).UnixNano(), j.Workspace, j.Service, j.Receiver, binding,
		j.DeliveryID, j.attempts, now.UnixNano(), j.baseAttempts)
	if err != nil {
		return nil, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return nil, err
	}
	if len(d.bindings) > 1 {
		d.afterBinding = binding
	}
	j.attempts += increment
	return &j, nil
}

func (d *worker) step(ctx context.Context) (bool, error) {
	j, err := d.claim(ctx)
	if j == nil || err != nil {
		return false, err
	}
	// A manual cycle can sit behind a paused route or a backoff. Recheck the
	// local episode before each attempt so an intervening recovery, correction
	// or newer episode cannot replay an obsolete alert.
	reason, retry := "stale_case", false
	current := true
	if j.baseAttempts > 0 {
		current, err = currentEpisode(ctx, d.db, j.Workspace, j.Service, j.DeliveryID, j.target.binding(), d.clock())
		if err != nil {
			return false, err
		}
	}
	if current {
		reason, retry = d.post(ctx, j)
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	now := d.clock()
	status := "accepted"
	accepted, next := now.UnixNano(), int64(0)
	if reason != "" {
		status = "failed"
		accepted = 0
		if retry && j.attempts-j.baseAttempts < maxAttempts {
			status = "retrying"
			pause := min(time.Second<<min(j.attempts-j.baseAttempts-1, 6), time.Minute)
			next = now.Add(pause).UnixNano()
		}
	}
	// Complete this lease and update its bounded retention dependencies
	// atomically. No SQL transaction was held over the HTTP call.
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE service_notify_outbox SET status=?,reason=?,accepted_ns=?,next_ns=?,lease=''
        WHERE w=? AND sid=? AND id=? AND status='sending' AND lease=?`,
		status, reason, accepted, next, j.Workspace, j.Service, j.DeliveryID, j.lease)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil || n != 1 {
		return true, err
	}
	if status != "retrying" {
		if j.Kind == "recovery" {
			if _, err = tx.ExecContext(ctx, `DELETE FROM service_notify_recovery WHERE w=? AND sid=? AND id=?`,
				j.Workspace, j.Service, j.DeliveryID); err != nil {
				return false, err
			}
		}
		if err = pruneTx(ctx, tx, j.Workspace, j.Service, now); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

// RoundTrip never follows redirects. The transport has no environment proxy.
// No response body, redirect destination or network error enters the journal.
func (d *worker) post(ctx context.Context, j *job) (reason string, retry bool) {
	if !hexID.MatchString(j.DeliveryID) || j.exhausted || j.attempts-j.baseAttempts > maxAttempts {
		return "delivery_unconfirmed", false
	}
	if j.Kind == "test" {
		if j.CaseID != "" || j.Rule != "" || j.Route != "" || j.Severity != "low" {
			return "invalid_message", false
		}
		j.Summary = testSummary
	} else {
		m := Message{Key: j.DeliveryID, CaseID: j.CaseID, Kind: j.Kind, Rule: j.Rule, Route: j.Route, Severity: j.Severity}
		if !m.valid() {
			return "invalid_message", false
		}
		if j.Kind == "recovery" && !j.priorAccepted {
			return "incident_not_accepted", false
		}
		j.Summary = summaryFor(j.Rule, j.Kind)
	}
	data, err := json.Marshal(j.receipt)
	if err != nil {
		return "invalid_message", false
	}
	ctx, cancel := context.WithTimeout(ctx, requestLimit)
	defer cancel()
	url := "http://127.0.0.1:" + strconv.Itoa(j.target.Port) + "/notify"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return "invalid_receiver", false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", j.DeliveryID)
	response, err := d.transport.RoundTrip(req)
	if err != nil {
		return "receiver_unavailable", true
	}
	response.Body.Close()
	switch {
	case response.StatusCode >= 200 && response.StatusCode < 300:
		return "", false
	case response.StatusCode == http.StatusInsufficientStorage:
		return "receiver_storage_unavailable", true
	case response.StatusCode == 408 || response.StatusCode == 429 || response.StatusCode >= 500:
		return "receiver_busy", true
	default:
		return "receiver_rejected", false
	}
}
