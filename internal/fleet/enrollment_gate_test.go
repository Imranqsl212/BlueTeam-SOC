package fleet

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"bluesoc/internal/privatefs"
)

// Two independent managers must use the same enrollment gate, before either
// opens the short-lived SQLite connection. Delivery has a different lock.
func TestIndexedEnrollmentGate(t *testing.T) {
	dir := testDir(t)
	a, b := openIndexTest(t, dir, nil), openIndexTest(t, dir, nil)
	s := testReceiver(t, b)
	existing := testIdentity(t, a, s, alias("already-enrolled"))
	g := mustGrant(t, b, alias("first-pending"))

	lock, err := privatefs.Lock(filepath.Join(dir, "enrollment.lock"), true)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	issued, redeemed := make(chan error, 1), make(chan error, 1)
	started := make(chan struct{}, 2)
	go func() {
		started <- struct{}{}
		_, e := a.Grant(testWorkspace, alias("second-pending"))
		issued <- e
	}()
	go func() {
		started <- struct{}{}
		_, e := Enroll(t.Context(), s.URL, b.CAPEM(), g.Token)
		redeemed <- e
	}()
	<-started
	<-started
	// A held enrollment gate must not block an existing device's heartbeat.
	delivered := make(chan error, 1)
	go func() {
		_, e := Send(t.Context(), s.URL, b.CAPEM(), existing, nil, "0.2.0")
		delivered <- e
	}()
	select {
	case err := <-delivered:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("enrollment lock blocked delivery")
	}
	select {
	case <-issued:
		t.Fatal("issue was not gated")
	case <-redeemed:
		t.Fatal("redeem was not gated")
	case <-time.After(70 * time.Millisecond):
	}
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	for _, done := range []chan error{issued, redeemed} {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("enrollment did not resume")
		}
	}
	_, err = Enroll(t.Context(), s.URL, b.CAPEM(), g.Token)
	requireError(t, err, ErrDenied)
}

func TestIndexedEnrollmentGateUnavailable(t *testing.T) {
	dir := testDir(t)
	a := openIndexTest(t, dir, nil)
	if err := os.Mkdir(filepath.Join(dir, "enrollment.lock"), 0700); err != nil {
		t.Fatal(err)
	}
	grant, err := a.Grant(testWorkspace, testSpec)
	if !errors.Is(err, ErrUnavailable) || grant.Token != "" {
		t.Fatal("could not establish safe enrollment exclusion")
	}
}

// Issue and redeem unique grants in both directions, without serializing the
// callers in the test. One failed or repeated request fails the entire run.
func TestIndexedConcurrentEnrollment(t *testing.T) {
	dir := testDir(t)
	managers := []*Manager{openIndexTest(t, dir, nil), openIndexTest(t, dir, nil)}
	origins := []string{testReceiver(t, managers[0]).URL, testReceiver(t, managers[1]).URL}
	const clients = 6
	const perClient = 12
	ready := make(chan struct{})
	result := make(chan error, clients)
	ctx := t.Context()
	for worker := 0; worker < clients; worker++ {
		go func() {
			<-ready
			issuer, receiver := worker%2, 1-worker%2
			for i := 0; i < perClient; i++ {
				spec := alias(fmt.Sprintf("case-%02d-%02d", worker, i))
				g, err := managers[issuer].Grant(testWorkspace, spec)
				if err != nil {
					result <- fmt.Errorf("issuing %s: %w", spec.Alias, err)
					return
				}
				id, err := Enroll(ctx, origins[receiver], managers[receiver].CAPEM(), g.Token)
				if err != nil || id.Device.ID != g.ExpectedDeviceID() || id.Device.Alias != spec.Alias || id.Device.Workspace != testWorkspace {
					result <- fmt.Errorf("receiving %s: %v", spec.Alias, err)
					return
				}
				if i == 0 {
					if _, err = Enroll(ctx, origins[issuer], managers[issuer].CAPEM(), g.Token); !errors.Is(err, ErrDenied) {
						result <- errors.New("grant accepted twice or not definitively denied")
						return
					}
				}
			}
			result <- nil
		}()
	}
	close(ready)
	for range clients {
		if e := <-result; e != nil {
			t.Error(e)
		}
	}
	for _, m := range managers {
		if got := len(m.Devices(testWorkspace)); got != clients*perClient {
			t.Errorf("persisted %d devices", got)
		}
	}
}
