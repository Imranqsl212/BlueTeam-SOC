package app

import (
	"bluesoc/internal/access"
	"bluesoc/internal/detect"
	"bluesoc/internal/ingest"
	"bluesoc/internal/investigate"
	"bluesoc/internal/model"
	"bluesoc/internal/readers"
	"bluesoc/internal/team"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mattn/go-sqlite3"
)

type obj = map[string]any

func (s *Store) state(tx *sql.Tx, w string, ctx context.Context) (any, error) {
	var src, a, b, raw string
	var n int
	if err := tx.QueryRow("SELECT source,a,b,summary FROM spaces WHERE w=?", w).Scan(&src, &a, &b, &raw); err != nil {
		return nil, err
	}
	if err := eventTotal(ctx, tx, w, &n); err != nil {
		return nil, err
	}
	spaces, err := readRows[string](tx, "SELECT json_quote(w) FROM spaces ORDER BY rowid")
	if err != nil {
		return nil, err
	}
	role, actor, profile := "local", "local", "lite"
	if s.teamDB != nil {
		profile = "team"
	}
	if user, restricted := access.From(ctx); restricted {
		role, actor = user.Role, user.ID
		spaces = slices.DeleteFunc(spaces, func(name string) bool { return !user.Allows(name) })
	}
	cs, err := cases(tx, w)
	if err != nil {
		return nil, err
	}
	spaces, cs, err = teamState(ctx, spaces, cs)
	if err != nil {
		return nil, err
	}
	tests, err := readRows[Test](tx, "SELECT data FROM tests WHERE w=? ORDER BY rowid DESC", w)
	if err != nil {
		return nil, err
	}
	r, err := detect.Parse(a)
	if err != nil {
		return nil, err
	}
	minutes, err := window(tx, w)
	if err != nil {
		return nil, err
	}
	fleetWorkspace := ""
	if s.fleet != nil && slices.Contains(spaces, s.fleet.workspace) {
		fleetWorkspace = s.fleet.workspace
	}
	// Resolve shared evidence versions and decisions before separating the
	// historical records from the current queue.
	var superseded []model.Case
	active := cs[:0]
	for _, c := range cs {
		if c.Superseded {
			superseded = append(superseded, c)
		} else {
			active = append(active, c)
		}
	}
	cs = active
	result := obj{"fleet_workspace": fleetWorkspace, "profile": profile, "actor": actor, "local_model": s.modelName(w, role), "active_digest": r.Digest, "can_create": access.MayCreate(ctx), "role": role, "minutes": minutes, "workspace": w, "workspaces": spaces, "source": src, "cases": cs, "count": n, "title": r.Title, "rule_a": a, "rule_b": b, "tests": tests, "summary": json.RawMessage(raw)}
	if strings.HasPrefix(w, "svc-") {
		result["gateway_rule"] = serviceAPIRuleA
	}
	if len(superseded) != 0 {
		result["superseded_cases"] = superseded
	}
	if (s.liveWorkspace == w || s.serviceTeamSpace(w)) && s.teamDB != nil {
		result["team_live"] = true
	}
	if f, err := latestFileRule(tx, w); err != nil {
		return nil, err
	} else if f.Initial != "" {
		result["file_initial_digest"] = f.Initial
	}
	return result, nil
}
func body(r *http.Request, v any) error {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("invalid or oversized JSON request")
	}
	return nil
}

var createDenied = errors.New("creating a workspace requires a global administrator")
var stale = errors.New("case changed, reload before saving")
var supersededCase = errors.New("case superseded by a Fleet replay, open the historical evidence instead")

// needsDisclosureReauthorization identifies operations whose response exposes
// evidence or a credential, including the result of a saved analyst run or
// a newly issued enrollment grant. Team checks these
// results again before the first response byte so a concurrent revocation
// cannot disclose buffered evidence. The assist body is bounded and restored
// while classifying its read-only inspect operation. We intentionally
// skip that second check when reporting a mutation alone. Returning an
// apparent 403/408 would invite an unsafe retry of an action that already
// happened.
func needsDisclosureReauthorization(r *http.Request) bool {
	if r.Method == http.MethodGet {
		return true
	}
	if r.Method != http.MethodPost {
		return false
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/")
	switch path {
	case "rule-impact", "fleet/grants", "preview", "questions", "questions/model", "bundles/preview", "bundles/inspect", "analyst/run":
		return true
	case "assist":
		data, err := io.ReadAll(io.LimitReader(r.Body, 8193))
		r.Body = io.NopCloser(bytes.NewReader(data))
		if err != nil {
			return false
		}
		var request assistRequest
		return parseAssist(data, &request) == nil && request.Op == "inspect"
	}
	parts := strings.Split(path, "/")
	return len(parts) == 3 && parts[0] == "tests" && parts[2] == "run" ||
		len(parts) == 4 && parts[0] == "services" && parts[3] == "preview" &&
			(parts[2] == "routes" || parts[2] == "rules" || parts[2] == "storage" || parts[2] == "notifications") ||
		len(parts) == 5 && parts[0] == "services" && parts[2] == "cases" && parts[4] == "analysis"
}

func patch(tx *sql.Tx, w, id string, r *http.Request) (any, error) {
	var req struct {
		Version     int     `json:"version"`
		Owner       *string `json:"owner,omitempty"`
		Disposition *string `json:"disposition,omitempty"`
		Note        *string `json:"note,omitempty"`
	}
	if err := body(r, &req); err != nil {
		return nil, err
	}
	c, err := caseByID(tx, w, id)
	if err != nil {
		return nil, err
	}
	if c.Superseded {
		return nil, supersededCase
	}
	if c.Version != req.Version {
		return nil, stale
	}
	if req.Owner != nil {
		if len(*req.Owner) > 128 {
			return nil, errors.New("owner too long")
		}
		c.Owner = strings.TrimSpace(*req.Owner)
	}
	if req.Note != nil {
		n := strings.TrimSpace(*req.Note)
		if n == "" || len(n) > 4096 || len(c.Notes) >= 100 {
			return nil, errors.New("use 1–4096 bytes per note, up to 100 notes")
		}
		c.Notes = append(c.Notes, n)
	}
	if req.Disposition != nil {
		if !slices.Contains([]string{"open", "investigating", "benign", "escalated", "closed"}, *req.Disposition) {
			return nil, errors.New("invalid disposition")
		}
		c.Disposition = *req.Disposition
	}
	c.Version++
	if _, err = tx.Exec("INSERT INTO history VALUES(?,?,?,?)", w, id, now(), encode(req)); err != nil {
		return nil, err
	}
	_, err = tx.Exec("UPDATE incidents SET version=?, data=? WHERE w=? AND id=? AND version=?", c.Version, encode(c), w, id, req.Version)
	if err == nil {
		err = recordServiceEdit(r.Context(), tx, w, id, c.Version, req.Owner, req.Disposition, req.Note)
	}
	return c, err
}
func (s *Store) dispatch(tx *sql.Tx, r *http.Request, w string) (any, error) {
	var ok int
	if err := tx.QueryRow("SELECT 1 FROM spaces WHERE w=?", w).Scan(&ok); err != nil {
		return nil, err
	}
	q := r.URL.Query()
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/")
	parts := strings.Split(path, "/")
	switch r.Method + " " + path {
	case "GET library", "POST library":
		return library(tx, w, r)
	case "POST assist":
		return assist(tx, w, r)
	case "POST questions":
		return questions(tx, w, r)
	case "GET automation", "POST automation":
		return automation(tx, w, r)
	case "GET coverage":
		return coverage(tx, w)
	case "GET academy", "POST academy":
		return academy(tx, w, r)
	case "GET revisions", "POST revisions":
		return revisions(tx, w, r)
	case "GET health":
		info, err := health(tx, w)
		if user, restricted := access.From(r.Context()); restricted && err == nil {
			if !user.CanCreate() {
				info.(obj)["database_bytes"] = nil
			}
			if parent, _ := info.(obj)["parent"].(string); parent != "" {
				if _, e := s.authorize(r.Context(), parent); !user.Allows(parent) || e != nil {
					info.(obj)["parent"] = ""
				}
			}
		}
		return info, err
	case "GET state":
		return s.state(tx, w, r.Context())
	case "GET events/detail":
		var data, raw string
		if err := tx.QueryRow("SELECT data,raw FROM events JOIN originals USING(w,id) WHERE w=? AND id=?", w, q.Get("id")).Scan(&data, &raw); err != nil {
			return nil, err
		}
		return obj{"event": json.RawMessage(data), "raw": raw}, nil
	case "GET events":
		filters, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			return nil, errors.New("invalid search query encoding")
		}
		return searchContext(r.Context(), tx, w, filters)
	case "POST workspaces":
		if s.teamDB != nil || !access.MayCreate(r.Context()) {
			return nil, createDenied
		}
		var input struct {
			Name string `json:"name"`
		}
		r.Body = http.MaxBytesReader(nil, r.Body, 512)
		if err := body(r, &input); err != nil {
			return nil, err
		}
		if !regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`).MatchString(input.Name) {
			return nil, errors.New("choose 1 to 48 lowercase letters, digits, underscores or hyphens starting with a letter or digit")
		}
		dest := "local-" + input.Name
		var exists bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM spaces WHERE w=?)", dest).Scan(&exists); err != nil {
			return nil, err
		}
		if exists {
			return nil, errors.New("workspace already exists")
		}
		if _, err := load(tx, ingest.Settings{Workspace: dest, Source: "local-file"}, strings.NewReader(""), s.Seed.A, s.Seed.B); err != nil {
			return nil, err
		}
		if err := writeAudit(tx, r, dest, "workspace/create"); err != nil {
			return nil, err
		}
		return obj{"workspace": dest}, nil
	case "POST imports":
		if s.teamDB != nil {
			return nil, team.ErrDenied
		}
		var p struct {
			Source, Host, Product, User, Data, Format string
			Append                                    bool
		}
		if err := body(r, &p); err != nil {
			return nil, err
		}
		if !p.Append && !access.MayCreate(r.Context()) {
			return nil, createDenied
		}
		if len(p.Data) > 16<<20 || p.Data == "" {
			return nil, errors.New("provide 1 byte to 16 MiB of JSONL")
		}
		if p.Format != "" && p.Format != "jsonl" {
			converted, err := readers.Convert(p.Format, p.Data)
			if err != nil {
				return nil, err
			}
			p.Data = converted
		}
		if p.Append {
			if !strings.HasPrefix(w, "local-") {
				return nil, errors.New("only local imports can receive additional rows")
			}
		} else {
			w = "local-" + uid()[:12]
		}
		sum, err := load(tx, ingest.Settings{Workspace: w, Source: p.Source, Host: p.Host, Product: p.Product, User: p.User}, strings.NewReader(p.Data), s.Seed.A, s.Seed.B)
		return obj{"workspace": w, "summary": sum}, err
	case "POST preview":
		var p struct {
			CaseID string `json:"case_id"`
			Rule   string
		}
		if err := body(r, &p); err != nil {
			return nil, err
		}
		result, _, err := preview(tx, w, p.CaseID, p.Rule)
		return result, err
	case "POST tests":
		var t Test
		if err := body(r, &t); err != nil {
			return nil, err
		}
		return saveTest(tx, w, t)
	case "POST bundles/preview", "POST bundles/open", "POST bundles/inspect":
		return portability(tx, w, path, r)
	}
	if len(parts) == 3 && parts[0] == "tests" && parts[2] == "run" && r.Method == "POST" {
		// An absent rule reruns the frozen revision. A supplied candidate
		// must parse on its own. Never silently test the saved version when
		// the client sent an empty, malformed or unknown override.
		var input *struct {
			Rule json.RawMessage `json:"rule"`
		}
		if err := body(r, &input); err != nil || input == nil {
			return nil, errors.New("provide {} or a rule string")
		}
		var candidate string
		if input.Rule != nil && (json.Unmarshal(input.Rule, &candidate) != nil || strings.TrimSpace(candidate) == "") {
			return nil, errors.New("provide a non-empty candidate rule")
		}
		return rerun(tx, w, parts[1], candidate)
	}
	if len(parts) >= 2 && parts[0] == "cases" {
		if len(parts) == 3 && parts[2] == "history" && r.Method == "GET" {
			return teamHistory(r.Context(), tx, w, parts[1])
		}
		if len(parts) == 3 && parts[2] == "handoff" && r.Method == "GET" {
			return handoff(r.Context(), tx, w, parts[1])
		}
		if len(parts) == 2 && r.Method == "PATCH" {
			return patch(tx, w, parts[1], r)
		}
		if len(parts) == 3 && r.Method == "GET" && parts[2] == "replay" {
			cutoff := q.Get("until")
			if cutoff != "" {
				if _, err := time.Parse(time.RFC3339Nano, cutoff); err != nil {
					return nil, errors.New("use an RFC3339 cutoff")
				}
			}
			var c model.Case
			var err error
			if q.Has("version") {
				u := sessionFor(r.Context())
				version, e := strconv.Atoi(q.Get("version"))
				if !u.live || e != nil || version < 1 || len(q["version"]) != 1 {
					return nil, errors.New("a positive Team live evidence version is required")
				}
				c, _, err = team.LiveEvidence(r.Context(), u.db, u.actor, w, parts[1], version)
			} else {
				c, err = scopedCase(r.Context(), tx, w, parts[1])
			}
			if err != nil {
				return nil, err
			}
			ev, err := evidence(tx, c)
			if err != nil {
				return nil, err
			}
			view := investigate.Snapshot(ev, c.Alerts, cutoff)
			view.Superseded = c.Superseded
			return view, nil
		}
	}
	return nil, sql.ErrNoRows
}
func (s *Store) Handler(host string, static http.Handler) http.Handler {
	return http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		h := out.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; object-src 'none'; form-action 'none'")
		fail := func(code int, msg string) {
			h.Set("Content-Type", "application/json")
			out.WriteHeader(code)
			json.NewEncoder(out).Encode(obj{"error": msg})
		}
		origin := r.Header.Get("Origin")
		if r.Host != host || origin != "" && origin != "http://"+host || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			fail(403, "use the local application origin")
			return
		}
		if r.URL.Path == "/health" && r.Method == "GET" {
			h.Set("Content-Type", "application/json")
			if s.teamDB != nil {
				check, stop := context.WithTimeout(r.Context(), 2*time.Second)
				defer stop()
				if err := s.teamDB.PingContext(check); err != nil {
					fail(503, "Team database unavailable")
					return
				}
				io.WriteString(out, `{"profile":"team","status":"ready"}`)
			} else {
				io.WriteString(out, `{"profile":"lite","status":"ready"}`)
			}
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			static.ServeHTTP(out, r)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/v1/") {
			fail(404, "unknown version")
			return
		}
		w := r.Header.Get("X-Workspace")
		if w == "" || r.Method != "GET" && (origin == "" || r.Header.Get("Content-Type") != "application/json") {
			fail(403, "workspace and same-origin JSON required")
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/live" {
			authorized, err := s.authorize(r.Context(), w)
			if err == nil {
				err = s.serveLive(out, r.WithContext(authorized), w)
			}
			switch {
			case err == nil:
			case errors.Is(err, ErrLiveCursorReset):
				fail(http.StatusConflict, err.Error())
			case errors.Is(err, sql.ErrNoRows):
				fail(404, "not found in this workspace")
			case errors.Is(err, team.ErrDenied):
				fail(403, "access denied")
			case errors.Is(err, team.ErrStore):
				fail(503, err.Error())
			default:
				fail(400, err.Error())
			}
			return
		}
		timeout := 15 * time.Second
		if (r.URL.Path == "/api/v1/rule-impact" && r.Method == http.MethodPost) || r.URL.Path == "/api/v1/analyst/run" || r.URL.Path == "/api/v1/providers/compare" || r.URL.Path == "/api/v1/providers/stream" {
			timeout = 40 * time.Second
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		r.Body = http.MaxBytesReader(out, r.Body, 32<<20)
		readOnlyDisclosure := needsDisclosureReauthorization(r)
		var result any
		authorized, err := s.authorize(ctx, w)
		if err == nil {
			r = r.WithContext(authorized)
			path := strings.TrimPrefix(r.URL.Path, "/api/v1/")
			switch {
			case path == "rule-impact" || strings.HasPrefix(path, "rule-impact/"):
				result, err = s.impactAPI(r, w, path)
			case path == "services" || strings.HasPrefix(path, "services/"):
				result, err = s.serviceAPI(r, w, path)
			case path == "providers/stream" && r.Method == http.MethodPost:
				var started bool
				started, err = s.streamTrial(out, r, w)
				if started {
					return
				}
			case path == "providers" || strings.HasPrefix(path, "providers/"):
				result, err = s.providerAPI(r, w, path)
			case path == "analyst" || path == "analyst/run":
				result, err = s.analystAPI(r, w, path)
			case s.teamDB != nil && r.Method == http.MethodGet && path == "session":
				// authorize has already matched the startup policy to the current
				// Team grant. The console must also notice a changed role when a
				// restarted panel recognizes the same actor and workspace.
				identity, _ := access.From(authorized)
				result = obj{"workspace": w, "actor": sessionFor(authorized).actor, "role": identity.Role}
			case path == "fleet" || strings.HasPrefix(path, "fleet/"):
				result, err = s.fleetAPI(r, w, path)
			case strings.HasPrefix(path, "team/"):
				result, err = s.administer(r, w, path)
			case r.Method == http.MethodGet && path == "ingestion/health":
				var n int
				q := r.URL.Query()
				if q.Has("recent") {
					n, err = strconv.Atoi(q.Get("recent"))
					if err != nil || n < 1 || n > 100 || len(q["recent"]) != 1 {
						err = errors.New("request 1 to 100 recent records")
					}
				}
				if err == nil {
					result, err = s.ingestionHealthReport(ctx, w, n)
				}
			case s.teamDB != nil && r.Method == "PATCH" && strings.HasPrefix(path, "cases/") && strings.Count(path, "/") == 1:
				result, err = s.updateTeam(r, w)
			case r.Method == "POST" && path == "questions/model":
				result, err = s.askModel(r, w)
			default:
				err = s.transaction(ctx, func(tx *sql.Tx) error {
					var err error
					result, err = s.dispatch(tx, r, w)
					if err != nil {
						return err
					}
					return logAction(tx, r, w)
				})
			}
		}
		// Team reads build a bounded result before the first response byte. Check
		// the effective grant again at that disclosure boundary so a revocation
		// committed while SQLite or a provider was being queried drops the
		// buffered result instead of returning stale authorized evidence.
		if err == nil && s.teamDB != nil && readOnlyDisclosure {
			if _, authorizationErr := s.authorize(ctx, w); authorizationErr != nil {
				result = nil
				err = authorizationErr
			}
		}
		var sqliteFailure sqlite3.Error
		var fleetErr *fleetFailure
		switch {
		case errors.As(err, &sqliteFailure) && sqliteFailure.Code == sqlite3.ErrFull:
			fail(http.StatusInsufficientStorage, "Database storage full. Free space or check the database limit before retrying.")
		case errors.Is(err, sql.ErrNoRows):
			fail(404, "not found in this workspace")
		case errors.Is(err, impactBusy):
			fail(http.StatusTooManyRequests, err.Error())
		case errors.Is(err, impactBlocked), errors.Is(err, impactStale):
			fail(http.StatusConflict, err.Error())
		case errors.Is(err, createDenied):
			fail(403, err.Error())
		case errors.Is(err, team.ErrDenied):
			fail(403, "access denied")
		case errors.Is(err, team.ErrStore), errors.Is(err, providerUnavailable):
			fail(503, err.Error())
		case errors.Is(err, team.ErrStale) && strings.HasPrefix(r.URL.Path, "/api/v1/team/"):
			fail(409, "This preview or access record has changed. Refresh before confirming again.")
		case errors.Is(err, stale), errors.Is(err, team.ErrStale), errors.Is(err, supersededCase), errors.Is(err, errConnectionChanged):
			fail(409, err.Error())
		case ctx.Err() != nil && (err != nil || readOnlyDisclosure):
			fail(408, "operation cancelled or timed out")
		case errors.As(err, &fleetErr):
			h.Set("Content-Type", "application/json")
			out.WriteHeader(fleetErr.status)
			json.NewEncoder(out).Encode(obj{"error": fleetErr.message, "code": fleetErr.code})
		case err != nil:
			fail(400, err.Error())
		default:
			h.Set("Content-Type", "application/json")
			json.NewEncoder(out).Encode(result)
		}
	})
}
