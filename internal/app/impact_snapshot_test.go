package app

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Both revisions match the same kind of event. Their activation boundaries
// and revision IDs must survive replacement, including for late arrivals.
func impactSnapshotFixture(t *testing.T) (*serviceTest, time.Time, impactSummary) {
	t.Helper()
	f, end, saved := impactGatewayCase(t)
	const w = serviceTestSpace
	other := shopDefinition()
	other.ID, other.Domain = "other", "other.test"
	f.call(w, "services", other, 200, nil)
	in := impactRequest{CaseID: saved.CaseID, Scope: "case", Rule: saved.Rule}
	var active impactSummary
	for i := range 2 {
		active = activateImpact(t, f.s, w, runImpact(t, f.s, w, in), 200)
		if active.Through != int64(33+4*i) {
			t.Fatal("unexpected activation position")
		}
		late := apiMinuteRows(end.Add(-time.Duration(5+i)*time.Minute), 2, 1, false, 5000+100*i)
		f.importSamples(w, "shop", late, "nginx", "app")
		in.Rule = strings.Replace(saved.Rule, "title: ", "title: Revised ", 1)
	}
	return f, end, active
}

func restoreImpactFixture(t *testing.T, f *serviceTest) *serviceTest {
	t.Helper()
	dir := t.TempDir()
	src, dest := filepath.Join(dir, "saved.db"), filepath.Join(dir, "restored.db")
	projectionCheck(t, f.s.Backup(t.Context(), src))
	projectionCheck(t, Restore(t.Context(), src, dest))
	s, err := Open(dest, Seed{}, false)
	projectionCheck(t, err)
	t.Cleanup(func() { s.DB.Close() })
	projectionCheck(t, s.ConfigureServices(t.Context(), "", "lite", false, nil))
	return &serviceTest{t, s, s.Handler("127.0.0.1", http.NotFoundHandler())}
}

func TestImpactSnapshotRestoresReplacedFiltersAndPositions(t *testing.T) {
	const w = serviceTestSpace
	f, end, active := impactSnapshotFixture(t)
	// Evict both reports through the normal bounded comparison history.
	for range impactKeep {
		runImpact(t, f.s, w, impactRequest{CaseID: active.CaseID, Scope: "case", Rule: serviceAPIFilter("/api/orders")})
	}
	f.call(w, "rule-impact/"+active.ID, nil, 404, nil)
	read := func(f *serviceTest) (filterSummary, eventPath) {
		t.Helper()
		var list []filterSummary
		f.call(w, "rule-impact/monitors", nil, 200, &list)
		if len(list) != 1 || list[0].Revision != active.ID || list[0].Through != 37 ||
			list[0].Matches != 1 || len(list[0].Recent) != 1 {
			t.Fatal("wrong active revision or match count")
		}
		var trace eventPath
		f.call(w, "services/shop/trace?id="+list[0].Recent[0], nil, 200, &trace)
		if trace.Position != 38 || trace.Stored == "" || trace.Projected == "" {
			t.Fatal("missing insertion clocks or journal position")
		}
		var positions string
		projectionCheck(t, f.s.DB.QueryRow(`SELECT group_concat(position,',') FROM
			(SELECT position FROM service_filter_matches WHERE w=? ORDER BY position)`, w).Scan(&positions))
		if positions != "34,38" {
			t.Fatal("lost or replayed a match from an earlier revision")
		}
		return list[0], trace
	}
	want, prior := read(f)
	copy := restoreImpactFixture(t, f)
	got, restored := read(copy)
	if encode(got) != encode(want) || restored.Stored != prior.Stored || restored.Projected != prior.Projected ||
		restored.Received != prior.Received || restored.Reference != prior.Reference {
		t.Fatal("restored filter or event trace changed")
	}
	rows := apiMinuteRows(end.Add(-7*time.Minute), 2, 1, false, 6000)
	for range 2 {
		copy.importSamples(w, "shop", rows, "nginx", "app")
	}
	var list []filterSummary
	copy.call(w, "rule-impact/monitors", nil, 200, &list)
	if len(list) != 1 || list[0].Matches != 2 || len(list[0].Recent) != 2 || list[0].Recent[1] != got.Recent[0] {
		t.Fatal("restored filter did not continue exactly once")
	}
	// Retired events lose their matches and paths. The surviving suffix
	// keeps its original positions and the activation is still meaningful.
	copy.ageReceipts(time.Now().UTC().Add(-48 * time.Hour))
	if expired := copy.expire(copy.reviewAge(24)); expired.Expired == 0 {
		t.Fatal("expected some unpinned observations to expire")
	}
	next := restoreImpactFixture(t, copy)
	next.call(w, "rule-impact/monitors", nil, 200, &list)
	if len(list) != 1 || list[0].Revision != active.ID || list[0].Through != 37 || list[0].Matches != 0 {
		t.Fatal("retirement invalidated the filter or kept expired matches")
	}
	read(f)
}

func TestImpactSnapshotAcceptsEarlierCatalogs(t *testing.T) {
	for _, paths := range []bool{false, true} {
		name := "before paths"
		if paths {
			name = "before filters"
		}
		t.Run(name, func(t *testing.T) {
			const w = serviceTestSpace
			f, end, saved := impactGatewayCase(t)
			_, err := f.s.DB.Exec("DROP TABLE service_filter_matches; DROP TABLE service_filters")
			projectionCheck(t, err)
			if !paths {
				_, err = f.s.DB.Exec("DROP TABLE service_event_path")
				projectionCheck(t, err)
			}
			copy := restoreImpactFixture(t, f)
			var old eventPath
			copy.call(w, "services/shop/trace?id="+saved.Positive[0], nil, 200, &old)
			if (old.Position > 0) != paths || (old.Stored != "") != paths || (old.Projected != "") != paths {
				t.Fatal("legacy trace was rewritten")
			}
			c := runImpact(t, copy.s, w, impactRequest{CaseID: saved.CaseID, Scope: "case", Rule: saved.Rule})
			activateImpact(t, copy.s, w, c, 200)
			copy.importSamples(w, "shop", apiMinuteRows(end.Add(-5*time.Minute), 2, 1, false, 5000), "nginx", "app")
			next := restoreImpactFixture(t, copy)
			var list []filterSummary
			next.call(w, "rule-impact/monitors", nil, 200, &list)
			if len(list) != 1 || list[0].Through != 33 || list[0].Matches != 1 {
				t.Fatal("upgrade did not preserve the original observation boundary")
			}
		})
	}
}

func TestImpactSnapshotRejectsInconsistentCopies(t *testing.T) {
	f, _, _ := impactSnapshotFixture(t)
	good := filepath.Join(t.TempDir(), "verified.db")
	projectionCheck(t, f.s.Backup(t.Context(), good))
	before, err := os.ReadFile(good)
	projectionCheck(t, err)
	for _, tc := range []struct{ name, query string }{
		{"recorded position", "UPDATE service_event_path SET position=2 WHERE position=1"},
		{"stored clock", "UPDATE service_event_path SET stored='unknown'"},
		{"projection clock", "UPDATE service_event_path SET projected=''"},
		{"missing matched path", "DELETE FROM service_event_path WHERE position=38"},
		{"active rule", "UPDATE service_filters SET rule=replace(rule,'5xx','4xx')"},
		{"rule identity", "UPDATE service_filters SET rule_id='other'"},
		{"active boundary", "UPDATE service_filters SET through=through-1"},
		{"decision attribution", "UPDATE service_filters SET reviewer='another'"},
		{"missing monitor", "DELETE FROM service_filters"},
		{"moved monitor", "UPDATE service_filters SET sid='other'"},
		{"future activation", "UPDATE service_history SET details=json_set(details,'$.through',99) WHERE action='filter_activated'"},
		{"past digest", "UPDATE service_filter_matches SET digest=lower(hex(zeroblob(32))) WHERE position=34"},
		{"other service", "UPDATE service_filter_matches SET sid='other' WHERE position=38"},
		{"wrong order", "UPDATE service_filter_matches SET position=position+1"},
		{"missing match", "DELETE FROM service_filter_matches WHERE position=38"},
		{"wrong revision", `UPDATE service_filter_matches SET revision=(SELECT revision FROM service_filters),
			digest=(SELECT digest FROM service_filters) WHERE position=34`},
		{"successful request", `UPDATE service_filter_matches SET id=(SELECT id FROM service_event_path WHERE position=39),
			position=39 WHERE position=38`},
		{"extra match", `INSERT INTO service_filter_matches SELECT f.w,f.sid,p.id,f.revision,p.position,f.digest
			FROM service_filters f JOIN service_event_path p USING(w) WHERE p.position=1`},
		{"partial filter schema", "DROP TABLE service_filter_matches"},
		{"missing filter schema", "DROP TABLE service_filter_matches; DROP TABLE service_filters"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "copy.db")
			projectionCheck(t, os.WriteFile(src, before, 0600))
			copy, err := Open(src, Seed{}, false)
			projectionCheck(t, err)
			result, err := copy.DB.Exec(tc.query)
			projectionCheck(t, copy.DB.Close())
			projectionCheck(t, err)
			changed, err := result.RowsAffected()
			if err != nil || changed == 0 && !strings.HasPrefix(tc.query, "DROP") {
				t.Fatal("fixture did not change")
			}
			out := t.TempDir()
			if err = Restore(t.Context(), src, filepath.Join(out, "published.db")); err == nil {
				t.Fatal("accepted an inconsistent snapshot")
			}
			files, err := os.ReadDir(out)
			if err != nil || len(files) != 0 {
				t.Fatal("published a partial copy")
			}
		})
	}
	after, err := os.ReadFile(good)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("verified backup changed")
	}
}
