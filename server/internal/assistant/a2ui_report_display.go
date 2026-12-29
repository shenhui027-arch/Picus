package assistant

import (
	"encoding/json"
	"maps"
	"strings"
)

// Only components with values in the historical display can be published.
// In particular incident-backed Timeline and live Topology are never refetched.
func freezeFigure(name string, props map[string]any) bool {
	switch name {
	case "Chart", "Sparkline", "BarList", "Table", "OpsView", "KeyValue", "Steps", "Diagram", "Topology", "Stat", "CompareCard", "WhatIf":
		return true
	case "VisualCanvas":
		html, ok := props["html"].(string)
		return ok && strings.TrimSpace(html) != ""
	case "Timeline":
		return props["items"] != nil
	}
	return false
}

// Keep sibling tables available while projecting the visible figures. A
// report must never publish a bar ranking that contradicts its source panel.
func (p *uiPanel) prepareReport() {
	p.evidence.ScopeConflicts = scopeConflicts(p.args.Components)
	p.conflicts = p.evidence.Conflicts
	groups := serviceRankings(p.args.Components)
	if len(p.conflicts) == 0 {
		p.conflicts = rankingConflicts(groups, p.evidence)
	}
	// Ignore a stale ranking attached to a reused component ID. Only the
	// ranking and detail rows actually projected into this display may cite it.
	if len(p.evidence.Rankings) > 0 {
		matched := map[string]uiServiceRanking{}
		for _, group := range groups {
			id := stringField(group.bar["id"])
			rank, ok := p.evidence.Rankings[id]
			if !ok || rank.Ref == "" || rank.Seconds <= 0 || rank.End < int64(rank.Seconds) ||
				len(rank.Rows) == 0 || rank.TableID != stringField(group.table["id"]) ||
				!group.sameSource(p.evidence.uiBindings, p.evidence.Rankings) || !rank.matches(group) {
				continue
			}
			matched[id] = rank
		}
		p.evidence.Rankings = matched
	}
	p.args.Components = p.reportFigures()
}

func (p uiPanel) reportFigures() []map[string]any {
	// jsonb text includes extra whitespace; re-encode before applying the byte limit.
	raw, err := json.Marshal(p.args)
	if err != nil {
		return nil
	}
	var figures []map[string]any
	_, problems := inspectUI(raw, true, func(id string, node uiNode, base any) {
		if !freezeFigure(node.name, node.props) {
			return
		}
		c := maps.Clone(node.props)
		c["id"], c["component"] = id, node.name
		for _, key := range []string{"title", "subtitle", "summary", "label", "caption", "unit", "value"} {
			if binding, ok := c[key].(map[string]any); ok {
				if path, ok := binding["@path"].(string); ok {
					c[key], _ = resolveUIPath(p.args.Data, base, path)
				}
			}
		}
		figures = append(figures, c)
	})
	if len(problems) != 0 {
		return nil
	}
	return figures
}
