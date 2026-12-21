package app

import (
	"database/sql"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLibrary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "library.db")
	s, err := Open(path, Seed{}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.DB.Close() })
	stamp := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	err = s.transaction(t.Context(), func(tx *sql.Tx) error {
		for _, w := range []string{"a", "b"} {
			if _, err := tx.Exec(`INSERT INTO spaces VALUES(?,'test','','','{}')`, w); err != nil {
				return err
			}
		}
		for i, e := range []struct{ w, id, host string }{
			{"a", "one", "X"}, {"a", "two", "Y"}, {"a", "three", "X"}, {"b", "four", "X"},
		} {
			ts := stamp.Add(time.Duration(i) * time.Nanosecond).Format("2006-01-02T15:04:05.000000000Z")
			if _, err := tx.Exec("INSERT INTO events VALUES(?,?,?,?,?)", e.w, e.id, ts, "hash", encode(obj{"host": e.host})); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	call := func(w, data string, valid bool) collection {
		t.Helper()
		method := "GET"
		if data != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, "/api/v1/library", strings.NewReader(data))
		var got any
		err := s.transaction(t.Context(), func(tx *sql.Tx) error {
			var e error
			got, e = library(tx, w, r)
			return e
		})
		if (err == nil) != valid {
			t.Fatalf("library(%q, %q) expected valid=%t, err=%v", w, data, valid, err)
		}
		if valid {
			return got.(collection)
		}
		return collection{}
	}
	g := call("a", "", true)
	if len(g.Hosts) != 2 || g.Hosts[0].Host != "X" || g.Hosts[0].Count != 2 ||
		g.Hosts[0].Last != stamp.Add(2*time.Nanosecond).Format(time.RFC3339Nano) || g.Hosts[0].Age < 3600 {
		t.Fatal(g.Hosts)
	}
	search := `{"kind":"search","name":"one","filters":{"q":"process","host":"X","from":"2026-03-10T09:00:00Z","device":"sensor-1","rule":"rule-1","source":"test"}}`
	mark := `{"kind":"bookmark","name":"one"}`
	remove := `{"kind":"bookmark","name":"one","remove":true}`
	call("a", search, true)
	call("a", mark, true)
	call("a", mark, true)
	call("b", mark, false)
	call("b", remove, true)
	for _, invalid := range []string{
		search,
		`{"kind":"search","name":"missing filters"}`,
		`{"kind":"search","name":"bad","filters":{"cursor":"x"}}`,
		`{"kind":"search","name":"bad","filters":{"rule":""}}`,
		`{"kind":"search","name":"bad","filters":{"device_id":"unsupported alias"}}`,
		`{"kind":"search","name":"bad","filters":{"from":"today"}}`,
		`{"kind":"search","name":"bad","filters":{"from":"2026-03-10T09:00:00Z","to":"2026-03-10T09:05:00+02:00"}}`,
		`{"kind":"bookmark","name":"one","filters":{"host":"Y"}}`,
		`{"kind":"bookmark","name":"four"}`,
		`{"kind":"bookmark","name":"one","workspace":"b"}`,
		`{"kind":"other","name":"one"}`,
	} {
		call("a", invalid, false)
	}
	if got := call("b", "", true); len(got.Items) != 0 || len(got.Hosts) != 1 || got.Hosts[0].Count != 1 {
		t.Fatal(got)
	}
	if err = s.DB.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path, Seed{}, false)
	if err != nil {
		t.Fatal(err)
	}
	s = reopened
	g = call("a", "", true)
	if len(g.Items) != 2 || g.Items[0].Kind != "bookmark" || g.Items[1].Filters["host"] != "X" ||
		g.Items[1].Filters["device"] != "sensor-1" || g.Items[1].Filters["rule"] != "rule-1" || g.Items[1].Filters["source"] != "test" {
		t.Fatal(g.Items)
	}
	if len(call("a", remove, true).Items) != 1 {
		t.Fatal("bookmark removal failed")
	}
	if len(call("a", `{"kind":"search","name":"one","remove":true}`, true).Items) != 0 {
		t.Fatal("search removal failed")
	}
}
