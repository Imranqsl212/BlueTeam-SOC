package app

import (
	"bytes"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/serviceexample"
)

func TestServiceCaseLinksUpgradeAndRestore(t *testing.T) {
	f := serviceFixture(t)
	const w = serviceTestSpace
	f.setup(w, "app", "nginx")
	f.setup("svc-separate")
	f.importSamples(w, "shop", serviceexample.Scenario(time.Now().Add(-time.Second)), "app", "nginx")
	var original serviceDetail
	f.call(w, "services/shop", nil, 200, &original)
	if len(original.Cases) != 1 {
		t.Fatal("missing case")
	}
	first := original.Cases[0]
	eventID := first.Case.EventIDs[0]
	_, err := f.s.DB.Exec("DROP TABLE service_case_events")
	projectionCheck(t, err)
	backup := filepath.Join(t.TempDir(), "previous.db")
	projectionCheck(t, f.s.Backup(t.Context(), backup))
	before, err := os.ReadFile(backup)
	projectionCheck(t, err)
	target := filepath.Join(t.TempDir(), "restored.db")
	projectionCheck(t, Restore(t.Context(), backup, target))
	store, err := Open(target, Seed{}, false)
	projectionCheck(t, err)
	defer store.DB.Close()
	for range 2 {
		projectionCheck(t, store.ConfigureServices(t.Context(), "", "lite", false, nil))
	}
	after, err := os.ReadFile(backup)
	projectionCheck(t, err)
	if !bytes.Equal(before, after) {
		t.Fatal("read-only backup changed")
	}
	g := serviceTest{t, store, store.Handler("127.0.0.1", http.NotFoundHandler())}
	var result servicePage
	path := "services/shop/events?context=" + eventID
	g.call(w, path, nil, 200, &result)
	if result.Related == nil || result.Related.Total != 1 || !slices.Equal(result.Related.IDs, []string{first.ID}) {
		t.Fatal("missing current reference after migration")
	}
	var indexed int
	projectionCheck(t, store.DB.QueryRow("SELECT count(*) FROM service_case_events WHERE w=?", w).Scan(&indexed))
	if indexed != len(first.Case.EventIDs) {
		t.Fatal("wrong migration count", indexed)
	}
	projectionCheck(t, checkServiceLinksSnapshot(t.Context(), store.DB))
	g.call("svc-separate", path, nil, 404, nil)
	g.call("svc-separate", "services/shop/cases?event_id="+eventID, nil, 404, nil)
	second := shopDefinition()
	second.ID = "other"
	g.call(w, "services", second, 200, nil)
	g.call(w, "services/other/cases?event_id="+eventID, nil, 404, nil)
	g.call(w, "services/other/events?context="+eventID, nil, 404, nil)
	for _, q := range []string{"", "x&event_id=y", strings.Repeat("z", 129)} {
		g.call(w, "services/shop/cases?event_id="+q, nil, 400, nil)
	}
}

func TestServiceCaseLinksCursorsAndScope(t *testing.T) {
	const w = serviceTestSpace
	const path = "services/shop/cases?event_id="
	f := liveFixture(t, "nginx", "app")
	issue := f.incidentTraining()
	ids := issue.Case.EventIDs
	// Several rules can cite the same observation. Expand only the test
	// journal to exercise pagination independently of detector thresholds.
	projectionCheck(t, f.s.transaction(t.Context(), func(tx *sql.Tx) error {
		for i := range 56 {
			id := fmt.Sprintf("case-%024x", i+1)
			if _, err := tx.Exec(`INSERT INTO incidents(w,id,version,data)
                SELECT w,?1,version,json_set(data,'$.id',?1) FROM incidents WHERE w=?2 AND id=?3`, id, w, issue.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO service_cases(w,sid,id,rule,route,info)
                SELECT w,sid,?1,rule,route,json_set(info,'$.id',?1) FROM service_cases WHERE w=?2 AND id=?3`, id, w, issue.ID); err != nil {
				return err
			}
			if err := updateServiceLinks(tx, w, id, nil, ids); err != nil {
				return err
			}
		}
		return nil
	}))
	var context servicePage
	f.call(w, "services/shop/events?context="+ids[0], nil, 200, &context)
	if context.Related == nil || context.Related.Total != 57 || len(context.Related.IDs) != 50 {
		t.Fatal("uncapped or incomplete links")
	}
	var first, second casePage
	f.call(w, path+ids[0], nil, 200, &first)
	if first.Total != 57 || len(first.Cases) != 50 || first.Next == "" {
		t.Fatal("missing first page")
	}
	for i, issue := range first.Cases {
		if issue.ID != context.Related.IDs[i] {
			t.Fatal("context priority differs")
		}
	}
	f.call(w, path+ids[0]+"&cursor="+first.Next, nil, 200, &second)
	if len(second.Cases) != 7 || second.Next != "" {
		t.Fatal("missing tail")
	}
	for _, c := range second.Cases {
		if slices.Contains(context.Related.IDs, c.ID) {
			t.Fatal("repeated case")
		}
	}
	for _, q := range []string{ids[1], ids[0] + "&scope=training", ids[0] + "&state=open"} {
		f.call(w, path+q+"&cursor="+first.Next, nil, 409, nil)
	}
	// Simulate a superseding assessment retiring a link. Earlier retention
	// pins survive. A failed transaction leaves the current links intact.
	projectionCheck(t, f.s.transaction(t.Context(), func(tx *sql.Tx) error {
		return updateServiceLinks(tx, w, issue.ID, ids, ids[1:])
	}))
	var reduced casePage
	f.call(w, path+ids[0], nil, 200, &reduced)
	if reduced.Total != 56 {
		t.Fatal("stale case in current links")
	}
	var pinned int
	projectionCheck(t, f.s.DB.QueryRow("SELECT count(*) FROM service_evidence WHERE w=? AND id=?", w, ids[0]).Scan(&pinned))
	if pinned != 1 {
		t.Fatal("earlier evidence was unpinned")
	}
	if err := f.s.transaction(t.Context(), func(tx *sql.Tx) error {
		return updateServiceLinks(tx, w, issue.ID, ids[1:], []string{"absent"})
	}); err == nil {
		t.Fatal("missing event accepted")
	}
	var retained casePage
	f.call(w, path+ids[1], nil, 200, &retained)
	if retained.Total != 57 {
		t.Fatal("failed update lost current link")
	}
}
