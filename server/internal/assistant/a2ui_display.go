package assistant

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"github.com/jackc/pgx/v5"
	"picus/internal/agent"
)

// Only fetch the heavy evidence column when a UI consumer needs it. Model
// history and generic tool reads keep the submitted arguments and small summary.
func loadUIPresentations(ctx context.Context, q db, steps []agent.Step) error {
	ids := make([]int64, 0)
	for _, step := range steps {
		if isDisplayStep(step) {
			ids = append(ids, step.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := q.Query(ctx, `SELECT id,presentation FROM agent_steps
 WHERE id=ANY($1) AND status='ok' AND name='show_ui' AND presentation IS NOT NULL`, ids)
	if err != nil {
		return fmt.Errorf("read UI evidence: %w", err)
	}
	defer rows.Close()
	data := make(map[int64]json.RawMessage)
	for rows.Next() {
		var id int64
		var raw json.RawMessage
		if err := rows.Scan(&id, &raw); err != nil {
			return err
		}
		data[id] = raw
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range steps {
		steps[i].Presentation = data[steps[i].ID]
	}
	return nil
}

func isDisplayStep(s agent.Step) bool {
	return s.Kind == agent.StepTool && s.Name == showUITool && s.Status == agent.StepOK
}

// The record is authoritative. Never trust a presentation field in historical
// model-authored JSON, including failed calls, or mutate the audit record.
func displayStep(s agent.Step) agent.Step {
	var args map[string]json.RawMessage
	if json.Unmarshal(s.Arguments, &args) != nil || args == nil {
		return s
	}
	delete(args, "presentation")
	if isDisplayStep(s) {
		if len(s.Presentation) > 0 {
			args["presentation"] = s.Presentation
		}
		rankedDisplayArgs(args, s.Presentation)
	}
	if b, err := json.Marshal(args); err == nil {
		s.Arguments = b
	}
	return s
}

type uiRecord struct {
	PanelID    string           `json:"panel_id,omitempty"`
	Components []map[string]any `json:"components"`
	Data       map[string]any   `json:"data,omitempty"`
}
type uiPanel struct {
	step      agent.Step
	args      uiRecord
	evidence  uiPresentation
	conflicts []string
}

// Only a single unadorned visual is eligible for implicit coalescing.
// Explicit comparisons, interactive elements and different windows survive.
func (p uiPanel) identity() string {
	if p.args.PanelID != "" {
		return "panel:" + p.args.PanelID
	}
	byID := map[string]map[string]any{}
	for _, c := range p.args.Components {
		id, _ := c["id"].(string)
		if id == "" || byID[id] != nil {
			return ""
		}
		byID[id] = c
	}
	id := "root"
	for len(byID) > 0 {
		c := byID[id]
		if c == nil {
			return ""
		}
		delete(byID, id)
		switch c["component"] {
		case "Row", "Column":
			kids, _ := c["children"].([]any)
			if len(c) != 3 || len(kids) != 1 {
				return ""
			}
			id, _ = kids[0].(string)
		case "Chart", "BarList", "Sparkline":
			if len(byID) != 0 {
				return ""
			}
			snap, ok := p.evidence.Snapshots[id]
			if query, _ := c["query"].(string); strings.TrimSpace(query) != "" && !ok {
				return ""
			}
			leaf := make(map[string]any, len(c))
			for k, v := range c {
				if k != "id" {
					leaf[k] = v
				}
			}
			b, _ := json.Marshal([]any{leaf, p.args.Data, snap})
			return fmt.Sprintf("single:%x", sha256.Sum256(b))
		default:
			return ""
		}
	}
	return ""
}

// Steps arrive in sequence order. Revisions replace in place within one reply.
// A failed correction cannot displace the last confirmed successful result.
func finalUIPanels(steps []agent.Step) []uiPanel {
	var out []uiPanel
	slots := map[string]int{}
	for _, s := range steps {
		if !isDisplayStep(s) {
			continue
		}
		p := uiPanel{step: s}
		if json.Unmarshal(s.Arguments, &p.args) != nil || len(p.args.Components) == 0 {
			continue
		}
		if len(s.Presentation) > 0 {
			if json.Unmarshal(s.Presentation, &p.evidence) != nil || p.evidence.Version != 1 {
				continue
			}
		}
		applyRankedRows(p.args.Components, p.evidence)
		if key := p.identity(); key != "" {
			if i, ok := slots[key]; ok {
				if p.args.PanelID != "" {
					out[i] = p
				}
				continue
			}
			slots[key] = len(out)
		}
		out = append(out, p)
	}
	return out
}

// Read only masked successful displays of the selected reply, under the
// conversation lock, in the transaction publishing a report or starting a follow-up.
func readUIDisplays(ctx context.Context, tx pgx.Tx, conversation, message int64, requireComplete bool) ([]uiPanel, error) {
	rows, err := tx.Query(ctx, `SELECT s.id,s.seq,s.arguments::text,s.presentation,s.started_at
 FROM assistant_messages m JOIN agent_steps s ON s.run_id=m.run_id
 WHERE m.conversation_id=$1 AND m.id=$2 AND m.role='assistant' AND m.status<>'streaming'
 AND (NOT $3 OR m.status='complete')
 AND s.kind='tool' AND s.name='show_ui' AND s.status='ok' ORDER BY s.seq`, conversation, message, requireComplete)
	if err != nil {
		return nil, err
	}
	steps, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (agent.Step, error) {
		s := agent.Step{Kind: agent.StepTool, Name: showUITool, Status: agent.StepOK}
		var raw string
		err := row.Scan(&s.ID, &s.Seq, &raw, &s.Presentation, &s.StartedAt)
		s.Arguments = json.RawMessage(raw)
		return s, err
	})
	if err != nil {
		return nil, err
	}
	return finalUIPanels(steps), nil
}

func readUIPanels(ctx context.Context, tx pgx.Tx, conversation, message int64) ([]uiPanel, error) {
	panels, err := readUIDisplays(ctx, tx, conversation, message, false)
	if err != nil {
		return nil, err
	}
	// Old steps could contain unreferenced definitions, malformed graphs or an
	// empty template. Publish only figures in a valid tree, in its reading order.
	for i := range panels {
		panels[i].prepareReport()
	}
	return panels, nil
}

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
