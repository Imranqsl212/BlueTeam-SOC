package main

import (
	"sync"
	"time"

	"bluesoc/internal/ingesttrace"
)

// One measurement per standalone grant check. No actor, SQL or token is
// captured. These observations never introduce additional database requests.
type roleRead struct {
	window          *roleWindow
	begin, acquired time.Time
}

func (o *receiverObserver) startRole() (ingesttrace.Observer, func()) {
	w := o.roles.Load()
	if w == nil {
		return nil, nil
	}
	r := &roleRead{window: w}
	return r, r.finish
}

func (r *roleRead) Mark(p ingesttrace.Phase, begin bool) {
	if p != ingesttrace.SharedCheckout {
		return
	}
	if begin {
		r.begin = time.Now()
	} else {
		r.acquired = time.Now()
	}
}

func (r *roleRead) finish() {
	if r.begin.IsZero() || r.acquired.IsZero() {
		return
	}
	end := time.Now()
	r.window.add(end.Sub(r.window.start), r.acquired.Sub(r.begin), end.Sub(r.acquired))
}

type roleBucket struct {
	Second   int64 `json:"second"`
	Reads    int64 `json:"reads"`
	Wait     int64 `json:"checkout_us"`
	Held     int64 `json:"after_checkout_us"`
	PeakWait int64 `json:"max_checkout_us"`
	PeakHeld int64 `json:"max_after_checkout_us"`
}

type roleWindow struct {
	start   time.Time
	mu      sync.Mutex
	buckets [61]roleBucket
}

func (w *roleWindow) add(at, wait, held time.Duration) {
	second := int64(at / time.Second)
	w.mu.Lock()
	defer w.mu.Unlock()
	b := &w.buckets[second%int64(len(w.buckets))]
	if b.Second > second {
		return
	}
	if b.Second != second {
		*b = roleBucket{Second: second}
	}
	b.Reads++
	b.Wait += wait.Microseconds()
	b.Held += held.Microseconds()
	b.PeakWait = max(b.PeakWait, wait.Microseconds())
	b.PeakHeld = max(b.PeakHeld, held.Microseconds())
}

func (w *roleWindow) snapshot(through time.Duration) object {
	w.mu.Lock()
	defer w.mu.Unlock()
	var totals []roleBucket
	// Include complete seconds only. The partial second after a failure
	// can contain calls that finished during cancellation.
	end := int64(through / time.Second)
	for second := max(0, end-60); second < end; second++ {
		b := w.buckets[second%int64(len(w.buckets))]
		if b.Second == second && b.Reads > 0 {
			totals = append(totals, b)
		}
	}
	return object{"scope": "Standalone role reads in the last 60 complete driver seconds by completion time. Summed microseconds across all workspaces. After checkout includes the statement, protocol and connection release. Concurrent reads overlap.", "seconds": totals}
}
