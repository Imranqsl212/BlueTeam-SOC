package router_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sync"
	"testing"

	"bluesoc/internal/providers/router"
)

func independentLocal(id string, cost router.Cost) router.Route {
	return router.Route{
		ID:           id,
		Kind:         router.RouteLocal,
		Provider:     "local-runtime",
		Region:       "device",
		Capabilities: []router.Capability{router.CapabilityTextOutput},
		Boundary:     router.BoundaryOnDevice,
		Configured:   true,
		Available:    true,
		UnitCost:     cost,
	}
}

func independentExternal(id string, kind router.RouteKind, cost router.Cost) router.Route {
	return router.Route{
		ID:           id,
		Kind:         kind,
		Provider:     "external-provider",
		Region:       "reviewed-region",
		Capabilities: []router.Capability{router.CapabilityTextOutput},
		Boundary:     router.BoundaryExternalProvider,
		Configured:   true,
		Available:    true,
		UnitCost:     cost,
	}
}

func independentRequest(id string, class router.DataClass) router.Requirements {
	return router.Requirements{
		RequestID:    id,
		DataClass:    class,
		Capabilities: []router.Capability{router.CapabilityTextOutput},
		Units:        1,
	}
}

func requireIndependentDecisionError(t *testing.T, err error) *router.DecisionError {
	t.Helper()
	if !errors.Is(err, router.ErrNoEligibleRoute) {
		t.Fatalf("error %v does not wrap ErrNoEligibleRoute", err)
	}
	var decisionError *router.DecisionError
	if !errors.As(err, &decisionError) {
		t.Fatalf("error %T is not a typed DecisionError", err)
	}
	return decisionError
}

func TestIndependentPrivateLocalOnlyDoesNotChooseEgress(t *testing.T) {
	budget := router.NewBudget(1_000)
	engine := &router.Engine{Budget: budget}
	policy := router.Policy{
		Mode:              router.PolicyOfflineLocalOnly,
		RequireKnownCost:  true,
		ApprovedProviders: []string{"external-provider"},
		ApprovedRegions:   []string{"reviewed-region"},
	}
	requirements := independentRequest("private-local-only", router.DataPrivate)

	local := independentLocal("local-unavailable", router.KnownCost(100))
	local.Available = false
	direct := independentExternal("healthy-direct", router.RouteDirect, router.KnownCost(100))
	proxy := independentExternal("nominally-local-proxy", router.RouteLocal, router.KnownCost(100))

	decision, err := engine.Decide(context.Background(), policy, requirements, []router.Route{proxy, direct, local})
	failure := requireIndependentDecisionError(t, err)
	if decision.Route.ID != "" || decision.Reservation != nil {
		t.Fatalf("denied private case returned an egress choice or reservation: %+v", decision)
	}
	want := map[string]struct {
		gate   router.Gate
		reason router.ReasonCode
	}{
		local.ID:  {router.GateAvailability, router.ReasonUnavailable},
		direct.ID: {router.GatePrivacyPermission, router.ReasonPrivacyDenied},
		proxy.ID:  {router.GatePrivacyPermission, router.ReasonPrivacyDenied},
	}
	if len(failure.Failures) != len(want) {
		t.Fatalf("failures=%+v", failure.Failures)
	}
	for _, denied := range failure.Failures {
		expected, ok := want[denied.RouteID]
		if !ok || denied.Gate != expected.gate || denied.Reason != expected.reason || denied.Action == "" {
			t.Fatalf("untyped or unexpected private-case denial: %+v", denied)
		}
	}
	if snapshot := budget.Snapshot(); snapshot.Cap != 1_000 || snapshot.Committed != 0 || snapshot.Reserved != 0 || snapshot.Remaining != 1_000 {
		t.Fatalf("privacy/availability denial changed budget: %+v", snapshot)
	}
}

func TestIndependentLocalKindCannotHideExternalBoundary(t *testing.T) {
	budget := router.NewBudget(50)
	proxy := independentExternal("local-kind-external-boundary", router.RouteLocal, router.KnownCost(10))
	direct := independentExternal("direct-external-boundary", router.RouteDirect, router.KnownCost(10))
	policy := router.Policy{
		Mode:              router.PolicyOfflineLocalOnly,
		ApprovedProviders: []string{"external-provider"},
		ApprovedRegions:   []string{"reviewed-region"},
		RequireKnownCost:  true,
	}

	_, err := (&router.Engine{Budget: budget}).Decide(
		context.Background(), policy, independentRequest("public-local-only", router.DataPublic), []router.Route{proxy, direct},
	)
	failure := requireIndependentDecisionError(t, err)
	if len(failure.Failures) != 2 {
		t.Fatalf("failures=%+v", failure.Failures)
	}
	for _, denied := range failure.Failures {
		if denied.Gate != router.GatePrivacyPermission || denied.Reason != router.ReasonExternalFallbackForbidden || denied.Action == "" {
			t.Fatalf("boundary was bypassed by route kind: %+v", denied)
		}
	}
	if snapshot := budget.Snapshot(); snapshot.Reserved != 0 || snapshot.Remaining != 50 {
		t.Fatalf("forbidden egress touched budget: %+v", snapshot)
	}
}

func TestIndependentExcludedRouteCannotBeReused(t *testing.T) {
	budget := router.NewBudget(20)
	route := independentLocal("revoked-after-failure", router.KnownCost(20))
	requirements := independentRequest("excluded-route", router.DataPrivate)
	requirements.PreferredRouteIDs = []string{route.ID}
	requirements.ExcludedRouteIDs = []string{route.ID}

	decision, err := (&router.Engine{Budget: budget}).Decide(
		context.Background(), router.Policy{Mode: router.PolicyOfflineLocalOnly, RequireKnownCost: true}, requirements, []router.Route{route},
	)
	failure := requireIndependentDecisionError(t, err)
	if decision.Route.ID != "" || decision.Reservation != nil || len(failure.Failures) != 1 {
		t.Fatalf("excluded route produced a decision: decision=%+v failure=%+v", decision, failure)
	}
	denied := failure.Failures[0]
	if denied.RouteID != route.ID || denied.Gate != router.GatePrivacyPermission || denied.Reason != router.ReasonExcluded || denied.Action == "" {
		t.Fatalf("excluded route was not rejected first: %+v", denied)
	}
	if snapshot := budget.Snapshot(); snapshot.Reserved != 0 || snapshot.Remaining != 20 {
		t.Fatalf("excluded route touched budget: %+v", snapshot)
	}
}

func TestIndependentConcurrentDecisionsRespectHardCap(t *testing.T) {
	const (
		cap         = uint64(35)
		unitCost    = uint64(7)
		attempts    = 64
		wantWinners = 5
	)
	budget := router.NewBudget(cap)
	engine := &router.Engine{Budget: budget}
	policy := router.Policy{Mode: router.PolicyOfflineLocalOnly, RequireKnownCost: true}
	route := independentLocal("concurrent-local", router.KnownCost(unitCost))
	type result struct {
		decision router.Decision
		err      error
	}
	start := make(chan struct{})
	results := make(chan result, attempts)
	var workers sync.WaitGroup
	for index := 0; index < attempts; index++ {
		workers.Add(1)
		go func(index int) {
			defer workers.Done()
			<-start
			requirements := independentRequest(fmt.Sprintf("concurrent-%d", index), router.DataPrivate)
			decision, err := engine.Decide(context.Background(), policy, requirements, []router.Route{route})
			results <- result{decision: decision, err: err}
		}(index)
	}
	close(start)
	workers.Wait()
	close(results)

	reservations := make([]*router.Reservation, 0, wantWinners)
	for result := range results {
		if result.err == nil {
			if result.decision.Reservation == nil || result.decision.Reservation.Amount() != unitCost {
				t.Fatalf("winner has no exact reservation: %+v", result.decision)
			}
			reservations = append(reservations, result.decision.Reservation)
			continue
		}
		failure := requireIndependentDecisionError(t, result.err)
		if !failure.Has(router.ReasonBudgetExceeded) || result.decision.Reservation != nil {
			t.Fatalf("concurrent loser bypassed hard cap: decision=%+v failure=%+v", result.decision, failure)
		}
	}
	if len(reservations) != wantWinners {
		t.Fatalf("successful reservations=%d, want %d", len(reservations), wantWinners)
	}
	if snapshot := budget.Snapshot(); snapshot.Cap != cap || snapshot.Reserved != cap || snapshot.Committed != 0 || snapshot.Remaining != 0 {
		t.Fatalf("concurrent hard-cap invariant failed: %+v", snapshot)
	}
	for index, reservation := range reservations {
		var err error
		if index == 0 {
			err = reservation.Commit()
		} else {
			err = reservation.Release()
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if snapshot := budget.Snapshot(); snapshot.Reserved != 0 || snapshot.Committed != unitCost || snapshot.Remaining != cap-unitCost {
		t.Fatalf("reservation settlement broke cap accounting: %+v", snapshot)
	}
}

func TestIndependentTraceIsDeterministic(t *testing.T) {
	routes := []router.Route{
		independentLocal("z-policy-first", router.KnownCost(0)),
		independentLocal("a-user-first", router.KnownCost(0)),
		independentLocal("m-unavailable", router.KnownCost(0)),
		independentExternal("x-forbidden", router.RouteDirect, router.KnownCost(0)),
	}
	routes[2].Available = false
	policy := router.Policy{Mode: router.PolicyOfflineLocalOnly, RouteOrder: []string{"z-policy-first", "a-user-first"}}
	requirements := independentRequest("deterministic-trace", router.DataPublic)
	requirements.PreferredRouteIDs = []string{"a-user-first"}

	first, err := (&router.Engine{}).Decide(context.Background(), policy, requirements, routes)
	if err != nil || first.Route.ID != "z-policy-first" || first.Reservation != nil {
		t.Fatalf("first decision=%+v err=%v", first, err)
	}
	reversed := append([]router.Route(nil), routes...)
	for left, right := 0, len(reversed)-1; left < right; left, right = left+1, right-1 {
		reversed[left], reversed[right] = reversed[right], reversed[left]
	}
	second, err := (&router.Engine{}).Decide(context.Background(), policy, requirements, reversed)
	if err != nil || second.Route.ID != first.Route.ID || !reflect.DeepEqual(second.Trace, first.Trace) {
		t.Fatalf("input order changed the decision or trace:\nfirst=%+v\nsecond=%+v\nerr=%v", first, second, err)
	}

	gateOrder := map[router.Gate]int{
		router.GatePrivacyPermission: 0,
		router.GateCapability:        1,
		router.GateProviderRegion:    2,
		router.GateBudget:            3,
		router.GateAvailability:      4,
		router.GatePreference:        5,
	}
	lastRoute, lastGate := "", -1
	for _, step := range first.Trace {
		if step.RouteID != lastRoute {
			if lastRoute != "" && step.RouteID < lastRoute {
				t.Fatalf("trace route order is not deterministic: %+v", first.Trace)
			}
			lastRoute, lastGate = step.RouteID, -1
		}
		position, known := gateOrder[step.Gate]
		if !known || position <= lastGate {
			t.Fatalf("trace gate order regressed at %+v", step)
		}
		if !step.Allowed && step.Action == "" {
			t.Fatalf("trace denial is not actionable: %+v", step)
		}
		lastGate = position
	}
}

type cancelOnCheckContext struct {
	context.Context
	cancel   context.CancelFunc
	cancelAt int
	mu       sync.Mutex
	checks   int
}

func newCancelOnCheckContext(cancelAt int) *cancelOnCheckContext {
	ctx, cancel := context.WithCancel(context.Background())
	return &cancelOnCheckContext{Context: ctx, cancel: cancel, cancelAt: cancelAt}
}

func (ctx *cancelOnCheckContext) Err() error {
	ctx.mu.Lock()
	defer ctx.mu.Unlock()
	ctx.checks++
	if ctx.checks == ctx.cancelAt {
		ctx.cancel()
	}
	return ctx.Context.Err()
}

func TestIndependentCancellationCannotLeakReservation(t *testing.T) {
	t.Run("already cancelled", func(t *testing.T) {
		budget := router.NewBudget(10)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		decision, err := (&router.Engine{Budget: budget}).Decide(
			ctx,
			router.Policy{Mode: router.PolicyOfflineLocalOnly, RequireKnownCost: true},
			independentRequest("cancelled-before", router.DataPrivate),
			[]router.Route{independentLocal("cancelled-local", router.KnownCost(10))},
		)
		if !errors.Is(err, context.Canceled) || decision.Reservation != nil {
			t.Fatalf("cancelled decision=%+v err=%v", decision, err)
		}
		if snapshot := budget.Snapshot(); snapshot.Reserved != 0 || snapshot.Remaining != 10 {
			t.Fatalf("pre-cancellation touched budget: %+v", snapshot)
		}
	})

	t.Run("after atomic reservation", func(t *testing.T) {
		budget := router.NewBudget(10)
		ctx := newCancelOnCheckContext(4)
		defer ctx.cancel()
		decision, err := (&router.Engine{Budget: budget}).Decide(
			ctx,
			router.Policy{Mode: router.PolicyOfflineLocalOnly, RequireKnownCost: true},
			independentRequest("cancelled-after-reserve", router.DataPrivate),
			[]router.Route{independentLocal("cancel-after-reserve", router.KnownCost(10))},
		)
		if !errors.Is(err, context.Canceled) || decision.Reservation != nil {
			t.Fatalf("cancelled decision=%+v err=%v", decision, err)
		}
		ctx.mu.Lock()
		checks := ctx.checks
		ctx.mu.Unlock()
		if checks != 4 {
			t.Fatalf("cancellation harness triggered after %d checks, want 4", checks)
		}
		if snapshot := budget.Snapshot(); snapshot.Reserved != 0 || snapshot.Committed != 0 || snapshot.Remaining != 10 {
			t.Fatalf("post-reservation cancellation leaked budget: %+v", snapshot)
		}
	})
}

func TestIndependentMalformedMetadataIsRejectedBeforeBudget(t *testing.T) {
	valid := independentLocal("valid-local", router.KnownCost(5))
	invalidUTF8 := valid
	invalidUTF8.Region = string([]byte{0xff})
	duplicateCapability := valid
	duplicateCapability.Capabilities = []router.Capability{router.CapabilityTextOutput, router.CapabilityTextOutput}
	unknownWithValue := valid
	unknownWithValue.UnitCost = router.Cost{State: router.CostUnknown, MicroUnits: 1}
	tests := []struct {
		name  string
		route router.Route
	}{
		{"whitespace route ID", func() router.Route { route := valid; route.ID = " valid-local"; return route }()},
		{"control provider ID", func() router.Route { route := valid; route.Provider = "local\nprovider"; return route }()},
		{"invalid UTF-8 region", invalidUTF8},
		{"unknown route kind", func() router.Route { route := valid; route.Kind = router.RouteKind("local-ish"); return route }()},
		{"unknown privacy boundary", func() router.Route {
			route := valid
			route.Boundary = router.PrivacyBoundary("device-ish")
			return route
		}()},
		{"duplicate capability", duplicateCapability},
		{"unknown cost carrying value", unknownWithValue},
		{"unknown cost state", func() router.Route {
			route := valid
			route.UnitCost.State = router.CostState("estimated")
			return route
		}()},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			budget := router.NewBudget(5)
			decision, err := (&router.Engine{Budget: budget}).Decide(
				context.Background(),
				router.Policy{Mode: router.PolicyOfflineLocalOnly, RequireKnownCost: true},
				independentRequest("malformed-metadata", router.DataPrivate),
				[]router.Route{test.route},
			)
			if err == nil || errors.Is(err, router.ErrNoEligibleRoute) || decision.Reservation != nil {
				t.Fatalf("malformed metadata reached routing: decision=%+v err=%v", decision, err)
			}
			if snapshot := budget.Snapshot(); snapshot.Reserved != 0 || snapshot.Remaining != 5 {
				t.Fatalf("malformed metadata touched budget: %+v", snapshot)
			}
		})
	}

	t.Run("duplicate exact route IDs", func(t *testing.T) {
		budget := router.NewBudget(10)
		first := independentLocal("duplicate-id", router.KnownCost(5))
		second := independentExternal("duplicate-id", router.RouteDirect, router.KnownCost(5))
		_, err := (&router.Engine{Budget: budget}).Decide(
			context.Background(),
			router.Policy{Mode: router.PolicyOfflineLocalOnly, RequireKnownCost: true},
			independentRequest("duplicate-route", router.DataPrivate),
			[]router.Route{first, second},
		)
		if err == nil || errors.Is(err, router.ErrNoEligibleRoute) {
			t.Fatalf("duplicate route IDs were not rejected as invalid input: %v", err)
		}
		if snapshot := budget.Snapshot(); snapshot.Reserved != 0 || snapshot.Remaining != 10 {
			t.Fatalf("duplicate route IDs touched budget: %+v", snapshot)
		}
	})

	t.Run("duplicate policy IDs", func(t *testing.T) {
		budget := router.NewBudget(10)
		policy := router.Policy{
			Mode:       router.PolicyOfflineLocalOnly,
			RouteOrder: []string{"valid-local", "valid-local"},
		}
		_, err := (&router.Engine{Budget: budget}).Decide(
			context.Background(), policy, independentRequest("duplicate-policy", router.DataPrivate), []router.Route{valid},
		)
		if err == nil || errors.Is(err, router.ErrNoEligibleRoute) {
			t.Fatalf("duplicate policy IDs were not rejected as invalid input: %v", err)
		}
		if snapshot := budget.Snapshot(); snapshot.Reserved != 0 || snapshot.Remaining != 10 {
			t.Fatalf("duplicate policy IDs touched budget: %+v", snapshot)
		}
	})
}

func TestIndependentUnknownCostAndOverflowCannotBypassBudget(t *testing.T) {
	tests := []struct {
		name       string
		route      router.Route
		units      uint64
		wantReason router.ReasonCode
	}{
		{
			name:       "unknown cost",
			route:      independentLocal("unknown-cost", router.UnknownCost()),
			units:      1,
			wantReason: router.ReasonUnknownCost,
		},
		{
			name:       "fixed point overflow",
			route:      independentLocal("overflow-cost", router.KnownCost(math.MaxUint64)),
			units:      2,
			wantReason: router.ReasonCostOverflow,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			budget := router.NewBudget(math.MaxUint64)
			requirements := independentRequest("budget-"+test.name, router.DataPrivate)
			requirements.Units = test.units
			decision, err := (&router.Engine{Budget: budget}).Decide(
				context.Background(),
				router.Policy{Mode: router.PolicyOfflineLocalOnly, RequireKnownCost: true},
				requirements,
				[]router.Route{test.route},
			)
			failure := requireIndependentDecisionError(t, err)
			if decision.Reservation != nil || len(failure.Failures) != 1 {
				t.Fatalf("budget denial returned a reservation: decision=%+v failure=%+v", decision, failure)
			}
			denied := failure.Failures[0]
			if denied.Gate != router.GateBudget || denied.Reason != test.wantReason || denied.Action == "" {
				t.Fatalf("budget failure is not typed/actionable: %+v", denied)
			}
			if snapshot := budget.Snapshot(); snapshot.Reserved != 0 || snapshot.Committed != 0 || snapshot.Remaining != math.MaxUint64 {
				t.Fatalf("unknown/overflow cost touched budget: %+v", snapshot)
			}
		})
	}
}
