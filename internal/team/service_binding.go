package team

import (
	"context"
	"database/sql"

	"bluesoc/internal/serviceid"
)

type serviceBindingKey struct{}

type serviceBinding struct {
	actor, fleet, service string
}

// WithServiceBinding records an operator-selected transfer of minimized
// Fleet observations into a service journal. It never grants permission.
func WithServiceBinding(ctx context.Context, actor, fleetWorkspace, serviceWorkspace string) context.Context {
	return context.WithValue(ctx, serviceBindingKey{}, serviceBinding{actor, fleetWorkspace, serviceWorkspace})
}

// Lock the effective grants in the append transaction. A concurrent change
// takes effect either before this check or after the journal commit.
func checkServiceBinding(ctx context.Context, tx *sql.Tx, w string) error {
	b, configured := ctx.Value(serviceBindingKey{}).(serviceBinding)
	if !configured {
		return nil
	}
	if !actorID(b.actor) || !liveWorkspace.MatchString(b.fleet) || !serviceid.Workspace(w) || w != b.service {
		return ErrDenied
	}
	if err := requireAdmin(ctx, tx, b.actor, b.fleet); err != nil {
		return err
	}
	return requireAdmin(ctx, tx, b.actor, w)
}
