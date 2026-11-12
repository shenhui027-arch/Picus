package devices

import "context"

// Devices returns every enrolled device as the console shows it, status and health included; the
// topology module builds host nodes and asks online Edges for what they see from it.
func (m *Module) Devices(ctx context.Context) ([]Device, error) {
	rows, _, err := m.store.list(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Device, 0, len(rows))
	for _, r := range rows {
		out = append(out, present(r))
	}
	return out, nil
}
