package app

import (
	"database/sql"
	"errors"
	"net/http"
	"sync"
	"time"

	"bluesoc/internal/serviceid"
	"bluesoc/internal/team"
)

// These observations are deliberately local to the running console. A slow
// tab, a replay or a client that never confirms a frame cannot delay storage,
// the notification worker or the stream. Keep no raw data, headers or tokens.
type streamKey struct {
	workspace, service, actor, cursor string
	replay                            bool
}

type streamReceipt struct {
	Sent string `json:"sent_at,omitempty"`
	Read string `json:"read_at,omitempty"`
}

const maxStreamReceipts = 4096

type serviceStreamReceipts struct {
	mu       sync.Mutex
	order    []streamKey
	next     int
	receipts map[streamKey]streamReceipt
}

func (s *Store) sentFrame(r *http.Request, frame LiveEvent, replay bool) {
	e := frame.Event
	if !serviceid.Workspace(e.Workspace) || e.Source != serviceid.Source || !serviceid.Valid(e.Host) {
		return
	}
	actor, _ := serviceActor(r.Context())
	key := streamKey{e.Workspace, e.Host, actor, frame.Cursor, replay}
	book := &s.streamReceipts
	book.mu.Lock()
	defer book.mu.Unlock()
	if book.receipts == nil {
		book.receipts = make(map[streamKey]streamReceipt)
	}
	// A reconnect or a second tab can flush the same cursor again. The
	// first confirmed read of this frame is still evidence of delivery.
	if _, found := book.receipts[key]; found {
		return
	}
	if len(book.order) < maxStreamReceipts {
		book.order = append(book.order, key)
	} else {
		delete(book.receipts, book.order[book.next])
		book.order[book.next] = key
		book.next = (book.next + 1) % maxStreamReceipts
	}
	book.receipts[key] = streamReceipt{Sent: now()}
}

func (s *Store) confirmStreamRead(r *http.Request, w, sid string) (any, error) {
	var data struct {
		Cursors []string `json:"cursors"`
		Replay  bool     `json:"replay"`
	}
	if r.URL.RawQuery != "" || !serviceid.Workspace(w) || body(r, &data) != nil || len(data.Cursors) == 0 || len(data.Cursors) > 100 {
		return nil, team.ErrInvalid
	}
	actor, _ := serviceActor(r.Context())
	seen := map[string]bool{}
	for _, cursor := range data.Cursors {
		if _, err := parseLiveCursor(cursor); err != nil || cursor == "" || cursor == "0" || seen[cursor] {
			return nil, team.ErrInvalid
		}
		seen[cursor] = true
	}
	confirmed := 0
	book := &s.streamReceipts
	book.mu.Lock()
	defer book.mu.Unlock()
	for cursor := range seen {
		key := streamKey{w, sid, actor, cursor, data.Replay}
		if receipt, ok := book.receipts[key]; ok {
			if receipt.Read == "" {
				receipt.Read = now()
				book.receipts[key] = receipt
			}
			confirmed++
		}
	}
	return obj{"confirmed": confirmed}, nil
}

type pathNotice struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	State    string `json:"state"`
	Attempts int    `json:"attempts"`
	Queued   string `json:"queued_at"`
	Accepted string `json:"accepted_at,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

type pathCase struct {
	ID      string       `json:"id"`
	Opened  string       `json:"opened_at"`
	Trigger bool         `json:"trigger"`
	Notices []pathNotice `json:"notices"`
}

type eventPath struct {
	Reference   string        `json:"reference"`
	Service     string        `json:"service"`
	Source      string        `json:"source"`
	Position    int64         `json:"position,omitempty"`
	Received    string        `json:"received_at"`
	Stored      string        `json:"stored_at,omitempty"`
	Projected   string        `json:"projected_at,omitempty"`
	Live        streamReceipt `json:"live"`
	Replay      streamReceipt `json:"replay"`
	Cases       []pathCase    `json:"cases"`
	Limited     bool          `json:"limited"`
	Checked     string        `json:"checked_at"`
	SourceCheck string        `json:"source_checked_at,omitempty"`
	SourceOK    string        `json:"source_ok_at,omitempty"`
	Lag         int64         `json:"lag_ms"`
	SourceState string        `json:"source_state"`
	Dropped     int64         `json:"service_dropped"`
}

// The service event ID is already a source-bound opaque digest. The shorter
// display reference is never accepted for a lookup. Older records have no
// recorded insert/index times; leave them unknown rather than inferring them.
func (s *Store) eventPath(tx *sql.Tx, r *http.Request, w string, item serviceDefinition) (eventPath, error) {
	q := r.URL.Query()
	id := q.Get("id")
	sid := item.ID
	if len(q) != 1 || len(q["id"]) != 1 || !serviceid.Belongs(id, serviceid.Prefix(w, sid, item.Environment)) {
		return eventPath{}, sql.ErrNoRows
	}
	result := eventPath{Reference: hash(id)[:20], Service: sid, Cases: []pathCase{}}
	var rowid int64
	var raw string
	err := tx.QueryRowContext(r.Context(), `SELECT e.rowid,e.data,i.iid,i.received,
	        coalesce(p.position,0),coalesce(p.stored,''),coalesce(p.projected,''),
	        coalesce((SELECT dropped FROM service_notify_stats WHERE w=i.w AND sid=i.sid),0)
	    FROM service_events i JOIN events e USING(w,id)
	    LEFT JOIN service_event_path p USING(w,id)
	    WHERE i.w=? AND i.sid=? AND i.id=?`, w, sid, id).Scan(&rowid, &raw, &result.Source, &result.Received, &result.Position, &result.Stored, &result.Projected, &result.Dropped)
	if err != nil {
		return eventPath{}, err
	}
	src, err := readSource(tx, w, sid, result.Source)
	if err != nil {
		return eventPath{}, err
	}
	status := s.describeSource(w, item, src.serviceSource, time.Now().UTC())
	result.SourceCheck, result.SourceOK, result.Lag, result.SourceState = status.Checked, status.LastOK, status.Lag, status.Status
	actor, _ := serviceActor(r.Context())
	key := streamKey{w, sid, actor, encodeLiveCursor(rowid, raw), false}
	book := &s.streamReceipts
	book.mu.Lock()
	result.Live = book.receipts[key]
	key.replay = true
	result.Replay = book.receipts[key]
	book.mu.Unlock()
	// Include a prior opening trigger even when the incident later accrued
	// different evidence. A related record is not necessarily its cause.
	rows, err := tx.QueryContext(r.Context(), `WITH related AS (
	    SELECT case_id FROM service_case_events WHERE w=?1 AND event_id=?3
	    UNION SELECT case_id FROM service_history WHERE w=?1 AND sid=?2 AND actor='service-rules'
	      AND action='opened' AND json_extract(details,'$.event_id')=?3
	  )
	  SELECT h.case_id,h.stamp,json_extract(h.details,'$.event_id')=?3,
	    coalesce(n.id,''),coalesce(n.kind,''),coalesce(n.status,''),coalesce(n.attempts,0),
	    coalesce(n.created_ns,0),coalesce(n.accepted_ns,0),coalesce(n.reason,'')
	  FROM related x JOIN service_history h ON h.w=?1 AND h.sid=?2 AND h.case_id=x.case_id
	  LEFT JOIN service_notify_outbox n ON n.w=h.w AND n.sid=h.sid AND n.case_id=h.case_id
	  WHERE h.actor='service-rules' AND h.action='opened'
	  ORDER BY h.seq,n.seq LIMIT 65`, w, sid, id)
	if err != nil {
		return eventPath{}, err
	}
	defer rows.Close()
	for n := 0; rows.Next(); n++ {
		if n == 64 {
			result.Limited = true
			break
		}
		var link pathCase
		var notice pathNotice
		var queued, accepted int64
		if err := rows.Scan(&link.ID, &link.Opened, &link.Trigger, &notice.ID, &notice.Kind, &notice.State, &notice.Attempts, &queued, &accepted, &notice.Reason); err != nil {
			return eventPath{}, err
		}
		if len(result.Cases) == 0 || result.Cases[len(result.Cases)-1].ID != link.ID {
			link.Notices = []pathNotice{}
			result.Cases = append(result.Cases, link)
		}
		if notice.ID != "" {
			if queued <= 0 {
				return eventPath{}, errServiceMode
			}
			notice.Queued = serviceStamp(time.Unix(0, queued))
			if accepted > 0 {
				notice.Accepted = serviceStamp(time.Unix(0, accepted))
			}
			c := &result.Cases[len(result.Cases)-1]
			c.Notices = append(c.Notices, notice)
		}
	}
	result.Checked = now()
	return result, rows.Err()
}

// Re-read just one committed event on demand through the same SSE encoder.
// Never restart the entire history, ingest data or enqueue a second alert.
func (s *Store) replayServiceFrame(out http.ResponseWriter, r *http.Request, w string) error {
	q := r.URL.Query()
	sid, id := q.Get("service"), q.Get("event")
	if !serviceid.Workspace(w) || !serviceid.Valid(sid) || len(q) != 2 || len(q["event"]) != 1 || len(q["service"]) != 1 || len(id) > 128 || r.Header.Get("Last-Event-ID") != "" {
		return errors.New("choose one service event")
	}
	var row int64
	if err := s.DB.QueryRowContext(r.Context(), `SELECT e.rowid FROM events e JOIN service_events i USING(w,id) WHERE w=? AND i.sid=? AND id=?`, w, sid, id).Scan(&row); err != nil {
		return err
	}
	items, err := s.readLiveBatch(r.Context(), w, row-1, 1)
	if err != nil {
		return err
	}
	if len(items) != 1 || items[0].Event.ID != id || items[0].Event.Host != sid || items[0].Event.Workspace != w {
		return sql.ErrNoRows
	}
	if _, err = s.authorize(r.Context(), w); err != nil {
		return err
	}
	out.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	out.Header().Set("X-Accel-Buffering", "no")
	if writeLiveFrame(out, items[0]) == nil {
		s.sentFrame(r, items[0], true)
	}
	return nil
}
