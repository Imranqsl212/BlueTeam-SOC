package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strconv"
	"time"

	"bluesoc/internal/app"
	"bluesoc/internal/model"
)

type reference struct{ id, digest string }
type stream struct {
	// Network subscribers share an immutable sender-side schedule. Only
	// the envelope digest and timing are retained per delivered frame.
	scope                                    string
	subscriber                               int
	route                                    routePlan
	sourceDigest                             string
	order                                    []string
	envelopes                                [][sha256.Size]byte
	duplicates, foreign, unexpected, invalid int
	failureKind                              string
	records                                  []reference
	delay                                    []time.Duration
	onValidated                              func(int)
}

func (s *stream) read(body io.Reader, scope string, expected map[string]string) error {
	sources := sha256.New()
	defer func() { s.sourceDigest = hex.EncodeToString(sources.Sum(nil)) }()
	scan := bufio.NewScanner(body)
	scan.Buffer(make([]byte, 4096), maxResponse)
	var seen map[string]bool
	eventKind := ""
	if s.order == nil {
		seen = make(map[string]bool, len(expected))
		s.records = make([]reference, 0, len(expected))
	} else {
		if len(s.order) == 0 || len(s.order) != len(expected) {
			return errors.New("invalid stream plan")
		}
		s.envelopes = make([][sha256.Size]byte, 0, len(expected))
	}
	s.delay = make([]time.Duration, 0, len(expected))
	for scan.Scan() {
		line := scan.Bytes()
		if value, ok := bytes.CutPrefix(line, []byte("event: ")); ok {
			switch string(value) {
			case "telemetry", "access-revoked", "unavailable":
				eventKind = string(value)
			default:
				eventKind = "other"
			}
			continue
		}
		data, ok := bytes.CutPrefix(line, []byte("data: "))
		if !ok {
			continue
		}
		received := time.Now()
		var frame app.LiveEvent
		if json.Unmarshal(data, &frame) != nil {
			s.invalid++
			s.failureKind = "malformed_data"
			return errors.New("invalid or interrupted live stream")
		}
		if frame.Cursor == "" {
			s.invalid++
			switch eventKind {
			case "access-revoked":
				s.failureKind = "access_revoked"
			case "unavailable":
				s.failureKind = "stream_unavailable"
			default:
				s.failureKind = "missing_cursor"
			}
			return errors.New("invalid or interrupted live stream")
		}
		event := frame.Event
		t, err := time.Parse(time.RFC3339Nano, event.Ingested)
		source, valid := event.Attrs["original"].(string)
		if event.Workspace != scope {
			s.foreign++
			return errors.New("wrong SSE recipient")
		}
		if seen[event.ID] || s.order != nil && s.order[len(s.delay)] != event.ID {
			if seen[event.ID] || slices.Contains(s.order[:len(s.delay)], event.ID) {
				s.duplicates++
				return errors.New("duplicate SSE event")
			}
			s.unexpected++
			return errors.New("unexpected or reordered SSE event")
		}
		if err != nil || t.After(received) || event.Source != "authenticated-endpoint" ||
			!valid || expected[event.ID] != hash([]byte(source)) || event.Attrs["original_sha256"] != expected[event.ID] {
			s.invalid++
			s.failureKind = "altered_telemetry"
			return errors.New("altered SSE record or invalid timestamp")
		}
		if s.order == nil {
			seen[event.ID] = true
			s.records = append(s.records, reference{event.ID, event.Hash})
		} else {
			var digest [sha256.Size]byte
			if len(event.Hash) != hex.EncodedLen(len(digest)) {
				s.invalid++
				return errors.New("invalid envelope digest size")
			}
			if _, err := hex.Decode(digest[:], []byte(event.Hash)); err != nil {
				s.invalid++
				return errors.New("invalid envelope digest")
			}
			s.envelopes = append(s.envelopes, digest)
		}
		appendSource(sources, event.ID, expected[event.ID])
		s.delay = append(s.delay, received.Sub(t))
		if s.onValidated != nil {
			s.onValidated(len(s.delay))
		}
		if len(s.delay) == len(expected) {
			if s.route.records != 0 && (s.route.records != len(s.delay) || s.route.digest != hex.EncodeToString(sources.Sum(nil))) {
				return errors.New("SSE ordered source digest differs from subscription plan")
			}
			return nil
		}
	}
	if scan.Err() != nil {
		s.failureKind = "read_error"
	} else if s.failureKind == "" {
		s.failureKind = "early_eof"
	}
	return errors.New("SSE ended before all rows were received")
}
func streamReport(feeds []*stream, total int) object {
	times := make([]time.Duration, 0, total)
	var duplicates, foreign, unexpected, invalid int
	var routes []object
	for _, feed := range feeds {
		duplicates += feed.duplicates
		foreign += feed.foreign
		unexpected += feed.unexpected
		invalid += feed.invalid
		if feed.order != nil {
			routes = append(routes, object{"workspace": feed.scope, "subscriber": feed.subscriber, "planned": len(feed.order), "received": len(feed.delay),
				"failure_kind":      feed.failureKind,
				"independent_quota": feed.route.records, "missing_at_close": len(feed.order) - len(feed.delay),
				"duplicate_frames": feed.duplicates, "foreign_frames": feed.foreign,
				"unexpected_or_reordered_frames": feed.unexpected, "invalid_frames": feed.invalid,
				"planned_sequence_sha256": feed.route.digest, "received_sequence_sha256": feed.sourceDigest,
				"verified": feed.complete()})
		}
		times = append(times, feed.delay...)
	}
	return object{"target_frames": total, "duplicate_frames": duplicates, "foreign_frames": foreign, "unexpected_or_reordered_frames": unexpected, "invalid_frames": invalid,
		"routes": routes, "subscription": "All records on /api/v1/live for one workspace per subscriber. Readers close at the last planned frame. Counts cover validated prefixes and the first rejected frame.",
		"frames": len(times), "missing_at_close": total - len(times),
		"missing_scope":         "Remaining frames against the full plan. Includes unsent work after an early stop.",
		"journal_to_sse_client": distribution(times),
		"clock":                 "PostgreSQL statement timestamp to client receipt of the SSE data line on the same host. No rendering measurement."}
}

// One database per workspace. Walk the events table in rowid order,
// then look up the original, avoiding a sort of wide joined rows.
const projectionScan = `SELECT e.id,e.hash,o.raw,e.ts,coalesce(json_extract(e.data,'$.ingested'),'')
	FROM events AS e NOT INDEXED CROSS JOIN originals AS o ON o.w=e.w AND o.id=e.id
	WHERE e.w=? ORDER BY e.rowid`

// Confirm the same complete ordered ledger in PostgreSQL, local SQLite and
// all streams. Recompute the envelope hash in addition to comparing source
// bytes on the SSE side. The expected set comes from the submitted packets.
func (l *lab) reconcile(ctx context.Context, expected map[string]string, feeds []*stream, out object) (err error) {
	started := time.Now()
	proof := newProof()
	defer func() { proof.finish(out, started, err) }()
	n := len(expected)
	out["planned_records"] = n
	var head, published, position, journal, projection, originals int
	if err := l.pg.QueryRowContext(ctx, `SELECT head,published,(SELECT count(*) FROM bluesoc_live.events WHERE workspace=$1)
		FROM bluesoc_live.workspaces WHERE workspace=$1`, l.scope).Scan(&head, &published, &journal); err != nil {
		return readError("journal counts", 0, errors.Join(ctx.Err(), err))
	}
	out["postgres_head"], out["postgres_published"], out["postgres_rows"] = head, published, journal
	if err := l.store.DB.QueryRowContext(ctx, `SELECT position,(SELECT count(*) FROM events WHERE w=?),(SELECT count(*) FROM originals WHERE w=?)
		FROM team_projection WHERE w=?`, l.scope, l.scope, l.scope).Scan(&position, &projection, &originals); err != nil {
		return readError("projection counts", 0, errors.Join(ctx.Err(), err))
	}
	out["sqlite_head"], out["sqlite_rows"], out["sqlite_originals"] = position, projection, originals
	switch {
	case head != n || published != n || journal != n:
		return mismatch("count", "journal", 0, "journal counts disagree with plan")
	case position != n || projection != n || originals != n:
		return mismatch("count", "projection", 0, "projection counts disagree with plan")
	case len(feeds) != l.streams:
		return mismatch("count", "subscribers", 0, "subscriber count disagrees with plan")
	}
	local, err := l.store.DB.QueryContext(ctx, projectionScan, l.scope)
	if err != nil {
		return readError("projection query", 1, errors.Join(ctx.Err(), err))
	}
	defer local.Close()
	const page = 128
	for after := 0; after < n; after += page {
		if err := l.comparePage(ctx, after, min(after+page, n), local, expected, feeds, proof); err != nil {
			return err
		}
	}
	if local.Next() {
		return mismatch("count", "projection", n+1, "unexpected extra projection row")
	}
	if err := local.Err(); err != nil {
		return readError("projection completion", n+1, errors.Join(ctx.Err(), err))
	}
	out["ordered_records_verified"] = n
	if err := proof.clocks.finish(out); err != nil {
		return mismatch("commit_clock", "journal", proof.clocks.first, err.Error())
	}
	return nil
}

// Sort one bounded range to fit the 8 MiB PostgreSQL temporary-file
// limit. Drain the PG cursor before the first (possibly slow) SQLite step.
type journalRow struct {
	position   int
	id, digest string
	raw        []byte
	ingested   time.Time
	committed  sql.NullTime
}

func (l *lab) journalPage(ctx context.Context, after, through int) ([]journalRow, error) {
	rows, err := l.pg.QueryContext(ctx, `SELECT position,event_id,raw,encode(digest,'hex'),ingested,pg_xact_commit_timestamp(xmin)
		FROM bluesoc_live.events WHERE workspace=$1 AND position>$2 AND position<=$3 ORDER BY position`, l.scope, after, through)
	if err != nil {
		return nil, readError("journal query", after+1, errors.Join(ctx.Err(), err))
	}
	defer rows.Close()
	page := make([]journalRow, through-after)
	for i := range page {
		r := &page[i]
		if !rows.Next() {
			return nil, readError("journal cursor", after+i+1, errors.Join(ctx.Err(), rows.Err()))
		}
		if err := rows.Scan(&r.position, &r.id, &r.raw, &r.digest, &r.ingested, &r.committed); err != nil {
			return nil, readError("journal scan", after+i+1, errors.Join(ctx.Err(), err))
		}
	}
	if rows.Next() {
		return nil, mismatch("count", "journal", through+1, fmt.Sprintf("unexpected journal row after position %d", through))
	}
	if err := rows.Err(); err != nil {
		return nil, readError("journal page completion", through, errors.Join(ctx.Err(), err))
	}
	return page, nil
}
func (r *journalRow) check(position int, id, digest string, raw []byte, expected map[string]string) error {
	switch {
	case r.position != position:
		return mismatch("sequence", "journal and projection", position, fmt.Sprintf("unexpected journal sequence at position %d", position))
	case r.id != id:
		return mismatch("identity", "journal and projection", position, fmt.Sprintf("projection ID differs at position %d", position))
	case expected[id] == "":
		return mismatch("identity", "journal and projection", position, fmt.Sprintf("unplanned journal ID at position %d", position))
	case r.digest != digest:
		return mismatch("envelope_digest", "journal and projection", position, fmt.Sprintf("projection digest differs at position %d", position))
	case digest != hash(raw):
		return mismatch("envelope_digest", "journal and projection", position, fmt.Sprintf("projection checksum mismatch at position %d", position))
	case !bytes.Equal(raw, r.raw):
		return mismatch("envelope_bytes", "journal and projection", position, fmt.Sprintf("journal bytes differ at position %d", position))
	}
	return nil
}

func (l *lab) comparePage(ctx context.Context, after, through int, local *sql.Rows, expected map[string]string, feeds []*stream, proof *prefixProof) error {
	rows, err := l.journalPage(ctx, after, through)
	if err != nil {
		return err
	}
	for slot := range rows {
		i := after + slot
		r := &rows[slot]
		if !local.Next() {
			return readError("projection cursor", i+1, errors.Join(ctx.Err(), local.Err()))
		}
		var id, digest, stamp, ingested string
		var raw []byte
		if err := local.Scan(&id, &digest, &raw, &stamp, &ingested); err != nil {
			return readError("projection scan", i+1, errors.Join(ctx.Err(), err))
		}
		if err := r.check(i+1, id, digest, raw, expected); err != nil {
			return err
		}
		if err := proof.checkOriginal(r, expected[id], stamp, ingested); err != nil {
			return err
		}
		proof.clocks.measure(r, l.timing, l.heartbeats[id])

		for _, feed := range feeds {
			if feed.order != nil {
				if len(feed.order) != len(expected) || len(feed.envelopes) != len(expected) || feed.order[i] != id || hex.EncodeToString(feed.envelopes[i][:]) != digest {
					return mismatch("subscription", fmt.Sprintf("subscriber %d", feed.subscriber), r.position, "timed SSE differs from persisted evidence")
				}
				continue
			}
			if len(feed.records) != len(expected) || feed.records[i] != (reference{id, digest}) {
				return mismatch("subscription", fmt.Sprintf("subscriber %d", feed.subscriber), r.position, "SSE differs from persisted evidence")
			}
		}
		proof.verified++
	}
	return nil
}

func (l *lab) cases(ctx context.Context, id string, total int, out object) error {
	var state struct {
		Profile  string
		TeamLive bool `json:"team_live"`
		Count    int
		Cases    []model.Case
	}
	if err := l.api(ctx, "one", "GET", "state", nil, 200, &state); err != nil {
		return err
	}
	if !state.TeamLive || state.Profile != "team" || state.Count != total || len(state.Cases) != 1 {
		return errors.New("unexpected Team incident count")
	}
	c := state.Cases[0]
	if len(c.Alerts) != 1 || c.Alerts[0].EventID != id+":2" || c.Alerts[0].RuleID != "lab-load-sleep" {
		return errors.New("missing synthetic rule match")
	}
	route := "cases/" + url.PathEscape(c.ID)
	note := "Checked the single synthetic match"
	patch := object{"version": c.Version, "note": note, "disposition": "benign"}
	if err := l.api(ctx, "one", "PATCH", route, patch, 200, nil); err != nil {
		return err
	}
	if err := l.api(ctx, "two", "PATCH", route, patch, 409, nil); err != nil {
		return err
	}
	if err := l.api(ctx, "two", "GET", "state", nil, 200, &state); err != nil {
		return err
	}
	if len(state.Cases) != 1 || state.Cases[0].Version != c.Version+1 || state.Cases[0].Disposition != "benign" || !slices.Equal(state.Cases[0].Notes, []string{note}) {
		return errors.New("analyst revision mismatch")
	}
	out["case"] = object{"alerts": 1, "decision_version": c.Version + 1, "stale_edit_status": 409}
	return nil
}

func (l *lab) pages(ctx context.Context, devices []device, out object) error {
	limit := "fleet?limit=" + strconv.Itoa(pageSize)
	route := limit
	n := 0
	var calls []time.Duration
	for n < len(devices) {
		var result struct {
			Devices []struct {
				ID, Alias            string
				Events, Alerts, Risk int
				Readings             []json.RawMessage
			}
			More  bool   `json:"has_more"`
			Alias string `json:"next_alias"`
			ID    string `json:"next_id"`
		}
		start := time.Now()
		if err := l.api(ctx, "two", "GET", route, nil, 200, &result); err != nil {
			return err
		}
		calls = append(calls, time.Since(start))
		if len(result.Devices) != min(len(devices)-n, pageSize) {
			return errors.New("incomplete Fleet page")
		}
		for _, row := range result.Devices {
			d := devices[n]
			if row.ID != d.id.Device.ID || row.Alias != d.id.Device.Alias || row.Events != d.accepted || len(row.Readings) != 1 || row.Alerts != 0 || row.Risk != 0 {
				return errors.New("Fleet aggregate, ordering or decision mismatch")
			}
			n++
		}
		if result.More != (n < len(devices)) {
			return errors.New("unexpected Fleet pagination result")
		}
		if result.More {
			last := devices[n-1].id.Device
			if result.ID != last.ID || result.Alias != last.Alias {
				return errors.New("invalid Fleet cursor")
			}
			route = limit + "&after_alias=" + url.QueryEscape(last.Alias) + "&after_id=" + url.QueryEscape(last.ID)
		}
	}
	out["fleet_devices_verified"] = n
	out["fleet_page_requests"] = distribution(calls)
	return nil
}
