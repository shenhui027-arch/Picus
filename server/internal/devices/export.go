package devices

import (
	"context"
	"time"
)

// Devices returns every enrolled device as the console shows it, status and health included; the
// topology module builds host nodes and asks online Edges for what they see from it.
func (m *Module) Devices(ctx context.Context) ([]Device, error) {
	rows, _, err := m.store.list(ctx)
	if err != nil {
		return nil, err
	}
	agents, err := m.store.agentsOf(ctx, deviceIDs(rows)...)
	if err != nil {
		return nil, err
	}
	out := make([]Device, 0, len(rows))
	for _, r := range rows {
		out = append(out, m.presentWithAgents(r, agents[r.ID]))
	}
	return out, nil
}

// Event is a change in an Edge's connection or in what its owner allows, for a device's recent changes.
type Event struct {
	At   time.Time `json:"at"`
	Kind string    `json:"kind"` // online, offline, scope
	// Changed names the grants that changed (actions, terminal, containers); scope events only.
	Changed []string `json:"changed"`
}

// Events returns a device's Edge events since a time, newest first, at most limit.
func (m *Module) Events(ctx context.Context, deviceID int64, since time.Time, limit int) ([]Event, error) {
	return m.store.events(ctx, deviceID, since, limit)
}
