package app

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"bluesoc/internal/team"
)

// The receipt identifies only this registration. A normal catalog read
// supplies the subsequent health, case counts and pre-existing readers.
type connectionReceipt struct {
	serviceDefinition
	Sources []serviceSource `json:"sources"`
}

// The caller checks the workspace grant and owns a single transaction.
// A reader cannot see a partial connection. A failure also rolls back any
// audit rows, route review invalidation and initial reader checkpoints.
func (s *Store) connectService(tx *sql.Tx, r *http.Request, w, sid string) (any, error) {
	var create bool
	var description json.RawMessage
	var inputs []json.RawMessage
	fields := map[string]any{"create": &create, "service": &description, "sources": &inputs}
	if r.URL.RawQuery != "" || readAdminFields(r.Body, 16<<10, fields) != nil ||
		len(fields) != 0 || len(inputs) < 1 || len(inputs) > maxServiceInputs {
		return nil, team.ErrInvalid
	}
	var reviewed serviceDefinition
	if err := readAdminFields(bytes.NewReader(description), 16<<10, map[string]any{
		"id": &reviewed.ID, "name": &reviewed.Name, "environment": &reviewed.Environment,
		"owner": &reviewed.Owner, "domain": &reviewed.Domain, "routes": &reviewed.Routes,
	}); err != nil || reviewed.ID != sid {
		return nil, team.ErrInvalid
	}
	if err := reviewed.validate(); err != nil {
		return nil, err
	}
	if create {
		if err := s.insertService(tx, r, w, reviewed); err != nil {
			return nil, err
		}
	}
	item, _, err := serviceByID(tx, w, sid)
	if err != nil {
		return nil, err
	}
	// A request to extend a service must carry the exact description shown
	// during review. Do not reinterpret an updated set of route templates.
	if !create && encode(item) != encode(reviewed) {
		return nil, errConnectionChanged
	}
	result := connectionReceipt{serviceDefinition: item}
	for _, input := range inputs {
		source, err := s.registerSource(tx, r, w, item, bytes.NewReader(input))
		if err != nil {
			return nil, err
		}
		result.Sources = append(result.Sources, *source)
	}
	return result, nil
}

var errConnectionChanged = errors.New("service changed, reload before connecting sources")
