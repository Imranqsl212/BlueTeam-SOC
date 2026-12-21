package team

import (
	"context"
	"errors"
	"strings"
	"testing"

	"bluesoc/internal/model"
)

func TestGrants(t *testing.T) {
	if err := validate(grants); err != nil {
		t.Fatal(err)
	}
	for i, bad := range [][]Grant{nil, {{"local", "viewer", "blue"}}, {{"actor", "admin", "*"}}, {{"actor", "viewer", ""}}, {{"a b", "viewer", "blue"}}, {{"a", "root", "blue"}}, {{"a", "analyst", "blue"}, {"a", "admin", "blue"}}} {
		if validate(bad) != ErrInvalid {
			t.Errorf("accepted invalid grant set %d", i)
		}
	}
}

func TestDecisionLimits(t *testing.T) {
	for i, p := range []Patch{
		{}, {Owner: ptr(strings.Repeat("x", 129))}, {Owner: ptr("a\x00")}, {Note: ptr("\n ")},
		{Note: ptr(strings.Repeat("é", 2049))}, {Note: ptr("\xff")}, {Disposition: ptr("other")},
	} {
		c := fixture()
		p.Version = c.Version
		if _, err := apply(&c, p); err != ErrInvalid {
			t.Errorf("accepted invalid patch %d", i)
		}
	}
	c := fixture()
	c.Notes = make([]string, 99)
	if _, err := apply(&c, Patch{Version: c.Version, Note: ptr(strings.Repeat("é", 2048))}); err != nil {
		t.Fatal(err)
	}
	if _, err := apply(&c, Patch{Version: c.Version, Note: ptr("overflow")}); err != ErrInvalid {
		t.Fatal("note cap")
	}
	if _, err := apply(&c, Patch{Version: 1, Note: ptr("old")}); err != ErrStale {
		t.Fatal("stale revision")
	}
}

func TestEvidenceFingerprint(t *testing.T) {
	c := fixture()
	d := fixture()
	d.Notes = nil
	d.Disposition = ""
	d.Owner = ""
	d.Version = 1
	if fingerprint(c) != fingerprint(d) {
		t.Fatal("digest includes local decisions")
	}
	for i, edit := range []func(*model.Case){
		func(c *model.Case) { c.Source = "another" }, func(c *model.Case) { c.Host = "other" },
		func(c *model.Case) { c.User = "" }, func(c *model.Case) { c.Workspace = "amber" },
		func(c *model.Case) { c.Start = c.End }, func(c *model.Case) { c.EventIDs[1] = "evt3" },
		func(c *model.Case) { c.Alerts[0].Reason = "changed" }, func(c *model.Case) { c.Alerts[0].Revision = "B" },
	} {
		d := fixture()
		edit(&d)
		if fingerprint(c) == fingerprint(d) {
			t.Errorf("ignored evidence change %d", i)
		}
	}
	for _, args := range [][2]string{{"*", strings.Repeat("a", 64)}, {"blue", strings.Repeat("z", 64)}, {"blue", "short"}} {
		if BindEvidence(context.Background(), nil, args[0], args[1]) != ErrInvalid {
			t.Fatal("invalid binding accepted")
		}
	}
}

func TestSafeErrors(t *testing.T) {
	if err := safeError(context.Background(), errors.New("private driver metadata")); err != ErrStore {
		t.Fatal("unsafe store error")
	}
}
