package serviceinbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"time"

	"bluesoc/internal/privatefs"
	"bluesoc/internal/servicenotify"
)

var (
	ErrNotRunning  = errors.New("start the inbox listener for this directory before sending a local test")
	ErrUnconfirmed = errors.New("local test unconfirmed")
)

// SendTest is an explicit CLI operation. The listener never calls it.
// A successful HTTP status alone does not prove the user's chosen inbox
// committed this receipt. Verify both the response and local journal.
func (b *Inbox) SendTest(ctx context.Context) (Entry, error) {
	if err := ctx.Err(); err != nil {
		return Entry{}, err
	}
	lockPath := filepath.Join(b.dir, "serve.lock")
	if privatefs.CheckFile(lockPath) != nil {
		return Entry{}, ErrNotRunning
	}
	lock, err := privatefs.TryLockShared(lockPath)
	if err == nil {
		lock.Close()
		return Entry{}, ErrNotRunning
	}
	if !errors.Is(err, privatefs.ErrLockBusy) {
		return Entry{}, ErrNotRunning
	}
	id, body, err := servicenotify.NewLocalCheck(b.target)
	if err != nil {
		return Entry{}, ErrConfig
	}
	deadline, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(deadline, http.MethodPost, "http://"+b.address()+"/notify", bytes.NewReader(body))
	if err != nil {
		return Entry{}, ErrConfig
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", id)
	// No environment proxy, redirects, retries or caller-supplied URL.
	transport := http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 8192}
	response, err := transport.RoundTrip(req)
	if err == nil {
		defer response.Body.Close()
		err = checkReply(response)
	} else {
		err = ErrUnconfirmed
	}
	var entry Entry
	if err == nil {
		entry, err = b.verifyCheck(id, body)
		if err != nil {
			err = ErrUnconfirmed
		}
	}
	if err == ErrUnconfirmed || err == ErrWrite {
		return Entry{}, fmt.Errorf("%w. Run blue-inbox receipt with the same -dir and -id %s before repeating", err, id)
	}
	return entry, err
}

// Keep the failure visible without printing response bodies or free text.
func checkReply(response *http.Response) error {
	data, err := io.ReadAll(io.LimitReader(response.Body, 1025))
	var result reply
	if err != nil || len(data) > 1024 || json.Unmarshal(data, &result) != nil {
		return ErrUnconfirmed
	}
	if response.StatusCode == http.StatusInsufficientStorage {
		switch result.Reason {
		case "insufficient_space":
			return ErrNoSpace
		case "space_check_failed":
			return ErrSpaceCheck
		case "unread_limit":
			return ErrUnreadLimit
		case "receipt_limit":
			return ErrReceiptLimit
		case "journal_limit":
			return ErrFull
		default:
			return ErrWrite
		}
	}
	if response.StatusCode == http.StatusServiceUnavailable && result.Reason == "busy" {
		return ErrBusy
	}
	if response.StatusCode != http.StatusAccepted || result != (reply{Accepted: true}) {
		return ErrUnconfirmed
	}
	return nil
}

func (b *Inbox) verifyCheck(id string, body []byte) (Entry, error) {
	var entry Entry
	digest := fingerprint(body)
	err := b.access(false, func(j *journal) (bool, error) {
		for _, m := range j.Entries {
			if m.ID == id && m.Kind == "test" && m.Digest == digest {
				entry = m.Entry
				return false, nil
			}
		}
		return false, ErrUnconfirmed
	})
	return entry, err
}
