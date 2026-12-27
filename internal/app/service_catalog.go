package app

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"bluesoc/internal/access"
	"bluesoc/internal/serviceid"
	"bluesoc/internal/serviceinput"
	"bluesoc/internal/team"
)

type serviceDefinition struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Environment string   `json:"environment"`
	Domain      string   `json:"domain"`
	Owner       string   `json:"owner"`
	Routes      []string `json:"routes"`
}

const maxServiceInputs = 32

type sourceDefinition struct {
	ID               string `json:"id"`
	Format           string `json:"format"`
	Mode             string `json:"mode"`
	Resource         string `json:"resource"`
	TrustedRequestID bool   `json:"trusted_request_id"`
	FileLabel        string `json:"file_label,omitempty"`
}

type sourceStats struct {
	FileObservedAt string          `json:"file_observed_at,omitempty"`
	FileIntegrity  string          `json:"file_integrity,omitempty"`
	Readiness      *localReadiness `json:"readiness,omitempty"`
	Registered     string          `json:"registered_at,omitempty"`
	Heartbeat      string          `json:"heartbeat_at,omitempty"`
	HeartbeatTime  string          `json:"heartbeat_time,omitempty"`
	Shutdown       string          `json:"shutdown_at,omitempty"`
	Latest         string          `json:"latest_event_at,omitempty"`
	DelayedSince   string          `json:"delayed_since,omitempty"`
	Gap            string          `json:"gap_at,omitempty"`
	Status         string          `json:"status"`
	Reason         string          `json:"reason"`
	First          string          `json:"first_at"`
	Last           string          `json:"last_at"`
	Checked        string          `json:"checked_at"`
	LastOK         string          `json:"last_ok_at,omitempty"`
	Lag            int64           `json:"lag_ms"`
	Accepted       int             `json:"accepted"`
	Duplicates     int             `json:"duplicates"`
	Conflicts      int             `json:"conflicts"`
	Invalid        int             `json:"invalid"`
	Version        string          `json:"version"`
}

type serviceSource struct {
	sourceDefinition
	sourceStats
}

type serviceItem struct {
	serviceDefinition
	Availability *serviceAvailability `json:"availability,omitempty"`
	Created      string               `json:"created_at"`
	Sources      []serviceSource      `json:"sources"`
	Status       string               `json:"status"`
	OpenCases    int                  `json:"open_cases"`
	Gateway      string               `json:"gateway"`
	Last         string               `json:"last_at"`
}

var dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func (item serviceDefinition) validate() error {
	if !serviceid.Valid(item.ID) || !serviceid.Valid(item.Environment) || strings.TrimSpace(item.Name) == "" ||
		utf8.RuneCountInString(item.Name) > 80 || utf8.RuneCountInString(item.Owner) > 64 || strings.Contains(item.Owner, "@") ||
		strings.IndexFunc(item.Name+item.Owner, unicode.IsControl) >= 0 {
		return errors.New("choose a service ID, environment, display name and optional team alias")
	}
	if item.Domain != "" {
		for _, part := range strings.Split(item.Domain, ".") {
			if len(item.Domain) > 253 || !dnsLabel.MatchString(part) {
				return errors.New("use a lowercase hostname without port, URL or query")
			}
		}
	}
	if len(item.Routes) == 0 || len(item.Routes) > 32 {
		return errors.New("provide 1 to 32 route templates")
	}
	for i, x := range item.Routes {
		if !serviceinput.ValidRoute(x) || slices.Contains(item.Routes[:i], x) {
			return errors.New("choose distinct route templates without query strings")
		}
	}
	return nil
}

func (item serviceDefinition) bind(w string, def sourceDefinition) serviceinput.Binding {
	return serviceinput.Binding{Workspace: w, Service: item.ID, Environment: item.Environment, Source: def.ID,
		Host: def.Resource, Format: def.Format, TrustedRequestID: def.TrustedRequestID, Routes: item.Routes}
}

func (b fileBinding) fileLabel() string {
	if b.Fleet != nil && b.Fleet.FileCheck != nil {
		return b.Fleet.FileCheck.Label
	}
	return ""
}

func (b fileBinding) matches(item serviceDefinition, def sourceDefinition) bool {
	return def.Mode == "live" && item.ID == b.Service && b.Source == def.ID && b.Environment == item.Environment &&
		b.Resource == def.Resource && b.Format == def.Format && b.fileLabel() == def.FileLabel
}

func (s *Store) addService(tx *sql.Tx, r *http.Request, w string) (any, error) {
	var item serviceDefinition
	if err := body(r, &item); err != nil {
		return nil, err
	}
	if err := s.insertService(tx, r, w, item); err != nil {
		return nil, err
	}
	return s.serviceItem(r.Context(), tx, w, item.ID)
}

func (s *Store) insertService(tx *sql.Tx, r *http.Request, w string, item serviceDefinition) error {
	if err := item.validate(); err != nil {
		return err
	}
	item.Name, item.Owner = strings.TrimSpace(item.Name), strings.TrimSpace(item.Owner)
	if s.services.inLab(w) && (item.ID == "shop" || item.ID == "second") && !s.services.labService(w, item) {
		return errors.New("the private lab requires its configured test host, environment, login and orders routes")
	}
	for _, b := range s.services.Inputs {
		if b.Workspace == w && b.Service == item.ID && b.Environment != item.Environment {
			return errors.New("service does not match the configured environment")
		}
	}
	created := now()
	res, err := tx.Exec(`INSERT INTO services(w,sid,definition,created)
     SELECT ?,?,?,? WHERE (SELECT count(*) FROM services WHERE w=?)<64 ON CONFLICT(w,sid) DO NOTHING`, w, item.ID, encode(item), created, w)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.New("service ID already registered or workspace reached its 64 service limit")
	}
	return writeAudit(tx, r, w, "services/create/"+item.ID)
}

func serviceByID(tx *sql.Tx, w, sid string) (serviceDefinition, string, error) {
	var data, created string
	var item serviceDefinition
	if err := tx.QueryRow("SELECT definition,created FROM services WHERE w=? AND sid=?", w, sid).Scan(&data, &created); err != nil {
		return item, "", err
	}
	if decode(data, &item) != nil || item.ID != sid || item.validate() != nil {
		return item, "", errServiceMode
	}
	return item, created, nil
}

func (s *Store) registerSource(tx *sql.Tx, r *http.Request, w string, item serviceDefinition, in io.Reader) (*serviceSource, error) {
	var def sourceDefinition
	var confirmed bool
	var label string
	fields := map[string]any{"id": &def.ID, "resource": &def.Resource, "format": &def.Format,
		"mode": &def.Mode, "trusted_request_id": &def.TrustedRequestID, "confirm_local_check": &confirmed,
		"confirm_file_label": &label}
	if err := readAdminFields(in, 4096, fields); err != nil {
		return nil, err
	}
	labelGiven := fields["confirm_file_label"] == nil
	delete(fields, "confirm_file_label")
	local := def.Format == "availability"
	if local && (!confirmed || def.Mode != "live" || len(fields) != 0) || !local && fields["confirm_local_check"] == nil {
		return nil, errors.New("confirm the configured local application check only when registering its live source")
	}
	if !serviceid.Valid(def.ID) || reservedExample(def.ID) || !resourceID.MatchString(def.Resource) ||
		!validInputFormat(def.Format, def.Mode) || !local && item.bind(w, def).Validate() != nil ||
		def.TrustedRequestID && def.Format != "nginx" && def.Format != "app" {
		return nil, errors.New("invalid source, resource or input format")
	}
	binding, bound := s.services.binding(w, item.ID, def.ID)
	if bound && def.Mode == "live" {
		def.FileLabel = binding.fileLabel()
	}
	if labelGiven != (def.FileLabel != "") || label != def.FileLabel {
		return nil, errors.New("confirm only the selected Fleet file label")
	}
	if def.Mode == "live" && (!bound || !binding.matches(item, def)) || def.Mode == "import" && bound {
		return nil, errors.New("select a configured live input or choose a separate file source ID")
	}
	var checkpoint string
	if local {
		if binding.LocalCheck == nil {
			return nil, errServiceConfig
		}
		var existing int
		if err := tx.QueryRow(`SELECT count(*) FROM service_inputs WHERE w=? AND sid=?
			AND json_extract(config,'$.format')='availability' AND json_extract(stats,'$.status')<>'revoked'`, w, item.ID).Scan(&existing); err != nil {
			return nil, err
		}
		if existing != 0 {
			return nil, errors.New("revoke the previous local application check first")
		}
		checkpoint = binding.localCheckID()
	}
	if bound && binding.Fleet != nil {
		var err error
		checkpoint, err = s.startServiceFleet(tx, binding)
		if err != nil {
			return nil, err
		}
	}
	stats := sourceStats{Status: "waiting", Version: def.Format + "/1", Registered: now()}
	res, err := tx.Exec(`INSERT INTO service_inputs(w,sid,iid,config,stats,checkpoint)
        SELECT ?,?,?,?,?,? WHERE (SELECT count(*) FROM service_inputs WHERE w=? AND sid=?)<?
        ON CONFLICT(w,sid,iid) DO NOTHING`, w, item.ID, def.ID, encode(def), encode(stats), checkpoint, w, item.ID, maxServiceInputs)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return nil, errors.New("source ID already used or service reached its 32 source limit")
	}
	if err = invalidateRouteReview(tx, w, item.ID, def); err != nil {
		return nil, err
	}
	if err := writeAudit(tx, r, w, "services/register/"+item.ID+"/"+def.ID); err != nil {
		return nil, err
	}
	return &serviceSource{def, stats}, nil
}

type storedSource struct {
	serviceSource
	checkpoint string
	generation int64
}

func readSource(tx *sql.Tx, w, sid, iid string) (storedSource, error) {
	var state storedSource
	var def, stats string
	err := tx.QueryRow("SELECT config,stats,checkpoint,generation FROM service_inputs WHERE w=? AND sid=? AND iid=?", w, sid, iid).Scan(&def, &stats, &state.checkpoint, &state.generation)
	if err != nil {
		return state, err
	}
	if decode(def, &state.sourceDefinition) != nil || decode(stats, &state.sourceStats) != nil || state.ID != iid {
		return state, errServiceMode
	}
	return state, nil
}

func (state storedSource) update(tx *sql.Tx, w, sid string) error {
	res, err := tx.Exec(`UPDATE service_inputs SET stats=?,checkpoint=?,generation=generation+1
        WHERE w=? AND sid=? AND iid=? AND generation=?`, encode(state.sourceStats), state.checkpoint, w, sid, state.ID, state.generation)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return stale
	}
	return nil
}

func changeSource(tx *sql.Tx, r *http.Request, w, sid, iid, action string) (any, error) {
	if err := adminBody(r, map[string]any{}); err != nil {
		return nil, err
	}
	state, err := readSource(tx, w, sid, iid)
	if err != nil {
		return nil, err
	}
	if state.Status == "revoked" {
		return nil, errors.New("source revoked, its evidence is retained")
	}
	switch action {
	case "revoke":
		state.Status = "revoked"
	case "pause":
		if state.Mode != "live" || state.Status == "paused" {
			return nil, stale
		}
		state.Status = "paused"
	case "resume":
		if state.Status != "paused" {
			return nil, stale
		}
		state.Status = "waiting"
		if state.Format == "availability" {
			var last string
			if state.Readiness != nil {
				last = state.Readiness.LastOK
			}
			state.Checked = ""
			state.Readiness = &localReadiness{LastOK: last, Resumed: serviceStamp(time.Now())}
		}
	case "restart-file":
		if state.Mode != "live" || state.Reason != "file_changed" {
			return nil, stale
		}
		state.checkpoint = ""
		state.Status = "waiting"
	default:
		return nil, sql.ErrNoRows
	}
	state.Reason = ""
	if err = state.update(tx, w, sid); err != nil {
		return nil, err
	}
	if err = invalidateRouteReview(tx, w, sid, state.sourceDefinition); err != nil {
		return nil, err
	}
	if err = writeAudit(tx, r, w, "services/"+action+"/"+sid+"/"+iid); err != nil {
		return nil, err
	}
	return state.serviceSource, nil
}

func (s *Store) describeSource(w string, item serviceDefinition, source serviceSource, at time.Time) serviceSource {
	if source.Mode != "live" || source.Status == "revoked" || source.Status == "paused" {
		return source
	}
	if binding, ok := s.services.binding(w, item.ID, source.ID); !ok || !binding.matches(item, source.sourceDefinition) {
		source.Status, source.Reason = "offline", "not_configured"
		return source
	}
	if source.Status == "error" || source.Status == "offline" {
		return source
	}
	checked, err := time.Parse(time.RFC3339Nano, source.Checked)
	last, _ := time.Parse(time.RFC3339Nano, source.Last)
	switch {
	case err != nil && source.Checked == "":
		source.Status = "waiting"
	case err != nil || staleReader(source.Format, checked, at):
		source.Status, source.Reason = "offline", "reader_stopped"
	case source.Format == "availability":
		source.Status = "healthy"
	case source.Format == "linux" && source.heartbeatStatus(at) != "":
		source.Status, source.Reason = source.heartbeatStatus(at), "heartbeat_overdue"
		if source.Status == "waiting" {
			source.Reason = ""
		}
	case source.Last == "":
		source.Status = "waiting"
	case source.Lag > 60000 && at.Sub(last) <= time.Minute:
		source.Status, source.Reason = "delayed", "source_lag"
	case at.Sub(last) > 30*time.Second:
		source.Status = "quiet"
	default:
		source.Status = "healthy"
	}
	return source
}

func (s *Store) serviceItemBase(ctx context.Context, tx *sql.Tx, w, sid string) (serviceItem, error) {
	item, created, err := serviceByID(tx, w, sid)
	if err != nil {
		return serviceItem{}, err
	}
	out := serviceItem{serviceDefinition: item, Created: created, Gateway: "unavailable", Status: "waiting", Sources: []serviceSource{}}
	if s.services.labService(w, item) && item.ID == "shop" {
		out.Gateway = "configured"
	}
	ids, err := readRowsContext[string](ctx, tx, "SELECT json_quote(iid) FROM service_inputs WHERE w=? AND sid=? ORDER BY rowid", w, sid)
	if err != nil {
		return out, err
	}
	at := time.Now()
	var last time.Time
	for _, id := range ids {
		src, err := readSource(tx, w, sid, id)
		if err != nil {
			return out, err
		}
		visible := s.describeSource(w, item, src.serviceSource, at)
		if visible.Format == "availability" {
			b, _ := s.services.binding(w, item.ID, id)
			if visible.Status != "revoked" && visible.Status != "paused" && (b.LocalCheck == nil || src.checkpoint != b.localCheckID()) {
				visible.Status, visible.Reason = "offline", "not_configured"
			}
			out.Availability = describeReadiness(visible)
		}
		out.Sources = append(out.Sources, visible)
		if visible.Format == "availability" {
			// A local application check cannot establish log coverage.
			continue
		}
		if t, _ := time.Parse(time.RFC3339Nano, visible.Last); t.After(last) {
			last = t
			out.Last = visible.Last
		}
		if visible.Mode == "live" && visible.Status != "revoked" {
			switch visible.Status {
			case "quiet", "healthy":
				if out.Status == "waiting" || out.Status == "imported" {
					out.Status = "healthy"
				}
			default:
				out.Status = "degraded"
			}
		} else if visible.Status == "imported" && out.Status == "waiting" {
			out.Status = "imported"
		}
	}
	return out, nil
}

func (s *Store) serviceItem(ctx context.Context, tx *sql.Tx, w, sid string) (serviceItem, error) {
	out, err := s.serviceItemBase(ctx, tx, w, sid)
	if err != nil {
		return out, err
	}
	keys, err := serviceCaseIndex(ctx, tx, w, []string{sid}, "all", true, "")
	if err == nil {
		out.OpenCases = openServiceCases(keys)
	}
	return out, err
}

func (s *Store) serviceCatalog(ctx context.Context, tx *sql.Tx, w string) (any, error) {
	list, err := serviceSpaceIDs(ctx, tx)
	if err != nil {
		return nil, err
	}
	if identity, ok := access.From(ctx); ok {
		list = slices.DeleteFunc(list, func(id string) bool { return !identity.Allows(id) })
		if s.teamDB != nil {
			effective, err := team.List(ctx, s.teamDB, identity.ID, identity.Role)
			if err != nil {
				return nil, err
			}
			list = slices.DeleteFunc(list, func(id string) bool { return !slices.Contains(effective, id) })
		}
	}
	active := slices.Contains(list, w)
	caps := s.serviceCapabilities(ctx, w)
	catalog := obj{"enabled": active, "atomic_connect": true, "can_create": s.teamDB == nil && access.MayCreate(ctx),
		"capabilities": caps, "workspaces": list, "services": []serviceItem{}, "connectors": []obj{}}
	if !active {
		return catalog, nil
	}
	var connectors = []obj{}
	if caps.Manage {
		for _, b := range s.services.Inputs {
			if b.Workspace == w {
				connector := obj{"service": b.Service, "environment": b.Environment, "source": b.Source, "format": b.Format, "resource": b.Resource, "lab": s.services.inLab(w)}
				if b.Fleet != nil {
					connector["via"] = "fleet"
					if label := b.fileLabel(); label != "" {
						connector["file_label"] = label
					}
				} else if b.LocalCheck != nil {
					connector["via"] = "local-check"
				}
				connectors = append(connectors, connector)
			}
		}
	}
	catalog["connectors"] = connectors
	ids, err := readRowsContext[string](ctx, tx, "SELECT json_quote(sid) FROM services WHERE w=? ORDER BY rowid", w)
	if err != nil {
		return nil, err
	}
	items := []serviceItem{}
	for _, id := range ids {
		item, err := s.serviceItem(ctx, tx, w, id)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	catalog["services"] = items
	return catalog, nil
}
