package topology

import (
	"time"

	"picus/internal/topology/catalog"
	"picus/internal/topology/discover"
)

type scrapeCheck struct {
	ID         string     `json:"id"`
	State      string     `json:"state"`
	Reason     string     `json:"reason,omitempty"`
	ObservedAt *time.Time `json:"observed_at,omitempty"`
}

type scrapeSnapshot struct {
	at     time.Time
	checks map[int64]scrapeCheck
}

func matchScrapes(at time.Time, targets []discover.ScrapeTargetIn, edges []discover.Edge, ids map[string]int64) *scrapeSnapshot {
	type targetHealth struct {
		url, health string
		ambiguous   bool
	}
	targetBySelector := make(map[[2]string]targetHealth)
	for _, target := range targets {
		if target.Job == "" || target.Instance == "" {
			continue
		}
		key := [2]string{target.Job, target.Instance}
		prior, exists := targetBySelector[key]
		if !exists {
			targetBySelector[key] = targetHealth{url: target.ScrapeURL, health: target.Health}
		} else if prior.url != target.ScrapeURL || prior.health != target.Health {
			prior.ambiguous = true
			targetBySelector[key] = prior
		}
	}

	type nodeSelector struct {
		key       [2]string
		ambiguous bool
	}
	selectors := make(map[int64]nodeSelector)
	for _, edge := range edges {
		via, _ := edge.Detail["via"].(string)
		id := ids[edge.To]
		if edge.Relation != discover.Monitors || (via != "scrape" && via != "exporter") || id <= 0 {
			continue
		}
		selected := selectors[id]
		if edge.Detail["metric_labels_ambiguous"] == true {
			selected.ambiguous = true
		}
		job, _ := edge.Detail["job"].(string)
		instance, _ := edge.Detail["instance"].(string)
		if job != "" && instance != "" {
			key := [2]string{job, instance}
			if selected.key == [2]string{} {
				selected.key = key
			} else if selected.key != key {
				selected.ambiguous = true
			}
		}
		selectors[id] = selected
	}

	snapshot := &scrapeSnapshot{at: at, checks: make(map[int64]scrapeCheck)}
	for id, selected := range selectors {
		target, found := targetBySelector[selected.key]
		switch {
		case selected.ambiguous || target.ambiguous:
			snapshot.checks[id] = scrapeCheck{State: "unknown", Reason: "ambiguous"}
		case !found:
			continue
		case target.health == "up" || target.health == "down":
			snapshot.checks[id] = scrapeCheck{State: target.health}
		default:
			snapshot.checks[id] = scrapeCheck{State: "unknown", Reason: "missing_health"}
		}
	}
	return snapshot
}

func (m *Module) autoChecks(n *gnode, now time.Time) []scrapeCheck {
	if n.presence.State != presenceOnline || n.stale || n.kind() != string(discover.KindMiddleware) {
		return []scrapeCheck{}
	}
	defs := catalog.Active()
	if defs.Kind(defs.RoleFamily(mapSubtype(n))) == "" {
		return []scrapeCheck{}
	}

	check := scrapeCheck{ID: "prometheus_scrape", State: "unknown"}
	snapshot := m.scrapes.Load()
	switch {
	case snapshot == nil:
		check.Reason = "unavailable"
	case now.Sub(snapshot.at) > m.staleAfterFor(string(discover.SourceMetrics)):
		check.Reason = "expired"
	default:
		if result, found := snapshot.checks[n.row.ID]; found {
			check.State, check.Reason = result.State, result.Reason
			observedAt := snapshot.at
			check.ObservedAt = &observedAt
		} else {
			check.Reason = "unmatched"
		}
	}
	return []scrapeCheck{check}
}
