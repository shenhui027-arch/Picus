package incidents

import "context"

// ErrNotFound is returned by Incident for an id no incident has.
var ErrNotFound = errNotFound

// Incident returns one incident; the topology module draws the part of the graph it touches.
func (s *Service) Incident(ctx context.Context, id int64) (Incident, error) {
	return getIncident(ctx, s.pool, id)
}
