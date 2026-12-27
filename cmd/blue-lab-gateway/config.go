//go:build unix

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	gw "bluesoc/internal/servicegateway"
)

// No host, route or upstream can come from a policy request.
type ports struct {
	Shop, Second, ShopUpstream, SecondUpstream int
}

func (p ports) valid() bool {
	for _, n := range []int{p.Shop, p.Second, p.ShopUpstream, p.SecondUpstream} {
		if n < 1024 || n > 65535 {
			return false
		}
	}
	return p.Shop != p.Second && p.Shop != p.ShopUpstream && p.Shop != p.SecondUpstream &&
		p.Second != p.ShopUpstream && p.Second != p.SecondUpstream
}

func digest(raw []byte) string {
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

func (p ports) secondVersion() string {
	return digest([]byte(p.server("second", p.Second, p.SecondUpstream, gw.Observe, "")))
}

func (p ports) config(s gw.State) []byte {
	return []byte(baseConfig + p.server("shop", p.Shop, p.ShopUpstream, s.Mode, s.Version) +
		p.server("second", p.Second, p.SecondUpstream, gw.Observe, p.secondVersion()) + "}\n")
}

// Written to the operator's private lab directory. There are no includes,
// interpolated request values, arbitrary proxies or admin listeners.
const baseConfig = `daemon off;
worker_processes 1;
worker_shutdown_timeout 2s;
pid nginx.pid;
error_log /dev/null crit;
events { worker_connections 128; }
http {
    access_log off;
    server_tokens off;
    keepalive_timeout 2s;
    client_header_timeout 2s;
    client_body_timeout 2s;
    client_max_body_size 1k;
    send_timeout 2s;
    proxy_connect_timeout 1s;
    proxy_send_timeout 1s;
    proxy_read_timeout 1s;
    proxy_buffering off;
    proxy_pass_request_headers off;
    proxy_pass_request_body off;
    proxy_set_header Content-Length "";
    proxy_set_header Host $server_name;
    proxy_set_header X-Request-ID $request_id;
    proxy_hide_header X-Request-ID;
    proxy_hide_header X-Blue-Version;
    proxy_hide_header X-Blue-Mode;
    proxy_hide_header X-Blue-Decision;
    proxy_ignore_headers X-Accel-Redirect;

    map $uri $safe_route {
        default /other;
        / /;
        /api/login /api/login;
        /api/orders /api/orders;
    }
    map $request_method $safe_method {
        default OTHER;
        GET GET;
        POST POST;
        PUT PUT;
        PATCH PATCH;
        DELETE DELETE;
        HEAD HEAD;
        OPTIONS OPTIONS;
    }
    map $limit_req_status $decision {
        default "";
        PASSED PASSED;
        REJECTED REJECTED;
        REJECTED_DRY_RUN REJECTED_DRY_RUN;
    }
    log_format blue escape=json '{"ts":"$time_iso8601","msec":$msec,'
        '"id":"$request_id","request_id":"$request_id","method":"$safe_method",'
        '"route":"$safe_route","status":$status,"request_time":$request_time,'
        '"decision":"$decision"}';
    limit_req_zone $binary_remote_addr zone=shop_login:1m rate=1r/s;
`

func (p ports) server(name string, port, upstream int, mode, version string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `    server {
        listen 127.0.0.1:%d;
        server_name %s.test;
        access_log %s.jsonl blue;
        add_header X-Blue-Version "%s" always;
        add_header X-Blue-Mode "%s" always;
        add_header X-Blue-Decision $decision always;
        add_header X-Request-ID $request_id always;
        location = /_blue_gateway_ready { access_log off; empty_gif; }
`, port, name, name, version, mode)
	for _, route := range []string{"/", "/api/orders", "/api/login"} {
		fmt.Fprintf(&b, "        location = %s {\n", route)
		if name == "shop" && route == "/api/login" {
			dryRun := "on"
			if mode == gw.Active {
				dryRun = "off"
			}
			fmt.Fprintf(&b, `            limit_req zone=shop_login;
            limit_req_status 429;
            limit_req_dry_run %s;
`, dryRun)
		}
		// A variable URI sends the allowlisted path without query parameters.
		fmt.Fprintf(&b, "            proxy_pass http://127.0.0.1:%d$safe_route;\n        }\n", upstream)
	}
	b.WriteString("        location / { deny all; }\n    }\n")
	return b.String()
}
