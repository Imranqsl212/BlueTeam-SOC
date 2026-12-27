package app

import (
	"bytes"
	"context"
	"database/sql"
	"slices"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/team"
)

func (s *Store) serviceTeamSpace(w string) bool {
	return slices.Contains(s.services.Workspaces, w)
}

// The process holds the SQLite writer for this workspace from grant checks
// through projection. Team commits evidence to the existing journal first.
// An interrupted local copy resumes from its last committed position.
func (s *Store) appendService(ctx context.Context, tx *sql.Tx, w string, item serviceDefinition, fresh []team.LiveRow) (int, error) {
	if s.teamDB != nil {
		if !s.serviceTeamSpace(w) {
			return 0, team.ErrDenied
		}
		receipt, err := team.AppendService(ctx, s.teamDB, w, item.ID, item.Environment, fresh)
		if err != nil {
			return 0, err
		}
		if err = s.projectServices(ctx, tx, s.teamDB, w, receipt.Position); err != nil {
			return 0, err
		}
		return receipt.Accepted, nil
	}
	var pos int64
	if err := tx.QueryRow("SELECT position FROM service_spaces WHERE w=? AND profile='lite'", w).Scan(&pos); err != nil {
		return 0, err
	}
	stamp := now()
	records := make([]team.LiveRecord, len(fresh))
	for i, row := range fresh {
		records[i] = team.LiveRecord{LiveRow: row, Position: pos + int64(i) + 1, Ingested: stamp}
	}
	changed := make(map[string][]model.Event)
	if err := insertServicePage(tx, w, pos, records, changed); err != nil {
		return 0, err
	}
	return len(fresh), s.reconcileServices(ctx, tx, w, changed)
}

func (s *Store) bindServiceProjection(ctx context.Context, db *sql.DB, w string) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var id, a, b string
		var pos, total, indexed int64
		err := tx.QueryRow(`SELECT identity,a,b,position,
         (SELECT count(*) FROM events WHERE w=?1),(SELECT count(*) FROM service_events WHERE w=?1)
         FROM service_spaces JOIN spaces USING(w) WHERE w=?1 AND profile='team'`, w).Scan(&id, &a, &b, &pos, &total, &indexed)
		if err != nil || total != pos || indexed != pos || a != serviceRuleA || b != serviceRuleB {
			return errServiceMode
		}
		if err = team.BindService(ctx, db, w, hash(encode([]string{"service-journal-v1", w, id})), hash(encode([]string{a, b, "service-signals-1"}))); err != nil {
			return err
		}
		head, err := team.LiveHead(ctx, db, w)
		if err != nil {
			return err
		}
		if pos > head {
			return errServiceMode
		}
		if err = verifyServicePrefix(ctx, tx, db, w, pos); err != nil {
			return err
		}
		return s.projectServices(ctx, tx, db, w, head)
	})
}

func verifyServicePrefix(ctx context.Context, tx *sql.Tx, db *sql.DB, w string, pos int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT e.id,e.hash,e.data,e.ts,o.raw,i.sid,i.iid,i.received,i.ts,i.size
        FROM events e CROSS JOIN originals o ON o.w=e.w AND o.id=e.id
        CROSS JOIN service_events i ON i.w=e.w AND i.id=e.id
        WHERE e.w=? ORDER BY e.rowid`, w)
	if err != nil {
		return err
	}
	defer rows.Close()
	for i := int64(0); i < pos; {
		page, err := team.LivePageThrough(ctx, db, w, i, pos, 256)
		if err != nil {
			return err
		}
		if len(page) == 0 {
			return errServiceMode
		}
		err = serviceRecords(w, i, page, func(e model.Event, clean []byte) error {
			var id, digest, data, stamp, sid, iid, received, order string
			var raw []byte
			var size int
			ts, _ := time.Parse(time.RFC3339Nano, e.TS)
			receipt, _ := time.Parse(time.RFC3339Nano, e.Ingested)
			if !rows.Next() || rows.Scan(&id, &digest, &data, &stamp, &raw, &sid, &iid, &received, &order, &size) != nil ||
				e.ID != id || digest != e.Hash || data != encode(e) || stamp != ts.UTC().Format(eventTimeLayout) ||
				!bytes.Equal(raw, clean) || sid != e.Host || iid != e.Attrs["source_id"] ||
				received != receipt.UTC().Format(eventTimeLayout) || order != stamp || size != len(raw) {
				return errServiceMode
			}
			return nil
		})
		if err != nil {
			return err
		}
		i += int64(len(page))
	}
	if rows.Next() {
		return errServiceMode
	}
	return rows.Err()
}

func (s *Store) projectServices(ctx context.Context, tx *sql.Tx, db *sql.DB, w string, head int64) error {
	var pos int64
	if err := tx.QueryRow("SELECT position FROM service_spaces WHERE w=? AND profile='team'", w).Scan(&pos); err != nil {
		return err
	}
	if head < pos {
		return errServiceMode
	}
	changed := make(map[string][]model.Event)
	for pos < head {
		page, err := team.LivePageThrough(ctx, db, w, pos, head, 256)
		if err != nil {
			return err
		}
		if len(page) == 0 {
			return errServiceMode
		}
		if err = insertServicePage(tx, w, pos, page, changed); err != nil {
			return err
		}
		pos += int64(len(page))
	}
	if err := s.reconcileServices(ctx, tx, w, changed); err != nil {
		return err
	}
	cs, err := cases(tx, w)
	if err != nil {
		return err
	}
	return team.PublishLive(ctx, db, w, pos, cs)
}
