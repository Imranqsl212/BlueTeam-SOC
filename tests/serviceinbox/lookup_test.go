//go:build unix

package serviceinbox_test

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bluesoc/internal/privatefs"
	"bluesoc/internal/serviceinbox"
)

func (r recipient) readError(t *testing.T, name string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, r.binary, append([]string{name, "-dir", r.dir}, args...)...)
	child.Env = []string{"LC_ALL=C", "GOMAXPROCS=1"}
	out, err := child.Output()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 1 || len(out) != 0 || len(exit.Stderr) == 0 {
		t.Fatal("expected an explicit failure with no success output")
	}
	return strings.TrimSpace(string(exit.Stderr))
}

// A local test may have reached the journal even if its reply was lost.
// Exercise the installed command against only the disposable loopback peer.
func TestReceiptAfterUnconfirmedCheck(t *testing.T) {
	binary := inboxTestBinary(t)
	for _, persist := range []bool{true, false} {
		t.Run("persisted="+strconv.FormatBool(persist), func(t *testing.T) {
			r := recipient{binary, filepath.Join(t.TempDir(), "inbox #1 + test")}
			server := httptest.NewUnstartedServer(nil)
			defer server.Close()
			addr := server.Listener.Addr().(*net.TCPAddr)
			if addr.IP.String() != "127.0.0.1" {
				t.Fatal("expected an IPv4 loopback fixture")
			}
			var target serviceinbox.Target
			r.command(t, &target, "init", "-workspace", workspace, "-service", service, "-receiver", "duty", "-port", strconv.Itoa(addr.Port))
			box, err := serviceinbox.Open(r.dir)
			require(t, err)
			lock, err := privatefs.TryLock(filepath.Join(r.dir, "serve.lock"))
			require(t, err)
			t.Cleanup(func() { _ = lock.Close() })
			start := read(t, filepath.Join(r.dir, "inbox.json"))
			ids := make(chan string, 1)
			var calls atomic.Int32
			server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if calls.Add(1) != 1 || req.Method != http.MethodPost || req.RequestURI != "/notify" {
					t.Error("unexpected local request")
					return
				}
				id := req.Header.Get("Idempotency-Key")
				body, err := io.ReadAll(io.LimitReader(req.Body, 4097))
				if err != nil || len(body) > 4096 || len(id) != 64 {
					t.Error("invalid local check")
					return
				}
				ids <- id
				if persist {
					if fresh, err := box.Accept(id, body); err != nil || !fresh {
						t.Error("failed to persist synthetic receipt")
						return
					}
				}
				// Simulate a response ending before the acknowledgement body.
				w.WriteHeader(http.StatusAccepted)
			})
			server.Start()
			msg := r.readError(t, "test")
			server.Close()
			require(t, lock.Close())
			if calls.Load() != 1 || len(ids) != 1 {
				t.Fatal("expected exactly one test, without an implicit retry")
			}
			id := <-ids
			if msg != serviceinbox.ErrUnconfirmed.Error()+". Run blue-inbox receipt with the same -dir and -id "+id+" before repeating" {
				t.Fatal("lost the original delivery ID or disclosed extra context")
			}
			state := filepath.Join(r.dir, "inbox.json")
			before := read(t, state)
			if persist {
				_, list, err := box.List(2, true)
				require(t, err)
				if len(list) != 1 || list[0].ID != id || list[0].CheckedAt != nil || bytes.Equal(before, start) {
					t.Fatal("missing fresh unread receipt")
				}
				r.checkReceipt(t, list[0])
			} else if !bytes.Equal(before, start) || r.readError(t, "receipt", "-id", id) != serviceinbox.ErrNoReceipt.Error() {
				t.Fatal("missing receipt presented as conclusive")
			}
			if !bytes.Equal(before, read(t, state)) {
				t.Fatal("receipt lookup changed the original journal")
			}
		})
	}
}
