package teamapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bluesoc/internal/app"
	"bluesoc/internal/providers/adapters"
	"bluesoc/internal/providers/router"
)

const (
	streamPath    = "providers/stream"
	firstFragment = `{"transfer_`
	lastFragment  = `established":false}`
)

// Each local fake stops between fragments until the test observes a flushed
// counter at the public HTTP boundary. No sleeps or upstream timing assumptions.
type personalTrial struct {
	actor, id, model string
	url              string
	release          chan struct{}
	dispatches       atomic.Int32
}

func newPersonalTrial(t *testing.T, actor, id string) *personalTrial {
	t.Helper()
	p := &personalTrial{actor: actor, id: id, model: id + "-model", release: make(chan struct{})}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model, Prompt string
			Stream        bool
		}
		if p.dispatches.Add(1) != 1 || r.Method != "POST" || r.URL.Path != "/api/generate" ||
			json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != p.model || !req.Stream ||
			!strings.Contains(req.Prompt, "synthetic case") || strings.Contains(req.Prompt, "e06") {
			t.Error("unexpected inference request or retry")
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		enc := json.NewEncoder(w)
		if enc.Encode(object{"model": p.model, "response": firstFragment, "done": false}) != nil {
			return
		}
		w.(http.Flusher).Flush()
		select {
		case <-p.release:
		case <-r.Context().Done():
			return
		case <-time.After(10 * time.Second):
			t.Error("trial did not reach the release barrier")
			return
		}
		// A disconnected client can close the response at either write.
		_ = enc.Encode(object{"model": p.model, "response": lastFragment, "done": false})
		_ = enc.Encode(object{"model": p.model, "response": "", "done": true, "done_reason": "stop", "prompt_eval_count": 25, "eval_count": 8})
	}))
	t.Cleanup(server.Close)
	p.url = server.URL
	return p
}

func (p *personalTrial) profile() object {
	return object{"workspace": demo, "actor": p.actor, "output_tokens": 48,
		"providers": []object{{"id": p.id, "kind": "ollama", "base_url": p.url, "models": []string{p.model}}}}
}

func (p *personalTrial) input() object {
	return object{"choice": object{"id": p.id, "model": p.model}}
}

func (p *personalTrial) checkUsage(t *testing.T, a api, want adapters.Usage) {
	t.Helper()
	var info struct {
		Personal bool
		Profiles []struct {
			ID     string
			Models []string
		}
		Tokens adapters.Usage
		Budget router.BudgetSnapshot
	}
	raw := a.call(t, p.actor, demo, "GET", "providers", nil, 200)
	check(t, json.Unmarshal(raw, &info))
	if !info.Personal || len(info.Profiles) != 1 || info.Profiles[0].ID != p.id ||
		!slices.Equal(info.Profiles[0].Models, []string{p.model}) || bytes.Contains(raw, []byte("127.0.0.1")) ||
		info.Tokens != want || info.Budget != (router.BudgetSnapshot{}) {
		t.Fatalf("unexpected profile, costs or token ledger for %s: %+v", p.actor, info.Tokens)
	}
}

// The handler owns the recorder until done is closed. Flush transfers an
// immutable copy of just the first frame to the controller.
type trialReply struct {
	*httptest.ResponseRecorder
	first  chan string
	done   chan struct{}
	cancel context.CancelFunc
}

func (r *trialReply) Flush() {
	r.ResponseRecorder.Flush()
	if r.first != nil {
		r.first <- r.Body.String()
		r.first = nil
	}
}
func (p *personalTrial) begin(t *testing.T, a api) *trialReply {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	body, err := json.Marshal(p.input())
	check(t, err)
	req := httptest.NewRequestWithContext(ctx, "POST", "http://127.0.0.1/api/v1/"+streamPath, bytes.NewReader(body))
	req.Header.Set("Origin", "http://127.0.0.1")
	req.Header.Set("X-Workspace", demo)
	req.Header.Set("Authorization", "Bearer "+digest(p.actor))
	req.Header.Set("Content-Type", "application/json")
	first := make(chan string, 1)
	reply := &trialReply{httptest.NewRecorder(), first, make(chan struct{}), cancel}
	go func() { defer close(reply.done); a.handler.ServeHTTP(reply, req) }()
	t.Cleanup(func() { cancel(); reply.wait(t) })
	select {
	case got := <-first:
		if got != p.progress(t, 1, len(firstFragment)) {
			t.Fatal("unexpected content in initial stream frame")
		}
	case <-reply.done:
		t.Fatalf("stream returned HTTP %d before the release barrier", reply.Code)
	case <-time.After(5 * time.Second):
		t.Fatal("missing initial stream flush")
	}
	return reply
}

func (p *personalTrial) progress(t *testing.T, n, size int) string {
	t.Helper()
	data, err := json.Marshal(object{"progress": adapters.TrialProgress{RouteID: p.id, Model: p.model, Chunks: n, Bytes: size}})
	check(t, err)
	return string(data) + "\n"
}
func (r *trialReply) wait(t *testing.T) {
	t.Helper()
	select {
	case <-r.done:
	case <-time.After(5 * time.Second):
		t.Fatal("stream did not terminate")
	}
}
func (p *personalTrial) verifyReply(t *testing.T, r *trialReply, completed bool) {
	t.Helper()
	r.wait(t)
	if r.Code != 200 || r.Header().Get("Content-Type") != "application/x-ndjson" {
		t.Fatal("invalid stream response")
	}
	raw := r.Body.String()
	initial := p.progress(t, 1, len(firstFragment))
	if !completed {
		if raw != initial {
			t.Fatal("stream emitted text, status or progress after cancellation or revocation")
		}
		return
	}
	prefix := initial + p.progress(t, 2, len(firstFragment+lastFragment))
	var result struct{ Trial adapters.Trial }
	if !strings.HasPrefix(raw, prefix) || strings.Contains(raw, "transfer_") || strings.Contains(raw, "established") ||
		strings.Count(raw, "\n") != 3 || json.Unmarshal([]byte(strings.TrimPrefix(raw, prefix)), &result) != nil ||
		!result.Trial.Verified || result.Trial.Status != "verified" || result.Trial.Model != p.model || result.Trial.RouteID != p.id {
		t.Fatal("unaffected participant did not receive exactly two counters and one verified trial")
	}
}

func TestTeamPersonalProviderStreamRevocation(t *testing.T) {
	main, other := pools(t)
	s := node(t, filepath.Join(t.TempDir(), "snapshot.db"), seed(t))
	p := policy(t, "")
	check(t, s.EnableTeam(t.Context(), main, p))
	adminNode := node(t, filepath.Join(t.TempDir(), "admin.db"), seed(t))
	check(t, adminNode.EnableTeam(t.Context(), other, p))
	admin := api{p.Wrap(adminNode.Handler("127.0.0.1", nil))}
	exercisePersonalStreams(t, s, api{p.Wrap(s.Handler("127.0.0.1", nil))}, &admin)
}

// The same barriers and accounting remain executable without PostgreSQL.
// This exercises request cancellation only. Revocation requires the Team test.
func TestLitePersonalProviderStreamCancellation(t *testing.T) {
	s := node(t, filepath.Join(t.TempDir(), "snapshot.db"), seed(t))
	exercisePersonalStreams(t, s, api{policy(t, "").Wrap(s.Handler("127.0.0.1", nil))}, nil)
}

func exercisePersonalStreams(t *testing.T, s *app.Store, a api, admin *api) {
	t.Helper()
	left := newPersonalTrial(t, "revoked", "amber")
	right := newPersonalTrial(t, "editor", "teal")
	data, err := json.Marshal(object{"local_only": true, "profiles": []object{left.profile(), right.profile()}})
	check(t, err)
	path := filepath.Join(t.TempDir(), "profiles.json")
	check(t, os.WriteFile(path, data, 0600))
	check(t, s.EnableProviders(t.Context(), path))
	for _, p := range []*personalTrial{left, right} {
		p.checkUsage(t, a, adapters.Usage{OutputLimit: 48})
		a.call(t, p.actor, demo, "GET", "events?id=e06", nil, 200)
	}
	a.call(t, left.actor, demo, "POST", streamPath, right.input(), 400)
	a.call(t, right.actor, demo, "POST", streamPath, left.input(), 400)
	a.call(t, left.actor, demo, "POST", streamPath, object{"choice": left.input()["choice"], "approve_external_synthetic": true}, 403)

	paused := left.begin(t, a)
	unaffected := right.begin(t, a)
	reserved := adapters.Usage{OutputLimit: 48, OutputReserved: 48}
	left.checkUsage(t, a, reserved)
	right.checkUsage(t, a, reserved)
	a.call(t, left.actor, demo, "POST", streamPath, left.input(), 400)
	if admin != nil {
		before := grantMembers(t, *admin, demo)[left.actor]
		revoked := commitGrant(t, *admin, demo, grantChange(before, "revoked", "synthetic shift ended"))
		close(left.release)
		left.verifyReply(t, paused, false)
		a.call(t, left.actor, demo, "GET", "providers", nil, 403)
		a.call(t, left.actor, demo, "POST", streamPath, left.input(), 403)
		a.call(t, left.actor, demo, "GET", "events?id=e06", nil, 403)
		a.call(t, left.actor, demo, "GET", "events/detail?id=e06", nil, 403)
		a.call(t, right.actor, demo, "GET", "events?id=e06", nil, 200)
		// Restore only after the original request has fully terminated.
		commitGrant(t, *admin, demo, grantChange(revoked, "analyst", "synthetic shift restored"))
	} else {
		paused.cancel()
		left.verifyReply(t, paused, false)
	}
	left.checkUsage(t, a, adapters.Usage{OutputLimit: 48, OutputDebited: 48, Unmeasured: 1})
	right.checkUsage(t, a, reserved)
	close(right.release)
	right.verifyReply(t, unaffected, true)
	right.checkUsage(t, a, adapters.Usage{OutputLimit: 48, OutputDebited: 8, InputTokens: 25, OutputTokens: 8})
	for _, p := range []*personalTrial{left, right} {
		a.call(t, p.actor, demo, "POST", streamPath, p.input(), 400)
		if p.dispatches.Load() != 1 {
			t.Fatal("blocked or repeated request reached a provider")
		}
	}
	var total, successful int
	check(t, s.DB.QueryRowContext(t.Context(), "SELECT count(*),count(CASE WHEN actor=? THEN 1 END) FROM audit WHERE w=? AND action='providers/stream'", right.actor, demo).Scan(&total, &successful))
	if total != 1 || successful != 1 {
		t.Fatal("audit did not isolate the completed stream")
	}
}
