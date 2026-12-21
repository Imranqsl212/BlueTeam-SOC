package router

import "testing"

func TestExternalFallbackRequiresExactRouteApproval(t *testing.T) {
	for _, mode := range []PolicyMode{PolicyBalanced, PolicyRestrictedCloud, PolicyCustom, PolicyLocalFirst} {
		t.Run(string(mode), func(t *testing.T) {
			primary := localRoute("primary", KnownCost(0))
			if mode == PolicyRestrictedCloud {
				primary = cloudRoute("primary", "provider-a", "eu", KnownCost(1))
			}
			alt := cloudRoute("alternate", "provider-a", "eu", KnownCost(3))
			routes := []Route{primary, alt}
			policy := Policy{
				Mode: mode, ApprovedProviders: []string{alt.Provider}, ApprovedRegions: []string{alt.Region},
				AllowedRouteIDs: []string{primary.ID, alt.ID}, ExplicitAlternatives: []string{"alternate-other"},
			}
			req := textRequest("retry", DataPublic)
			req.ExcludedRouteIDs = []string{primary.ID}
			req.PreferredRouteIDs = []string{alt.ID}
			engine := Engine{Budget: NewBudget(10)}
			denied, err := engine.Decide(t.Context(), policy, req, routes)
			if denied.Route.ID != "" || denied.Reservation != nil || engine.Budget.Snapshot().Remaining != 10 {
				t.Fatalf("unapproved retry selected %q or changed the budget: %+v", denied.Route.ID, engine.Budget.Snapshot())
			}
			failure := decisionFailure(t, err)
			if !failure.Has(ReasonExcluded) || !failure.Has(ReasonAlternativeNotApproved) || len(failure.Trace) != 2 {
				t.Fatalf("expected both routes to stop at the privacy gate: %+v", failure.Trace)
			}
			for _, step := range failure.Trace {
				if step.Gate != GatePrivacyPermission || step.Allowed || step.Action == "" {
					t.Fatalf("unexpected denial: %+v", step)
				}
			}

			policy.ExplicitAlternatives = []string{alt.ID}
			got, err := engine.Decide(t.Context(), policy, req, routes)
			if err != nil || got.Route.ID != alt.ID || got.Reservation.Amount() != 3 {
				t.Fatalf("approved retry=%+v err=%v", got, err)
			}
			if err := got.Reservation.Release(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestBalancedFallbackPreservesPrimaryLocalAndRequestLimits(t *testing.T) {
	cloud := cloudRoute("remote", "provider-a", "eu", KnownCost(3))
	local := localRoute("second-local", KnownCost(0))
	policy := Policy{Mode: PolicyBalanced, ApprovedProviders: []string{cloud.Provider}, ApprovedRegions: []string{cloud.Region}}
	engine := Engine{Budget: NewBudget(10)}
	req := textRequest("initial", DataPublic)
	req.PreferredRouteIDs = []string{cloud.ID}
	req.Units = 2
	first, err := engine.Decide(t.Context(), policy, req, []Route{local, cloud})
	if err != nil || first.Route.ID != cloud.ID || first.Reservation.Amount() != 6 {
		t.Fatalf("initial selection=%+v err=%v", first, err)
	}
	if err := first.Reservation.Commit(); err != nil {
		t.Fatal(err)
	}

	// The failed route may have been removed from the current catalog.
	req.RequestID = "retry"
	req.ExcludedRouteIDs = []string{"first-local"}
	req.Units = 1
	second, err := engine.Decide(t.Context(), policy, req, []Route{local, cloud})
	if err != nil || second.Route.ID != local.ID || second.Reservation != nil {
		t.Fatalf("local retry=%+v err=%v", second, err)
	}

	policy.ExplicitAlternatives = []string{cloud.ID}
	for _, tc := range []struct {
		name             string
		mode             PolicyMode
		class            DataClass
		provider, region string
		units            uint64
		reason           ReasonCode
	}{
		{"offline", PolicyOfflineLocalOnly, DataPublic, "provider-a", "eu", 1, ReasonExternalFallbackForbidden},
		{"private", PolicyBalanced, DataPrivate, "provider-a", "eu", 1, ReasonPrivacyDenied},
		{"provider", PolicyBalanced, DataPublic, "provider-b", "eu", 1, ReasonProviderNotApproved},
		{"region", PolicyBalanced, DataPublic, "provider-a", "us", 1, ReasonRegionNotApproved},
		{"budget", PolicyBalanced, DataPublic, "provider-a", "eu", 2, ReasonBudgetExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, r := policy, req
			p.Mode = tc.mode
			r.DataClass, r.Units = tc.class, tc.units
			r.ApprovedProviders, r.ApprovedRegions = []string{tc.provider}, []string{tc.region}
			got, err := engine.Decide(t.Context(), p, r, []Route{cloud})
			if failure := decisionFailure(t, err); !failure.Has(tc.reason) || got.Reservation != nil {
				t.Fatalf("expected %s, got %+v", tc.reason, failure.Failures)
			}
			if snapshot := engine.Budget.Snapshot(); snapshot != (BudgetSnapshot{Cap: 10, Committed: 6, Remaining: 4}) {
				t.Fatalf("denied request changed the budget: %+v", snapshot)
			}
		})
	}
}
