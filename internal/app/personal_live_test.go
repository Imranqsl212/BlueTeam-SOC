package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bluesoc/internal/providers/adapters"
	"bluesoc/internal/providers/router"
)

const (
	personalCase  = "same-local-case"
	personalRoute = "desk"
	personalSpace = "local-cedar"
	simFirst      = "simulator:cedar"
	simSecond     = "simulator:fir"
)

// Keep the scheduling, outage, cancellation and accounting checks in the
// offline suite. Only the opt-in test forwards B to the private launcher.
func TestPersonalWorkspaceSimulator(t *testing.T) {
	runPersonalWorkspaces(t, false)
}

func TestPersonalWorkspaceOllama(t *testing.T) {
	if os.Getenv("BLUE_SOC_PERSONAL_OLLAMA") != "1" {
		t.Skip("set BLUE_SOC_PERSONAL_OLLAMA=1 with the private cloud-disabled Ollama launcher running")
	}
	client, err := adapters.New(adapters.Config{Kind: "ollama", BaseURL: adapters.CLIOrigin})
	if err != nil {
		t.Fatal(err)
	}
	models, err := client.Models(t.Context())
	if err != nil || !slices.ContainsFunc(models, func(m adapters.Model) bool { return m.ID == adapters.CLIModel }) {
		t.Fatal("the approved local Qwen model is not available on the isolated launcher")
	}
	runPersonalWorkspaces(t, true)
}

// The gate owns its disposable listener, never the service behind it. We
// synchronize on arrival at the provider instead of relying on model latency.
type personalGate struct {
	server             *httptest.Server
	spec               providerSpec
	arrived            chan personalArrival
	release, cancelled chan struct{}
	calls              atomic.Int32
}

type personalArrival struct {
	model     string
	linkedDNS bool
}

func newPersonalGate(t *testing.T, live bool, models ...string) *personalGate {
	t.Helper()
	g := &personalGate{
		spec:    providerSpec{ID: personalRoute, Kind: "ollama", Models: models, Key: hash(uid())},
		arrived: make(chan personalArrival, 1), release: make(chan struct{}, 1), cancelled: make(chan struct{}, 1),
	}
	g.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := g.calls.Add(1)
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
		var request struct {
			Model   string
			Stream  bool
			Prompt  string
			Format  struct{ Type string }
			Options struct {
				Limit int `json:"num_predict"`
			}
		}
		if err != nil || r.Method != "POST" || r.URL.RequestURI() != "/api/generate" ||
			r.Header.Get("Authorization") != "Bearer "+g.spec.Key || json.Unmarshal(body, &request) != nil ||
			!slices.Contains(models, request.Model) || request.Stream || request.Options.Limit != 96 ||
			request.Format.Type != "object" {
			t.Error("expected a bounded local assessment of the linked synthetic observations")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for _, private := range []string{personalCase, Demo, otherAnalysisSpace, personalSpace, g.spec.Key, "PRIVATE_", "e06", "LAB-01", "LedgerExport", "summary.csv", "reports.example.invalid"} {
			if bytes.Contains(body, []byte(private)) {
				t.Error("private case or account data reached a provider")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		}
		linkedDNS := strings.HasSuffix(request.Prompt, `["file_create","dns_query"] ->`)
		if !linkedDNS && (live || !strings.HasSuffix(request.Prompt, `["file_create"] ->`)) {
			t.Error("unexpected classification input at the provider boundary")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case g.arrived <- personalArrival{request.Model, linkedDNS}:
		default:
			t.Error("unexpected overlapping dispatch on one personal provider")
			w.WriteHeader(http.StatusConflict)
			return
		}
		var answer []byte
		if live {
			// Forward only this authenticated, single synthetic assessment,
			// with fresh headers, a fixed URL and no inherited proxy or redirect.
			if n != 1 || request.Model != adapters.CLIModel {
				t.Error("unexpected extra request to the private model")
				w.WriteHeader(http.StatusForbidden)
				return
			}
			req, err := http.NewRequestWithContext(r.Context(), "POST", adapters.CLIOrigin+"/api/generate", bytes.NewReader(body))
			if err != nil {
				t.Error("invalid fixed launcher URL")
				w.WriteHeader(502)
				return
			}
			req.Header.Set("Content-Type", "application/json")
			client := http.Client{Timeout: 28 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, DisableCompression: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			resp, err := client.Do(req)
			if err != nil {
				t.Error("private Qwen request failed")
				w.WriteHeader(502)
				return
			}
			defer resp.Body.Close()
			answer, err = io.ReadAll(io.LimitReader(resp.Body, 65537))
			if err != nil || resp.StatusCode != 200 || len(answer) > 65536 {
				t.Errorf("invalid local Qwen response, HTTP %d", resp.StatusCode)
				w.WriteHeader(502)
				return
			}
		} else {
			classification := `{"pattern":"both","check":"network"}`
			if !linkedDNS {
				classification = `{"pattern":"file","check":"file"}`
			}
			answer = []byte(encode(obj{"model": request.Model, "response": classification,
				"done": true, "done_reason": "stop", "prompt_eval_count": 20, "eval_count": 5}))
		}
		select {
		case <-g.release:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(answer)
		case <-r.Context().Done():
			select {
			case g.cancelled <- struct{}{}:
			default:
				t.Error("unexpected extra cancellation")
			}
		case <-t.Context().Done():
		case <-time.After(15 * time.Second):
			t.Error("the concurrent workspace requests did not progress")
		}
	}))
	g.spec.Base = g.server.URL
	t.Cleanup(g.server.Close)
	return g
}

func personalQuestion(marker string, routes ...choice) obj {
	return obj{"case": personalCase, "question": "Does e06 prove a transfer? PRIVATE_" + marker, "routes": routes}
}

// Run the application endpoint with the same authentication, authorization,
// store and request cancellation as the interactive API.
func (g *personalGate) start(t *testing.T, ctx context.Context, a *analysisAPI, actor, w, marker string, selected choice) func(int) conversation {
	t.Helper()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- inferenceRequest(ctx, a.handler, w, "POST", "analyst/run", a.tokens[actor], personalQuestion(marker, selected))
	}()
	select {
	case event := <-g.arrived:
		// The cancelled request is dispatched after withdrawing the DNS
		// observation. The earlier completion must not restore this fact.
		if event.model != selected.Model || event.linkedDNS != (marker != "cancelled") {
			t.Fatal("wrong model or obsolete observations reached the provider")
		}
	case rec := <-done:
		t.Fatalf("investigation returned HTTP %d before dispatch", rec.Code)
	case <-time.After(5 * time.Second):
		t.Fatal("investigation did not reach the provider")
	}
	return func(want int) conversation {
		t.Helper()
		if want != http.StatusRequestTimeout {
			g.release <- struct{}{}
		}
		var item conversation
		select {
		case rec := <-done:
			if rec.Code != want || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("investigation returned %d, want %d with no-store", rec.Code, want)
			}
			if want != 200 {
				if strings.Contains(rec.Body.String(), "findings") || strings.Contains(rec.Body.String(), "PRIVATE_") {
					t.Fatal("failed request disclosed case content")
				}
				return item
			}
			if json.Unmarshal(rec.Body.Bytes(), &item) != nil || item.Case != personalCase || item.Question != personalQuestion(marker)["question"] ||
				!item.Report.Verified || !item.Report.Abstained || item.Report.ModelAssessment != "both" || item.Report.Model != selected.Model ||
				item.Report.Provider != "ollama" || item.Report.Usage.RouteID != selected.ID || !item.Report.Usage.UsageKnown ||
				item.Report.Usage.InputTokens < 1 || item.Report.Usage.OutputTokens < 1 || item.Report.Usage.OutputTokens > 96 {
				t.Fatal("missing evidence check, route, transfer limitation or measured usage")
			}
		case <-time.After(32 * time.Second):
			t.Fatal("investigation did not complete")
		}
		return item
	}
}

type personalProfileView struct {
	Profiles []struct {
		ID     string
		Models []string
	}
	Personal bool
	Tokens   adapters.Usage
	Budget   router.BudgetSnapshot
	Defaults modelDefaults
}

func personalView(a *analysisAPI, actor, w string) personalProfileView {
	a.t.Helper()
	var view personalProfileView
	a.call(actor, w, "providers", nil, 200, &view)
	return view
}

func runPersonalWorkspaces(t *testing.T, live bool) {
	const (
		aSpace = Demo
		bSpace = otherAnalysisSpace
		cSpace = personalSpace
		// Three measured simulator classifications, one metered trial
		// and a full reservation for the deliberately interrupted request.
		cLimit = 3*5 + 5 + 96
	)
	a := newAnalysisAPI(t, cSpace)
	// Generated case IDs are normally workspace-specific. Give the three
	// copies the same ID in this disposable database to exercise real key
	// collisions in addition to the same source event IDs.
	if _, err := a.store.DB.Exec("UPDATE incidents SET id=?,data=json_set(data,'$.id',?)", personalCase, personalCase); err != nil {
		t.Fatal(err)
	}
	initial := a.incident(aSpace)
	for _, w := range []string{aSpace, bSpace, cSpace} {
		c := a.incident(w)
		if c.ID != personalCase || c.Workspace != w || !slices.Equal(c.EventIDs, initial.EventIDs) || !slices.Contains(c.EventIDs, "e06") {
			t.Fatal("the workspace copies do not share the same local case and evidence IDs")
		}
	}
	b := newPersonalGate(t, live, adapters.CLIModel)
	c := newPersonalGate(t, false, simFirst, simSecond)
	// The separately labeled external route is also just a loopback
	// protocol simulator. Only the fixed synthetic comparison may use it.
	metered := newOllamaLab(t, "metered-simulator", true)
	configs := []providerConfig{
		{Workspace: aSpace, Disabled: true},
		{Workspace: bSpace, Actor: "jade", LocalOnly: true, Tokens: 192, Providers: []providerSpec{b.spec}},
		{Workspace: cSpace, Actor: "ops", Tokens: cLimit, Budget: 5, Providers: []providerSpec{c.spec, metered.spec}},
	}
	file := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(file, []byte(encode(obj{"profiles": configs})), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.store.EnableProviders(t.Context(), file); err != nil {
		t.Fatal(err)
	}
	qwen := choice{personalRoute, adapters.CLIModel}
	first, second := choice{personalRoute, simFirst}, choice{personalRoute, simSecond}
	paid := choice{metered.spec.ID, labModel}
	pick := func(actor, w string, route choice) choice {
		t.Helper()
		a.call(actor, w, "providers/defaults", obj{"routes": []choice{route}}, 200, nil)
		view := personalView(a, actor, w)
		if !view.Personal || !slices.Equal(view.Defaults.Routes, []choice{route}) {
			t.Fatal("personal model selection did not round-trip")
		}
		return view.Defaults.Routes[0]
	}
	a.call("teal", aSpace, "analyst/run", personalQuestion("A", qwen), 400, nil)
	a.call("jade", bSpace, "analyst/run", personalQuestion("B", first), 400, nil)
	a.call("ops", cSpace, "analyst/run", personalQuestion("C", qwen), 400, nil)
	a.call("ops", cSpace, "analyst/run", personalQuestion("C", paid), 403, nil)
	a.call("ops", cSpace, "providers/compare", obj{"choices": []choice{paid}}, 403, nil)
	bChoice := pick("jade", bSpace, qwen)
	cChoice := pick("ops", cSpace, first)
	if b.calls.Load()+c.calls.Load()+metered.runs.Load() != 0 {
		t.Fatal("denied or saved choices dispatched a model")
	}

	// Hold both personal routes at the provider. A must finish while B and C
	// have work in flight. Switching C's default cannot retarget that work.
	bDone := b.start(t, t.Context(), a, "jade", bSpace, "B", bChoice)
	cDone := c.start(t, t.Context(), a, "ops", cSpace, "C1", cChoice)
	aFirst := a.ask("teal", personalCase, "Who launched e03? PRIVATE_A")
	cChoice = pick("ops", cSpace, second)
	if busy := a.call("ops", cSpace, "analyst/run", personalQuestion("contender", cChoice), 400, nil); !strings.Contains(busy, "model already in use") {
		t.Fatal("a concurrent request bypassed the personal model slot")
	}
	for _, view := range []personalProfileView{personalView(a, "jade", bSpace), personalView(a, "ops", cSpace)} {
		if view.Tokens.OutputReserved != 96 || view.Tokens.OutputDebited != 0 || view.Budget.Committed != 0 {
			t.Fatal("concurrent reservations were not isolated")
		}
	}
	cFirst := cDone(200)
	bFirst := bDone(200)
	usage := bFirst.Report.Usage
	b.server.Close() // Only cut B's test link. Never stop or reconfigure Ollama.
	msg := a.call("jade", bSpace, "analyst/run", personalQuestion("unreachable", qwen), 400, nil)
	if !strings.Contains(msg, adapters.ErrUnavailable.Error()) || strings.Contains(msg, b.spec.Base) || metered.runs.Load() != 0 {
		t.Fatal("an outage needs a local explanation without external fallback or private diagnostics")
	}
	aLast := a.ask("teal", personalCase, "Tell me more")
	var bLast conversation
	a.call("jade", bSpace, "analyst/run", obj{"case": personalCase, "question": "Tell me more"}, 200, &bLast)
	if aLast.Report.Intent != "parent" || bLast.Report.Intent != "limits" || bLast.Report.Provider != "deterministic-local" || !bLast.Report.Verified {
		t.Fatal("offline follow-ups lost their own investigation context")
	}
	cLast := c.start(t, t.Context(), a, "ops", cSpace, "C2", cChoice)(200)
	for _, status := range []string{"verified", "blocked"} {
		var trials []adapters.Trial
		a.call("ops", cSpace, "providers/compare", obj{"choices": []choice{paid}, "approve_external_synthetic": true}, 200, &trials)
		if len(trials) != 1 || trials[0].Status != status {
			t.Fatal("simulated monetary cap failed")
		}
	}
	// Withdraw an observation while C is waiting. The stale completion
	// consumed measured tokens, but cannot become a published case turn.
	staleDone := c.start(t, t.Context(), a, "ops", cSpace, "withdrawn", cChoice)
	if _, err := a.store.DB.Exec(`UPDATE incidents SET version=version+1,
		data=json_set(json_remove(data,'$.event_ids[#-1]'),'$.version',version+1)
		WHERE w=? AND id=?`, cSpace, personalCase); err != nil {
		t.Fatal(err)
	}
	staleDone(409)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cancelDone := c.start(t, ctx, a, "ops", cSpace, "cancelled", cChoice)
	cancel()
	cancelDone(408)
	select {
	case <-c.cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("cancellation did not reach the loopback simulator")
	}
	if msg := a.call("ops", cSpace, "analyst/run", personalQuestion("exhausted", first), 400, nil); !strings.Contains(msg, router.ErrBudgetExceeded.Error()) {
		t.Fatal("the simulator output cap did not block the next request")
	}
	if b.calls.Load() != 1 || c.calls.Load() != 4 || metered.runs.Load() != 1 {
		t.Fatal("an unexpected model request was dispatched")
	}

	bView, cView := personalView(a, "jade", bSpace), personalView(a, "ops", cSpace)
	if !slices.Equal(bView.Defaults.Routes, []choice{qwen}) || !slices.Equal(cView.Defaults.Routes, []choice{second}) ||
		bView.Tokens != (adapters.Usage{OutputLimit: 192, InputTokens: uint64(usage.InputTokens), OutputTokens: uint64(usage.OutputTokens), OutputDebited: uint64(usage.OutputTokens) + 96, Unmeasured: 1}) ||
		bView.Budget != (router.BudgetSnapshot{}) ||
		cView.Tokens != (adapters.Usage{OutputLimit: cLimit, InputTokens: 81, OutputTokens: 20, OutputDebited: cLimit, Unmeasured: 1}) ||
		cView.Budget != (router.BudgetSnapshot{Cap: 5, Committed: 5}) {
		t.Fatalf("incorrect accounting, B %+v / %+v, C %+v / %+v", bView.Tokens, bView.Budget, cView.Tokens, cView.Budget)
	}
	for _, scope := range []struct {
		w, owner string
		history  []conversation
	}{
		{aSpace, "teal", []conversation{aLast, aFirst}},
		{bSpace, "jade", []conversation{bLast, bFirst}},
		{cSpace, "ops", []conversation{cLast, cFirst}},
	} {
		for _, actor := range []string{"teal", "jade", "ops"} {
			history := a.journal(actor, scope.w, personalCase).History
			if actor == scope.owner {
				if encode(history) != encode(scope.history) {
					t.Fatal("missing or unauthorized turn in personal history")
				}
			} else if len(history) > 0 {
				t.Fatal("history crossed an account or workspace")
			}
			if actor != scope.owner || scope.w == aSpace {
				view := personalView(a, actor, scope.w)
				if view.Personal || len(view.Profiles)+len(view.Defaults.Routes) > 0 || view.Tokens != (adapters.Usage{}) || view.Budget != (router.BudgetSnapshot{}) {
					t.Fatal("personal settings or costs visible outside their owner")
				}
			}
		}
		var count int
		if err := a.store.DB.QueryRow("SELECT count(*) FROM audit WHERE w=? AND action='analyst/run'", scope.w).Scan(&count); err != nil || count != 2 {
			t.Fatal("failed or stale investigation counted as a committed turn")
		}
	}
	t.Logf("A deterministic only, B live=%t model=%s input=%d output=%d elapsed_ms=%d plus 96 unmeasured on isolated outage, C simulator switched models, 116/116 output debited and 5/5 simulated microUSD, stale=409 cancelled=408, two committed turns per workspace", live, qwen.Model, usage.InputTokens, usage.OutputTokens, usage.ElapsedMS)
}
