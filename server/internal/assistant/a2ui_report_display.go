package assistant

import (
	"encoding/json"
	"maps"
)

// Keep sibling tables available while projecting the visible figures. A
// report must never publish a bar ranking that contradicts its source panel.
func (p *uiPanel) prepareReport() {
	p.evidence.ScopeConflicts = scopeConflicts(p.args.Components)
	p.conflicts = p.evidence.Conflicts
	if len(p.conflicts) == 0 {
		p.conflicts = rankingConflicts(serviceRankings(p.args.Components), p.evidence)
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
	_, problems := inspectUI(raw, func(id string, node uiNode, base any) {
		if node.name != "Chart" && node.name != "Sparkline" && node.name != "BarList" {
			return
		}
		c := maps.Clone(node.props)
		c["id"], c["component"] = id, node.name
		for _, key := range []string{"title", "label"} {
			if binding, ok := c[key].(map[string]any); ok {
				path, _ := binding["@path"].(string)
				v, _ := resolveUIPath(p.args.Data, base, path)
				c[key], _ = v.(string)
			}
		}
		figures = append(figures, c)
	})
	if len(problems) != 0 {
		return nil
	}
	return figures
}
