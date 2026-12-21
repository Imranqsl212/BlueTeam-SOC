package app

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
	"bluesoc/internal/readers"
)

// Poll temporary copies of the synthetic samples only. No log daemon,
// network source, credential or platform collector participates here.
func TestConnectorImportAndFollow(t *testing.T) {
	for _, m := range readers.Manifests() {
		t.Run(m.ID, func(t *testing.T) {
			dir := t.TempDir()
			db, path := filepath.Join(dir, "workspace.db"), filepath.Join(dir, "selected.log")
			s := snapshotFixture(t, db)
			sample, err := os.ReadFile(filepath.Join("../readers", m.Sample))
			if err != nil {
				t.Fatal(err)
			}
			body := string(sample)
			lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
			n := len(lines)
			if n == 0 || !strings.HasSuffix(body, "\n") {
				t.Fatal("expected complete records")
			}
			const source = "test-source"
			h := s.Handler("127.0.0.1", http.NotFoundHandler())
			post := func(w, data string, appendRows bool) (int, string, ingest.Summary) {
				t.Helper()
				res := inferenceRequest(t.Context(), h, w, "POST", "imports", "", obj{"source": source, "format": m.ID, "data": data, "append": appendRows})
				var result struct {
					Workspace string
					Summary   ingest.Summary
				}
				if err := decode(res.Body.String(), &result); err != nil {
					t.Fatal(err)
				}
				return res.Code, result.Workspace, result.Summary
			}
			status, local, sum := post(Demo, body, false)
			if status != 200 || !strings.HasPrefix(local, "local-") || sum.Accepted != n {
				t.Fatalf("import status %d, accepted %d", status, sum.Accepted)
			}
			if status, _, sum := post(local, body, true); status != 200 || sum.Duplicates != n {
				t.Fatalf("append status %d, duplicates %d", status, sum.Duplicates)
			}
			if status, _, _ := post(local, body+"invalid\n", true); status != 400 {
				t.Fatalf("malformed import returned %d", status)
			}
			verify := func(w string) {
				t.Helper()
				filters := url.Values{"source": {source}}
				if m.ID == "endpoint" {
					filters.Set("device", "0123456789abcdef0123456789abcdef")
				}
				res := inferenceRequest(t.Context(), h, w, "GET", "events?"+filters.Encode(), "", nil)
				var page struct {
					Events []model.Event
					Next   string
				}
				if res.Code != 200 || decode(res.Body.String(), &page) != nil || len(page.Events) != n || page.Next != "" {
					t.Fatalf("search status %d, rows %d", res.Code, len(page.Events))
				}
				seen := map[string]bool{}
				for _, e := range page.Events {
					original, _ := e.Attrs["original"].(string)
					if e.Workspace != w || e.Source != source || e.Attrs["reader"] != m.ID+"/1" || !slices.Contains(lines, original) || seen[original] || e.Attrs["original_sha256"] != hash(original) {
						t.Fatal("source, reader, original or digest changed")
					}
					seen[original] = true
				}
			}
			verify(local)
			syncWrite(t, path, body)
			preview, err := s.SyncFile(t.Context(), path, m.ID, source, 500, false)
			if err != nil || preview.Committed || preview.Summary.Accepted != n || preview.Workspace == local {
				t.Fatal("bad preview", err)
			}
			w := preview.Workspace
			checkSync(t, s, w, "", 0, 0, 0)
			// A pending line is intentionally a replay. On completion it
			// advances the byte cursor but never duplicates the event.
			pending := body + lines[0]
			completed := pending + "\n"
			syncWrite(t, path, pending)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			step := 0
			err = s.FollowFile(ctx, path, m.ID, source, 500, 100*time.Millisecond, func(v SyncFollowStatus) {
				r := v.Report
				if step != 1 && (v.State != "connected" || r.Workspace != w) {
					t.Fatalf("unexpected source state at %d: %v", step, v.State)
				}
				switch step {
				case 0:
					if !r.Committed || !r.Partial || r.Before != 0 || r.Through != n || r.Summary.Accepted != n {
						t.Fatal("bad initial commit", r)
					}
					if err := os.Rename(path, path+".paused"); err != nil {
						t.Fatal(err)
					}
				case 1:
					if v.State != "unavailable" || v.Error != "source_unavailable" || r.Committed {
						t.Fatal("missing source was not reported", v)
					}
					if err := os.Rename(path+".paused", path); err != nil {
						t.Fatal(err)
					}
				case 2:
					if r.Committed || r.Before != n || r.Through != n || !r.Partial {
						t.Fatal("advanced across partial row", r)
					}
					syncWrite(t, path, completed)
				case 3:
					if !r.Committed || r.Partial || r.Before != n || r.Through != n+1 || r.Summary.Duplicates != 1 || r.Summary.Accepted != 0 {
						t.Fatal("replay changed rows", r)
					}
					cancel()
				default:
					t.Fatal("follow did not cancel")
				}
				step++
			})
			if !errors.Is(err, context.Canceled) || step != 4 {
				t.Fatal("follow did not complete", step, err)
			}
			matches := 0
			if m.ID == "sysmon" || m.ID == "wazuh" {
				matches = 1
			}
			checkSync(t, s, w, completed, n, matches, 2)
			verify(w)
			if err = s.DB.Close(); err != nil {
				t.Fatal(err)
			}
			s = snapshotFixture(t, db)
			h = s.Handler("127.0.0.1", http.NotFoundHandler())
			verify(local)
			verify(w)
			stopOnError := func(data, why string) {
				t.Helper()
				syncWrite(t, path, data)
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				err := s.FollowFile(ctx, path, m.ID, source, 500, 100*time.Millisecond, func(v SyncFollowStatus) { t.Fatalf("unexpected follow status: %+v", v) })
				if err == nil || !strings.Contains(err.Error(), why) {
					t.Fatalf("expected %q, got %v", why, err)
				}
				checkSync(t, s, w, completed, n, matches, 2)
			}
			stopOnError("", "truncated")
			if err := os.Rename(path, path+".old"); err != nil {
				t.Fatal(err)
			}
			stopOnError(" "+completed, "prefix")
			stopOnError(completed+lines[0]+"\ninvalid\n", "line 2")
			repaired := completed + lines[0] + "\n"
			syncWrite(t, path, repaired)
			resumed, err := s.SyncFile(t.Context(), path, m.ID, source, 500, true)
			if err != nil || !resumed.Committed || resumed.Before != n+1 || resumed.Through != n+2 || resumed.Summary.Duplicates != 1 {
				t.Fatal("bad repaired cursor", resumed, err)
			}
			checkSync(t, s, w, repaired, n, matches, 3)
			t.Logf("%s: %d original rows + hashes via API and local poll; 1 missing-source retry, partial completion, 2 duplicate rows, 3 commits, cursor %d after restart + repair", m.ID, n, resumed.Through)
		})
	}
}
