package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"bluesoc/internal/ingest"
	"bluesoc/internal/model"
	"bluesoc/internal/serviceid"
	"bluesoc/internal/serviceinput"
	"bluesoc/internal/team"
)

const (
	serviceRowLimit    = 100_000
	serviceByteLimit   = 128 << 20
	serviceReserve     = serviceinput.ServiceReserve
	serviceImportRows  = 500
	serviceImportBytes = 1 << 20
)

var errServiceCapacity = errors.New("service storage paused, check free space and retained row and byte limits")

func (s *Store) serviceCapacity(tx *sql.Tx, w string, add int, size int) error {
	var n, used int
	if err := tx.QueryRow("SELECT records,bytes FROM service_usage WHERE w=?", w).Scan(&n, &used); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if n+add > serviceRowLimit || used+size > serviceByteLimit {
		return errServiceCapacity
	}
	free, err := serviceFreeBytes(s.serviceDir)
	if err != nil || free < serviceReserve+uint64(size)*4 {
		return errServiceCapacity
	}
	return nil
}

// The same minimizer precedes all durable writes, including PostgreSQL.
// Conflicting deliveries never overwrite the first committed observation.
func prepareServiceBatch(tx *sql.Tx, b serviceinput.Binding, lines [][]byte) ([]team.LiveRow, ingest.Summary, int, error) {
	summary := ingest.Summary{Issues: []ingest.Issue{}}
	unique := make(map[string]string, len(lines))
	fresh := make([]team.LiveRow, 0, len(lines))
	size := 0
	lookup, err := tx.Prepare(`SELECT hash FROM events WHERE w=?1 AND id=?2
        UNION ALL SELECT lower(hex(content)) FROM service_expired WHERE w=?1 AND reference=?3 AND sid=?4 LIMIT 1`)
	if err != nil {
		return nil, summary, 0, err
	}
	defer lookup.Close()
	for i, line := range lines {
		raw, err := serviceinput.Normalize(b, bytes.TrimSuffix(line, []byte{'\r'}))
		if err != nil {
			summary.Invalid++
			if len(summary.Issues) < ingest.MaxIssues {
				summary.Issues = append(summary.Issues, ingest.Issue{Line: i + 1, Kind: "invalid", Message: "check the selected format, timestamp and route allowlist"})
			}
			continue
		}
		var ref struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &ref) != nil || !serviceid.Belongs(ref.ID, serviceid.Prefix(b.Workspace, b.Service, b.Environment)) {
			return nil, summary, 0, errServiceMode
		}
		digest := hash(string(raw))
		prior, found := unique[ref.ID]
		if !found {
			err = lookup.QueryRow(b.Workspace, ref.ID, retiredID(ref.ID), b.Service).Scan(&prior)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, summary, 0, err
			}
			found = err == nil
		}
		if found {
			if prior == digest {
				summary.Duplicates++
			} else {
				summary.Conflicts++
				if len(summary.Issues) < ingest.MaxIssues {
					summary.Issues = append(summary.Issues, ingest.Issue{Line: i + 1, Kind: "conflict", Message: "the first record or its retained fingerprint takes precedence"})
				}
			}
			continue
		}
		unique[ref.ID] = digest
		size += len(raw)
		fresh = append(fresh, team.LiveRow{ID: ref.ID, Raw: raw})
	}
	return fresh, summary, size, nil
}

func serviceRecords(w string, pos int64, records []team.LiveRecord, visit func(model.Event, []byte) error) error {
	var buf bytes.Buffer
	for _, record := range records {
		buf.Write(record.Raw)
		buf.WriteByte('\n')
	}
	offset := 0
	result, err := ingest.Read(&buf, ingest.Settings{Workspace: w, Source: serviceid.Source, LineOffset: int(pos)}, time.Time{}, func(e model.Event, raw []byte) (string, error) {
		if offset >= len(records) {
			return "", errServiceMode
		}
		r := records[offset]
		if r.Position != pos+int64(offset)+1 || r.ID != e.ID || !bytes.Equal(r.Raw, raw) || e.Product != serviceinput.Product || e.Host != e.Attrs["service"] {
			return "", errServiceMode
		}
		if _, err := time.Parse(time.RFC3339Nano, r.Ingested); err != nil {
			return "", errServiceMode
		}
		e.Ingested = r.Ingested
		e.Observed = r.Ingested
		offset++
		return "accepted", visit(e, raw)
	})
	if err != nil {
		return err
	}
	if result.Accepted != len(records) || offset != len(records) || result.Invalid != 0 {
		return errServiceMode
	}
	return nil
}

type servicePair struct{ service, source string }

// Input counters and the search projection commit with the original cleaned
// bytes. If the Team journal has advanced, replay restores the counters too.
func insertServicePage(tx *sql.Tx, w string, pos int64, records []team.LiveRecord, changed map[string][]model.Event) error {
	sources := map[servicePair]*storedSource{}
	definitions := map[string]serviceDefinition{}
	trace, err := tx.Prepare("INSERT INTO service_event_path(w,id,position,stored,projected) VALUES(?,?,?,?,?)")
	if err != nil {
		return err
	}
	defer trace.Close()
	filters := map[string][]eventFilter{}
	position := pos
	err = serviceRecords(w, pos, records, func(e model.Event, raw []byte) error {
		iid, _ := e.Attrs["source_id"].(string)
		key := servicePair{e.Host, iid}
		state := sources[key]
		if state == nil {
			source, err := readSource(tx, w, e.Host, iid)
			if err != nil {
				return errServiceMode
			}
			sources[key] = &source
			state = &source
			if _, ok := definitions[e.Host]; !ok {
				def, _, err := serviceByID(tx, w, e.Host)
				if err != nil {
					return errServiceMode
				}
				definitions[e.Host] = def
				active, err := activeFilters(tx, w, e.Host)
				if err != nil {
					return err
				}
				filters[e.Host] = active
			}
		}
		item := definitions[e.Host]
		if item.Environment != e.Attrs["environment"] || state.Resource != e.Attrs["resource"] ||
			state.Format+"/1" != e.Attrs["reader"] || !serviceid.Belongs(e.ID, serviceid.Prefix(w, e.Host, item.Environment)) {
			return errServiceMode
		}
		eventTime, _ := time.Parse(time.RFC3339Nano, e.TS)
		receiptTime, _ := time.Parse(time.RFC3339Nano, e.Ingested)
		stamp := eventTime.UTC().Format(eventTimeLayout)
		if _, err := tx.Exec("INSERT INTO events(w,id,ts,hash,data) VALUES(?,?,?,?,?)", w, e.ID, stamp, e.Hash, encode(e)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO originals(w,id,raw) VALUES(?,?,?)", w, e.ID, raw); err != nil {
			return err
		}
		stored := now()
		if _, err := tx.Exec("INSERT INTO service_events(w,sid,iid,id,ts,received,size) VALUES(?,?,?,?,?,?,?)",
			w, e.Host, iid, e.ID, stamp, receiptTime.UTC().Format(eventTimeLayout), len(raw)); err != nil {
			return err
		}
		// Only a committed transaction exposes either clock. Neither is an
		// estimate of the later fsync or of time spent on the source device.
		position++
		if _, err := trace.Exec(w, e.ID, position, stored, now()); err != nil {
			return err
		}
		if err := recordFilterMatches(tx, e, position, filters[e.Host]); err != nil {
			return err
		}
		changed[e.Host] = append(changed[e.Host], e)
		if e.Kind == "reader_status" {
			return state.applyReaderMarker(e)
		}
		if e.Kind == "availability" || state.Format == "availability" {
			if err := state.applyCheck(e, eventTime); err != nil {
				return err
			}
		}
		state.received(e, eventTime, receiptTime)
		if state.Status != "paused" && state.Status != "revoked" {
			state.Status = "healthy"
			state.Reason = ""
			if state.Mode == "import" {
				state.Status = "imported"
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for key, state := range sources {
		if err = state.update(tx, w, key.service); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("UPDATE service_spaces SET position=? WHERE w=?", pos+int64(len(records)), w); err != nil {
		return err
	}
	return nil
}

func (s *Store) ingestService(ctx context.Context, tx *sql.Tx, w string, item serviceDefinition, input storedSource, lines [][]byte, checkpoint string) (ingest.Summary, error) {
	if input.Format == "availability" {
		return ingest.Summary{}, errServiceMode
	}
	if input.Status == "paused" || input.Status == "revoked" {
		return ingest.Summary{}, errors.New("source is paused or revoked")
	}
	if len(lines) > 1000 {
		return ingest.Summary{}, errors.New("service input exceeds the maximum page size")
	}
	target := item.bind(w, input.sourceDefinition)
	if input.FileLabel != "" {
		// Plain JSONL readers and file imports have no authority to report a
		// Fleet comparison. Bind only a live source and its pinned cursor.
		b, ok := s.services.binding(w, item.ID, input.ID)
		var cursor serviceFleetCursor
		if !ok || !b.validFleet() || !b.matches(item, input.sourceDefinition) ||
			decode(checkpoint, &cursor) != nil || cursor.Binding != hash(encode(b)) {
			return ingest.Summary{}, errServiceFleet
		}
		target.FileLabel = input.FileLabel
	}
	fresh, sum, size, err := prepareServiceBatch(tx, target, lines)
	if err != nil {
		return sum, err
	}
	if len(fresh) > 0 {
		if err = s.serviceCapacity(tx, w, len(fresh), size); err != nil {
			return sum, err
		}
		accepted, err := s.appendService(ctx, tx, w, item, fresh)
		if err != nil {
			return sum, err
		}
		sum.Accepted = accepted
		sum.Duplicates += len(fresh) - accepted
		input, err = readSource(tx, w, item.ID, input.ID)
		if err != nil {
			return sum, err
		}
	}
	input.Checked = now()
	input.checkpoint = checkpoint
	input.Invalid += sum.Invalid
	input.Conflicts += sum.Conflicts
	input.Duplicates += sum.Duplicates
	if sum.Invalid+sum.Conflicts > 0 {
		input.Status, input.Reason = "error", "rejected_rows"
	} else if len(lines) > 0 || input.Status == "offline" || input.Reason != "rejected_rows" {
		input.LastOK = input.Checked
		input.Reason = ""
		switch {
		case input.Last == "":
			input.Status = "waiting"
		case input.Mode == "import":
			input.Status = "imported"
		default:
			input.Status = "healthy"
		}
	}
	if b, ok := s.services.binding(w, item.ID, input.ID); ok && b.Fleet == nil && input.Mode == "live" {
		if err = s.finishRead(ctx, tx, b, item, input); err != nil {
			return sum, err
		}
	} else if err = input.update(tx, w, item.ID); err != nil {
		return sum, err
	}
	if len(lines) > 0 {
		_, err = tx.Exec("UPDATE spaces SET summary=? WHERE w=?", encode(sum), w)
	}
	return sum, err
}

func (s *Store) importService(tx *sql.Tx, r *http.Request, w string, item serviceDefinition, id string) (any, error) {
	source, err := readSource(tx, w, item.ID, id)
	if err != nil {
		return nil, err
	}
	if source.Mode != "import" || reservedExample(id) {
		return nil, errors.New("choose an explicit file import source")
	}
	var payload struct {
		Data string `json:"data"`
	}
	if err = body(r, &payload); err != nil {
		return nil, err
	}
	raw := []byte(payload.Data)
	if len(raw) == 0 || len(raw) > serviceImportBytes {
		return nil, errors.New("select 1 byte to 1 MiB of pre-cleaned JSONL")
	}
	lines := bytes.Split(bytes.TrimSuffix(raw, []byte{'\n'}), []byte{'\n'})
	if len(lines) > serviceImportRows {
		return nil, errors.New("choose a page of at most 500 lines")
	}
	result, err := s.ingestService(r.Context(), tx, w, item, source, lines, "")
	if err != nil {
		return nil, err
	}
	return result, writeAudit(tx, r, w, "services/import/"+item.ID+"/"+id)
}
