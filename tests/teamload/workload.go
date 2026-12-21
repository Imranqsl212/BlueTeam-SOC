package main

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"sync"
	"time"

	"bluesoc/internal/fleet"
)

func milliseconds(d time.Duration) float64 { return math.Round(float64(d)/1000) / 1000 }

// Nearest rank, using only completed operations. Preserve input order.
func distribution(d []time.Duration) object {
	if len(d) == 0 {
		return object{"samples": 0}
	}
	sorted := slices.Clone(d)
	slices.Sort(sorted)
	at := func(percent int) float64 { return milliseconds(sorted[(len(d)*percent+99)/100-1]) }
	return object{"samples": len(d), "p50_ms": at(50), "p95_ms": at(95), "p99_ms": at(99)}
}

// A single issuer paces all workers. It never catches up with a burst if
// the service slows down. Handshakes and requests run in bounded workers.
func paced(parent context.Context, n int, work func(context.Context, int) error) error {
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	jobs := make(chan int)
	var group sync.WaitGroup
	for range workers {
		group.Add(1)
		go func() {
			defer group.Done()
			for i := range jobs {
				if ctx.Err() != nil {
					return
				}
				if err := work(ctx, i); err != nil {
					cancel(err)
					return
				}
			}
		}()
	}
	// Issue the first job at t=0, leaving one interval for the final receipt.
	// Drop missed ticks instead of queuing work to compensate for stalls.
	interval := time.Second / rate
	ticks := time.NewTicker(interval)
	defer ticks.Stop()
issue:
	for i := 0; i < n; {
		if i > 0 {
			select {
			case <-ctx.Done():
				break issue
			case stamp := <-ticks.C:
				if time.Since(stamp) >= interval {
					continue
				}
			}
		}
		select {
		case <-ctx.Done():
			break issue
		case jobs <- i:
			i++
		}
	}
	close(jobs)
	group.Wait()
	return context.Cause(ctx)
}

// The simulation uses fixed source times. No OS data, agent or collector
// participates. Only the first mixed batch triggers the sleep rule.
func packet(d fleet.Device, i int) []json.RawMessage {
	row := func(seq int, kind string, fields object) json.RawMessage {
		fields["schema"], fields["sequence"], fields["kind"] = 1, seq, kind
		fields["device_id"], fields["host_alias"] = d.ID, d.Alias
		fields["observed_unix_ms"] = int64(1769947200000) + int64(i*10+seq)
		data, err := json.Marshal(fields)
		if err != nil {
			panic("invalid synthetic fixture")
		}
		return data
	}
	health := row(1, "endpoint_health", object{
		"os": "linux", "arch": "aarch64", "collector_version": "1.0.0", "logical_cpus": 2,
		"collector_uptime_ms": 1200, "collector_cpu_user_ms": 3, "collector_cpu_system_ms": 1,
		"collector_max_rss_bytes": 524288, "collector_resource_visibility": "available",
		"collection_profile": "standard", "process_scope": "tree", "process_visibility": "polling",
		"process_error": nil, "process_count": 3, "metrics_visibility": "available",
		"cpu_total_ticks": 1234, "cpu_idle_ticks": 900, "memory_total_bytes": 10000, "memory_available_bytes": 7000,
		"disk_total_bytes": 100000, "disk_available_bytes": 50000,
		"network_visibility": "disabled", "security_event_visibility": "disabled", "software_visibility": "disabled",
	})
	rows := []json.RawMessage{health}
	if i%10 == 0 {
		name := "sample-worker"
		if i == 0 {
			name = "sleep"
		}
		rows = append(rows, row(2, "process_start", object{"proc": d.ID + ":7:301", "pid": 7, "ppid": 1, "parent": "", "name": name,
			"process_start_marker": 301, "process_start_clock": "boot_ticks"}))
	}
	return rows
}

type device struct {
	id                   fleet.Identity
	enrollment, delivery time.Duration
	accepted, duplicates int
}

func (l *lab) exercise(ctx context.Context, p stage, out object) (err error) {
	devices := make([]device, p.Devices)
	phase := func(name string, n int, fn func(context.Context, int) error) error {
		out["phase"] = name
		start := time.Now()
		failure := paced(ctx, n, fn)
		out[name+"_ms"] = milliseconds(time.Since(start))
		return failure
	}
	var delivered int
	var deliveryTime time.Duration
	defer func() {
		var enroll, deliver []time.Duration
		var dup int
		for _, d := range devices {
			if d.id.Device.ID != "" {
				enroll = append(enroll, d.enrollment)
			}
			if d.accepted > 0 {
				deliver = append(deliver, d.delivery)
				delivered += d.accepted
			}
			dup += d.duplicates
		}
		out["enrolled_devices"] = len(enroll)
		out["devices_with_receipts"] = len(deliver)
		out["accepted_records"] = delivered
		out["duplicate_records"] = dup
		out["grant_and_enrollment"] = distribution(enroll)
		out["mtls_receipt"] = distribution(deliver)
		if deliveryTime > 0 {
			out["accepted_records_per_delivery_second"] = math.Round(float64(delivered)*1000/deliveryTime.Seconds()) / 1000
		}
	}()
	if err = l.api(ctx, "one", "POST", "fleet/grants", object{}, 403, nil); err != nil {
		return err
	}
	out["analyst_grant_denied"] = true
	err = phase("enrollment", len(devices), func(ctx context.Context, i int) error {
		start := time.Now()
		id, err := l.enroll(ctx, i)
		if err == nil {
			devices[i].enrollment = time.Since(start)
			devices[i].id = id
		}
		return err
	})
	if err != nil {
		return err
	}
	out["spent_grant_denied"] = true
	expected := map[string]string{}
	for i, d := range devices {
		for j, row := range packet(d.id.Device, i) {
			expected[d.id.Device.ID+":"+strconv.Itoa(j+1)] = hash(row)
		}
	}
	if len(expected) != p.Devices+p.Devices/10 {
		return errors.New("non-unique device identity")
	}
	out["phase"] = "stream_setup"
	streamCtx, stop := context.WithCancelCause(ctx)
	feeds := make([]*stream, 0, subscribers)
	var group sync.WaitGroup
	defer func() {
		stop(nil)
		group.Wait()
		out["streams"] = streamReport(feeds, subscribers*len(expected))
	}()
	for _, actor := range []string{"one", "two"} {
		resp, failure := l.request(streamCtx, actor, "GET", "live", nil, 200)
		if failure != nil {
			return failure
		}
		feed := &stream{}
		feeds = append(feeds, feed)
		group.Add(1)
		go func() {
			defer group.Done()
			defer resp.Body.Close()
			if err := feed.read(resp.Body, l.scope, expected); err != nil {
				stop(err)
			}
		}()
	}
	deliver := func(ctx context.Context, i int) error {
		d := &devices[i]
		packet := packet(d.id.Device, i)
		start := time.Now()
		r, err := fleet.Send(ctx, l.sensor.URL, l.ca, d.id, packet, "1.0.0")
		if err != nil || r != (fleet.Receipt{Accepted: len(packet)}) {
			return errors.New("expected a fresh receipt for each synthetic packet")
		}
		d.delivery = time.Since(start)
		d.accepted = r.Accepted
		return nil
	}
	start := time.Now()
	out["phase"] = "delivery"
	err = paced(streamCtx, len(devices), deliver)
	deliveryTime = time.Since(start)
	out["delivery_ms"] = milliseconds(deliveryTime)
	if err != nil {
		return err
	}
	out["phase"] = "stream_drain"
	timer := time.AfterFunc(queueDrain, func() { stop(errors.New("stream drain timeout")) })
	group.Wait()
	timer.Stop()
	out["drain_ms"] = milliseconds(time.Since(start) - deliveryTime)
	if err = context.Cause(streamCtx); err != nil {
		return err
	}
	stop(nil)
	err = phase("replay", p.Devices/20, func(ctx context.Context, n int) error {
		i := n * 20
		d := &devices[i]
		rows := packet(d.id.Device, i)
		r, err := fleet.Send(ctx, l.sensor.URL, l.ca, d.id, rows, "1.0.0")
		if err != nil || r != (fleet.Receipt{Duplicates: len(rows)}) {
			return errors.New("expected idempotent replay")
		}
		d.duplicates = r.Duplicates
		return nil
	})
	if err != nil {
		return err
	}
	first := devices[0].id
	// Different valid source timestamp under the same device and sequence.
	if _, failure := fleet.Send(ctx, l.sensor.URL, l.ca, first, packet(first.Device, 1), "1.0.0"); !errors.Is(failure, fleet.ErrConflict) {
		return errors.New("expected a payload conflict")
	}
	out["payload_conflict_rejected"] = true
	out["phase"] = "reconcile"
	if err = l.reconcile(ctx, expected, feeds, out); err != nil {
		return err
	}
	if err = l.cases(ctx, first.Device.ID, len(expected), out); err != nil {
		return err
	}
	if err = l.pages(ctx, devices, out); err != nil {
		return err
	}
	out["phase"] = "complete"
	return nil
}
