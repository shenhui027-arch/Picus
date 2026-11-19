package devices

import (
	"context"
	"errors"
	"strings"

	"picus/internal/edgeproto"
)

// ErrAmbiguousHost means several devices match a device name or hostname.
var ErrAmbiguousHost = errors.New("ambiguous device name or hostname")

// ToolHost is what running a skill tool needs to know about a device.
type ToolHost struct {
	ID         int64
	Name       string
	Online     bool
	Features   []string                  // of the current tunnel; nil when offline
	SkillTools *edgeproto.SkillToolScope // from facts; nil from an Edge too old to report it
}

// FindToolHost finds a device by its name or its reported hostname, case-insensitively and exactly.
// It returns ErrNotFound when there is none and ErrAmbiguousHost when several match.
func (m *Module) FindToolHost(ctx context.Context, name string) (ToolHost, error) {
	rows, _, err := m.store.list(ctx)
	if err != nil {
		return ToolHost{}, err
	}
	var host ToolHost
	for _, row := range rows {
		if !strings.EqualFold(row.Name, name) && (row.Facts.Hostname == "" || !strings.EqualFold(row.Facts.Hostname, name)) {
			continue
		}
		if host.ID != 0 {
			return ToolHost{}, ErrAmbiguousHost
		}
		host = ToolHost{ID: row.ID, Name: row.Name, Online: row.Online, SkillTools: row.Facts.SkillTools}
	}
	if host.ID == 0 {
		return ToolHost{}, ErrNotFound
	}
	if link, ok := m.Link(host.ID); host.Online && ok {
		host.Features = link.Features
	} else {
		host.Online = false
	}
	return host, nil
}
