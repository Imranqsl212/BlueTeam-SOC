package team

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceid"
)

func TestServiceJournalUsesItsOwnScope(t *testing.T) {
	const w = "svc-main"
	prefix := serviceid.Prefix(w, "shop", "lab")
	id := prefix + ":svc-" + strings.Repeat("d", 64)
	row := LiveRow{ID: id, Raw: []byte(fmt.Sprintf(`{"id":%q,"host":"shop","service":"shop","source_id":"app","product":"bluesoc-service","environment":"lab"}`, id))}
	if !validJournalRow(w, prefix, row) || validJournalRow("svc-other", prefix, row) || validJournalRow("fleet-main", prefix, row) {
		t.Fatal("cross-scope journal row")
	}
	ctx := context.Background()
	if _, err := AppendLive(ctx, nil, w, prefix, []LiveRow{row}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	for _, scope := range []string{"fleet-shop", "demo-third-export", "svc-main"} {
		if _, err := AppendService(ctx, nil, scope, "shop", "staging", []LiveRow{row}); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	c := model.Case{ID: "review", Workspace: w, Source: serviceid.Source, Host: "shop", EventIDs: []string{id}, Alerts: []model.Alert{{EventID: id}}}
	if _, err := liveSnapshot(w, c); err != nil {
		t.Fatal(err)
	}
	c.Source = liveSource
	if _, err := liveSnapshot(w, c); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}
