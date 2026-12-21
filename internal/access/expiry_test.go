package access_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/access"
)

func withExpiry(row, value string) string {
	return strings.TrimSuffix(row, "}") + `,"expires_at":` + value + "}"
}

func TestPolicyExpiryValidation(t *testing.T) {
	row := account("analyst", "a", `["training"]`)
	for _, value := range []string{
		"null", "false", "1234", `""`, `"CANARY"`, `"2035-01-01"`, `"0001-01-01T00:00:00Z"`,
		`"2035-02-30T12:00:00Z"`, `"2035-03-30T12:00:00+24:00"`, `"2035-03-30T12:00:00+00:60"`,
		`"2035-03-30T12:00:00.1234567890Z"`, `"2035-03-30T12:00:00,5Z"`,
		`"2035-03-30T12:00:00Z","expires_at":"2035-04-30T00:00:00Z"`,
		`"2035-03-30T12:00:00Z","unrelated":true`,
	} {
		input := "[" + withExpiry(row, value) + "]"
		if p, err := access.Load(file(t, input)); err == nil || p != nil || strings.Contains(err.Error(), "CANARY") {
			t.Fatal("malformed expiry was accepted or echoed")
		}
	}
	if _, err := access.Load(file(t, "["+strings.Replace(withExpiry(row, `"2035-03-30T12:00:00Z"`), "expires_at", "Expires_At", 1)+"]")); err == nil {
		t.Fatal("accepted case-insensitive expiry field")
	}
}

func TestPolicyExpiresOnlyTheSpecifiedAccount(t *testing.T) {
	until := time.Now().Add(time.Hour).In(time.FixedZone("east", 6*3600))
	rows := []string{
		withExpiry(account("viewer", "a", `["training"]`), `"2020-01-01T12:00:00Z"`),
		withExpiry(account("approver", "b", `["training"]`), `"`+until.Format(time.RFC3339Nano)+`"`),
		account("analyst", "c", `["training"]`),
	}
	p, err := access.Load(file(t, "["+strings.Join(rows, ",")+"]"))
	if err != nil {
		t.Fatal(err)
	}
	check(t, p, request("a", "training", "GET session", ""), 401, "")
	check(t, p, request("b", "training", "GET session", ""), 204, "")
	check(t, p, request("c", "training", "GET session", ""), 204, "")
	count := 0
	if err := p.EachGrant(func(string, string, string) { count++ }); err != nil || count != 3 {
		t.Fatal("credential expiry rewrote grant history")
	}
	for _, earlier := range []bool{false, true} {
		r := request("b", "training", "GET live", "")
		want := until
		if earlier {
			want = time.Now().Add(time.Minute)
			ctx, cancel := context.WithDeadline(r.Context(), want)
			defer cancel()
			r = r.WithContext(ctx)
		}
		seen := false
		p.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got, ok := r.Context().Deadline()
			if !ok || !got.Equal(want) {
				t.Fatal("incorrect absolute stream deadline")
			}
			seen = true
		})).ServeHTTP(httptest.NewRecorder(), r)
		if !seen {
			t.Fatal("valid credential denied")
		}
	}
}

func TestPolicyDeadlineInterruptsOpenStream(t *testing.T) {
	end := time.Now().Add(750 * time.Millisecond)
	row := withExpiry(account("admin", "d", `["*"]`), `"`+end.UTC().Format(time.RFC3339Nano)+`"`)
	p, err := access.Load(file(t, "["+row+"]"))
	if err != nil {
		t.Fatal(err)
	}
	if p.EachGrant(func(string, string, string) {}) == nil {
		t.Fatal("Team wildcard accepted")
	}
	called := false
	p.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		select {
		case <-time.After(3 * time.Second):
			t.Fatal("stream remained open after expiry")
		case <-r.Context().Done():
		}
		id, ok := access.From(r.Context())
		if !ok || !errors.Is(r.Context().Err(), context.DeadlineExceeded) || id.Allows("training") || id.CanCreate() || access.MayCreate(r.Context()) {
			t.Fatal("expired credential retained privileges or became unguarded")
		}
	})).ServeHTTP(httptest.NewRecorder(), request("d", "training", "GET live", ""))
	if !called {
		t.Fatal("stream was not opened")
	}
	check(t, p, request("d", "training", "GET session", ""), 401, "")
	if p.EachGrant(func(string, string, string) {}) == nil {
		t.Fatal("expired wildcard accepted for Team")
	}
}
