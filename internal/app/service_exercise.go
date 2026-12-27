package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/serviceexample"
	"bluesoc/internal/serviceinput"
	"bluesoc/internal/team"
)

// Example events are available only to the two fixed training readers. They
// never drive live health, a real traffic forecast or another service's case.
func reservedExample(id string) bool { return id == "example-nginx" || id == "example-app" }

func trainingEvent(e model.Event) bool {
	id, _ := e.Attrs["source_id"].(string)
	return reservedExample(id)
}

var errExercise = errors.New("connect both live sources, verify the shop request and use an active training source in a private lab")

func (s *Store) readyShop(ctx context.Context, tx *sql.Tx, w, sid string) (serviceDefinition, error) {
	if !s.services.inLab(w) || sid != "shop" {
		return serviceDefinition{}, team.ErrDenied
	}
	item, _, err := serviceByID(tx, w, sid)
	if err != nil {
		return item, err
	}
	if !s.services.labService(w, item) {
		return item, team.ErrDenied
	}
	for _, format := range []string{"app", "nginx"} {
		b, ok := s.services.binding(w, sid, format)
		if !ok || b.Format != format {
			return item, errExercise
		}
		src, err := readSource(tx, w, sid, format)
		if err != nil || !b.matches(item, src.sourceDefinition) || !src.TrustedRequestID {
			return item, errExercise
		}
		visible := s.describeSource(w, item, src.serviceSource, time.Now())
		if visible.Status != "quiet" && visible.Status != "healthy" {
			return item, errExercise
		}
	}
	events, err := readRowsContext[model.Event](ctx, tx, serviceSelect+` AND i.iid IN ('nginx','app')
   AND json_extract(e.data,'$.kind')='http_request' ORDER BY i.ts DESC,i.id DESC LIMIT 256`, w, sid)
	if err != nil {
		return item, err
	}
	for _, q := range serviceinput.Correlate(events) {
		if q.Counted && q.Confidence == "paired" && q.Status == 200 && q.Route == "/api/orders" {
			return item, nil
		}
	}
	return item, errExercise
}

// Keep both batches stable across retries. The short incident fits the UTC
// five-minute scope used by case replay, even at a bucket boundary.
func exerciseEnd(at time.Time) time.Time {
	end := at.UTC().Truncate(time.Millisecond)
	bucket := end.Truncate(5 * time.Minute)
	if end.Sub(bucket) < 10*time.Second {
		end = bucket.Add(-time.Millisecond)
	}
	return end
}

func (s *Store) exerciseService(r *http.Request, w, sid string) (any, error) {
	ctx := r.Context()
	if !s.services.inLab(w) || sid != "shop" || !s.serviceCapabilities(ctx, w).Manage {
		return nil, team.ErrDenied
	}
	var set string
	if err := adminBody(r, map[string]any{"set": &set}); err != nil {
		return nil, err
	}
	if set != "control" && set != "incident" {
		return nil, errExercise
	}
	// In Team the definitions must already exist if the journal commits and
	// the local projection is interrupted. Register before appending evidence.
	var anchor string
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		if _, err := s.readyShop(ctx, tx, w, sid); err != nil {
			return err
		}
		for _, format := range []string{"nginx", "app"} {
			def := sourceDefinition{ID: "example-" + format, Format: format, Resource: "fixture", Mode: "import", TrustedRequestID: true}
			stats := sourceStats{Status: "waiting", Version: format + "/1"}
			if _, err := tx.Exec(`INSERT INTO service_inputs(w,sid,iid,config,stats)
     SELECT ?,?,?,?,? WHERE (SELECT count(*) FROM service_inputs WHERE w=? AND sid=?)<32
     ON CONFLICT(w,sid,iid) DO NOTHING`, w, sid, def.ID, encode(def), encode(stats), w, sid); err != nil {
				return err
			}
			src, err := readSource(tx, w, sid, def.ID)
			if err != nil || src.sourceDefinition != def || src.Status == "revoked" {
				return errExercise
			}
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO service_exercises(w,sid,anchor) VALUES(?,?,?)`, w, sid, serviceStamp(exerciseEnd(time.Now()))); err != nil {
			return err
		}
		return tx.QueryRow("SELECT anchor FROM service_exercises WHERE w=? AND sid=?", w, sid).Scan(&anchor)
	})
	if err != nil {
		return nil, err
	}
	end, err := time.Parse(time.RFC3339Nano, anchor)
	if err != nil {
		return nil, errServiceMode
	}
	rows := serviceexample.Scenario(end)
	if set == "control" {
		rows = serviceexample.Control(end.Add(-65 * time.Second))
	}
	if _, err = s.authorize(ctx, w); err != nil {
		return nil, err
	}
	accepted := 0
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		item, err := s.readyShop(ctx, tx, w, sid)
		if err != nil {
			return err
		}
		var fresh []team.LiveRow
		size := 0
		for _, format := range []string{"nginx", "app"} {
			src, err := readSource(tx, w, sid, "example-"+format)
			if err != nil || src.Status == "revoked" {
				return errExercise
			}
			var lines [][]byte
			for _, row := range rows {
				if row.Format == format {
					lines = append(lines, row.Row)
				}
			}
			page, summary, n, err := prepareServiceBatch(tx, item.bind(w, src.sourceDefinition), lines)
			if err != nil {
				return err
			}
			if summary.Invalid+summary.Conflicts != 0 {
				return errServiceMode
			}
			fresh = append(fresh, page...)
			size += n
		}
		if len(fresh) > 0 {
			if err = s.serviceCapacity(tx, w, len(fresh), size); err != nil {
				return err
			}
			accepted, err = s.appendService(ctx, tx, w, item, fresh)
			if err != nil {
				return err
			}
			if err = writeAudit(tx, r, w, "services/lab/example/"+sid+"/"+set); err != nil {
				return err
			}
		}
		return nil
	})
	return obj{"accepted": accepted, "duplicates": len(rows) - accepted}, err
}
