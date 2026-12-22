package app

import (
	"testing"

	"bluesoc/internal/fleet"
	"bluesoc/internal/ingesttrace"
	"bluesoc/internal/readers"
)

type journalPageCounts [ingesttrace.Count]int

func (c *journalPageCounts) Mark(phase ingesttrace.Phase, start bool) {
	if start {
		c[phase]++
	}
}

func TestTeamDeliveryUsesCommittedJournalHead(t *testing.T) {
	primary := newProjectionLab(t).start(t, true)
	d := primary.enroll(fleet.Spec{Alias: "journal-lab", OS: "linux", Arch: "arm64", Profile: "standard"}).Device
	row := fleetRow(d, 1, "connection_test", nil)
	data, err := readers.Convert("endpoint", string(row))
	projectionCheck(t, err)

	var calls journalPageCounts
	ctx := ingesttrace.With(t.Context(), &calls)
	got, err := primary.store.receiveTeamFleet(ctx, d, data, 1)
	projectionCheck(t, err)
	if got != (fleet.Receipt{Accepted: 1}) {
		t.Fatalf("unexpected receipt %+v", got)
	}
	projectionDetail(t, primary, d.ID+":1", row)
	if calls[ingesttrace.HeadLock] != 1 || calls[ingesttrace.PageCheckout] != 1 || calls[ingesttrace.PageQuery] != 1 ||
		calls[ingesttrace.PageHeadCheckout] != 0 || calls[ingesttrace.PageHeadQuery] != 0 {
		t.Fatalf("head locks %d, page checkout/query %d/%d, extra head checkout/query %d/%d",
			calls[ingesttrace.HeadLock], calls[ingesttrace.PageCheckout], calls[ingesttrace.PageQuery],
			calls[ingesttrace.PageHeadCheckout], calls[ingesttrace.PageHeadQuery])
	}
}
