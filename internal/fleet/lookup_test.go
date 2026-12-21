package fleet

import (
	"crypto/ed25519"
	"errors"
	"testing"
	"time"
)

func TestEnrollmentStatusAcrossRegistryBackends(t *testing.T) {
	for _, indexed := range []bool{false, true} {
		name := "file"
		if indexed {
			name = "indexed"
		}
		t.Run(name, func(t *testing.T) {
			var m *Manager
			if indexed {
				m = openIndexTest(t, testDir(t), nil)
			} else {
				m = openTest(t, testDir(t), nil)
			}
			spec := testSpec
			spec.Alias = "status-pending"
			grant := mustGrant(t, m, spec)
			hash := digest([]byte(grant.Token))

			devices, pending, err := m.EnrollmentStatus(testWorkspace, spec.Alias, hash)
			if err != nil || !pending || len(devices) != 0 {
				t.Fatalf("new grant status = devices %d, pending %t, err %v", len(devices), pending, err)
			}
			devices, pending, err = m.EnrollmentStatus(testWorkspace, spec.Alias, hash)
			if err != nil || !pending || len(devices) != 0 {
				t.Fatalf("repeat status changed the grant: devices %d, pending %t, err %v", len(devices), pending, err)
			}
			for _, tc := range []struct{ workspace, alias, hash string }{
				{"other-workspace", spec.Alias, hash},
				{testWorkspace, "other-alias", hash},
				{testWorkspace, spec.Alias, digest([]byte("unknown"))},
			} {
				got, active, err := m.EnrollmentStatus(tc.workspace, tc.alias, tc.hash)
				if err != nil || active || len(got) != 0 {
					t.Errorf("mismatched grant status = devices %d, pending %t, err %v", len(got), active, err)
				}
			}

			replacement := mustGrant(t, m, spec)
			_, active, err := m.EnrollmentStatus(testWorkspace, spec.Alias, hash)
			if err != nil || active {
				t.Fatalf("replaced grant remains active: %t, %v", active, err)
			}
			newHash := digest([]byte(replacement.Token))
			_, active, err = m.EnrollmentStatus(testWorkspace, spec.Alias, newHash)
			if err != nil || !active {
				t.Fatalf("replacement grant is not active: %t, %v", active, err)
			}
			deadline, err := time.Parse(time.RFC3339Nano, replacement.ExpiresAt)
			if err != nil {
				t.Fatal(err)
			}
			m.mu.Lock()
			m.now = func() time.Time { return deadline }
			m.mu.Unlock()
			_, active, err = m.EnrollmentStatus(testWorkspace, spec.Alias, newHash)
			if err != nil || active {
				t.Fatalf("exact-deadline grant remains active: %t, %v", active, err)
			}

			consumedSpec := testSpec
			consumedSpec.Alias = "status-consumed"
			consumed := mustGrant(t, m, consumedSpec)
			key := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
			if _, err := m.enroll(consumed.Token, key.Public().(ed25519.PublicKey)); err != nil {
				t.Fatal(err)
			}
			deviceID := Grant{Token: consumed.Token}.ExpectedDeviceID()
			devices, active, err = m.EnrollmentStatus(testWorkspace, consumedSpec.Alias, digest([]byte(consumed.Token)))
			if err != nil || active || len(devices) != 1 || devices[0].ID != deviceID {
				t.Fatalf("consumed grant status = devices %d, pending %t, err %v", len(devices), active, err)
			}
			if err := m.Revoke(testWorkspace, deviceID); err != nil {
				t.Fatal(err)
			}
			devices, active, err = m.EnrollmentStatus(testWorkspace, consumedSpec.Alias, digest([]byte(consumed.Token)))
			if err != nil || active || len(devices) != 0 {
				t.Fatalf("revoked device status = devices %d, pending %t, err %v", len(devices), active, err)
			}
		})
	}
}

func TestEnrollmentStatusRejectsMalformedIdentity(t *testing.T) {
	m := openTest(t, testDir(t), nil)
	if _, _, err := m.EnrollmentStatus(testWorkspace, testSpec.Alias, "token"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("malformed token digest: %v", err)
	}
}
