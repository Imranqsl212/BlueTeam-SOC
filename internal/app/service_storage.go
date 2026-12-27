package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"bluesoc/internal/serviceid"
	"bluesoc/internal/team"
)

const (
	expiryBatch        = 1000
	expiryReceiptLimit = 500000
	expiryReviewTTL    = 5 * time.Minute
)

// This belongs to the named service space, never to the Demo database,
// independent files or Fleet. Expiry is opt-in and is disabled in Team.
// The paired PostgreSQL journal depends on its complete local prefix.
const serviceStorageSchema = `
CREATE TABLE IF NOT EXISTS service_retention (
 w TEXT, sid TEXT, revision TEXT NOT NULL, hours INTEGER NOT NULL CHECK(hours IN (0,1,24,168,720,2160)),
 actor TEXT NOT NULL, local INTEGER NOT NULL, changed TEXT NOT NULL, swept TEXT NOT NULL DEFAULT '',
 paused TEXT NOT NULL DEFAULT '', PRIMARY KEY(w,sid), FOREIGN KEY(w,sid) REFERENCES services(w,sid)
);
CREATE TABLE IF NOT EXISTS service_expiry_reviews (
 w TEXT, sid TEXT, actor TEXT, local INTEGER NOT NULL, token_hash TEXT NOT NULL, hours INTEGER NOT NULL,
 revision TEXT NOT NULL, created TEXT NOT NULL, expires TEXT NOT NULL, cutoff TEXT NOT NULL, digest TEXT NOT NULL,
 PRIMARY KEY(w,sid,actor), FOREIGN KEY(w,sid) REFERENCES services(w,sid)
);
CREATE TABLE IF NOT EXISTS service_expired (
 w TEXT, sid TEXT NOT NULL, reference BLOB CHECK(length(reference)=32),
 content BLOB NOT NULL CHECK(length(content)=32),
 PRIMARY KEY(w,reference), FOREIGN KEY(w,sid) REFERENCES services(w,sid)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS service_expiry_order ON service_events(w,sid,received,id);
CREATE INDEX IF NOT EXISTS service_expired_site ON service_expired(w,sid);
CREATE TABLE IF NOT EXISTS service_evidence (
 w TEXT, sid TEXT NOT NULL, id TEXT, PRIMARY KEY(w,id),
 FOREIGN KEY(w,sid) REFERENCES services(w,sid),
 FOREIGN KEY(w,id) REFERENCES service_events(w,id)
) WITHOUT ROWID;
`

type serviceStorage struct {
	Workspace        string `json:"workspace"`
	Service          string `json:"service"`
	Profile          string `json:"profile"`
	Manage           bool   `json:"manage"`
	Records          int    `json:"records"`
	Bytes            int    `json:"bytes"`
	WorkspaceRecords int    `json:"workspace_records"`
	WorkspaceBytes   int    `json:"workspace_bytes"`
	MaxRecords       int    `json:"max_records"`
	MaxBytes         int    `json:"max_bytes"`
	Disk             string `json:"disk"`
	ReserveBytes     int    `json:"reserve_bytes"`
	Hours            int    `json:"hours"`
	Protected        int    `json:"protected"`
	Eligible         int    `json:"eligible"`
	Oldest           string `json:"oldest_at"`
	LastSweep        string `json:"last_sweep_at"`
	Expired          int    `json:"expired"`
	WorkspaceExpired int    `json:"workspace_expired"`
	MaxExpired       int    `json:"max_expired"`
	Paused           string `json:"paused"`
	revision, actor  string
	local            bool
}

type expiryPreview struct {
	Workspace string `json:"workspace"`
	Service   string `json:"service"`
	Hours     int    `json:"hours"`
	ID        string `json:"preview_id"`
	Expires   string `json:"expires_at"`
	Cutoff    string `json:"cutoff"`
	Eligible  int    `json:"eligible"`
	Bytes     int    `json:"eligible_bytes"`
	Protected int    `json:"protected"`
	Batch     int    `json:"batch_limit"`
}

func validRetentionHours(h int) bool {
	return slices.Contains([]int{0, 1, 24, 168, 720, 2160}, h)
}

func (s *Store) serviceDisk() string {
	n, err := serviceFreeBytes(s.serviceDir)
	if err != nil {
		return "unavailable"
	}
	if n < serviceReserve {
		return "reserve"
	}
	return "ok"
}

func (s *Store) storageHeader(ctx context.Context, tx *sql.Tx, w, sid string) (serviceStorage, error) {
	st := serviceStorage{Workspace: w, Service: sid, MaxBytes: serviceByteLimit, MaxRecords: serviceRowLimit, ReserveBytes: serviceReserve, MaxExpired: expiryReceiptLimit}
	if !serviceid.Workspace(w) || !serviceid.Valid(sid) {
		return st, sql.ErrNoRows
	}
	err := tx.QueryRowContext(ctx, `SELECT sp.profile,
       coalesce(p.revision,''),coalesce(p.hours,0),coalesce(p.actor,''),coalesce(p.local,0),coalesce(p.swept,''),coalesce(p.paused,''),
       coalesce(u.records,0),coalesce(u.bytes,0),
       (SELECT count(*) FROM service_expired WHERE w=?1),
       (SELECT count(*) FROM service_expired WHERE w=?1 AND sid=?2)
       FROM services s JOIN service_spaces sp USING(w)
       LEFT JOIN service_usage u USING(w) LEFT JOIN service_retention p USING(w,sid)
       WHERE s.w=?1 AND s.sid=?2`, w, sid).Scan(&st.Profile, &st.revision, &st.Hours, &st.actor, &st.local, &st.LastSweep, &st.Paused,
		&st.WorkspaceRecords, &st.WorkspaceBytes, &st.WorkspaceExpired, &st.Expired)
	if err != nil {
		return st, err
	}
	if !validRetentionHours(st.Hours) || (st.Profile == "team") != (s.teamDB != nil) ||
		st.Hours != 0 && (len(st.revision) != 64 || st.actor == "") {
		return st, errServiceMode
	}
	st.Disk = s.serviceDisk()
	st.Manage = st.Profile == "lite" && s.serviceCapabilities(ctx, w).Manage
	switch {
	case st.Profile != "lite":
		st.Paused = "profile"
	case st.Disk != "ok":
		st.Paused = "disk"
	case st.WorkspaceExpired >= expiryReceiptLimit:
		st.Paused = "receipts_full"
	case st.Hours != 0 && !s.expiryAuthorized(st):
		st.Paused = "profile"
	}
	return st, nil
}

func (s *Store) expiryAuthorized(st serviceStorage) bool {
	if st.Profile != "lite" || s.teamDB != nil {
		return false
	}
	if st.local {
		return s.serviceAuth == nil && st.actor == "local"
	}
	return s.serviceAuth.ServiceAdministrator(st.actor, st.Workspace)
}

func expireBefore(at time.Time, hours int) string {
	if hours == 0 {
		return ""
	}
	return serviceStamp(at.Add(-time.Duration(hours) * time.Hour))
}

func (s *Store) serviceStorageStatus(ctx context.Context, tx *sql.Tx, w, sid string, at time.Time) (serviceStorage, error) {
	st, err := s.storageHeader(ctx, tx, w, sid)
	if err != nil {
		return st, err
	}
	// One site with expiry off is the default Lite installation. The
	// transaction already read the workspace counters. Use them only
	// after confirming this site owns the entire workspace. Count the
	// retained IDs from the same evidence query used for a full review.
	// Never use this shortcut to preview, authorize or perform a deletion.
	if st.Hours == 0 {
		err = tx.QueryRowContext(ctx, protectedServiceIDs+`
		    SELECT coalesce((SELECT min(received) FROM service_events WHERE w=?1 AND sid=?2),''),
		        (SELECT count(*) FROM held h CROSS JOIN service_events e
		         ON e.w=?1 AND e.id=h.id WHERE e.sid=?2)
		    WHERE NOT EXISTS (SELECT 1 FROM services WHERE w=?1 AND sid<>?2)`,
			w, sid).Scan(&st.Oldest, &st.Protected)
		if err == nil {
			st.Records, st.Bytes = st.WorkspaceRecords, st.WorkspaceBytes
			return st, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return serviceStorage{}, err
		}
	}
	plan, err := reviewExpiry(ctx, tx, w, sid, expireBefore(at, st.Hours), false)
	if err != nil {
		return serviceStorage{}, err
	}
	st.Records, st.Bytes, st.Protected, st.Eligible, st.Oldest = plan.records, plan.size, plan.protected, plan.count, plan.oldest
	return st, nil
}

// The preview records a one-use capability digest and a digest of *all*
// eligible rows at the original cutoff, not just the first batch. Later
// arrivals are outside this review. Changed evidence requires another review.
func (s *Store) serviceStorageAPI(tx *sql.Tx, r *http.Request, w, sid string, p []string) (any, error) {
	ctx := r.Context()
	if r.URL.RawQuery != "" {
		return nil, team.ErrInvalid
	}
	if len(p) == 3 && r.Method == http.MethodGet {
		return s.serviceStorageStatus(ctx, tx, w, sid, time.Now())
	}
	if r.Method != http.MethodPost || len(p) != 4 || p[3] != "preview" && p[3] != "apply" {
		return nil, sql.ErrNoRows
	}
	st, err := s.storageHeader(ctx, tx, w, sid)
	if err != nil {
		return nil, err
	}
	if !st.Manage || s.teamDB != nil {
		return nil, team.ErrDenied
	}
	actor, role := serviceActor(ctx)
	local := role == "local"
	if local && s.serviceAuth != nil || !local && !s.serviceAuth.ServiceAdministrator(actor, w) {
		return nil, team.ErrDenied
	}
	hours := -1
	var id string
	var confirm bool
	fields := map[string]any{"hours": &hours}
	if p[3] == "apply" {
		fields["confirm"] = &confirm
		fields["preview_id"] = &id
	}
	if adminBody(r, fields) != nil || !validRetentionHours(hours) || p[3] == "apply" && (!confirm || len(id) != 64 || strings.Trim(id, "0123456789abcdef") != "") {
		return nil, team.ErrInvalid
	}
	if hours != 0 && st.Paused != "" {
		return nil, errServiceCapacity
	}
	at := time.Now().UTC()
	if p[3] == "preview" {
		v := expiryPreview{Workspace: w, Service: sid, ID: hash(uid()), Hours: hours, Expires: serviceStamp(at.Add(expiryReviewTTL)), Cutoff: expireBefore(at, hours), Batch: expiryBatch}
		plan, err := reviewExpiry(ctx, tx, w, sid, v.Cutoff, true)
		if err != nil {
			return nil, err
		}
		v.Eligible, v.Bytes, v.Protected = plan.count, plan.eligibleBytes, plan.protected
		_, err = tx.ExecContext(ctx, `INSERT INTO service_expiry_reviews(w,sid,actor,local,token_hash,hours,revision,created,expires,cutoff,digest)
            VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(w,sid,actor) DO UPDATE SET
            local=excluded.local,token_hash=excluded.token_hash,hours=excluded.hours,revision=excluded.revision,
            created=excluded.created,expires=excluded.expires,cutoff=excluded.cutoff,digest=excluded.digest`,
			w, sid, actor, local, hash(v.ID), hours, st.revision, serviceStamp(at), v.Expires, v.Cutoff, plan.digest)
		if err != nil {
			return nil, err
		}
		return v, writeAudit(tx, r, w, "services/storage/preview/"+sid)
	}
	var cutoff, digest string
	err = tx.QueryRowContext(ctx, `SELECT cutoff,digest FROM service_expiry_reviews
        WHERE w=? AND sid=? AND actor=? AND local=? AND token_hash=? AND hours=? AND revision=? AND created<=? AND expires>?`,
		w, sid, actor, local, hash(id), hours, st.revision, serviceStamp(at), serviceStamp(at)).Scan(&cutoff, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, stale
	}
	if err != nil {
		return nil, err
	}
	plan, err := reviewExpiry(ctx, tx, w, sid, cutoff, true)
	if err != nil {
		return nil, err
	}
	if plan.digest != digest || hours == 0 && cutoff != "" || hours != 0 && (cutoff == "" || cutoff > expireBefore(at, hours)) {
		return nil, stale
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM service_expiry_reviews WHERE w=? AND sid=?", w, sid); err != nil {
		return nil, err
	}
	st.Hours, st.actor, st.local, st.revision = hours, actor, local, hash(uid())
	_, err = tx.ExecContext(ctx, `INSERT INTO service_retention(w,sid,hours,revision,actor,local,changed) VALUES(?,?,?,?,?,?,?)
        ON CONFLICT(w,sid) DO UPDATE SET hours=excluded.hours,revision=excluded.revision,actor=excluded.actor,
        local=excluded.local,changed=excluded.changed,paused=''`, w, sid, hours, st.revision, actor, local, serviceStamp(at))
	if err != nil {
		return nil, err
	}
	if err = logGateway(tx, w, sid, "", actor, "retention_changed", "", "", fmt.Sprintf("Confirmed %d hours of receipt-based retention. Zero disables expiry.", hours)); err != nil {
		return nil, err
	}
	if hours != 0 {
		if err = s.expireServiceBatch(ctx, tx, st, plan, at); err != nil {
			return nil, err
		}
	}
	if err = writeAudit(tx, r, w, fmt.Sprintf("services/storage/apply/%s/%d", sid, hours)); err != nil {
		return nil, err
	}
	select {
	case s.expiryWake <- struct{}{}:
	default:
	}
	return s.serviceStorageStatus(ctx, tx, w, sid, at)
}

// Keep only matching digests for replay recognition after expiry. The old
// payload, timestamp, route, endpoint and original source ID are not stored.
func retiredID(id string) []byte {
	key := sha256.Sum256([]byte(id))
	return key[:]
}

func retainDigest(tx *sql.Tx, w, sid, id, content string) error {
	digest, err := hex.DecodeString(content)
	if err != nil || len(digest) != sha256.Size {
		return errServiceMode
	}
	_, err = tx.Exec("INSERT INTO service_expired(w,sid,reference,content) VALUES(?,?,?,?)", w, sid, retiredID(id), digest)
	return err
}
