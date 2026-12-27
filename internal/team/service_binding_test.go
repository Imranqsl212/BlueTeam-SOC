package team

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/serviceid"
)

func TestServiceBindingScope(t *testing.T) {
	const target = "svc-main"
	if err := checkServiceBinding(t.Context(), nil, target); err != nil {
		t.Fatal("ordinary service imports should have no Fleet grant dependency")
	}
	for _, params := range [][3]string{
		{"", liveTestWorkspace, target}, {"local", liveTestWorkspace, target}, {"operator", "other", target},
		{"operator", liveTestWorkspace, "svc-other"}, {"operator", target, target},
	} {
		ctx := WithServiceBinding(t.Context(), params[0], params[1], params[2])
		if !errors.Is(checkServiceBinding(ctx, nil, target), ErrDenied) {
			t.Fatal("unexpected grant scope")
		}
	}
}

func TestServiceBindingRevocation(t *testing.T) {
	const admin, target, owner = "link-admin", "svc-main", "owner"
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	db, other := clients(t, ctx)
	check(t, Migrate(ctx, db))
	check(t, BindLive(ctx, db, liveTestWorkspace, liveTestAuthority, liveTestRules))
	check(t, BindService(ctx, db, target, liveTestAuthority, liveTestRules))
	check(t, Seed(ctx, db, []Grant{
		{admin, "admin", liveTestWorkspace}, {admin, "admin", target}, {owner, "admin", liveTestWorkspace}, {owner, "admin", target},
		{"limited", "viewer", liveTestWorkspace}, {"limited", "admin", target},
	}))
	scoped := WithServiceBinding(ctx, admin, liveTestWorkspace, target)
	prefix := serviceid.Prefix(target, "shop", "lab")
	appendRow := func(c context.Context, tag string, want error) {
		t.Helper()
		id := prefix + ":svc-" + strings.Repeat(tag, 64)
		data := fmt.Sprintf(`{"id":%q,"host":"shop","service":"shop","source_id":"node","product":"bluesoc-service","environment":"lab","kind":"heartbeat"}`, id)
		_, err := AppendService(c, db, target, "shop", "lab", []LiveRow{{ID: id, Raw: []byte(data)}})
		if !errors.Is(err, want) {
			t.Fatalf("append got %v, expected %v", err, want)
		}
	}
	appendRow(WithServiceBinding(ctx, "limited", liveTestWorkspace, target), "a", ErrDenied)
	appendRow(WithServiceBinding(ctx, admin, liveTestWorkspace, "svc-other"), "a", ErrDenied)
	appendRow(scoped, "a", nil)

	// A second transaction cannot change either row until this transfer
	// finishes. SKIP LOCKED gives a deterministic check without timeouts.
	tx, err := db.BeginTx(ctx, nil)
	check(t, err)
	defer tx.Rollback()
	check(t, checkServiceBinding(scoped, tx, target))
	unlocked := func(want int) {
		t.Helper()
		var n int
		check(t, other.QueryRowContext(ctx, `SELECT count(*) FROM
		  (SELECT actor FROM bluesoc_team.grants WHERE actor=$1 FOR UPDATE SKIP LOCKED) AS available`, admin).Scan(&n))
		if n != want {
			t.Fatalf("unlocked grants=%d want %d", n, want)
		}
	}
	unlocked(0)
	check(t, tx.Commit())
	unlocked(2)
	policy := map[string]string{admin: "admin", owner: "admin"}
	for _, w := range []string{liveTestWorkspace, target} {
		members, err := Members(ctx, db, owner, w, policy)
		check(t, err)
		var revision string
		for _, m := range members {
			if m.Actor == admin {
				revision = m.Revision
			}
		}
		removed, err := ChangeAccess(ctx, other, owner, w, policy, AccessChange{Actor: admin, Role: "revoked", Reason: "pause the test transfer", Revision: revision})
		check(t, err)
		appendRow(scoped, "b", ErrDenied)
		head, err := LiveHead(ctx, db, target)
		check(t, err)
		if head != 1 {
			t.Fatal("denied transfer advanced the service journal")
		}
		_, err = ChangeAccess(ctx, other, owner, w, policy, AccessChange{Actor: admin, Role: "admin", Reason: "resume the test transfer", Revision: removed.Revision})
		check(t, err)
	}
	appendRow(scoped, "b", nil)
	head, err := LiveHead(ctx, db, target)
	check(t, err)
	if head != 2 {
		t.Fatal("restored grants did not permit the next record")
	}
}
