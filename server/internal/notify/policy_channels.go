package notify

import (
	"context"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"picus/internal/config"
)

const channelRefLimit = 1000

// PolicyChannels describes the current configuration for incident alerts.
// It contains no recipients or credentials and never probes a destination.
type PolicyChannels struct {
	Items           []ChannelRef
	Truncated       bool
	EnabledCount    int
	ConclusionsOnly bool
}

// PolicyChannels reads the bounded name list and the full enabled count in
// one snapshot. An enabled channel may be outside the displayed page.
func (s *Service) PolicyChannels(ctx context.Context) (PolicyChannels, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, kind, enabled, count(*) FILTER (WHERE enabled) OVER ()
		FROM notify_channels ORDER BY id LIMIT $1`, channelRefLimit+1)
	if err != nil {
		return PolicyChannels{}, fmt.Errorf("list channel references: %w", err)
	}
	view := PolicyChannels{Items: []ChannelRef{}, ConclusionsOnly: s.cfg.Notifications.Mode == config.NotifyConclusionsOnly}
	var ref ChannelRef
	_, err = pgx.ForEachRow(rows, []any{&ref.ID, &ref.Name, &ref.Kind, &ref.Enabled, &view.EnabledCount}, func() error {
		if len(view.Items) < channelRefLimit {
			view.Items = append(view.Items, ref)
		} else {
			view.Truncated = true
		}
		return nil
	})
	if err != nil {
		return PolicyChannels{}, fmt.Errorf("list channel references: %w", err)
	}
	return view, nil
}

// Status distinguishes an unavailable snapshot from a successful empty read.
func (c *PolicyChannels) Status() string {
	switch {
	case c == nil:
		return "unknown"
	case c.ConclusionsOnly:
		return "conclusions_only"
	case c.EnabledCount != 0:
		return "enabled"
	case len(c.Items) != 0:
		return "disabled"
	default:
		return "empty"
	}
}

func (c *PolicyChannels) EnabledNames() []string {
	var names []string
	for _, ch := range c.Items {
		if ch.Enabled {
			names = append(names, ch.Name)
		}
	}
	slices.Sort(names)
	return names
}

// TargetStatus checks logical channel selectors against the enabled names.
// A wildcard selects all enabled channels. It cannot prove reachability.
func (c *PolicyChannels) TargetStatus(names []string) string {
	if c == nil {
		return "unknown"
	}
	if c.ConclusionsOnly {
		return "conclusions_only"
	}
	if c.EnabledCount == 0 {
		return "none"
	}
	matched := 0
	for _, name := range names {
		if name == "*" {
			matched++
			continue
		}
		i := slices.IndexFunc(c.Items, func(ch ChannelRef) bool { return ch.Name == name })
		if i < 0 {
			if c.Truncated {
				return "unknown"
			}
		} else if c.Items[i].Enabled {
			matched++
		}
	}
	switch {
	case matched == 0:
		return "none"
	case matched < len(names):
		return "partial"
	default:
		return "enabled"
	}
}
