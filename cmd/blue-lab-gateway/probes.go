//go:build unix

package main

import (
	"context"
	"net/http"
	"strconv"
	"time"

	gw "bluesoc/internal/servicegateway"
)

type observer struct {
	ports     ports
	transport *http.Transport
}

func newObserver(p ports) *observer {
	// Fresh connections make a response from a retiring pre-reload worker
	// distinguishable. RoundTrip never follows redirects or uses a proxy.
	return &observer{p, &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 8192}}
}

type observation struct {
	status   int
	decision string
}

func (o *observer) probe(ctx context.Context, port int, route, mode, version string) observation {
	method := "GET"
	if route == "/_blue_gateway_ready" {
		method = "HEAD"
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://127.0.0.1:"+strconv.Itoa(port)+route, nil)
	if err != nil {
		return observation{}
	}
	resp, err := o.transport.RoundTrip(req)
	if err != nil {
		return observation{}
	}
	defer resp.Body.Close()
	if resp.Header.Get("X-Blue-Version") != version || resp.Header.Get("X-Blue-Mode") != mode {
		return observation{}
	}
	return observation{resp.StatusCode, resp.Header.Get("X-Blue-Decision")}
}

// An nginx -t result and a successful signal alone cannot prove activation.
// Verify the running worker revision for both listeners without generating
// ordinary access-log rows on every dashboard refresh.
func (o *observer) live(s gw.State, wait bool) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	// Nginx 1.31.11 starts replacement workers, then waits 100 ms before
	// asking the old ones to retire (ngx_process_cycle.c). A single reply
	// from the new worker in that overlap does not establish activation.
	var since time.Time
	for {
		ok := o.probe(ctx, o.ports.Shop, "/_blue_gateway_ready", s.Mode, s.Version).status == 200 &&
			o.probe(ctx, o.ports.Second, "/_blue_gateway_ready", gw.Observe, o.ports.secondVersion()).status == 200
		if !wait {
			return ok
		}
		if !ok {
			since = time.Time{}
		} else if since.IsZero() {
			since = time.Now()
		} else if time.Since(since) >= 150*time.Millisecond {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (o *observer) controls(s gw.State) (gw.Controls, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	// Exactly two ordinary reads of the artificial login route, a purchase
	// check and one call to the unrelated site. No arbitrary probe targets.
	first := o.probe(ctx, o.ports.Shop, "/api/login", s.Mode, s.Version)
	login := o.probe(ctx, o.ports.Shop, "/api/login", s.Mode, s.Version)
	orders := o.probe(ctx, o.ports.Shop, "/api/orders", s.Mode, s.Version)
	secondVersion := o.ports.secondVersion()
	second := o.probe(ctx, o.ports.Second, "/api/login", gw.Observe, secondVersion)
	c := gw.Controls{Login: login.status, Decision: login.decision, Orders: orders.status, Second: second.status}
	if second.status != 0 {
		c.SecondVersion = secondVersion
	}
	ok := func(status int) bool { return status >= 200 && status < 300 }
	permitted := func(r observation) bool { return ok(r.status) || r.status == http.StatusUnauthorized }
	passed := first.decision == "PASSED" && permitted(first)
	if !ok(orders.status) || orders.decision != "" || !ok(second.status) || second.decision != "" {
		return c, false
	}
	if s.Mode == gw.Active {
		limited := func(r observation) bool { return r.status == http.StatusTooManyRequests && r.decision == "REJECTED" }
		return c, (passed || limited(first)) && limited(login)
	}
	dryRun := func(r observation) bool { return r.decision == "REJECTED_DRY_RUN" && permitted(r) }
	return c, (passed || dryRun(first)) && dryRun(login)
}
