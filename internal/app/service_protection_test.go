package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	gw "bluesoc/internal/servicegateway"
)

// This stub checks the panel's control protocol and failure states. It
// deliberately cannot stand in for the real Nginx acceptance exercise.
type serviceControlFixture struct {
	mu                          sync.Mutex
	state                       gw.State
	queries, applies, rollbacks int
	dropApply, offline          bool
}

func (g *serviceControlFixture) command(c gw.Command) (gw.State, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.offline {
		return gw.State{}, false
	}
	at := time.Now().UTC()
	switch c.Action {
	case "status":
		g.queries++
	case "apply":
		if c.Request.ExpectedVersion != g.state.Version || c.Request.DurationSeconds != gw.DefaultSeconds || g.state.Mode != gw.Observe || c.Request.OperationID == "" {
			return gw.State{}, false
		}
		g.applies++
		g.state = gw.State{Mode: gw.Active, Version: hash("active-" + c.Request.OperationID), OperationID: c.Request.OperationID,
			Verified: true, StartedAt: at, ExpiresAt: at.Add(time.Duration(c.Request.DurationSeconds) * time.Second), LastVerifiedAt: at,
			Controls: gw.Controls{Login: 429, Decision: "REJECTED", Orders: 200, Second: 200, SecondVersion: hash("second")}}
		if g.dropApply {
			return gw.State{}, false
		}
	case "rollback":
		if c.Request.OperationID == "" || c.Request.OperationID != g.state.OperationID || g.state.Mode != gw.Active {
			return gw.State{}, false
		}
		g.rollbacks++
		g.state.Mode = gw.Observe
		g.state.Version = hash("ended-" + c.Request.OperationID)
		g.state.EndedAt = at
		g.state.LastVerifiedAt = at
		g.state.EndReason = "manual"
		g.state.Controls.Login = 200
		g.state.Controls.Decision = "REJECTED_DRY_RUN"
	default:
		return gw.State{}, false
	}
	return g.state, true
}

func (g *serviceControlFixture) change(edit func(*serviceControlFixture)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	edit(g)
}

func (g *serviceControlFixture) counts() (int, int, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.queries, g.applies, g.rollbacks
}

func controlFixture(t *testing.T) (*serviceTest, *serviceControlFixture, serviceIncident) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("lab executor requires a Unix socket with private file permissions")
	}
	f := liveFixture(t, "nginx", "app")
	// A release rehearsal nests TMPDIR inside a private extraction tree.
	// Some Unix systems have only 104 bytes including the trailing NUL
	// for a socket path. Keep the database in the caller's TMPDIR and
	// match the lab's short, private directory for the socket if needed.
	base := os.TempDir()
	if !filepath.IsAbs(base) || len(filepath.Join(base, "bsc-4294967295", gw.Socket)) >= 104 {
		var err error
		if base, err = filepath.EvalSymlinks("/tmp"); err != nil {
			t.Fatal(err)
		}
	}
	dir, err := os.MkdirTemp(base, "bsc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, gw.Socket)
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(socket, 0600); err != nil {
		listener.Close()
		t.Fatal(err)
	}
	g := &serviceControlFixture{state: gw.State{Mode: gw.Observe, Version: hash("original"), Verified: true, LastVerifiedAt: time.Now().UTC()}}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			_ = c.SetDeadline(time.Now().Add(2 * time.Second))
			var command gw.Command
			if json.NewDecoder(c).Decode(&command) == nil {
				if s, ok := g.command(command); ok {
					_ = json.NewEncoder(c).Encode(gw.Reply{State: s})
				}
			}
			c.Close()
		}
	}()
	t.Cleanup(func() { listener.Close(); <-finished })
	f.s.services.Lab.Socket = socket
	return f, g, f.incidentTraining()
}

const shopProtection = "services/shop/protection"

func (f *serviceTest) proposeProtection(id string) actionProposal {
	f.t.Helper()
	var response serviceProtection
	f.call(serviceTestSpace, shopProtection+"?case="+id, nil, 200, &response)
	if !response.Available || !response.Policy.Verified || !response.CanPropose {
		f.t.Fatal("proposal not available", response)
	}
	f.call(serviceTestSpace, shopProtection+"/propose", obj{"case_id": id, "policy_version": response.Policy.Version}, 200, &response)
	if response.Proposal == nil || response.Proposal.Status != "pending" || !response.CanApprove || !response.CanCancel ||
		response.Proposal.Proposer != "local" || response.Proposal.Duration != 600 {
		f.t.Fatal(response)
	}
	return *response.Proposal
}

func confirmService(p actionProposal) obj {
	return obj{"id": p.ID, "revision": p.Revision, "confirm": true}
}

func TestProtectionLostReplyAndIdempotentDecision(t *testing.T) {
	if runtime.GOOS != "windows" {
		longDir := filepath.Join(t.TempDir(), strings.Repeat("archive-", 13))
		if err := os.Mkdir(longDir, 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("TMPDIR", longDir)
	}
	f, g, c := controlFixture(t)
	const w = serviceTestSpace
	p := f.proposeProtection(c.ID)
	var got serviceProtection
	f.call(w, shopProtection+"/propose", obj{"case_id": c.ID, "policy_version": p.PolicyVersion}, 200, &got)
	if got.Proposal.Operation != p.Operation || got.Proposal.Revision != p.Revision {
		t.Fatal("retry replaced pending proposal")
	}
	g.change(func(g *serviceControlFixture) { g.dropApply = true })
	for range 2 {
		f.call(w, shopProtection+"/approve", confirmService(p), 200, &got)
		if got.Proposal.Status != "active" || got.Proposal.Approver != "local" || !got.CanRollback || !confirmedActive(got.Policy, p) {
			t.Fatal(got)
		}
	}
	g.change(func(g *serviceControlFixture) { g.offline = true })
	f.call(w, shopProtection, nil, 200, &got)
	if got.Proposal.Status != "unconfirmed" || got.CanRollback || got.Policy.Verified {
		t.Fatal("claimed active while disconnected")
	}
	f.call(w, shopProtection+"/rollback", confirmService(p), 409, nil)
	g.change(func(g *serviceControlFixture) { g.offline = false })
	for range 2 {
		f.call(w, shopProtection+"/rollback", confirmService(p), 200, &got)
		if !confirmedEnd(got.Policy, p) || got.Proposal.Status != "rolled_back" || got.CanRollback || got.Proposal.EndReason != "manual" {
			t.Fatal(got)
		}
	}
	f.call(w, shopProtection+"/approve", confirmService(p), 200, &got)
	if got.Proposal.Status != "rolled_back" {
		t.Fatal("repeated approval reopened action")
	}
	if _, a, b := g.counts(); a != 1 || b != 1 {
		t.Fatal("duplicate command", a, b)
	}
	counts := map[string]int{}
	for _, r := range got.History {
		counts[r.Action]++
	}
	if counts["approved"] != 1 || counts["rollback_requested"] != 1 || counts["rolled_back"] != 1 || counts["unconfirmed"] < 1 {
		t.Fatal(counts)
	}
}

func TestProtectionExplicitConfirmationAndScopes(t *testing.T) {
	f, g, c := controlFixture(t)
	const w = serviceTestSpace
	p := f.proposeProtection(c.ID)
	q, _, _ := g.counts()
	for _, bad := range []obj{
		{}, {"id": p.ID, "revision": p.Revision}, {"id": p.ID, "revision": p.Revision, "confirm": false},
		{"id": p.ID, "revision": p.Revision, "confirm": true, "duration_seconds": 1},
		{"id": p.ID, "revision": p.Revision, "confirm": true, "route": "/api/orders"},
		{"id": p.ID, "revision": p.Revision, "confirm": true, "service": "second"},
	} {
		f.call(w, shopProtection+"/approve", bad, 400, nil)
	}
	f.call(w, shopProtection+"/approve", obj{"id": p.ID, "revision": hash("other"), "confirm": true}, 409, nil)
	f.call(w, shopProtection+"/approve", obj{"id": uid(), "revision": p.Revision, "confirm": true}, 404, nil)
	f.call(w, shopProtection+"?case="+c.ID+"&case="+c.ID, nil, 400, nil)
	f.call(w, shopProtection+"/apply", confirmService(p), 404, nil)
	f.call(w, shopProtection+"/propose", obj{"case_id": c.ID, "policy_version": p.PolicyVersion, "profile": "other"}, 400, nil)
	second := shopDefinition()
	second.ID, second.Domain = "second", "second.test"
	f.call(w, "services", second, 200, nil)
	f.setup("svc-other")
	for _, path := range []struct{ space, route string }{{w, "services/second/protection"}, {"svc-other", shopProtection}} {
		var response serviceProtection
		f.call(path.space, path.route, nil, 200, &response)
		if response.Available || response.Proposal != nil || response.Policy.Mode != "unavailable" {
			t.Fatal("wrong service binding")
		}
		f.call(path.space, path.route+"/observe", obj{}, 403, nil)
		f.call(path.space, path.route+"/approve", confirmService(p), 404, nil)
		f.call(path.space, path.route+"?case="+c.ID, nil, 404, nil)
	}
	if n, a, b := g.counts(); n != q || a+b != 0 {
		t.Fatal("unauthorized gateway request", q, n, a, b)
	}
	for range 2 {
		f.call(w, shopProtection+"/cancel", confirmService(p), 200, nil)
	}
	f.call(w, shopProtection+"/approve", confirmService(p), 409, nil)
	if _, a, b := g.counts(); a+b != 0 {
		t.Fatal("cancelled proposal changed the gateway")
	}
}

func TestProtectionStaleEvidencePolicyOrSource(t *testing.T) {
	for _, why := range []string{"evidence", "policy", "profile", "paused", "expiry"} {
		t.Run(why, func(t *testing.T) {
			f, g, c := controlFixture(t)
			const w = serviceTestSpace
			p := f.proposeProtection(c.ID)
			switch why {
			case "evidence":
				res := inferenceRequest(t.Context(), f.h, w, http.MethodPatch, "cases/"+c.ID, "", obj{"version": c.Case.Version, "note": "Further review"})
				if res.Code != 200 {
					t.Fatal(res.Code)
				}
			case "policy":
				g.change(func(g *serviceControlFixture) { g.state.Version = hash("changed") })
			case "profile":
				f.s.services.Lab.Seconds = 45
			case "paused":
				f.call(w, "services/shop/sources/app/pause", obj{}, 200, nil)
			case "expiry":
				err := f.s.transaction(t.Context(), func(tx *sql.Tx) error {
					record, err := readAction(tx, w, "shop", c.ID, p.ID)
					if err != nil {
						return err
					}
					record.Proposal.Expires = serviceStamp(time.Now().Add(-time.Minute))
					record.Proposal.Revision = record.seal(w)
					p = record.Proposal
					_, err = tx.Exec("UPDATE service_actions SET plan=? WHERE w=? AND id=?", encode(record), w, p.ID)
					return err
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			f.call(w, shopProtection+"/approve", confirmService(p), 409, nil)
			var result serviceProtection
			f.call(w, shopProtection, nil, 200, &result)
			if result.Proposal == nil || result.Proposal.Status != "stale" && result.Proposal.Status != "expired" || result.CanApprove {
				t.Fatal(result)
			}
			if _, a, b := g.counts(); a+b != 0 {
				t.Fatal("stale proposal dispatched")
			}
		})
	}
}

func TestProtectionAdministrativeConflictIsNeverOverwritten(t *testing.T) {
	f, g, c := controlFixture(t)
	p := f.proposeProtection(c.ID)
	f.call(serviceTestSpace, shopProtection+"/approve", confirmService(p), 200, nil)
	g.change(func(g *serviceControlFixture) {
		g.state.Mode, g.state.Verified, g.state.Reason = gw.Conflict, false, "file_changed"
	})
	f.call(serviceTestSpace, shopProtection+"/rollback", confirmService(p), 409, nil)
	var response serviceProtection
	f.call(serviceTestSpace, shopProtection, nil, 200, &response)
	if response.Proposal.Status != "conflict" || response.CanRollback || response.CanApprove {
		t.Fatal(response)
	}
	if _, a, b := g.counts(); a != 1 || b != 0 {
		t.Fatal(a, b)
	}
}

func TestProtectionBindingIsNotPortable(t *testing.T) {
	f, g, c := controlFixture(t)
	p := f.proposeProtection(c.ID)
	res, err := f.s.DB.Exec("UPDATE service_actions SET plan=json_set(plan,'$.proposal.duration_seconds',1) WHERE id=?", p.ID)
	if err != nil || res == nil {
		t.Fatal(err)
	}
	f.call(serviceTestSpace, shopProtection+"/approve", confirmService(p), 400, nil)
	if _, a, b := g.counts(); a+b != 0 {
		t.Fatal("changed authorization parameters reached gateway")
	}
	if _, err = f.s.checkReview(context.Background(), serviceTestSpace, &actionRecord{Proposal: p, Binding: strings.Repeat("0", 64)}, "local", nil); err == nil {
		t.Fatal("different binding")
	}
}
