// The live ledger is opt-in. PostgreSQL owns the append order and evidence,
// while the receiver projects committed records into a shared local SQLite
// database. A failed projection can resume at its last committed position.
package team

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"

	"bluesoc/internal/ingest"
	"bluesoc/internal/ingesttrace"
	"github.com/lib/pq"
)

// Heap and index extension locks are per relation. Spread new journals
// across a fixed number of physical relations without adding DDL on a
// workspace bind. Both uniqueness constraints include the partition key.
// Existing single-table journals keep their layout and logical contract.
const liveEventPartitions = ` PARTITION BY HASH (workspace);
DO $partition$
BEGIN
 FOR bucket IN 0..15 LOOP
  EXECUTE format('CREATE TABLE bluesoc_live.events_p%s PARTITION OF bluesoc_live.events
                  FOR VALUES WITH (MODULUS 16, REMAINDER %s)', bucket, bucket);
 END LOOP;
END;
$partition$`

const liveSchema = `CREATE SCHEMA bluesoc_live;
CREATE TABLE bluesoc_live.meta (
 singleton boolean PRIMARY KEY CHECK (singleton),
 version integer NOT NULL CHECK (version=1)
);
INSERT INTO bluesoc_live.meta VALUES(true,1);
CREATE TABLE bluesoc_live.workspaces (
 workspace text COLLATE "C" PRIMARY KEY REFERENCES bluesoc_team.evidence(workspace),
 identity_digest bytea NOT NULL CHECK (octet_length(identity_digest)=32),
 rules_digest bytea NOT NULL CHECK (octet_length(rules_digest)=32),
 head bigint NOT NULL DEFAULT 0 CHECK (head>=0),
 published bigint NOT NULL DEFAULT 0 CHECK (published BETWEEN 0 AND head)
);
CREATE TABLE bluesoc_live.events (
 workspace text COLLATE "C" NOT NULL REFERENCES bluesoc_live.workspaces(workspace),
 position bigint NOT NULL CHECK (position>0),
 device text COLLATE "C" NOT NULL CHECK (device ~ '^[0-9a-f]{32}$'),
 event_id text COLLATE "C" NOT NULL CHECK (event_id LIKE device || ':%'),
 raw bytea NOT NULL CHECK (octet_length(raw) BETWEEN 1 AND 262144),
 digest bytea NOT NULL CHECK (digest=sha256(raw)),
 ingested timestamptz NOT NULL DEFAULT statement_timestamp(),
 PRIMARY KEY (workspace,position),
 UNIQUE (workspace,event_id)
)` + liveEventPartitions + `;
CREATE TABLE bluesoc_live.case_versions (
 workspace text COLLATE "C" NOT NULL,
 case_id text COLLATE "C" NOT NULL,
 version bigint NOT NULL CHECK (version>0),
 position bigint NOT NULL,
 snapshot bytea NOT NULL,
 digest bytea NOT NULL CHECK (digest=sha256(snapshot)),
 PRIMARY KEY (workspace,case_id,version),
 UNIQUE (workspace,case_id,position),
 FOREIGN KEY (workspace,case_id) REFERENCES bluesoc_team.decisions(workspace,case_id),
 FOREIGN KEY (workspace,position) REFERENCES bluesoc_live.events(workspace,position)
)`

var (
	liveWorkspace = regexp.MustCompile(`^fleet-[A-Za-z0-9_.-]{1,56}$`)
	liveDevice    = regexp.MustCompile(`^[a-f0-9]{32}$`)
)

// Use the existing Team startup lock to serialize both binding modes and the
// first opt-in installation. Missing relations after restore must fail closed.
func bindingLock(ctx context.Context, tx *sql.Tx) (bool, error) {
	if _, err := tx.ExecContext(ctx, `SELECT pg_catalog.pg_advisory_xact_lock(1112298835,1)`); err != nil {
		return false, err
	}
	var installed bool
	err := tx.QueryRowContext(ctx, `SELECT to_regnamespace('bluesoc_live') IS NOT NULL
        FROM bluesoc_team.meta WHERE singleton AND version=2`).Scan(&installed)
	return installed, err
}

func hasLiveBinding(ctx context.Context, tx *sql.Tx, w string) (bool, error) {
	var bound bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM bluesoc_live.workspaces WHERE workspace=$1)
        FROM bluesoc_live.meta WHERE singleton AND version=1
          AND EXISTS (SELECT FROM pg_catalog.pg_class c WHERE c.oid='bluesoc_live.events'::regclass
              AND (c.relkind='r' OR (c.relkind='p' AND
                  (SELECT count(*) FROM pg_catalog.pg_inherits WHERE inhparent=c.oid)=16)))`, w).Scan(&bound)
	return bound, err
}

// BindLive pins the receiver and rule configuration digests for one Fleet
// workspace. A domain-separated pin in the original evidence table protects
// against starting an old snapshot-only server over live decisions.
func BindLive(ctx context.Context, db *sql.DB, w, identity, rules string) error {
	if !liveWorkspace.MatchString(w) {
		return ErrInvalid
	}
	return bindJournal(ctx, db, w, identity, rules)
}

func bindJournal(ctx context.Context, db *sql.DB, w, identity, rules string) error {
	if len(identity) != 64 || len(rules) != 64 {
		return ErrInvalid
	}
	a, err := hex.DecodeString(identity)
	b, other := hex.DecodeString(rules)
	if err != nil || other != nil {
		return ErrInvalid
	}
	pin := sha256.Sum256(append(append([]byte("bluesoc-live-v1:"+w+":"), a...), b...))
	_, err = transact(ctx, db, func(tx *sql.Tx) (bool, error) {
		installed, err := bindingLock(ctx, tx)
		if err != nil {
			return false, err
		}
		if !installed {
			if _, err = tx.ExecContext(ctx, liveSchema); err != nil {
				return false, err
			}
		}
		bound, err := hasLiveBinding(ctx, tx, w)
		if err != nil {
			return false, err
		}
		if bound {
			var same bool
			if err = tx.QueryRowContext(ctx, `SELECT identity_digest=$2 AND rules_digest=$3 AND digest=$4
                AND head=coalesce((SELECT max(position) FROM bluesoc_live.events WHERE workspace=$1),0)
                AND head=(SELECT count(*) FROM bluesoc_live.events WHERE workspace=$1)
                FROM bluesoc_live.workspaces JOIN bluesoc_team.evidence USING(workspace)
                WHERE workspace=$1`, w, a, b, pin[:]).Scan(&same); err != nil {
				return false, err
			}
			if !same {
				return false, ErrStale
			}
			return true, nil
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO bluesoc_team.evidence(workspace,digest)
            SELECT $1,$2 WHERE NOT EXISTS(SELECT FROM bluesoc_team.decisions WHERE workspace=$1)
            ON CONFLICT DO NOTHING`, w, pin[:])
		if err != nil {
			return false, err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return false, ErrStale
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO bluesoc_live.workspaces(workspace,identity_digest,rules_digest)
             VALUES($1,$2,$3)`, w, a, b)
		return true, err
	})
	return err
}

type LiveRow struct {
	ID  string
	Raw []byte // One converted endpoint row, including the original source bytes.
}

type LiveRecord struct {
	LiveRow
	Position int64
	Device   string
	Ingested string
}

type LiveReceipt struct {
	Accepted, Duplicates int
	Position             int64
}

// The authenticated receiver validates and converts the endpoint record.
// Recheck its identity against the server-owned scope before persistence.
func (r LiveRow) valid(device string) bool {
	if len(r.Raw) == 0 || len(r.Raw) > ingest.MaxRowBytes || !utf8.Valid(r.Raw) || bytes.ContainsAny(r.Raw, "\r\n") {
		return false
	}
	var fields struct {
		ID       string `json:"id"`
		Device   string `json:"device_id"`
		Sequence uint64 `json:"sequence"`
	}
	return json.Unmarshal(r.Raw, &fields) == nil && fields.Device == device && fields.Sequence > 0 &&
		fields.ID == r.ID && r.ID == device+":"+strconv.FormatUint(fields.Sequence, 10)
}

// AppendLive accepts a validated batch from one authenticated device. One
// row lock orders all commits within a workspace, even across receivers.
// Reject the entire batch on conflict, including new rows before a collision.
func AppendLive(ctx context.Context, db *sql.DB, w, device string, rows []LiveRow) (LiveReceipt, error) {
	if !liveWorkspace.MatchString(w) {
		return LiveReceipt{}, ErrInvalid
	}
	return appendJournal(ctx, db, w, device, rows, 256)
}

func appendJournal(ctx context.Context, db *sql.DB, w, device string, rows []LiveRow, limit int) (LiveReceipt, error) {
	if !liveDevice.MatchString(device) || len(rows) == 0 || len(rows) > limit {
		return LiveReceipt{}, ErrInvalid
	}
	ids := make([]string, 0, len(rows))
	pending := make(map[string][]byte, len(rows))
	size := 0
	for _, r := range rows {
		size += len(r.Raw)
		if size > 16<<20 || !validJournalRow(w, device, r) {
			return LiveReceipt{}, ErrInvalid
		}
		if previous, ok := pending[r.ID]; ok {
			if !bytes.Equal(previous, r.Raw) {
				return LiveReceipt{}, ErrStale
			}
			continue
		}
		ids = append(ids, r.ID)
		pending[r.ID] = r.Raw
	}
	return transact(ctx, db, func(tx *sql.Tx) (LiveReceipt, error) {
		if err := checkServiceBinding(ctx, tx, w); err != nil {
			return LiveReceipt{}, err
		}
		var head int64
		finish := ingesttrace.Start(ctx, ingesttrace.HeadLock)
		err := tx.QueryRowContext(ctx, `SELECT head FROM bluesoc_live.workspaces WHERE workspace=$1 FOR UPDATE`, w).Scan(&head)
		finish()
		if err != nil {
			return LiveReceipt{}, err
		}
		finish = ingesttrace.Start(ctx, ingesttrace.PriorRows)
		prior, err := tx.QueryContext(ctx, `SELECT event_id,raw FROM bluesoc_live.events WHERE workspace=$1 AND event_id=ANY($2)`, w, pq.Array(ids))
		if err != nil {
			finish()
			return LiveReceipt{}, err
		}
		defer prior.Close()
		for prior.Next() {
			var id string
			var raw []byte
			if err = prior.Scan(&id, &raw); err != nil {
				finish()
				return LiveReceipt{}, err
			}
			if !bytes.Equal(raw, pending[id]) {
				finish()
				return LiveReceipt{}, ErrStale
			}
			delete(pending, id)
		}
		finish()
		if err = prior.Err(); err != nil {
			return LiveReceipt{}, err
		}
		accepted := len(pending)
		if accepted > 0 {
			if head > math.MaxInt64-int64(accepted) {
				return LiveReceipt{}, ErrStore
			}
			var fresh []string
			var data pq.ByteaArray
			for _, id := range ids {
				if raw, ok := pending[id]; ok {
					fresh = append(fresh, id)
					data = append(data, raw)
				}
			}
			finish = ingesttrace.Start(ctx, ingesttrace.InsertRows)
			result, err := tx.ExecContext(ctx, `INSERT INTO bluesoc_live.events(workspace,position,device,event_id,raw,digest)
              SELECT $1,$2::bigint+n,$3,event_id,raw,sha256(raw)
              FROM unnest($4::text[],$5::bytea[]) WITH ORDINALITY AS batch(event_id,raw,n)`, w, head, device, pq.Array(fresh), data)
			finish()
			if err != nil {
				return LiveReceipt{}, err
			}
			if n, err := result.RowsAffected(); err != nil || n != int64(accepted) {
				return LiveReceipt{}, ErrStore
			}
			head += int64(accepted)
			finish = ingesttrace.Start(ctx, ingesttrace.UpdateHead)
			_, err = tx.ExecContext(ctx, `UPDATE bluesoc_live.workspaces SET head=$2 WHERE workspace=$1`, w, head)
			finish()
			if err != nil {
				return LiveReceipt{}, err
			}
		}
		return LiveReceipt{Accepted: accepted, Duplicates: len(rows) - accepted, Position: head}, nil
	})
}

// LiveHead and LivePage are internal projection operations. They do not
// authorize an HTTP client to read a workspace.
func LiveHead(ctx context.Context, db *sql.DB, w string) (int64, error) {
	if !journalWorkspace(w) {
		return 0, ErrInvalid
	}
	conn, release, err := ingesttrace.Checkout(ctx, db, ingesttrace.PageHeadCheckout)
	if err != nil {
		return 0, safeError(ctx, err)
	}
	defer release()
	defer ingesttrace.Start(ctx, ingesttrace.PageHeadQuery)()
	var head int64
	err = conn.QueryRowContext(ctx, `SELECT head FROM bluesoc_live.workspaces WHERE workspace=$1`, w).Scan(&head)
	return head, safeError(ctx, err)
}

func LivePage(ctx context.Context, db *sql.DB, w string, after int64, limit int) ([]LiveRecord, error) {
	if after < 0 || limit < 1 || limit > 256 {
		return nil, ErrInvalid
	}
	head, err := LiveHead(ctx, db, w)
	if err != nil {
		return nil, err
	}
	return LivePageThrough(ctx, db, w, after, head, limit)
}

// LivePageThrough reads a contiguous page through a committed position
// supplied by LiveHead or AppendLive for this workspace. The journal is
// append-only, so later commits cannot change this prefix. Publication
// still checks the current head before making a projection visible.
func LivePageThrough(ctx context.Context, db *sql.DB, w string, after, head int64, limit int) ([]LiveRecord, error) {
	if !journalWorkspace(w) || after < 0 || head < 0 || limit < 1 || limit > 256 {
		return nil, ErrInvalid
	}
	if after > head {
		return nil, ErrStale
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	limit = int(min(int64(limit), head-after))
	page := make([]LiveRecord, 0, limit)
	if limit == 0 {
		return page, nil
	}
	conn, release, err := ingesttrace.Checkout(ctx, db, ingesttrace.PageCheckout)
	if err != nil {
		return nil, safeError(ctx, err)
	}
	defer release()
	defer ingesttrace.Start(ctx, ingesttrace.PageQuery)()
	rows, err := conn.QueryContext(ctx, `SELECT position,device,event_id,raw,ingested,digest FROM bluesoc_live.events
        WHERE workspace=$1 AND position>$2 ORDER BY position LIMIT $3`, w, after, limit)
	if err != nil {
		return nil, safeError(ctx, err)
	}
	defer rows.Close()
	for rows.Next() {
		var r LiveRecord
		var ingested time.Time
		var digest []byte
		if err = rows.Scan(&r.Position, &r.Device, &r.ID, &r.Raw, &ingested, &digest); err != nil {
			return nil, safeError(ctx, err)
		}
		sum := sha256.Sum256(r.Raw)
		if r.Position != after+int64(len(page))+1 || !bytes.Equal(digest, sum[:]) || !validJournalRow(w, r.Device, r.LiveRow) {
			return nil, ErrStore
		}
		r.Ingested = ingested.UTC().Format(time.RFC3339Nano)
		page = append(page, r)
	}
	if err = rows.Err(); err != nil {
		return nil, safeError(ctx, err)
	}
	if len(page) != limit {
		return nil, ErrStore
	}
	return page, nil
}
