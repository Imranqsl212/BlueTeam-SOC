package app

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	gw "bluesoc/internal/servicegateway"
)

// The explicit observation step sends four fixed normal reads. Probe results
// are validated separately from the file reader and cannot apply a policy.
func (s *Store) observeLab(r *http.Request, w string, policy gw.State) error {
	ctx := r.Context()
	if err := s.transaction(ctx, func(tx *sql.Tx) error {
		if _, err := s.readyShop(ctx, tx, w, "shop"); err != nil {
			return err
		}
		return writeAudit(tx, r, w, "services/lab/observe/shop")
	}); err != nil {
		return err
	}
	if _, err := s.authorize(ctx, w); err != nil {
		return err
	}
	l := s.services.Lab
	call, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	transport := &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 8192}
	defer transport.CloseIdleConnections()
	for i, p := range []struct {
		port  int
		route string
	}{{l.ShopPort, gw.Route}, {l.ShopPort, gw.Route}, {l.ShopPort, "/api/orders"}, {l.SecondPort, gw.Route}} {
		req, err := http.NewRequestWithContext(call, http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(p.port)+p.route, nil)
		if err != nil {
			return err
		}
		resp, err := transport.RoundTrip(req)
		if err != nil {
			return gw.ErrUnconfirmed
		}
		_, err = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		decision := resp.Header.Get("X-Blue-Decision")
		if err != nil || resp.StatusCode != http.StatusOK || resp.Header.Get("X-Blue-Mode") != gw.Observe ||
			resp.Header.Get("X-Blue-Version") == "" || i < 3 && resp.Header.Get("X-Blue-Version") != policy.Version ||
			len(resp.Header.Get("X-Request-ID")) != 32 ||
			(i == 0 && decision != "PASSED" && decision != "REJECTED_DRY_RUN") || i == 1 && decision != "REJECTED_DRY_RUN" || i > 1 && decision != "" {
			return gw.ErrUnconfirmed
		}
	}
	for _, b := range s.services.Inputs {
		if b.Workspace != w || b.Service != "shop" && b.Service != "second" || b.Source != "nginx" && b.Source != "app" {
			continue
		}
		if _, err := s.pollService(ctx, b); err != nil && !errors.Is(err, stale) {
			return err
		}
	}
	actor, _ := serviceActor(ctx)
	return s.transaction(ctx, func(tx *sql.Tx) error {
		return logGateway(tx, w, "shop", "", actor, "observation_checked", "", policy.Version, "Four normal reads were admitted. The second login was marked as a dry-run limit.")
	})
}
