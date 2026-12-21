package analyst

import (
	"context"
	"errors"
	"testing"

	"bluesoc/internal/model"
	"bluesoc/internal/providers/adapters"
)

// Verification receives the latest fixed set of case evidence. A statement
// saved earlier may cease to be supported after late observations arrive.
func TestFindingTracksProcessLifetimeAndImportedIdentity(t *testing.T) {
	linked := caseRequest()
	for i := range linked.Events {
		e := &linked.Events[i]
		e.Product = "bluesoc-endpoint"
		e.Attrs["device_id"] = "north"
	}
	s, err := newScope(linked)
	if err != nil {
		t.Fatal(err)
	}
	claim := s.finding("file", false, "focus", "artifact")
	if !Verify(linked, claim) {
		t.Fatal("missing original link")
	}
	add := func(e model.Event) Request {
		q := linked
		q.Events = append(append([]model.Event(nil), linked.Events...), e)
		q.Case.EventIDs = append(append([]string(nil), linked.Case.EventIDs...), e.ID)
		return q
	}
	marker := s.byID["focus"]
	marker.Kind, marker.ID, marker.TS = "process_exit", "exit", "2026-09-10T12:00:04.500Z"
	if Verify(add(marker), claim) {
		t.Error("old reference remained valid past an intervening exit")
	}
	marker.TS = "2026-09-10T12:00:05.500Z"
	if !Verify(add(marker), claim) {
		t.Error("later exit invalidated a historical link")
	}
	// A second device can use the same host alias and process identifier.
	marker = s.byID["focus"]
	marker.ID = "other"
	marker.Attrs = map[string]any{"device_id": "south"}
	if !Verify(add(marker), claim) {
		t.Error("process on another endpoint hid valid evidence")
	}
	marker.Attrs = map[string]any{"device_id": "north"}
	if Verify(add(marker), claim) {
		t.Error("two matching starts should be ambiguous")
	}
	// An imported artifact from another device cannot substantiate the
	// existing file claim or serve as a historical input to this trigger.
	for i := range linked.Events {
		if linked.Events[i].ID == "artifact" {
			linked.Events[i].Attrs["device_id"] = "south"
		}
	}
	if Verify(linked, claim) {
		t.Error("joined devices by alias and PID")
	}
	for i := range linked.Case.Alerts {
		if linked.Case.Alerts[i].EventID == "focus" {
			linked.Case.Alerts[i].EvidenceIDs = []string{"reader"}
		}
	}
	s.byID["reader"].Attrs["device_id"] = "south"
	if _, err := newScope(linked); !errors.Is(err, ErrScope) {
		t.Error("inconsistent multi-event alert was still eligible for a report")
	}
}

func TestCitationIdentityBeforeAnalysisAndReview(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Request)
	}{
		{"another workspace", func(r *Request) { r.Events[0].Workspace = "other" }},
		{"missing reference", func(r *Request) { r.Case.Alerts[1].EvidenceIDs[1] = "missing" }},
		{"duplicate citation", func(r *Request) { r.Case.Alerts[1].EvidenceIDs[1] = "scheduler" }},
		{"same alert ID on two launches", func(r *Request) { r.Case.Alerts[1].ID = r.Case.Alerts[0].ID }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := caseRequest()
			// Two distinct alerts may legitimately share an earlier observation.
			req.Case.Alerts[0].EvidenceIDs = []string{"scheduler", "regular"}
			req.Case.Alerts[1].EvidenceIDs = []string{"scheduler", "reader", "focus"}
			report := reviewReport(t, req)
			var comparison Finding
			for _, f := range report.Findings {
				if f.Code == "contrast" {
					comparison = f
				}
			}
			if !Verify(req, comparison) {
				t.Fatal("valid comparison with shared history was lost")
			}
			tc.edit(&req)
			if Verify(req, comparison) {
				t.Error("comparison still verified on invalid evidence")
			}
			calls := 0
			client := mock(func(context.Context, adapters.Request) (adapters.Result, error) {
				calls++
				return adapters.Result{}, adapters.ErrUnavailable
			})
			if _, err := Run(t.Context(), req, client); !errors.Is(err, ErrScope) {
				t.Errorf("Run: %v, expected ErrScope", err)
			}
			if _, err := Review(t.Context(), req, report, "behavior", client); !errors.Is(err, ErrScope) {
				t.Errorf("Review: %v, expected ErrScope", err)
			}
			if calls != 0 {
				t.Errorf("invalid citations reached the generator %d times", calls)
			}
		})
	}
}

func TestRunRechecksCitationsAfterAssessment(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Request)
		want error
	}{
		{"workspace changed", func(r *Request) { r.Events[0].Workspace = "elsewhere" }, ErrScope},
		{"reference disappeared", func(r *Request) { r.Case.EventIDs[0] = "missing" }, ErrScope},
		{"duplicate ID", func(r *Request) { r.Events[0].ID = r.Events[1].ID }, ErrScope},
		{"DNS record detached", func(r *Request) { r.Events[0].Proc = "unrelated" }, ErrProof},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := caseRequest()
			calls := 0
			client := mock(func(context.Context, adapters.Request) (adapters.Result, error) {
				calls++
				// Simulate a caller replacing records while waiting for a result.
				// The synthetic classification matches only the initial snapshot.
				tc.edit(&req)
				return adapters.Result{Text: `{"pattern":"both","check":"network"}`}, nil
			})
			got, err := Run(t.Context(), req, client)
			if !errors.Is(err, tc.want) || calls != 1 || got.Verified || len(got.Findings) != 0 {
				t.Errorf("err=%v calls=%d verified=%v findings=%d", err, calls, got.Verified, len(got.Findings))
			}
		})
	}
}
