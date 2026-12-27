package app

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"bluesoc/internal/serviceinput"
	"bluesoc/internal/team"
)

// An approved template permits the normalizer to accept that exact value.
// It does not alter a website, configure a redirect or send a request.
type routeReader struct {
	ID     string `json:"id"`
	Format string `json:"format"`
	Mode   string `json:"mode"`
	Paused bool   `json:"paused"`
}

type routeReview struct {
	Service     string        `json:"service"`
	Environment string        `json:"environment"`
	Current     []string      `json:"current"`
	Add         []string      `json:"add"`
	Readers     []routeReader `json:"readers"`
	ID          string        `json:"preview_id"`
	Created     string        `json:"generated_at"`
	Expires     string        `json:"expires_at"`
}

func usesTemplates(input sourceDefinition) bool {
	return (input.Format == "app" || input.Format == "nginx") && !reservedExample(input.ID)
}

// A pause followed by a resume can look identical to the original
// configuration. Invalidate outstanding reviews on both transitions,
// without binding review lifetime to ordinary reader progress.
func invalidateRouteReview(tx *sql.Tx, w, sid string, def sourceDefinition) error {
	if !usesTemplates(def) {
		return nil
	}
	_, err := tx.Exec("DELETE FROM service_route_reviews WHERE w=? AND sid=?", w, sid)
	return err
}

func (s *Store) routeSelection(ctx context.Context, tx *sql.Tx, w string, item serviceDefinition, add []string) (routeReview, string, error) {
	review := routeReview{Service: item.ID, Environment: item.Environment, Current: item.Routes, Add: add, Readers: []routeReader{}}
	ids, err := readRowsContext[string](ctx, tx, "SELECT json_quote(iid) FROM service_inputs WHERE w=? AND sid=? ORDER BY iid", w, item.ID)
	if err != nil {
		return review, "", err
	}
	// Bind the preview to exact reader mappings, including the operator's
	// file selection, without putting those paths in the response or audit.
	var inputs []string
	for _, id := range ids {
		state, err := readSource(tx, w, item.ID, id)
		if err != nil {
			return review, "", err
		}
		if !usesTemplates(state.sourceDefinition) || state.Status == "revoked" {
			continue
		}
		binding, _ := s.services.binding(w, item.ID, id)
		inputs = append(inputs, hash(encode([]any{state.sourceDefinition, binding})))
		review.Readers = append(review.Readers, routeReader{ID: id, Format: state.Format, Mode: state.Mode, Paused: state.Status == "paused"})
	}
	return review, hash(encode([]any{"route-approval-v1", w, item, add, review.Readers, inputs})), nil
}

func (s *Store) extendServiceRoutes(tx *sql.Tx, r *http.Request, w string, item serviceDefinition, op string) (any, error) {
	if op != "preview" && op != "apply" {
		return nil, sql.ErrNoRows
	}
	ctx := r.Context()
	if !s.serviceCapabilities(ctx, w).Manage || s.services.inLab(w) {
		return nil, team.ErrDenied
	}
	var add []string
	var reviewID string
	var confirm bool
	params := map[string]any{"add": &add}
	if op == "apply" {
		params["preview_id"], params["confirm"] = &reviewID, &confirm
	}
	if r.URL.RawQuery != "" || adminBody(r, params) != nil || len(params) != 0 || len(add) == 0 || len(add) > 31 ||
		op == "apply" && (!confirm || len(reviewID) != 64 || strings.Trim(reviewID, "0123456789abcdef") != "") {
		return nil, team.ErrInvalid
	}
	for i, route := range add {
		if !serviceinput.ValidRoute(route) || slices.Contains(add[:i], route) {
			return nil, team.ErrInvalid
		}
	}
	actor, role := serviceActor(ctx)
	sid := item.ID
	review, selection, err := s.routeSelection(ctx, tx, w, item, add)
	if err != nil {
		return nil, err
	}
	epoch, err := s.serviceAdminEpoch(ctx, w, actor)
	if err != nil {
		return nil, err
	}
	epoch = role + "/" + epoch
	updated := item
	updated.Routes = slices.Concat(item.Routes, add)
	at := time.Now()
	stamp := serviceStamp(at)
	if op == "preview" {
		if err := updated.validate(); err != nil {
			return nil, err
		}
		review.ID = hash(encode([]string{"service-routes", uid(), selection, actor, epoch, stamp}))
		review.Created, review.Expires = stamp, serviceStamp(at.Add(5*time.Minute))
		if _, err = tx.Exec(`DELETE FROM service_route_reviews WHERE w=? AND sid=? AND (actor=? OR expires<=?)`,
			w, sid, actor, stamp); err != nil {
			return nil, err
		}
		_, err = tx.Exec(`INSERT INTO service_route_reviews(w,sid,actor,token_hash,epoch,selection,created,expires)
            VALUES(?,?,?,?,?,?,?,?)`, w, sid, actor, hash(review.ID), epoch, selection, review.Created, review.Expires)
		return review, err
	}

	// Consume the exact preview and update its service in one transaction.
	// Changed selection, admin grant or clock requires a new review.
	res, err := tx.Exec(`DELETE FROM service_route_reviews
        WHERE w=? AND sid=? AND actor=? AND token_hash=? AND epoch=? AND selection=? AND created<=? AND expires>?`,
		w, sid, actor, hash(reviewID), epoch, selection, stamp, stamp)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 || updated.validate() != nil {
		return nil, stale
	}
	if _, err = tx.Exec("UPDATE services SET definition=? WHERE w=? AND sid=?", encode(updated), w, sid); err != nil {
		return nil, err
	}
	if _, err = tx.Exec("DELETE FROM service_route_reviews WHERE w=? AND sid=?", w, sid); err != nil {
		return nil, err
	}
	if _, err = tx.Exec("DELETE FROM service_rule_reviews WHERE w=? AND sid=?", w, sid); err != nil {
		return nil, err
	}
	details := obj{"version": selection, "added": add, "reason": fmt.Sprintf("Approved %d additional route templates for future log records. Earlier evidence is unchanged.", len(add))}
	if _, err = tx.Exec(`INSERT INTO service_history(w,sid,case_id,stamp,actor,action,details)
         VALUES(?,?,'',?,?,'routes_added',?)`, w, sid, stamp, actor, encode(details)); err != nil {
		return nil, err
	}
	if err = writeAudit(tx, r, w, "services/routes/apply/"+sid+"/"+selection); err != nil {
		return nil, err
	}
	return s.serviceItem(ctx, tx, w, sid)
}
