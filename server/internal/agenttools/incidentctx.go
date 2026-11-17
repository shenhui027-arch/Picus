package agenttools

import "context"

type incidentKey struct{}

// WithIncident marks ctx as that of the investigation of incident id: the knowledge tools then leave
// out the cases written from that very incident, so an investigation run again does not take its own
// earlier conclusion for history.
func WithIncident(ctx context.Context, id int64) context.Context {
	return context.WithValue(ctx, incidentKey{}, id)
}

// IncidentOf is the incident ctx investigates (WithIncident); ok is false outside an investigation.
func IncidentOf(ctx context.Context) (id int64, ok bool) {
	id, ok = ctx.Value(incidentKey{}).(int64)
	return id, ok
}
