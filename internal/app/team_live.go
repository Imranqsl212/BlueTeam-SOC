package app

import (
	"bluesoc/internal/access"
	"bluesoc/internal/fleet"
	"bluesoc/internal/ingest"
	"bluesoc/internal/ingesttrace"
	"bluesoc/internal/model"
	"bluesoc/internal/team"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

var errProjection = errors.New("use a fresh Team Fleet database or restore the matching projection, receiver and PostgreSQL journal")

// CheckFleetMode is called before bootstrap or opening a receiver. A Team
// projection is never served with the unauthenticated Lite defaults.
func (s *Store) CheckFleetMode(ctx context.Context, w string, enabled, primary bool, p *access.Policy) error {
	var marked bool
	if err := s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='team_projection')").Scan(&marked); err != nil {
		return err
	}
	if !enabled {
		if marked {
			return errProjection
		}
		return nil
	}
	permitted := false
	if err := p.EachGrant(func(_, role, scope string) {
		if scope == w && role == "admin" {
			permitted = true
		}
	}); err != nil || !permitted {
		return team.ErrDenied
	}
	if marked {
		var bound string
		if err := s.DB.QueryRowContext(ctx, "SELECT w FROM team_projection").Scan(&bound); err != nil || bound != w {
			return errProjection
		}
	} else {
		var used bool
		if err := s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM spaces WHERE w LIKE 'fleet-%')").Scan(&used); err != nil {
			return err
		}
		if used || !primary {
			return errProjection
		}
	}
	s.liveWorkspace = w
	return nil
}

func installProjection(tx *sql.Tx, w string, fresh bool) error {
	// SQLite uses rowid as the implicit tie-breaker in this index. A live
	// reader can seek past its cursor, or step back from the newest row,
	// without sorting the workspace by rowid on the receiver's connection.
	// Install on existing projections too, preserving every cursor.
	if _, err := tx.Exec("CREATE INDEX IF NOT EXISTS team_event_arrival ON events(w)"); err != nil {
		return err
	}
	if !fresh {
		var pos int64
		if err := tx.QueryRow("SELECT position FROM team_projection WHERE w=?", w).Scan(&pos); err != nil {
			return errProjection
		}
		return nil
	}
	if _, err := tx.Exec("CREATE TABLE team_projection(w TEXT PRIMARY KEY REFERENCES spaces(w), position INTEGER NOT NULL CHECK(position>=0))"); err != nil {
		return err
	}
	_, err := tx.Exec("INSERT INTO team_projection VALUES(?,0)", w)
	return err
}

// Stream projection order directly from the events table. Starting with the
// originals index would require sorting all joined payloads before the first
// journal page could be checked. The originals lookup uses its (w,id) key.
const projectionPrefix = `SELECT e.id,e.hash,e.data,e.ts,o.raw
	FROM events AS e NOT INDEXED CROSS JOIN originals AS o ON o.w=e.w AND o.id=e.id
	WHERE e.w=? ORDER BY e.rowid`

func (s *Store) bindLiveProjection(ctx context.Context, db *sql.DB) error {
	w := s.liveWorkspace
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var ca, link, a, b string
		var pos, count int64
		if err := tx.QueryRow("SELECT authority,link,a,b,position,(SELECT count(*) FROM events WHERE w=?) FROM fleet_links JOIN spaces USING(w) JOIN team_projection USING(w) WHERE w=? AND source=?", w, w, fleetSource).Scan(&ca, &link, &a, &b, &pos, &count); err != nil || pos != count {
			return errProjection
		}
		// A secondary can be the first process to reopen an old projection.
		// It does not run receiver pairing, but must understand withdrawals
		// before projecting any outstanding journal rows.
		if s.fleet == nil {
			if err := installFleetAggregates(tx, w); err != nil {
				return err
			}
		}
		minutes, err := window(tx, w)
		if err != nil {
			return err
		}
		if err = team.BindLive(ctx, db, w, hash(encode([]string{w, ca, link})), hash(encode([]any{a, b, minutes}))); err != nil {
			return err
		}
		head, err := team.LiveHead(ctx, db, w)
		if err != nil {
			return err
		}
		if head < pos {
			return errProjection
		}
		// Check the complete prefix on startup. Equal row counts alone cannot
		// distinguish two restored copies with divergent evidence.
		rows, err := tx.Query(projectionPrefix, w)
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
				return errProjection
			}
			var input bytes.Buffer
			for _, r := range page {
				input.Write(r.Raw)
				input.WriteByte('\n')
			}
			cfg := ingest.Settings{Workspace: w, Source: fleetSource, LineOffset: int(i)}
			checked, err := ingest.Read(&input, cfg, time.Time{}, func(e model.Event, _ []byte) (string, error) {
				var id, digest, data, stamp string
				var raw []byte
				record := page[i-int64(cfg.LineOffset)]
				e.Ingested = record.Ingested
				at, err := time.Parse(time.RFC3339Nano, e.TS)
				if err != nil || e.ID != record.ID || !rows.Next() || rows.Scan(&id, &digest, &data, &stamp, &raw) != nil || id != e.ID || digest != e.Hash || stamp != at.Format(eventTimeLayout) || data != encode(e) || !bytes.Equal(raw, record.Raw) {
					return "", errProjection
				}
				i++
				return "accepted", nil
			})
			if err != nil || checked.Accepted != len(page) {
				return errProjection
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
		return projectJournal(ctx, tx, db, w, team.LiveReceipt{Position: head})
	})
}

// Only an authenticated batch validated by both readers and ingest can enter
// the canonical journal. If projection or publish fails after append, a retry
// sees the same immutable rows and catches up before returning a receipt.
func (s *Store) receiveTeamFleet(ctx context.Context, d fleet.Device, data string, n int) (fleet.Receipt, error) {
	if s.teamDB == nil {
		return fleet.Receipt{}, fleet.ErrUnavailable
	}
	var rows []team.LiveRow
	sum, err := ingest.Read(strings.NewReader(data), ingest.Settings{Workspace: d.Workspace, Source: fleetSource}, time.Now(), func(e model.Event, raw []byte) (string, error) {
		rows = append(rows, team.LiveRow{ID: e.ID, Raw: raw})
		return "accepted", nil
	})
	if err != nil || sum.Accepted != n || sum.Invalid != 0 {
		return fleet.Receipt{}, fleet.ErrInvalid
	}
	var receipt team.LiveReceipt
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		var err error
		finish := ingesttrace.Start(ctx, ingesttrace.Append)
		receipt, err = team.AppendLive(ctx, s.teamDB, d.Workspace, d.ID, rows)
		finish()
		if errors.Is(err, team.ErrStale) {
			return fleet.ErrConflict
		}
		if errors.Is(err, team.ErrInvalid) {
			return fleet.ErrInvalid
		}
		if err != nil {
			return err
		}
		return projectJournal(ctx, tx, s.teamDB, d.Workspace, receipt)
	})
	if err != nil {
		if !errors.Is(err, fleet.ErrConflict) && !errors.Is(err, fleet.ErrInvalid) {
			err = fleet.ErrUnavailable
		}
		return fleet.Receipt{}, err
	}
	return fleet.Receipt{Accepted: receipt.Accepted, Duplicates: receipt.Duplicates}, nil
}

// The write lock for this host's projection spans append, catch-up and
// publication. The projection cursor commits with the corresponding events.
func projectJournal(ctx context.Context, tx *sql.Tx, db *sql.DB, w string, receipt team.LiveReceipt) error {
	head := receipt.Position
	var pos int64
	var reconciled bool
	if err := tx.QueryRow(`SELECT position, EXISTS(SELECT 1 FROM fleet_reconciled WHERE w=?1)
		FROM team_projection WHERE w=?1`, w).Scan(&pos, &reconciled); err != nil {
		return err
	}
	if pos > head {
		return errProjection
	}
	from := pos
	var regrouped bool
	for pos < head {
		finish := ingesttrace.Start(ctx, ingesttrace.Page)
		page, err := team.LivePageThrough(ctx, db, w, pos, head, 256)
		finish()
		if err != nil {
			return err
		}
		if len(page) == 0 {
			return errProjection
		}
		var buf bytes.Buffer
		stamps := map[string]string{}
		actors := map[string]bool{}
		for _, r := range page {
			buf.Write(r.Raw)
			buf.WriteByte('\n')
			stamps[r.ID] = r.Ingested
			actors[r.Device] = true
		}
		finish = ingesttrace.Start(ctx, ingesttrace.Projection)
		sum, err := loadTracked(tx, ingest.Settings{Workspace: w, Source: fleetSource, LineOffset: int(pos)}, &buf, "", "", stamps, &regrouped)
		finish()
		if err != nil {
			return err
		}
		if sum.Accepted != len(page) {
			return errProjection
		}
		for actor := range actors {
			if _, err := tx.Exec("INSERT INTO audit(stamp,w,actor,action) VALUES(?,?,?,'fleet ingest')", now(), w, actor); err != nil {
				return err
			}
		}
		pos += int64(len(page))
		if _, err = tx.Exec("UPDATE team_projection SET position=? WHERE w=?", pos, w); err != nil {
			return err
		}
	}
	// A published head is immutable. Correct any legacy cases only on the
	// next advancing delivery and publish the full evidence set with it.
	if from < pos && !reconciled {
		if err := reconcileLegacyFleet(tx, w); err != nil {
			return err
		}
		regrouped = true
	}
	// Only the exact new interval may reuse previously checked cases. Startup,
	// catch-up, duplicate delivery and any regrouping always compare all cases.
	if reuseProjectedCases(receipt, from, regrouped) {
		finish := ingesttrace.Start(ctx, ingesttrace.Advance)
		advanced, err := team.AdvanceUnchangedLive(ctx, db, w, from, pos)
		finish()
		if err != nil || advanced {
			return err
		}
	}
	finish := ingesttrace.Start(ctx, ingesttrace.Cases)
	cs, err := cases(tx, w)
	finish()
	if err != nil {
		return err
	}
	defer ingesttrace.Start(ctx, ingesttrace.Publish)()
	return team.PublishLive(ctx, db, w, pos, cs)
}

func reuseProjectedCases(receipt team.LiveReceipt, from int64, regrouped bool) bool {
	return !regrouped && receipt.Accepted > 0 && receipt.Duplicates == 0 && receipt.Position-from == int64(receipt.Accepted)
}
