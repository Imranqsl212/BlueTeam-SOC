package servicesignals

import (
	"slices"
	"testing"
	"time"

	"bluesoc/internal/model"
)

func TestAPISignalKeepsBothMinutesAndExplainsEachCondition(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		before, after, delay, minimum int
		errors, latency               bool
	}{
		{"latency alone", 0, 0, 1000, 3, false, true},
		{"exact rise", 2, 3, 900, 3, true, false},
		{"both", 0, 3, 1000, 3, true, true},
		{"unchanged errors", 3, 3, 900, 3, false, false},
		{"threshold raised", 1, 3, 900, 4, false, false},
		{"latency remains independent", 1, 3, 1000, 4, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ev []model.Event
			// The event exactly two minutes before the cutoff must be
			// excluded. The event one minute before it is in the baseline.
			ev = append(ev, httpHalf(0, "nginx", "", 500, 95000))
			for i := 1; i <= 10; i++ {
				delay, errors := 500, tc.before
				if i > 5 {
					delay, errors = tc.delay, tc.after
				}
				status := 200
				if (i-1)%5 < errors {
					status = 503
				}
				for _, reader := range []string{"nginx", "app"} {
					ev = append(ev, httpHalf(10+i*11, reader, "", status, delay))
				}
			}
			// Include one request exactly at 60 seconds.
			ev[9], ev[10] = httpHalf(60, "nginx", "", 200, 500), httpHalf(60, "app", "", 200, 500)
			s := scope
			s.Minimums = Minimums{Denied: 4, Errors: tc.minimum}
			f := Evaluate(s, ev)[0]
			active := tc.errors || tc.latency
			if f.Rule != APIErrors || f.Active != active || (f.Comparison != nil) != active {
				t.Fatalf("%+v", f)
			}
			if !active {
				return
			}
			c := f.Comparison
			if !c.Valid(tc.minimum, len(ev)) || c.Valid(tc.minimum, 9) || c.ErrorsMet != tc.errors || c.LatencyMet != tc.latency ||
				!c.End.Equal(origin.Add(120*time.Second)) || c.Previous == nil || *c.Previous != (APIMinute{5, tc.before, 500}) || c.Current != (APIMinute{5, tc.after, float64(tc.delay)}) {
				t.Fatalf("wrong adjacent-minute comparison: %+v", c)
			}
			if len(f.Evidence) != 20 || slices.Contains(f.Evidence, ev[0].ID) || !slices.Contains(f.Evidence, ev[10].ID) {
				t.Fatal("wrong retained requests")
			}
			c.ErrorsMet = !c.ErrorsMet
			if c.Valid(tc.minimum, len(ev)) {
				t.Fatal("contradictory condition flags accepted")
			}
		})
	}
}

func TestAPISignalDoesNotInventAPreviousMinute(t *testing.T) {
	var ev []model.Event
	for i := 1; i <= 4; i++ {
		ev = append(ev, httpHalf(i, "nginx", "", 200, 100))
	}
	for i := 61; i <= 65; i++ {
		ev = append(ev, httpHalf(i, "nginx", "", 503, 2000))
	}
	f := Evaluate(scope, ev)[0]
	if f.Comparison == nil || f.Comparison.Previous != nil || f.Comparison.LatencyMet || !f.Comparison.ErrorsMet ||
		!f.Comparison.Valid(3, 9) || len(f.Evidence) != 5 {
		t.Fatal("insufficient history must not be treated as a baseline")
	}
}
