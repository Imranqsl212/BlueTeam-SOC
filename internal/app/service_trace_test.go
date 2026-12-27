package app

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceid"
)

func TestServicePathSeparatesReceiptFromDisplay(t *testing.T) {
	f := liveFixture(t, "app", "nginx")
	const w = serviceTestSpace
	const path = "services/shop/trace"
	f.call(w, "services/shop/notifications/configure", obj{"receiver": "duty", "enabled": true, "min_severity": "medium"}, 200, nil)
	c := f.incidentTraining()
	var detail serviceDetail
	f.call(w, "services/shop", nil, 200, &detail)
	for _, src := range detail.Service.Sources {
		if src.Mode == "live" && (src.LastOK == "" || src.Checked != src.LastOK) {
			t.Fatal("missing source check", src.ID)
		}
	}
	id := c.Case.Alerts[0].EventID
	read := func() eventPath {
		t.Helper()
		var p eventPath
		raw := f.call(w, path+"?id="+url.QueryEscape(id), nil, 200, &p)
		if strings.Contains(raw, "request_id") || strings.Contains(raw, "/api/login") || strings.Contains(raw, "duty") || strings.Contains(raw, id) || len(p.Reference) != 20 || p.Service != "shop" || len(p.Cases) != 1 || len(p.Cases[0].Notices) != 1 {
			t.Fatal(raw)
		}
		return p
	}
	p := read()
	d := p.Cases[0].Notices[0]
	if p.Position < 1 || p.Stored == "" || p.Received == "" || p.Projected == "" || p.Live.Sent != "" || p.Replay.Read != "" || p.Cases[0].ID != c.ID || !p.Cases[0].Trigger || d.State != "queued" || d.Accepted != "" || d.Queued == "" || p.SourceOK != "" {
		t.Fatal(p)
	}
	f.call(w, path+"?id="+id+"&id="+id, nil, 404, nil)
	f.call(w, "services/second/trace?id="+id, nil, 404, nil)
	f.setup("svc-neighbor")
	f.call("svc-neighbor", path+"?id="+id, nil, 404, nil)
	f.call(w, "live?event="+id+"&service=second", nil, 404, nil)
	out := f.call(w, "live?event="+id+"&service=shop", nil, 200, nil)
	var frame LiveEvent
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "data: ") && json.Unmarshal([]byte(line[6:]), &frame) != nil {
			t.Fatal("invalid SSE data")
		}
	}
	if frame.Cursor == "" || frame.Event.ID != id || read().Replay.Sent == "" || read().Replay.Read != "" {
		t.Fatal("replay did not send the selected event")
	}
	ack := obj{"cursors": []string{frame.Cursor}, "replay": true}
	f.call(w, path+"/read", obj{"cursors": []string{frame.Cursor, frame.Cursor}}, 400, nil)
	if raw := f.call("svc-neighbor", path+"/read", ack, 200, nil); !strings.Contains(raw, `"confirmed":0`) {
		t.Fatal(raw)
	}
	f.call(w, path+"/read", ack, 200, nil)
	q := read()
	if q.Replay.Read == "" || q.Live.Read != "" || q.Live.Sent != "" || q.Cases[0].Notices[0] != d {
		t.Fatal("replay changed live or notice status", q)
	}
	f.call(w, path+"/read", ack, 200, nil)
	if read().Replay != q.Replay {
		t.Fatal("duplicate changed the first client read")
	}
	f.call(w, "live?event="+id+"&service=shop", nil, 200, nil)
	if again := read(); again.Replay != q.Replay || again.Live != q.Live {
		t.Fatal("reopening this frame in another tab lost a confirmed read")
	}
	if _, err := f.s.DB.Exec("UPDATE service_notify_outbox SET status='accepted',attempts=2,accepted_ns=? WHERE w=? AND id=?", time.Now().UnixNano(), w, d.ID); err != nil {
		t.Fatal(err)
	}
	final := read()
	if final.Live.Read != "" || final.Cases[0].Notices[0].Accepted == "" || final.Cases[0].Notices[0].Attempts != 2 || final.Position != p.Position {
		t.Fatal(final)
	}
	request := httptest.NewRequest("GET", "/api/v1/live", nil)
	f.s.sentFrame(request, frame, false)
	f.call(w, path+"/read", obj{"cursors": []string{frame.Cursor}}, 200, nil)
	confirmed := read().Live
	f.s.sentFrame(request, frame, false)
	if again := read(); confirmed.Read == "" || again.Live != confirmed || again.Replay != q.Replay {
		t.Fatal("a reconnect lost the live receipt or changed the separate replay")
	}
	if _, err := f.s.DB.Exec("DELETE FROM service_event_path WHERE w=? AND id=?", w, id); err != nil {
		t.Fatal(err)
	}
	old := read()
	if old.Stored != "" || old.Projected != "" || old.Received == "" || old.Position != 0 {
		t.Fatal("old evidence was assigned new clocks", old)
	}
}
func TestServiceStreamReceiptBound(t *testing.T) {
	s := &Store{}
	r := httptest.NewRequest("GET", "http://127.0.0.1/api/v1/live", nil)
	for i := 0; i < maxStreamReceipts+20; i++ {
		s.sentFrame(r, LiveEvent{Cursor: fmt.Sprint(i), Event: model.Event{Workspace: serviceTestSpace, Host: "shop", Source: serviceid.Source}}, false)
	}
	if len(s.streamReceipts.receipts) != maxStreamReceipts || len(s.streamReceipts.order) != maxStreamReceipts {
		t.Fatal("unbounded observation history")
	}
	if _, ok := s.streamReceipts.receipts[streamKey{serviceTestSpace, "shop", "local", "0", false}]; ok {
		t.Fatal("old receipt not evicted")
	}
}
