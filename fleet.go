package main

import (
	"bluesoc/internal/app"
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"
)

type fleetOptions struct {
	listen, dir, host, workspace, rule string
	teamLive, indexed                  bool
}

func (p *fleetOptions) flags(f *flag.FlagSet) {
	f.BoolVar(&p.teamLive, "team-fleet", false, "opt in to Team live evidence with PostgreSQL and a dedicated projection")
	f.BoolVar(&p.indexed, "fleet-indexed", false, "open or migrate the receiver registry to indexed storage")
	f.StringVar(&p.listen, "fleet-listen", "", "explicit TLS telemetry IP:port, disabled by default")
	f.StringVar(&p.dir, "fleet-dir", "", "private receiver state directory")
	f.StringVar(&p.host, "fleet-host", "", "reachable host or IP for certificate and enrollment")
	f.StringVar(&p.workspace, "fleet-workspace", "fleet-main", "dedicated endpoint workspace")
	f.StringVar(&p.rule, "fleet-rule", "", "optional initial Sigma rule file")
}
func (p fleetOptions) start(ctx context.Context, s *app.Store, done chan<- error, requests *requestTracker, ready func() error) (func(), error) {
	if p.listen == "" {
		return func() {}, ready()
	}
	ip, _, err := net.SplitHostPort(p.listen)
	if err != nil || net.ParseIP(ip) == nil || p.dir == "" {
		return nil, errors.New("provide -fleet-dir and -fleet-listen IP:port")
	}
	if p.teamLive && !(net.ParseIP(ip).IsPrivate() || net.ParseIP(ip).IsLoopback()) {
		return nil, errors.New("Team Fleet requires a loopback or private interface address")
	}
	if p.host == "" {
		p.host = ip
	}
	var text string
	if p.rule != "" {
		data, err := os.ReadFile(p.rule)
		if err != nil {
			return nil, err
		}
		text = string(data)
		if text == "" {
			return nil, errors.New("fleet rule is empty")
		}
	}
	listener, err := net.Listen("tcp", p.listen)
	if err != nil {
		return nil, fmt.Errorf("cannot start the Fleet TLS receiver. Check that -fleet-listen uses an IP on this host and an available port. Keep the port stable for enrolled devices: %w", err)
	}
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	origin := "https://" + net.JoinHostPort(p.host, port)
	open := s.EnableFleet
	if p.indexed || p.teamLive {
		open = s.EnableIndexedFleet
	}
	m, err := open(ctx, p.dir, p.workspace, p.host, origin, text)
	if err == nil {
		err = ready()
	}
	if err != nil {
		listener.Close()
		return nil, err
	}
	server := &http.Server{TLSConfig: m.TLSConfig(), Handler: requests.wrap(m.Handler()), ReadTimeout: 15 * time.Second, ReadHeaderTimeout: 4 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	fmt.Printf("Fleet receiver · %s · %s\n", origin, p.workspace)
	go func() {
		if err := server.ServeTLS(listener, "", ""); !errors.Is(err, http.ErrServerClosed) {
			done <- err
		}
	}()
	return func() {
		timeout, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if server.Shutdown(timeout) != nil {
			server.Close()
		}
	}, nil
}
