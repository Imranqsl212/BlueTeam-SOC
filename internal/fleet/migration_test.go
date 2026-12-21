package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func registryBytes(t *testing.T, dir, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestExplicitIndexMigrationAndCurrentRollbackOverTLS(t *testing.T) {
	ctx, dir := t.Context(), testDir(t)
	v1 := openTest(t, dir, nil)
	old := testReceiver(t, v1)
	ca, link := v1.CAPEM(), randomID(32)
	if err := v1.Pair(testWorkspace, func(_, known string, occupied bool, _ []string) (string, []string, error) {
		if known != "" || occupied {
			t.Fatal("new receiver already paired")
		}
		return link, nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	confirmed := testIdentity(t, v1, old, testSpec)
	toActivate, err := Rotate(ctx, old.URL, ca, confirmed)
	if err != nil {
		t.Fatal(err)
	}
	revoked := testIdentity(t, v1, old, alias("test-old"))
	if err := v1.Revoke(testWorkspace, revoked.Device.ID); err != nil {
		t.Fatal(err)
	}
	unspent := mustGrant(t, v1, alias("test-unspent"))
	v1.mu.Lock()
	v1.now = func() time.Time { return time.Now().Add(-grantTTL) }
	v1.mu.Unlock()
	expired := mustGrant(t, v1, alias("test-expired"))
	old.Close()
	before := registryBytes(t, dir, "registry.json")
	want := openTest(t, dir, nil).Devices(testWorkspace)
	if _, err := os.Stat(filepath.Join(dir, indexName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("legacy startup implicitly upgraded")
	}
	indexed := openIndexTest(t, dir, func(_ context.Context, d Device, rows []json.RawMessage) (Receipt, error) {
		if d.Version == "fail" {
			return Receipt{}, ErrUnavailable
		}
		return Receipt{Accepted: len(rows)}, nil
	})
	if indexed.CAPEM() != ca || !reflect.DeepEqual(want, indexed.Devices(testWorkspace)) {
		t.Fatal("migration altered evidence or CA")
	}
	if _, err := Open(dir, []string{"localhost"}, v1.deliver); err == nil || v1.Devices(testWorkspace) != nil {
		t.Fatal("legacy receiver accepted v2")
	}
	_, err = v1.Grant(testWorkspace, alias("test-stale"))
	requireError(t, err, ErrUnavailable)
	if _, err := indexed.decodeLegacy(registryBytes(t, dir, "registry.json")); err == nil {
		t.Fatal("v1 binary could still write to a migrated registry")
	}
	copyDir := testDir(t)
	if err := ExportLegacy(dir, copyDir); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, registryBytes(t, copyDir, "registry.json")) {
		t.Fatal("round trip lost a grant, revocation or pending certificate")
	}
	if err := indexed.Pair(testWorkspace, func(_, known string, occupied bool, deny []string) (string, []string, error) {
		if known != link || !occupied || !reflect.DeepEqual(deny, []string{revoked.Device.ID}) {
			t.Fatal("migration lost workspace link or revocations")
		}
		return known, nil, nil
	}); err != nil {
		t.Fatal(err)
	}

	server := testReceiver(t, indexed)
	send := func(id Identity, version string) error {
		_, err := Send(ctx, server.URL, ca, id, nil, version)
		return err
	}
	requireError(t, send(revoked, "1"), ErrRevoked)
	requireError(t, send(toActivate, "fail"), ErrUnavailable)
	if err := send(confirmed, "1"); err != nil {
		t.Fatal("activation failure discarded the original key", err)
	}
	if err := send(toActivate, "2"); err != nil {
		t.Fatal("pending key lost in migration", err)
	}
	requireError(t, send(confirmed, "1"), ErrRevoked)
	_, err = Enroll(ctx, server.URL, ca, expired.Token)
	requireError(t, err, ErrDenied)
	newDevice, err := Enroll(ctx, server.URL, ca, unspent.Token)
	if err != nil {
		t.Fatal(err)
	}
	if err := indexed.Revoke(testWorkspace, newDevice.Device.ID); err != nil {
		t.Fatal(err)
	}
	if err := indexed.Update(testWorkspace, toActivate.Device.ID, "New team", []string{"staging"}); err != nil {
		t.Fatal(err)
	}
	next, err := Rotate(ctx, server.URL, ca, toActivate)
	if err != nil {
		t.Fatal(err)
	}
	newGrant := mustGrant(t, indexed, alias("test-after"))
	server.Close()
	restarted := openIndexTest(t, dir, nil)
	want = restarted.Devices(testWorkspace)
	dst := testDir(t)
	if err := ExportLegacy(dir, dst); err != nil {
		t.Fatal(err)
	}
	if err := ExportLegacy(dir, dst); !errors.Is(err, os.ErrExist) {
		t.Fatal("existing rollback directory reused", err)
	}
	requireError(t, ExportLegacy(dir, filepath.Join(dir, "inside")), ErrInvalid)
	if !reflect.DeepEqual(want, restarted.Devices(testWorkspace)) {
		t.Fatal("rollback mutated indexed source")
	}
	for _, name := range []string{"authority.pem", "links.json", "registry.json"} {
		st, err := os.Lstat(filepath.Join(dst, name))
		if err != nil || st.Mode().Perm() != 0600 {
			t.Fatalf("rollback %s is not private", name)
		}
		if name != "registry.json" && !bytes.Equal(registryBytes(t, dir, name), registryBytes(t, dst, name)) {
			t.Fatal("rollback replaced CA or workspace link")
		}
	}
	rollback := openTest(t, dst, nil)
	if !reflect.DeepEqual(want, rollback.Devices(testWorkspace)) || rollback.CAPEM() != ca {
		t.Fatal("rollback restored a stale snapshot")
	}
	server = testReceiver(t, rollback)
	_, err = Enroll(ctx, server.URL, ca, unspent.Token)
	requireError(t, err, ErrDenied)
	_, err = Enroll(ctx, server.URL, ca, newGrant.Token)
	if err != nil {
		t.Fatal("new pending grant lost in rollback", err)
	}
	requireError(t, send(revoked, "3"), ErrRevoked)
	requireError(t, send(newDevice, "3"), ErrRevoked)
	requireError(t, send(confirmed, "3"), ErrRevoked)
	if err := send(toActivate, "3"); err != nil {
		t.Fatal("current key lost in rollback", err)
	}
	if err := send(next, "4"); err != nil {
		t.Fatal("pending key lost in rollback", err)
	}
	requireError(t, send(toActivate, "3"), ErrRevoked)
}

func TestResumeInterruptedRegistryMigration(t *testing.T) {
	for _, step := range []string{"database", "marker", "mismatched-source", "stale-legacy"} {
		t.Run(step, func(t *testing.T) {
			dir := testDir(t)
			m := openTest(t, dir, nil)
			g := mustGrant(t, m, testSpec)
			before := registryBytes(t, dir, "registry.json")
			if step == "stale-legacy" {
				openIndexTest(t, dir, nil)
				if err := m.persist("registry.json", before); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := m.locked(func() error {
					state, err := m.decodeLegacy(before)
					if err != nil {
						return err
					}
					if err := m.stageIndex(state, digest(before)); err != nil {
						return err
					}
					switch step {
					case "marker":
						return m.persist("registry.json", m.marker())
					case "mismatched-source":
						delete(state.Grants, digest([]byte(g.Token)))
						return m.save(state)
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			expected := registryBytes(t, dir, "registry.json")
			if step == "mismatched-source" || step == "stale-legacy" {
				if _, err := OpenIndexed(dir, []string{"localhost"}, m.deliver); err == nil {
					t.Fatal("silently reused a stale grant or registry")
				}
				if !bytes.Equal(expected, registryBytes(t, dir, "registry.json")) {
					t.Fatal("inconsistent source was overwritten")
				}
				return
			}
			active := openIndexTest(t, dir, nil)
			if active.indexID != m.indexID {
				t.Fatal("recovery created a second registry")
			}
			s := testReceiver(t, active)
			if _, err := Enroll(t.Context(), s.URL, active.CAPEM(), g.Token); err != nil {
				t.Fatal(err)
			}
			_, err := Enroll(t.Context(), s.URL, active.CAPEM(), g.Token)
			requireError(t, err, ErrDenied)
		})
	}
}

func TestIndexRejectsUnsafeOrMismatchedFiles(t *testing.T) {
	for _, fault := range []string{"missing", "permissions", "symlink", "hardlink", "marker", "journal", "wal", "swapped", "authority", "links"} {
		t.Run(fault, func(t *testing.T) {
			dir := testDir(t)
			m := openIndexTest(t, dir, nil)
			mustGrant(t, m, testSpec)
			path := filepath.Join(dir, indexName)
			var err error
			switch fault {
			case "missing":
				err = os.Remove(path)
			case "permissions":
				err = os.Chmod(path, 0644)
			case "symlink":
				if err = os.Rename(path, path+".old"); err == nil {
					err = os.Symlink(path+".old", path)
				}
			case "hardlink":
				err = os.Link(path, path+".old")
			case "marker":
				err = m.persist("registry.json", append(m.marker(), '\n'))
			case "journal":
				err = os.Symlink(path, path+"-journal")
			case "wal":
				err = os.WriteFile(path+"-wal", []byte("bad"), 0600)
			case "swapped":
				unrelated := openIndexTest(t, testDir(t), nil)
				err = m.persist(indexName, registryBytes(t, unrelated.dir, indexName))
			case "authority":
				err = os.Remove(filepath.Join(dir, "authority.pem"))
			case "links":
				err = m.persist("links.json", []byte("null"))
			}
			if err != nil {
				t.Fatal(err)
			}
			before := registryBytes(t, dir, "registry.json")
			if _, err := OpenIndexed(dir, []string{"localhost"}, m.deliver); err == nil {
				t.Fatal("unsafe or mismatched files accepted")
			}
			if !bytes.Equal(before, registryBytes(t, dir, "registry.json")) {
				t.Fatal("silently replaced marker")
			}
			if err := ExportLegacy(dir, testDir(t)); err == nil {
				t.Fatal("exported an unusable registry")
			}
			if fault != "authority" && fault != "links" {
				if m.Devices(testWorkspace) != nil {
					t.Fatal("running receiver ignored replaced storage")
				}
			}
		})
	}
}
