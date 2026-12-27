//go:build linux && bluesoc_site_lab

package servicevps

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// Only create the synthetic application after newTrial has verified the
// isolated guest. The manager must never contact it during configuration.
type localApplication struct {
	port string
	hits atomic.Int32
}

func (x *trial) localApplication() *localApplication {
	x.t.Helper()
	a := &localApplication{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "/healthz" || r.Method != "GET" || r.Header.Get("Authorization") != "" ||
			r.Header.Get("Cookie") != "" || r.ContentLength != 0 {
			x.t.Error("unexpected readiness request")
		}
		w.Header().Set("X-Blue-SOC-Service", "svc-site/site/production")
		w.Header().Set("X-Test-Private", "omit-readiness-header")
		if a.hits.Add(1) > 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_, _ = w.Write([]byte("omit-readiness-body"))
	}))
	x.t.Cleanup(server.Close)
	address := server.Listener.Addr().(*net.TCPAddr)
	x.check(address.IP.String() == "127.0.0.1" && address.Port >= 1024, "expected isolated IPv4 loopback")
	a.port = strconv.Itoa(address.Port)
	return a
}

type readiness struct {
	Source         string `json:"source_id"`
	Status, Reason string
	Code           int    `json:"http_status"`
	LastOK         string `json:"last_ok_at"`
	Checked        string `json:"checked_at"`
	Every          int    `json:"interval_seconds"`
}

func (x *trial) readiness() readiness {
	x.t.Helper()
	var detail struct {
		Service struct {
			Status       string
			Availability *readiness
		}
		Traffic struct{ Requests int }
	}
	data := x.service("/site", nil)
	x.check(json.Unmarshal(data, &detail) == nil && detail.Service.Availability != nil &&
		detail.Service.Status != "healthy" && detail.Traffic.Requests == 0, "a check cannot establish traffic or log coverage")
	a := detail.Service.Availability
	x.check(a.Every == 30 && a.Source != "", "missing check details")
	return *a
}

func (x *trial) approveCheck(id string) {
	x.t.Helper()
	x.service("/site/sources", object{"id": id, "mode": "live", "format": "availability",
		"resource": "app-vps", "trusted_request_id": false, "confirm_local_check": true})
}

func TestLocalApplicationCheck(t *testing.T) {
	x := newTrial(t, "local-application", 8153)
	app := x.localApplication()
	x.init("--port", "8153", "--inbox")
	plain := x.private("service-inputs.json")
	x.check(!bytes.Contains(plain, []byte("local_check")), "application checks enabled by default")
	const check = "readiness"
	for _, bad := range []string{"0", "1023", "65536", "8153", "19120", "+8211", "127.0.0.1:8211"} {
		x.call(false, "bind-check", check, "--port", bad)
	}
	x.call(false, "bind-check", check, "--port", app.port, "--path", "/")
	x.call(false, "bind-check", "edge", "--port", app.port)
	x.check(bytes.Equal(plain, x.private("service-inputs.json")), "invalid check changed the initial configuration")
	x.call(true, "bind-check", check, "--port", app.port)
	x.call(false, "bind-check", "another", "--port", app.port)
	x.call(false, "replace-source", "app", check)
	x.call(false, "unbind-check", "another")
	x.call(false, "start", "--approve", x.approval)
	x.review()
	review := x.call(true, "review")
	for _, value := range []string{"GET /healthz", "127.0.0.1:" + app.port, "svc-site/site/production", "svc-site owner",
		"resumes on startup", "Response bodies and headers are discarded", "cannot confirm current readiness"} {
		x.check(strings.Contains(review, value), "check approval omitted a material condition")
	}
	first := x.approval
	x.call(true, "unbind-check", check)
	x.check(bytes.Equal(plain, x.private("service-inputs.json")), "unbinding changed the other inputs")
	x.call(true, "bind-check", check, "--port", app.port)
	x.review()
	x.check(x.approval != first, "a rebound endpoint reused a prior approval")
	x.call(false, "start", "--approve", first)
	x.unused()
	x.start("start")
	x.call(false, "unbind-check", check)
	x.check(strings.Contains(x.call(true, "diagnose"), "format=availability configured=yes"), "no diagnostic for the local check")
	x.service("", object{"id": "site", "name": "Local shop", "environment": "production", "routes": []string{"/"}})
	body := object{"id": check, "mode": "live", "format": "availability", "resource": "app-vps", "trusted_request_id": false}
	x.request(api+"/site/sources", space, x.token, body, 400)
	body["confirm_local_check"] = false
	x.request(api+"/site/sources", space, x.token, body, 400)
	x.check(app.hits.Load() == 0, "the manager or an unregistered source contacted the application")
	x.approveCheck(check)
	x.until("a matching local application response", func() bool {
		a := x.readiness()
		return a.Source == check && a.Status == "up" && a.Code == 200 && a.Checked != "" && a.LastOK == a.Checked
	})
	healthy := x.readiness().LastOK
	x.check(app.hits.Load() == 1, "unexpected local check count")
	x.service("/site/sources/readiness/pause", object{})
	x.start("restart")
	x.check(x.readiness().Status == "paused" && app.hits.Load() == 1, "restart resumed a paused check")
	x.service("/site/sources/readiness/resume", object{})
	x.until("maintenance reported separately from reader health", func() bool {
		a := x.readiness()
		return a.Source == check && a.Status == "down" && a.Reason == "http" && a.Code == 503 && a.LastOK == healthy
	})
	x.check(x.readers()[check].Status == "healthy" && app.hits.Load() == 2, "an unhealthy target was confused with reader failure")
	const path = "/site/events?kind=availability"
	history := x.service(path, nil)
	var page struct{ Events []json.RawMessage }
	x.check(json.Unmarshal(history, &page) == nil && len(page.Events) == 2, "incorrect application history")
	for _, value := range []string{"omit-readiness", "X-Test-Private", "127.0.0.1", "/healthz", `"port":`} {
		x.check(!bytes.Contains(history, []byte(value)), "the check stored an application response or target")
	}
	// Resume while the existing worker is between attempts. The active
	// registration now awaits the first observation after that decision.
	x.service("/site/sources/readiness/pause", object{})
	x.service("/site/sources/readiness/resume", object{})
	x.check(x.readiness().Status == "waiting", "resume reused an old readiness claim")
	x.call(true, "stop")
	const snapshot = home + "/readiness.db"
	x.call(true, "backup", snapshot)
	x.call(true, "unbind-check", check)
	x.review()
	x.start("start")
	a := x.readiness()
	x.check(a.Status == "unknown" && a.Reason == "configuration" && a.LastOK == healthy &&
		bytes.Equal(history, x.service(path, nil)), "unbinding lost history or implied fresh readiness")
	x.call(true, "stop")
	t.Log("explicit local consent, one 200 and one 503, pause across restart, no traffic attributed to readiness")

	// A backup contains historical observations, not an instruction for a
	// different host to contact the former application or a new one.
	y := newTrial(t, "local-application-restored", 8154)
	next := y.localApplication()
	y.init("--port", "8154")
	y.call(true, "bind-check", check, "--port", next.port)
	y.call(false, "restore", snapshot)
	y.unused()
	y.call(true, "unbind-check", check)
	y.call(true, "restore", snapshot)
	y.check(!bytes.Contains(y.private("service-inputs.json"), []byte("local_check")), "restore installed an application endpoint")
	y.call(true, "bind-check", check, "--port", next.port)
	y.review()
	y.start("start")
	a = y.readiness()
	y.check(a.Status == "unknown" && a.Reason == "configuration" && bytes.Equal(history, y.service(path, nil)),
		"old permission was redirected to another local application")
	y.call(true, "stop")
	y.check(next.hits.Load() == 0 && app.hits.Load() == 2, "restoration or changed configuration sent an unauthorized request")
	// An identical selection with prior active consent resumes only after
	// explicit operator binding, review and startup in the restored site.
	y.call(true, "unbind-check", check)
	y.call(true, "bind-check", check, "--port", app.port)
	y.review()
	y.start("start")
	y.until("an approved application after recovery", func() bool {
		a := y.readiness()
		return a.Status == "down" && a.Code == 503 && a.LastOK == healthy && app.hits.Load() == 3
	})
	y.service("/site/sources/readiness/revoke", object{})
	y.call(true, "stop")
	y.call(true, "unbind-check", check)
	const fresh = "next-check"
	y.call(true, "bind-check", fresh, "--port", next.port)
	y.review()
	y.start("start")
	y.check(next.hits.Load() == 0 && app.hits.Load() == 3, "a replacement was checked before owner confirmation")
	y.approveCheck(fresh)
	y.until("a separately approved local application", func() bool {
		a := y.readiness()
		return a.Source == fresh && a.Status == "up" && a.Code == 200
	})
	y.service("/site/sources/next-check/revoke", object{})
	y.check(next.hits.Load() == 1 && y.readiness().Status == "revoked", "unexpected activity or stale status after revocation")
	y.call(true, "stop")
	t.Log("no endpoint copied, identical operator binding resumed, changed application needed a new ID and fresh confirmation")
}
