package app

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"bluesoc/internal/fleet"
	"bluesoc/internal/ingest"
	"bluesoc/internal/readers"
)

// Before clock repair, the trailing Z sorted after every fractional digit.
// Reproduce the old projection in a private test database only.
const legacyReceiptTrigger = `
DROP TABLE IF EXISTS fleet_clock_v2;
DROP TRIGGER IF EXISTS fleet_stat_event;
CREATE TRIGGER fleet_stat_event AFTER INSERT ON events
 WHEN NEW.w GLOB 'fleet-*' AND EXISTS (SELECT 1 FROM fleet_totals WHERE w=NEW.w)
 BEGIN
   UPDATE fleet_totals SET events=events+1 WHERE w=NEW.w;
   INSERT INTO fleet_stats(w,device,events,last_event,verified_at)
   VALUES (NEW.w,substr(NEW.id,1,32),1,json_extract(NEW.data,'$.ingested'),
     CASE WHEN json_extract(NEW.data,'$.kind')='connection_test'
          THEN json_extract(NEW.data,'$.ingested') ELSE '' END)
   ON CONFLICT(w,device) DO UPDATE SET events=events+1,
     last_event=max(last_event,excluded.last_event), verified_at=max(verified_at,excluded.verified_at);
 END;`

func TestFleetReceiptClocks(t *testing.T) {
	for _, mode := range []string{"incremental", "backfill", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			s, device := healthStore(t, t.TempDir())
			other := device // Reuse the same device ID in a separate workspace.
			other.Workspace = "fleet-other-clock"
			if _, err := s.DB.Exec("INSERT INTO spaces SELECT ?,source,a,b,summary FROM spaces WHERE w=?", other.Workspace, device.Workspace); err != nil {
				t.Fatal(err)
			}
			install := func(d fleet.Device) {
				t.Helper()
				if err := s.transaction(t.Context(), func(tx *sql.Tx) error {
					return installFleetAggregates(tx, d.Workspace)
				}); err != nil {
					t.Fatal(err)
				}
			}
			install(other)
			if mode == "legacy" {
				if _, err := s.DB.Exec(legacyReceiptTrigger); err != nil {
					t.Fatal(err)
				}
			}
			put := func(d fleet.Device, seq int, stamp string, verification bool) {
				t.Helper()
				row := fleetRow(d, seq, "connection_test", nil)
				if !verification {
					row = healthSample(d, seq, nil)
				}
				text, err := readers.Convert("endpoint", string(row)+"\n")
				if err != nil {
					t.Fatal(err)
				}
				cfg := ingest.Settings{Workspace: d.Workspace, Source: fleetSource}
				arrivals := map[string]string{fmt.Sprintf("%s:%d", d.ID, seq): stamp}
				if err := s.transaction(t.Context(), func(tx *sql.Tx) error {
					sum, err := loadStamped(tx, cfg, strings.NewReader(text), "", "", arrivals)
					if err == nil && sum.Accepted != 1 {
						return fmt.Errorf("accepted %d rows, expected one", sum.Accepted)
					}
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}
			check := func(d fleet.Device, count int, last, verified string) {
				t.Helper()
				page := deviceMap(d)
				if err := s.transaction(t.Context(), func(tx *sql.Tx) error {
					return readFleetPage(t.Context(), tx, d.Workspace, page)
				}); err != nil {
					t.Fatal(err)
				}
				got := page[d.ID]
				if got.Events != count || got.LastEvent != last || got.VerifiedAt != verified {
					t.Fatalf("%s: records %d, received %q, verified %q, want %d, %q, %q", d.Workspace, got.Events, got.LastEvent, got.VerifiedAt, count, last, verified)
				}
			}
			evidence := func() string {
				t.Helper()
				var data string
				err := s.DB.QueryRow(`SELECT group_concat(hex(data)||':'||hex(raw),'|') FROM
                    (SELECT e.data,o.raw FROM events e JOIN originals o USING(w,id) ORDER BY e.rowid)`).Scan(&data)
				if err != nil {
					t.Fatal(err)
				}
				return hash(data)
			}
			const base = "2026-02-04T12:05:10"
			const peer = "2026-02-04T12:05:11"
			put(other, 1, peer+".2Z", true)
			put(other, 2, peer+".23Z", true)
			put(device, 1, base+"Z", true)
			put(device, 2, base+".1Z", true)
			if mode == "incremental" {
				check(device, 2, base+".1Z", base+".1Z")
			}
			put(device, 3, base+".18Z", true)
			put(device, 4, base+".180000001Z", false)
			put(device, 5, base+".12Z", true) // Older receipt arrives last.
			if mode == "legacy" {
				check(device, 5, base+"Z", base+"Z")
				check(other, 2, peer+".2Z", peer+".2Z")
			}
			before := evidence()
			if mode == "backfill" {
				if _, err := s.DB.Exec("DELETE FROM fleet_totals WHERE w=?", device.Workspace); err != nil {
					t.Fatal(err)
				}
			}
			if mode != "incremental" {
				install(device)
				install(other)
			}
			check(device, 5, base+".180000001Z", base+".18Z")
			check(other, 2, peer+".23Z", peer+".23Z")
			install(device)
			install(other)
			if evidence() != before {
				t.Fatal("repair changed the normalized events or their original bytes")
			}
			put(device, 6, base+".3Z", true)
			put(device, 7, base+".31Z", true)
			check(device, 7, base+".31Z", base+".31Z")
			check(other, 2, peer+".23Z", peer+".23Z")
		})
	}
}

func TestFleetCommitClockRepair(t *testing.T) {
	s, d := healthStore(t, t.TempDir())
	const base = "2026-02-04T12:05:10"
	put := func(stamp string) {
		t.Helper()
		if _, err := s.DB.Exec("INSERT INTO audit(stamp,w,actor,action) VALUES(?,?,?,'fleet ingest')", stamp, d.Workspace, d.ID); err != nil {
			t.Fatal(err)
		}
	}
	read := func(n int, want string) {
		t.Helper()
		h, err := s.IngestionHealthReport(t.Context(), d.Workspace)
		if err != nil || h.CommitCount != n || h.LastCommit != want {
			t.Fatalf("got commits=%d time=%s err=%v, want %d %s", h.CommitCount, h.LastCommit, err, n, want)
		}
	}
	put(base + "Z")
	put(base + ".1Z")
	put(base + ".12Z")
	put(base + ".119999999Z")
	read(4, base+".12Z")
	if _, err := s.DB.Exec(`DROP TABLE IF EXISTS fleet_clock_v2;
		DROP TRIGGER fleet_commit_insert;
		CREATE TRIGGER fleet_commit_insert AFTER INSERT ON audit
		WHEN NEW.w GLOB 'fleet-*' AND NEW.action IN ('sync file','fleet ingest')
		BEGIN
		 UPDATE fleet_commits SET commits=commits+1,last_commit=max(last_commit,NEW.stamp) WHERE w=NEW.w;
		END;
		UPDATE fleet_commits SET last_commit=? WHERE w=?`, base+"Z", d.Workspace); err != nil {
		t.Fatal(err)
	}
	install := func() {
		t.Helper()
		if err := s.transaction(t.Context(), func(tx *sql.Tx) error { return installFleetAggregates(tx, d.Workspace) }); err != nil {
			t.Fatal(err)
		}
	}
	install()
	read(4, base+".12Z")
	put(base + ".120000001Z")
	read(5, base+".120000001Z")
	if _, err := s.DB.Exec("DROP TRIGGER fleet_commit_insert; DROP TABLE fleet_commits"); err != nil {
		t.Fatal(err)
	}
	read(5, base+".120000001Z")
	install()
	install()
	read(5, base+".120000001Z")
}
