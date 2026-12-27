package app

import (
	"database/sql"
	"net/http"
	"net/url"
	"strings"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/serviceid"
	"bluesoc/internal/team"
)

// Service routes enter after the same origin, workspace and Team grant
// checks as case reads. A service ID never substitutes for a workspace.
func (s *Store) serviceAPI(r *http.Request, w, path string) (any, error) {
	p := strings.Split(path, "/")
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		return nil, sql.ErrNoRows
	}
	if len(p) > 5 {
		return nil, sql.ErrNoRows
	}
	if len(p) > 1 && !serviceid.Valid(p[1]) {
		return nil, sql.ErrNoRows
	}
	limit := int64(16 << 10)
	if len(p) == 5 && p[2] == "sources" && p[4] == "import" {
		limit = 6*serviceImportBytes + 64
	}
	r.Body = http.MaxBytesReader(nil, r.Body, limit)
	if _, err := url.ParseQuery(r.URL.RawQuery); err != nil {
		return nil, errServiceQuery
	}
	if len(p) == 5 && p[2] == "cases" && p[4] == "analysis" {
		return s.analysisAPI(r, w, p[1], p[3])
	}
	if r.Method == http.MethodGet && len(p) == 3 && p[2] == "changes" {
		return s.serviceChanges(r.Context(), w, p[1], r.URL.Query())
	}
	if r.Method == http.MethodPost && len(p) == 4 && p[2] == "trace" && p[3] == "read" {
		return s.confirmStreamRead(r, w, p[1])
	}
	if len(p) >= 3 && p[2] == "protection" {
		return s.protectionAPI(r, w, p)
	}
	if r.Method == http.MethodPost && len(p) == 3 && p[2] == "exercise" {
		return s.exerciseService(r, w, p[1])
	}
	if r.Method == http.MethodPost && len(p) == 3 && p[2] == "sample" {
		return s.sampleService(r, w, p[1])
	}
	var result any
	err := s.transaction(r.Context(), func(tx *sql.Tx) error {
		var err error
		result, err = s.serviceRoute(tx, r, w, p)
		return err
	})
	return result, err
}

func (s *Store) serviceRoute(tx *sql.Tx, r *http.Request, w string, p []string) (any, error) {
	ctx := r.Context()
	var source string
	if err := tx.QueryRowContext(ctx, "SELECT source FROM spaces WHERE w=?", w).Scan(&source); err != nil {
		return nil, err
	}
	if r.Method == http.MethodGet && len(p) == 1 {
		return s.serviceCatalog(ctx, tx, w)
	}
	rights := s.serviceCapabilities(ctx, w)
	if r.Method == http.MethodPost && len(p) == 2 && p[1] == "workspaces" {
		if s.teamDB != nil || !access.MayCreate(ctx) {
			return nil, createDenied
		}
		var id string
		if err := adminBody(r, map[string]any{"id": &id}); err != nil {
			return nil, err
		}
		target := "svc-" + id
		if err := ensureServiceSpace(tx, target, "lite", true); err != nil {
			return nil, err
		}
		if err := writeAudit(tx, r, target, "services/workspace"); err != nil {
			return nil, err
		}
		return obj{"workspace": target}, nil
	}
	if source != serviceid.Source || !serviceid.Workspace(w) {
		return nil, sql.ErrNoRows
	}
	if r.Method == http.MethodGet && len(p) == 4 && p[1] == "workspaces" && p[2] == "current" && p[3] == "shift" {
		return s.serviceShift(ctx, tx, w, r.URL.Query(), time.Now().UTC())
	}
	if len(p) >= 3 && p[2] == "notifications" {
		if _, _, err := serviceByID(tx, w, p[1]); err != nil {
			return nil, err
		}
		return s.serviceNotifications(tx, r, w, p[1], p)
	}
	if len(p) == 5 && p[2] == "cases" && p[4] == "regression" {
		return serviceRegression(tx, r, w, p[1], p[3])
	}
	if r.Method == http.MethodPost && !rights.Manage {
		return nil, team.ErrDenied
	}
	if len(p) == 1 {
		return s.addService(tx, r, w)
	}
	if r.Method == http.MethodPost && len(p) == 3 && p[2] == "connect" {
		return s.connectService(tx, r, w, p[1])
	}
	item, _, err := serviceByID(tx, w, p[1])
	if err != nil {
		return nil, err
	}
	switch {
	case r.Method == http.MethodGet && len(p) == 3 && p[2] == "trace":
		return s.eventPath(tx, r, w, item)
	case r.Method == http.MethodPost && len(p) == 4 && p[2] == "routes":
		return s.extendServiceRoutes(tx, r, w, item, p[3])
	case len(p) >= 3 && p[2] == "storage":
		return s.serviceStorageAPI(tx, r, w, item.ID, p)
	case r.Method == http.MethodGet && len(p) == 2:
		minutes, err := serviceMinutes(r.URL.Query())
		if err != nil {
			return nil, err
		}
		return s.serviceDetail(ctx, tx, w, item.ID, minutes, time.Now().UTC())
	case len(p) >= 3 && p[2] == "rules":
		return s.serviceRules(tx, r, w, item, p)
	case r.Method == http.MethodGet && len(p) == 3 && p[2] == "report":
		return s.serviceReport(ctx, tx, w, item.ID, r.URL.Query())
	case r.Method == http.MethodGet && len(p) == 3 && p[2] == "events":
		return serviceEvents(ctx, tx, w, item.ID, r.URL.Query())
	case r.Method == http.MethodGet && len(p) == 3 && p[2] == "cases":
		return serviceCasePage(ctx, tx, w, item.ID, r.URL.Query())
	case r.Method == http.MethodGet && len(p) == 4 && p[2] == "cases":
		return serviceIssue(ctx, tx, w, item.ID, p[3])
	case r.Method == http.MethodPost && len(p) == 3 && p[2] == "sources":
		return s.registerSource(tx, r, w, item, r.Body)
	case r.Method == http.MethodPost && len(p) == 5 && p[2] == "sources" && serviceid.Valid(p[3]):
		if p[4] == "import" {
			return s.importService(tx, r, w, item, p[3])
		}
		return changeSource(tx, r, w, item.ID, p[3], p[4])
	default:
		return nil, sql.ErrNoRows
	}
}
