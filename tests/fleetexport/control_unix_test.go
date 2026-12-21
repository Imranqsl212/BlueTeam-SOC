//go:build unix

package fleetexport

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestControlStopAcknowledgesReleasedRegistry(t *testing.T) {
	l := newLab(t)
	dir := filepath.Join(l.root, "receiver")
	const control = "server.sock" // Relative to the disposable lab.
	cmd := l.serve(context.Background(), dir, filepath.Join(l.root, "lite.db"), true)
	cmd.Args = append(cmd.Args, "-control", control)
	s := l.ready(cmd)
	_, ca := s.register("control")
	before := registry(t, dir)

	// Complete TLS to prove this server accepted the preconnect. As with an
	// idle client that has yet to send headers, shutdown must drain this
	// connection or close it before acknowledging that the receiver stopped.
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(ca)) {
		t.Fatal("invalid lab authority")
	}
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp",
		strings.TrimPrefix(s.tls, "https://"), &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots})
	if err != nil {
		t.Fatal("cannot preconnect to the lab receiver")
	}
	defer conn.Close()
	release := time.AfterFunc(time.Second, func() { conn.Close() })
	defer release.Stop()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	start := time.Now()
	if err := l.command(ctx, "stop", "-control", control).Run(); err != nil {
		t.Fatal("control stop did not finish successfully")
	}
	elapsed := time.Since(start)
	// Deliberately do not wait for the process before issuing the next command.
	dst := filepath.Join(l.root, "rollback")
	code, message := l.export(dir, dst)
	_, statErr := os.Lstat(dst)
	unchanged := reflect.DeepEqual(before, registry(t, dir))
	t.Logf("stop exit=0 elapsed_ms=%d immediate_export_exit=%d busy=%t destination_exists=%t registry_unchanged=%t",
		elapsed.Milliseconds(), code, strings.Contains(message, "stop all receivers"), statErr == nil, unchanged)
	select {
	case <-s.done:
		if s.err != nil {
			t.Fatal("receiver shutdown failed after acknowledgement")
		}
	case <-ctx.Done():
		t.Fatal("receiver did not exit after control stop")
	}
	if code != 0 || statErr != nil || !unchanged {
		t.Fatal("control stop must release the receiver lease before reporting success")
	}
}
