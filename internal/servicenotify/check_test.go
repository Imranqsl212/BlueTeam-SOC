package servicenotify

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
)

func TestStandaloneCheckUsesTheMinimizedTestReceipt(t *testing.T) {
	target := Target{Workspace: "svc-site", Service: "site", ID: "duty", Channel: "webhook", Port: 19120}
	previous := ""
	for i := 0; i < 2; i++ {
		id, data, err := NewLocalCheck(target)
		if err != nil || id == previous || !hexID.MatchString(id) || bytes.Contains(data, []byte("127.0.0.1")) || bytes.Contains(data, []byte("port")) {
			t.Fatal("channel check must have a new ID with no address", err)
		}
		previous = id
		preview, err := DecodePreview(data)
		if err != nil || preview.DeliveryID != id || preview.CreatedAt.IsZero() {
			t.Fatal(err)
		}
		want := receipt{Version: 1, DeliveryID: id, Workspace: target.Workspace, Service: target.Service, Receiver: target.ID,
			CreatedAt: stamp(preview.CreatedAt.UnixNano()), Kind: "test", Severity: "low", Summary: testSummary}
		expected, err := json.Marshal(want)
		if err != nil || !bytes.Equal(expected, data) {
			t.Fatal("different channel contract", err)
		}
	}
	target.Port = 80
	if id, data, err := NewLocalCheck(target); !errors.Is(err, ErrInvalid) || id != "" || len(data) != 0 {
		t.Fatal("unexpected document for an invalid recipient")
	}
}
