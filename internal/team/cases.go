package team

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"bluesoc/internal/model"
)

type Patch struct {
	Version     int     `json:"version"`
	Owner       *string `json:"owner,omitempty"`
	Disposition *string `json:"disposition,omitempty"`
	Note        *string `json:"note,omitempty"`
}

type Change struct {
	Patch
	Actor            string `json:"actor"`
	Role             string `json:"role"`
	At               string `json:"at"`
	EvidenceVersion  int    `json:"evidence_version,omitempty"`
	EvidencePosition int64  `json:"evidence_position,omitempty"`
}

type binding struct {
	ID     string `json:"case_id"`
	Digest string `json:"evidence"`
}

// Exclude every local decision. The evidence digest binds this workspace,
// source, ordered event IDs, ordered alert descriptors and case context.
// The caller owns the immutable raw events referenced by those IDs.
func snapshotBytes(c model.Case) []byte {
	c.Version, c.Owner, c.Disposition, c.Notes = 0, "", "", nil
	data, _ := json.Marshal(c)
	return data
}

func fingerprint(c model.Case) string {
	sum := sha256.Sum256(snapshotBytes(c))
	return hex.EncodeToString(sum[:])
}

// load runs after authorization in the caller's transaction. Bind every
// first view in one statement, then read one consistent batch. Ordered
// inserts avoid deadlocks for concurrent batches presented in reverse order.
func load(ctx context.Context, tx *sql.Tx, w string, cs []model.Case, lock, live bool) ([]model.Case, error) {
	if err := requireProjection(ctx, tx, w, live); err != nil {
		return nil, err
	}
	bindings := make([]binding, len(cs))
	index := make(map[string]int, len(cs))
	for i, c := range cs {
		if c.Workspace != w {
			return nil, ErrDenied
		}
		if _, exists := index[c.ID]; exists || !name.MatchString(c.ID) || c.Source == "" {
			return nil, ErrInvalid
		}
		index[c.ID] = i
		bindings[i] = binding{c.ID, fingerprint(c)}
	}
	encoded, err := json.Marshal(bindings)
	if err != nil {
		return nil, ErrInvalid
	}
	payload := string(encoded)
	const batch = `jsonb_to_recordset($2::jsonb) AS b(case_id text,evidence text)`
	// Live cases are bound only by publication, never by a reader.
	if !live {
		if _, err := tx.ExecContext(ctx, `
 INSERT INTO bluesoc_team.decisions(workspace,case_id,evidence)
 SELECT $1,b.case_id,decode(b.evidence,'hex') FROM `+batch+`
 ORDER BY b.case_id COLLATE "C" ON CONFLICT (workspace,case_id) DO NOTHING`, w, payload); err != nil {
			return nil, err
		}
	}
	query := `SELECT d.case_id,encode(d.evidence,'hex'),d.version,d.owner,d.disposition,d.notes
 FROM bluesoc_team.decisions AS d JOIN ` + batch + ` ON d.case_id=b.case_id
 WHERE d.workspace=$1`
	if lock {
		query += " FOR UPDATE OF d"
	}
	rows, err := tx.QueryContext(ctx, query, w, payload)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := slices.Clone(cs)
	for rows.Next() {
		var id, digest, owner, disposition string
		var notes []byte
		var version int
		if err := rows.Scan(&id, &digest, &version, &owner, &disposition, &notes); err != nil {
			return nil, err
		}
		i, ok := index[id]
		if !ok || bindings[i].Digest != digest {
			return nil, ErrStale
		}
		delete(index, id)
		c := &result[i]
		c.Version, c.Owner, c.Disposition, c.Notes = version, owner, disposition, nil
		if err := json.Unmarshal(notes, &c.Notes); err != nil {
			return nil, err
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(index) > 0 {
		return nil, ErrStale
	}
	return result, nil
}

// Reads requires one workspace and preserves the caller's case ordering.
func Reads(ctx context.Context, db *sql.DB, actor string, cs []model.Case) ([]model.Case, error) {
	return reads(ctx, db, actor, cs, false)
}

func reads(ctx context.Context, db *sql.DB, actor string, cs []model.Case, live bool) ([]model.Case, error) {
	if len(cs) == 0 {
		return []model.Case{}, nil
	}
	w := cs[0].Workspace
	return transact(ctx, db, func(tx *sql.Tx) ([]model.Case, error) {
		if _, err := grant(ctx, tx, actor, w); err != nil {
			return nil, err
		}
		return load(ctx, tx, w, cs, false, live)
	})
}

func Read(ctx context.Context, db *sql.DB, actor string, c model.Case) (model.Case, error) {
	cs, err := Reads(ctx, db, actor, []model.Case{c})
	if err != nil {
		return model.Case{}, err
	}
	return cs[0], nil
}

func validText(s string) bool { return utf8.ValidString(s) && !strings.ContainsRune(s, 0) }

// Return only the normalized fields supplied by this writer for the audit row.
func apply(c *model.Case, p Patch) (Patch, error) {
	if p.Version != c.Version {
		return Patch{}, ErrStale
	}
	if p.Owner == nil && p.Disposition == nil && p.Note == nil {
		return Patch{}, ErrInvalid
	}
	if p.Owner != nil {
		if len(*p.Owner) > 128 || !validText(*p.Owner) {
			return Patch{}, ErrInvalid
		}
		c.Owner = strings.TrimSpace(*p.Owner)
		p.Owner = &c.Owner
	}
	if p.Disposition != nil {
		switch *p.Disposition {
		case "open", "investigating", "benign", "escalated", "closed":
			c.Disposition = *p.Disposition
		default:
			return Patch{}, ErrInvalid
		}
	}
	if p.Note != nil {
		note := strings.TrimSpace(*p.Note)
		if !validText(note) || len(note) == 0 || len(note) > 4096 || len(c.Notes) >= 100 {
			return Patch{}, ErrInvalid
		}
		c.Notes = append(c.Notes, note)
		p.Note = &note
	}
	c.Version++
	p.Version = c.Version
	return p, nil
}

func Update(ctx context.Context, db *sql.DB, actor string, c model.Case, p Patch) (model.Case, error) {
	return update(ctx, db, actor, c, p, false)
}

func update(ctx context.Context, db *sql.DB, actor string, c model.Case, p Patch, live bool) (model.Case, error) {
	return transact(ctx, db, func(tx *sql.Tx) (model.Case, error) {
		role, err := grant(ctx, tx, actor, c.Workspace)
		if err != nil {
			return model.Case{}, err
		}
		if role != "analyst" && role != "admin" {
			return model.Case{}, ErrDenied
		}
		cases, err := load(ctx, tx, c.Workspace, []model.Case{c}, true, live)
		if err != nil {
			return model.Case{}, err
		}
		current := cases[0]
		change, err := apply(&current, p)
		if err != nil {
			return model.Case{}, err
		}
		notes, err := json.Marshal(current.Notes)
		if err != nil {
			return model.Case{}, err
		}
		result, err := tx.ExecContext(ctx, `
 UPDATE bluesoc_team.decisions SET version=version+1,owner=$4,disposition=$5,notes=$6::jsonb
 WHERE workspace=$1 AND case_id=$2 AND version=$3`, c.Workspace, c.ID, p.Version, current.Owner, current.Disposition, string(notes))
		if err != nil {
			return model.Case{}, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return model.Case{}, err
		}
		if n != 1 {
			return model.Case{}, ErrStale
		}
		_, err = tx.ExecContext(ctx, `
 INSERT INTO bluesoc_team.history(workspace,case_id,version,actor,role,owner,disposition,note)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, c.Workspace, c.ID, change.Version, actor, role, change.Owner, change.Disposition, change.Note)
		return current, err
	})
}

// History returns the latest 100 committed changes in ascending revision
// order. Older versions remain in PostgreSQL.
func History(ctx context.Context, db *sql.DB, actor, w, id string) (any, error) {
	changes, err := transact(ctx, db, func(tx *sql.Tx) ([]Change, error) {
		if _, err := grant(ctx, tx, actor, w); err != nil {
			return nil, err
		}
		if !name.MatchString(id) {
			return nil, ErrInvalid
		}
		live, err := liveBinding(ctx, tx, w)
		if err != nil {
			return nil, err
		}
		query := `SELECT version,actor,role,at,owner,disposition,note,0,0
 FROM bluesoc_team.history WHERE workspace=$1 AND case_id=$2 ORDER BY version DESC LIMIT 100`
		if live {
			query = `SELECT h.version,h.actor,h.role,h.at,h.owner,h.disposition,h.note,s.version,s.position
 FROM bluesoc_team.history h LEFT JOIN LATERAL (
  SELECT version,position FROM bluesoc_live.case_versions
  WHERE workspace=h.workspace AND case_id=h.case_id AND version<=h.version
  ORDER BY version DESC LIMIT 1
 ) s ON true WHERE h.workspace=$1 AND h.case_id=$2 ORDER BY h.version DESC LIMIT 100`
		}
		rows, err := tx.QueryContext(ctx, query, w, id)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		entries := []Change{}
		for rows.Next() {
			var entry Change
			var at time.Time
			if err := rows.Scan(&entry.Version, &entry.Actor, &entry.Role, &at, &entry.Owner, &entry.Disposition, &entry.Note, &entry.EvidenceVersion, &entry.EvidencePosition); err != nil {
				return nil, err
			}
			entry.At = at.UTC().Format(time.RFC3339Nano)
			entries = append(entries, entry)
		}
		slices.Reverse(entries)
		return entries, rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return changes, nil
}
