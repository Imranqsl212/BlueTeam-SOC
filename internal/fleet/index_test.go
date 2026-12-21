package fleet

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func openIndexTest(t *testing.T, dir string, callback func(context.Context, Device, []json.RawMessage) (Receipt, error)) *Manager {
	t.Helper()
	if callback == nil {
		callback = func(_ context.Context, _ Device, rows []json.RawMessage) (Receipt, error) {
			return Receipt{Accepted: len(rows)}, nil
		}
	}
	m, err := OpenIndexed(dir, []string{"127.0.0.1", "localhost"}, callback)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func alias(name string) Spec {
	spec := testSpec
	spec.Alias = name
	return spec
}

func TestIndexedGrantRedemptionAcrossReceivers(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "fleet ? #")
	a := openIndexTest(t, dir, nil)
	b := openIndexTest(t, dir, nil)
	s1, s2 := testReceiver(t, a), testReceiver(t, b)
	initial := mustGrant(t, a, testSpec)
	g := mustGrant(t, b, testSpec)
	for _, file := range []string{indexName, "registry.lock", "registry.json", "authority.pem"} {
		path := filepath.Join(dir, file)
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("insecure %s", file)
		}
		data, err := os.ReadFile(path)
		if err != nil || bytes.Contains(data, []byte(g.Token)) || bytes.Contains(data, []byte(initial.Token)) {
			t.Fatal("grant stored in plaintext or state unreadable")
		}
	}
	_, err := Enroll(t.Context(), s1.URL, a.CAPEM(), initial.Token)
	requireError(t, err, ErrDenied)
	start := make(chan struct{})
	results := make(chan error, 8)
	for i := 0; i < cap(results); i++ {
		s := []*httptest.Server{s1, s2}[i%2]
		go func() {
			<-start
			_, err := Enroll(t.Context(), s.URL, a.CAPEM(), g.Token)
			results <- err
		}()
	}
	close(start)
	var accepted int
	for range cap(results) {
		if err := <-results; err == nil {
			accepted++
		} else {
			requireError(t, err, ErrDenied)
		}
	}
	if accepted != 1 || len(a.Devices(testWorkspace)) != 1 || len(b.Devices(testWorkspace)) != 1 {
		t.Fatalf("accepted %d copies of one grant", accepted)
	}
	_, err = b.Grant(testWorkspace, testSpec)
	requireError(t, err, ErrConflict)
	g = mustGrant(t, b, alias("test-alpine"))
	at, err := time.Parse(time.RFC3339Nano, g.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.now = func() time.Time { return at }
	a.mu.Unlock()
	_, err = Enroll(t.Context(), s1.URL, a.CAPEM(), g.Token)
	requireError(t, err, ErrDenied)
	// The new grant expires an old one at the exact nanosecond. Setting
	// another receiver's clock back must not make that grant usable again.
	mustGrant(t, a, alias("test-other"))
	_, err = Enroll(t.Context(), s2.URL, b.CAPEM(), g.Token)
	requireError(t, err, ErrDenied)
}

func TestIndexedRevokeSerializesOnlyItsDeliveryStripe(t *testing.T) {
	dir := testDir(t)
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	m := openIndexTest(t, dir, func(ctx context.Context, d Device, rows []json.RawMessage) (Receipt, error) {
		if d.Alias == testSpec.Alias {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return Receipt{}, ctx.Err()
			}
		}
		return Receipt{Accepted: len(rows)}, nil
	})
	other := openIndexTest(t, dir, nil)
	s := testReceiver(t, m)
	first := testIdentity(t, m, s, testSpec)
	second := testIdentity(t, m, s, alias("test-second"))
	for i := 0; first.Device.ID[:2] == second.Device.ID[:2]; i++ {
		second = testIdentity(t, m, s, alias(fmt.Sprintf("test-third-%d", i)))
	}
	send := func(id Identity) error {
		_, err := Send(t.Context(), s.URL, m.CAPEM(), id, []json.RawMessage{marker(id.Device)}, "v1")
		return err
	}
	sent, revoked, independent := make(chan error, 1), make(chan error, 1), make(chan error, 1)
	go func() { sent <- send(first) }()
	select {
	case <-started:
	case err := <-sent:
		t.Fatalf("first callback ended early: %v", err)
	}
	go func() { revoked <- other.Revoke(testWorkspace, first.Device.ID) }()
	go func() { independent <- send(second) }()
	select {
	case err := <-independent:
		if err != nil {
			t.Fatal(err)
		}
	case err := <-revoked:
		t.Fatalf("revocation overtook a delivery: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("unrelated device blocked by delivery")
	}
	unblock()
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	if err := <-revoked; err != nil {
		t.Fatal(err)
	}
	requireError(t, send(first), ErrRevoked)
	if err := send(second); err != nil {
		t.Fatal(err)
	}
}

func TestDevicePagesAndPairRevocation(t *testing.T) {
	dir := testDir(t)
	legacy := openTest(t, dir, nil)
	s := testReceiver(t, legacy)
	prior := testIdentity(t, legacy, s, testSpec)
	if err := legacy.Revoke(testWorkspace, prior.Device.ID); err != nil {
		t.Fatal(err)
	}
	current := testIdentity(t, legacy, s, testSpec)
	testIdentity(t, legacy, s, alias("test-amber"))
	testIdentity(t, legacy, s, alias("test-zinc"))
	cross, err := legacy.Grant("test-control", testSpec)
	if err != nil {
		t.Fatal(err)
	}
	control, err := Enroll(t.Context(), s.URL, legacy.CAPEM(), cross.Token)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	want := legacy.Devices(testWorkspace)
	if len(want) != 4 {
		t.Fatal("missing initial devices")
	}
	checkPages := func(m *Manager) {
		t.Helper()
		var list []Device
		var afterAlias, afterID string
		for i := range len(want) {
			page, more, err := m.DevicesPage(testWorkspace, afterAlias, afterID, 1)
			if err != nil || len(page) != 1 || more != (i+1 < len(want)) {
				t.Fatalf("invalid page %d: %v, more=%t", i, err, more)
			}
			list = append(list, page[0])
			afterAlias, afterID = page[0].Alias, page[0].ID
		}
		if !reflect.DeepEqual(want, list) {
			t.Fatal("pagination skipped, duplicated or reordered a device")
		}
		page, more, err := m.DevicesPage(testWorkspace, afterAlias, afterID, 1)
		if err != nil || page == nil || len(page) > 0 || more {
			t.Fatal("invalid empty final page")
		}
		for _, bad := range []struct {
			alias, id string
			limit     int
		}{
			{"", afterID, 1}, {afterAlias, "", 1}, {"!", afterID, 1}, {"", "", 0}, {"", "", 501},
		} {
			_, _, err := m.DevicesPage(testWorkspace, bad.alias, bad.id, bad.limit)
			requireError(t, err, ErrInvalid)
		}
	}
	checkPages(legacy)
	m := openIndexTest(t, dir, nil)
	checkPages(m)
	s = testReceiver(t, m)
	pending, err := Rotate(t.Context(), s.URL, m.CAPEM(), current)
	if err != nil {
		t.Fatal(err)
	}
	link := randomID(32)
	if err := m.Pair(testWorkspace, func(authority, known string, occupied bool, revoked []string) (string, []string, error) {
		if !occupied || known != "" || authority != digest(m.authority.Raw) || !reflect.DeepEqual(revoked, []string{prior.Device.ID}) {
			t.Error("wrong pairing lineage or revocations")
		}
		return link, []string{current.Device.ID, control.Device.ID, randomID(16)}, nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []Identity{current, pending, prior} {
		_, err := Send(t.Context(), s.URL, m.CAPEM(), id, nil, "v1")
		requireError(t, err, ErrRevoked)
	}
	if _, err := Send(t.Context(), s.URL, m.CAPEM(), control, nil, "v1"); err != nil {
		t.Fatal(err)
	}
	requireError(t, m.Update("test-control", current.Device.ID, "", nil), ErrInvalid)
	requireError(t, m.Revoke(testWorkspace, control.Device.ID), ErrInvalid)
	requireError(t, m.Update(testWorkspace, current.Device.ID, "", nil), ErrRevoked)
	err = m.Pair(testWorkspace, func(_, known string, _ bool, revoked []string) (string, []string, error) {
		if known != link || len(revoked) != 2 {
			t.Fatal("lost prior link or revocations")
		}
		return randomID(32), nil, nil
	})
	requireError(t, err, ErrInvalid)
}

func TestIndexRejectsDamagedRecordsAndRollbackDoesNotWrite(t *testing.T) {
	m := openIndexTest(t, testDir(t), nil)
	g := mustGrant(t, m, testSpec)
	// Force insertion to fail after the grant was consumed in the same
	// transaction. A retry with the original token must still work.
	exec := func(stmt string) {
		t.Helper()
		err := m.withIndex(true, func(db *sql.DB) error {
			_, err := db.Exec(stmt)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TRIGGER test_abort BEFORE INSERT ON devices BEGIN SELECT RAISE(ABORT,'test'); END")
	s := testReceiver(t, m)
	_, err := Enroll(t.Context(), s.URL, m.CAPEM(), g.Token)
	requireError(t, err, ErrUnavailable)
	exec("DROP TRIGGER test_abort")
	id, err := Enroll(t.Context(), s.URL, m.CAPEM(), g.Token)
	if err != nil {
		t.Fatal(err)
	}
	exec("UPDATE devices SET revoked=1")
	_, err = Send(t.Context(), s.URL, m.CAPEM(), id, nil, "v1")
	requireError(t, err, ErrUnavailable)
	if m.Devices(testWorkspace) != nil {
		t.Fatal("damaged row returned as valid device")
	}
	_, _, err = m.DevicesPage(testWorkspace, "", "", 10)
	requireError(t, err, ErrUnavailable)
	dest := testDir(t)
	requireError(t, ExportLegacy(m.dir, dest), ErrUnavailable)
	if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("export created an unusable registry")
	}
}

func TestIndexedRegistryOutgrowsLegacyWithoutTruncatingExport(t *testing.T) {
	if testing.Short() {
		t.Skip("requires a temporary registry larger than 16 MiB")
	}
	m := openIndexTest(t, testDir(t), nil)
	s := testReceiver(t, m)
	id := testIdentity(t, m, s, testSpec)
	// Fill a temporary registry in one transaction with syntactically valid
	// pending grants. Escaped labels limit the number of rows needed here.
	spec := alias("test-large")
	spec.Tags = nil
	for i := range 16 {
		spec.Tags = append(spec.Tags, fmt.Sprintf("%02d%s", i, strings.Repeat("<", 62)))
	}
	_, record := newGrant(testWorkspace, spec, time.Now())
	canonical, err := json.Marshal(record)
	if err != nil || !spec.valid() {
		t.Fatal("invalid fixture")
	}
	err = m.withIndex(true, func(db *sql.DB) error {
		_, err := db.Exec(`WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM seq WHERE i<?)
				INSERT INTO grants(token_hash,workspace,alias,expires,body)
				SELECT printf('%064x',i),?,'test-large-'||i,?,CAST(replace(?,'test-large','test-large-'||i) AS BLOB) FROM seq`,
			maxRegistry/len(canonical)+1, testWorkspace, expiry(record.ExpiresAt), canonical)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Send(t.Context(), s.URL, m.CAPEM(), id, nil, "large"); err != nil {
		t.Fatal(err)
	}
	list, more, err := m.DevicesPage(testWorkspace, "", "", 1)
	if err != nil || more || len(list) != 1 || list[0].Version != "large" {
		t.Fatal("indexed update or paging failed", err)
	}
	dst := testDir(t)
	requireError(t, ExportLegacy(m.dir, dst), ErrLegacyTooLarge)
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial export created")
	}
}
