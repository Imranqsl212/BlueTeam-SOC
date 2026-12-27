package servicenotify

import (
	"crypto/rand"
	"encoding/json"
	"time"
)

const testSummary = "Blue SOC notification channel test. No incident or action was created."

// NewLocalCheck creates one content-free webhook document for the operator's
// standalone inbox test. It uses the worker's format without touching a
// route or an outbox. No recipient address is serialized in the document.
func NewLocalCheck(target Target) (string, []byte, error) {
	if err := validate([]Target{target}); err != nil {
		return "", nil, err
	}
	id := fingerprint("inbox-test/1", rand.Text())
	msg := receipt{Version: 1, DeliveryID: id, Workspace: target.Workspace, Service: target.Service,
		Receiver: target.ID, Kind: "test", Severity: "low", CreatedAt: stamp(time.Now().UnixNano()), Summary: testSummary}
	raw, err := json.Marshal(msg)
	if err != nil {
		return "", nil, err
	}
	return id, raw, nil
}
