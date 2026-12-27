package app

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"bluesoc/internal/detect"
	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
	"bluesoc/internal/serviceid"
	"bluesoc/internal/serviceinput"
	"bluesoc/internal/servicenotify"
)

// The ordinary snapshot verifier already checks SQLite, case JSON, references,
// event IDs, timestamps and original digests. Also check the service indexes,
// not just the independently valid copies of the same evidence. A restored
// receiver must never use a mismatched receipt time or attribution for expiry.
type serviceSnapshot struct {
	positions map[string]int
	last      map[string]int
}

func checkServiceSnapshot(ctx context.Context, db *sql.DB) (serviceSnapshot, error) {
	var snapshot serviceSnapshot
	var installed, evidence, paths bool
	var storage, filters int
	if err := db.QueryRowContext(ctx, `SELECT
        EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='service_spaces'),
        EXISTS(SELECT 1 FROM spaces WHERE source=? AND w GLOB 'svc-*'),
        EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='service_event_path'),
        (SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('service_filters','service_filter_matches')),
        (SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN (
            'service_expired','service_retention','service_expiry_reviews','service_evidence'))`, serviceid.Source).Scan(&installed, &evidence, &paths, &filters, &storage); err != nil {
		return snapshot, err
	}
	if (!installed && (evidence || storage != 0 || paths || filters != 0)) || (storage != 0 && storage != 4) ||
		(filters != 0 && (filters != 2 || !paths)) {
		return snapshot, errServiceMode
	}
	if !installed {
		return snapshot, nil
	}

	// The first catalog revision has no retirement tables. Verify it without
	// creating any on the snapshot. Installation happens only on the copy.
	retired := "0"
	if storage == 4 {
		retired = "(SELECT count(*) FROM service_expired x WHERE x.w=p.w)"
		if err := checkServiceStorageSnapshot(ctx, db); err != nil {
			return snapshot, err
		}
	}

	rows, err := db.QueryContext(ctx, `SELECT p.w,p.position,p.profile,s.source,
        coalesce(u.records,0),coalesce(u.bytes,0),
        (SELECT count(*) FROM events e WHERE e.w=p.w),
        (SELECT count(*) FROM service_events i WHERE i.w=p.w),
        (SELECT coalesce(sum(i.size),0) FROM service_events i WHERE i.w=p.w),`+retired+`
        FROM service_spaces p JOIN spaces s USING(w) LEFT JOIN service_usage u USING(w)`)
	if err != nil {
		return snapshot, err
	}
	defer rows.Close()
	snapshot.positions = map[string]int{}
	snapshot.last = map[string]int{}
	for rows.Next() {
		var w, profile, source string
		var position, n, size, events, indexed, bytes, expired int
		if err = rows.Scan(&w, &position, &profile, &source, &n, &size, &events, &indexed, &bytes, &expired); err != nil {
			return snapshot, err
		}
		if !serviceid.Workspace(w) || source != serviceid.Source || n != events || n != indexed || size != bytes ||
			position != n+expired || (profile != "lite" && (profile != "team" || expired > 0)) ||
			expired > expiryReceiptLimit || n > serviceRowLimit || bytes > serviceByteLimit {
			return snapshot, errors.New("service snapshot position or retained usage does not match the evidence")
		}
		snapshot.positions[w] = position
	}
	if err = rows.Err(); err != nil {
		return snapshot, err
	}
	if err = rows.Close(); err != nil {
		return snapshot, err
	}
	var bad bool
	err = db.QueryRowContext(ctx, `SELECT EXISTS(
        SELECT 1 FROM spaces s WHERE s.source=? AND s.w GLOB 'svc-*' AND NOT EXISTS(SELECT 1 FROM service_spaces p WHERE p.w=s.w)
        UNION ALL SELECT 1 FROM services WHERE NOT json_valid(definition) OR json_extract(definition,'$.id') IS NOT sid
        UNION ALL SELECT 1 FROM service_inputs WHERE NOT json_valid(config) OR NOT json_valid(stats)
            OR json_extract(config,'$.id') IS NOT iid OR generation<1
        UNION ALL SELECT 1 FROM service_events i JOIN events e USING(w,id) JOIN originals o USING(w,id)
            JOIN service_inputs k USING(w,sid,iid) JOIN services d USING(w,sid)
            WHERE e.ts<>i.ts OR i.size<=0 OR length(CAST(o.raw AS BLOB))<>i.size
            OR json_extract(e.data,'$.host') IS NOT i.sid OR json_extract(e.data,'$.attrs.source_id') IS NOT i.iid
            OR json_extract(e.data,'$.attrs.environment') IS NOT json_extract(d.definition,'$.environment')
            OR json_extract(e.data,'$.attrs.resource') IS NOT json_extract(k.config,'$.resource')
            OR json_extract(e.data,'$.attrs.reader') IS NOT (json_extract(k.config,'$.format')||'/1')
        UNION ALL SELECT 1 FROM service_cases k JOIN incidents c USING(w,id)
            WHERE NOT json_valid(k.info) OR json_extract(k.info,'$.id') IS NOT k.id OR json_extract(k.info,'$.service') IS NOT k.sid
            OR json_extract(c.data,'$.id') IS NOT k.id OR json_extract(c.data,'$.workspace') IS NOT k.w
            OR json_extract(c.data,'$.host') IS NOT k.sid OR json_extract(c.data,'$.version') IS NOT c.version
            OR json_type(c.data,'$.event_ids') IS NOT 'array'
            OR EXISTS (SELECT 1 FROM json_each(c.data,'$.event_ids') a WHERE NOT EXISTS (
                SELECT 1 FROM service_events i WHERE i.w=k.w AND i.id=a.value AND i.sid=k.sid))
        UNION ALL SELECT 1 FROM service_history h WHERE NOT json_valid(h.details)
            OR (h.case_id<>'' AND NOT EXISTS(SELECT 1 FROM service_cases c WHERE c.w=h.w AND c.id=h.case_id AND c.sid=h.sid))
        UNION ALL SELECT 1 FROM service_notify_outbox o WHERE o.kind<>'test'
            AND NOT EXISTS (SELECT 1 FROM service_cases c WHERE c.w=o.w AND c.id=o.case_id AND c.sid=o.sid)
        UNION ALL SELECT 1 FROM service_actions a JOIN service_cases k ON a.w=k.w AND a.case_id=k.id WHERE a.sid<>k.sid
    )`, serviceid.Source).Scan(&bad)
	if err != nil {
		return snapshot, err
	}
	if bad {
		return snapshot, errors.New("service snapshot contains inconsistent evidence or cases")
	}
	if err := checkServiceLinksSnapshot(ctx, db); err != nil {
		return snapshot, err
	}
	if err := checkServiceAssessments(ctx, db); err != nil {
		return snapshot, err
	}
	if paths {
		if err := checkServicePaths(ctx, db); err != nil {
			return snapshot, err
		}
	}
	if err := checkServiceFilters(ctx, db, filters == 2); err != nil {
		return snapshot, err
	}
	if err := servicenotify.ValidateRecovery(ctx, db); err != nil {
		return snapshot, err
	}
	return snapshot, checkServiceActionsSnapshot(ctx, db)
}

// Pre-upgrade events have no path. Check recorded positions against the
// original line, including after retirement has left gaps in that sequence.
func checkServicePaths(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, `SELECT p.position,p.stored,p.projected,json_extract(e.data,'$.locator')
        FROM service_event_path p JOIN events e USING(w,id)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var position int64
		var stored, projected, locator string
		if err := rows.Scan(&position, &stored, &projected, &locator); err != nil {
			return err
		}
		if position <= 0 || locator != "line:"+strconv.FormatInt(position, 10) ||
			!snapshotClock(stored) || !snapshotClock(projected) {
			return errServiceMode
		}
	}
	return rows.Err()
}

func snapshotClock(stamp string) bool {
	at, err := time.Parse(time.RFC3339Nano, stamp)
	return err == nil && !at.IsZero()
}

type filterSite struct{ workspace, service string }

type filterTimeline struct {
	versions                []eventFilter
	author, reviewer, stamp string
}

type snapshotFilters map[filterSite]map[string]*filterTimeline

func checkServiceFilters(ctx context.Context, db *sql.DB, installed bool) error {
	sites := snapshotFilters{}
	if err := sites.loadHistory(ctx, db); err != nil {
		return err
	}
	if !installed {
		if len(sites) != 0 {
			return errServiceMode
		}
		return nil
	}
	if err := sites.checkActive(ctx, db); err != nil {
		return err
	}
	var remaining int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM service_filter_matches").Scan(&remaining); err != nil {
		return err
	}
	for site, rules := range sites {
		n, err := checkFilterMatches(ctx, db, site, rules)
		if err != nil {
			return err
		}
		remaining -= n
	}
	if remaining != 0 {
		return errServiceMode
	}
	return nil
}

// Activation history and the rule library outlive the bounded comparison
// reports. A replacement keeps earlier matches under their own revision.
func (sites snapshotFilters) loadHistory(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, `SELECT h.w,h.sid,h.actor,h.stamp,r.rule,r.digest,p.profile,p.position,
        json_extract(h.details,'$.report'),json_extract(h.details,'$.author'),json_extract(h.details,'$.through')
        FROM service_history h JOIN service_spaces p USING(w)
        LEFT JOIN revisions r ON r.w=h.w AND r.digest=json_extract(h.details,'$.digest')
        WHERE h.action='filter_activated' ORDER BY h.seq`)
	if err != nil {
		return err
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var site filterSite
		var actor, stamp, raw, digest, profile, author string
		var position int64
		var f eventFilter
		if err := rows.Scan(&site.workspace, &site.service, &actor, &stamp, &raw, &digest, &profile, &position,
			&f.revision, &author, &f.through); err != nil {
			return err
		}
		f.rule, err = detect.Parse(raw)
		if err != nil || f.rule.Digest != digest || len(f.revision) != 24 || strings.Trim(f.revision, "0123456789abcdef") != "" ||
			f.through < 0 || f.through > position || !snapshotClock(stamp) || actor == "" || author == "" ||
			profile == "team" && actor == author {
			return errServiceMode
		}
		key := site.workspace + "/" + f.revision
		if seen[key] {
			return errServiceMode
		}
		seen[key] = true
		if sites[site] == nil {
			sites[site] = map[string]*filterTimeline{}
		}
		line := sites[site][f.rule.ID]
		if line == nil {
			line = &filterTimeline{}
			sites[site][f.rule.ID] = line
		}
		if n := len(line.versions); n > 0 && line.versions[n-1].through > f.through {
			return errServiceMode
		}
		line.versions = append(line.versions, f)
		line.author, line.reviewer, line.stamp = author, actor, stamp
	}
	return rows.Err()
}

func (sites snapshotFilters) checkActive(ctx context.Context, db *sql.DB) error {
	expected := 0
	for _, rules := range sites {
		expected += len(rules)
	}
	active, err := db.QueryContext(ctx, `SELECT w,sid,rule_id,revision,rule,digest,through,author,reviewer,checked FROM service_filters`)
	if err != nil {
		return err
	}
	defer active.Close()
	for active.Next() {
		var site filterSite
		var id, revision, raw, digest, author, reviewer, checked string
		var through int64
		if err := active.Scan(&site.workspace, &site.service, &id, &revision, &raw, &digest, &through, &author, &reviewer, &checked); err != nil {
			return err
		}
		line := sites[site][id]
		if line == nil || author != line.author || reviewer != line.reviewer || checked != line.stamp {
			return errServiceMode
		}
		last := line.versions[len(line.versions)-1]
		if revision != last.revision || through != last.through || digest != last.rule.Digest || hash(raw) != digest {
			return errServiceMode
		}
		expected--
	}
	if err := active.Err(); err != nil {
		return err
	}
	if expected != 0 {
		return errServiceMode
	}
	return nil
}

// Only retained events can have matches. Count exact (workspace, service,
// event, position, revision, digest) tuples and reject any extra rows.
func checkFilterMatches(ctx context.Context, db *sql.DB, site filterSite, rules map[string]*filterTimeline) (int, error) {
	rows, err := db.QueryContext(ctx, `SELECT e.data,(SELECT json_group_object(m.revision,m.digest)
            FROM service_filter_matches m WHERE m.w=i.w AND m.id=i.id AND m.sid=i.sid AND m.position=p.position)
        FROM service_events i JOIN events e USING(w,id) LEFT JOIN service_event_path p USING(w,id)
        WHERE i.w=? AND i.sid=?`, site.workspace, site.service)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var data, raw string
		if err := rows.Scan(&data, &raw); err != nil {
			return 0, err
		}
		var e model.Event
		var matches map[string]string
		if decode(data, &e) != nil || raw != "{}" && decode(raw, &matches) != nil {
			return 0, errServiceMode
		}
		if trainingEvent(e) {
			continue
		}
		position, err := strconv.ParseInt(strings.TrimPrefix(e.Locator, "line:"), 10, 64)
		if err != nil {
			return 0, errServiceMode
		}
		for _, line := range rules {
			i := sort.Search(len(line.versions), func(i int) bool { return line.versions[i].through >= position })
			if i == 0 {
				continue
			}
			version := line.versions[i-1]
			if version.rule.Eval(e).Match {
				if matches[version.revision] != version.rule.Digest {
					return 0, errServiceMode
				}
				count++
			}
		}
	}
	return count, rows.Err()
}

// A case keeps its last positive assessment across recovery or
// correction. Join it in one read pass. Avoid a second connection while
// a snapshot cursor is active.
func checkServiceAssessments(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, `SELECT i.data,h.details
        FROM service_cases k JOIN incidents i USING(w,id)
        JOIN service_history h ON h.seq=(
            SELECT seq FROM service_history x
            WHERE x.w=k.w AND x.sid=k.sid AND x.case_id=k.id
            AND x.actor='service-rules' AND x.action IN ('opened','updated')
            ORDER BY seq DESC LIMIT 1)
        WHERE k.rule='api_errors'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var data, detail string
		if err := rows.Scan(&data, &detail); err != nil {
			return err
		}
		var c model.Case
		if decode(data, &c) != nil {
			return errServiceMode
		}
		if _, _, err := decodeAssessment(detail, &c); err != nil {
			return err
		}
	}
	return rows.Err()
}

func checkServiceStorageSnapshot(ctx context.Context, db *sql.DB) error {
	var bad bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(
        SELECT 1 FROM service_retention r JOIN service_spaces p USING(w) WHERE p.profile<>'lite' OR length(r.revision)<>64
           OR r.actor='' OR r.local NOT IN (0,1) OR (r.local=1 AND r.actor<>'local')
        UNION ALL SELECT 1 FROM service_expired WHERE typeof(reference)<>'blob' OR typeof(content)<>'blob'
        UNION ALL SELECT 1 FROM service_evidence h JOIN service_events i USING(w,id) WHERE h.sid<>i.sid
    )`).Scan(&bad); err != nil {
		return err
	}
	if bad {
		return errors.New("service snapshot includes inconsistent retention metadata")
	}
	return nil
}

func checkServiceActionsSnapshot(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, `SELECT w,sid,plan,status,operation_id,case_id,id FROM service_actions`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var w, sid, raw, status, op, cid, id string
		if err = rows.Scan(&w, &sid, &raw, &status, &op, &cid, &id); err != nil {
			return err
		}
		if _, err = decodeAction(w, sid, raw, status, op, cid, id); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (s serviceSnapshot) verifyEvent(e model.Event, raw, receipt string) error {
	if e.Source != serviceid.Source || !serviceid.Workspace(e.Workspace) {
		return nil
	}
	ordinal, err := strconv.Atoi(strings.TrimPrefix(e.Locator, "line:"))
	if err != nil || ordinal <= s.last[e.Workspace] || ordinal > s.positions[e.Workspace] {
		return errServiceMode
	}
	at, err := time.Parse(time.RFC3339Nano, e.Ingested)
	environment, _ := e.Attrs["environment"].(string)
	if err != nil || serviceStamp(at) != receipt || !serviceid.Valid(environment) ||
		!serviceid.Belongs(e.ID, serviceid.Prefix(e.Workspace, e.Host, environment)) ||
		e.Product != serviceinput.Product || e.Attrs["service"] != e.Host {
		return errServiceMode
	}
	expected, err := ingest.ReplayLine([]byte(raw), e.Workspace, e.Source, e.Ingested, ordinal)
	expected.Observed = e.Ingested
	if err != nil || !reflect.DeepEqual(e, expected) {
		return errors.New("service projection differs from the retained cleaned record")
	}
	s.last[e.Workspace] = ordinal
	return nil
}
