package agenttools

import (
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"picus/internal/agent"
	"picus/internal/rca"
	"picus/internal/redact"
	"picus/internal/textutil"
)

// Each row is an ordered set of fragments. fit only removes trailing rows and
// candidates, so slicing after it runs retains the exact model-facing order.
type rcaCandidatePresentation struct {
	limit      int
	ChangeWhat []rca.Message   `json:"change_what,omitempty"`
	ID         string          `json:"id"`
	Supports   [][]rca.Message `json:"supports"`
	Against    [][]rca.Message `json:"against"`
}

type rcaExcludedPresentation struct {
	Object   string        `json:"object"`
	Rule     string        `json:"rule"`
	Messages []rca.Message `json:"messages"`
}

type rcaPresentation struct {
	Kind       string                     `json:"kind"`
	Version    int                        `json:"version"`
	Candidates []rcaCandidatePresentation `json:"candidates"`
	Excluded   []rcaExcludedPresentation  `json:"excluded"`
}

func (out *rcaCandidatesOutput) result(summary string) (agent.ToolResult, error) {
	res, err := result(out, summary)
	if err != nil || len(out.Candidates) == 0 && len(out.Excluded) == 0 {
		return res, err
	}
	data := rcaPresentation{Kind: "rca_evidence", Version: 1, Candidates: []rcaCandidatePresentation{}, Excluded: []rcaExcludedPresentation{}}
	for _, e := range out.Excluded {
		data.Excluded = append(data.Excluded, rcaExcludedPresentation{Object: e.Object, Rule: e.Rule, Messages: e.messages})
	}
	for _, c := range out.Candidates {
		p := c.presentation
		p.Supports = p.Supports[:len(c.Supports)]
		p.Against = p.Against[:len(c.Against)]
		if p.limit > 0 {
			p.ChangeWhat = rcaBriefMessages(p.ChangeWhat, p.limit)
			for _, group := range [][][]rca.Message{p.Supports, p.Against} {
				for i, row := range group {
					group[i] = rcaBriefMessages(row, p.limit)
				}
			}
		}
		data.Candidates = append(data.Candidates, p)
	}
	// Use the same encoding as Content so the engine can recognize XML
	// credentials before storing the step. jsonb cannot represent U+0000.
	presentation, err := marshal(data)
	if err != nil {
		return res, err
	}
	if strings.Contains(presentation, `\u0000`) && strings.Contains(strings.ReplaceAll(presentation, `\\`, ""), `\u0000`) {
		return res, nil
	}
	res.Presentation = []byte(presentation)
	return res, nil
}

// Keep large log samples and lists of services bounded when fit shortened
// their evidence. Fragments can share parameters with another candidate.
func rcaBriefMessages(row []rca.Message, limit int) []rca.Message {
	brief := slices.Clone(row)
	for j, part := range row {
		params := maps.Clone(part.Params)
		for key, value := range params {
			switch v := value.(type) {
			case string:
				params[key] = rcaClipEvidence(v, limit, textutil.ClipRunes)
			case []string:
				remaining := limit
				for n, name := range v {
					size := utf8.RuneCountInString(name)
					if size > remaining {
						params[key] = append(v[:n:n], rcaClipEvidence(name, remaining, textutil.ClipRunes))
						break
					}
					remaining = max(0, remaining-size-1)
				}
			}
		}
		brief[j].Params = params
	}
	return brief
}

// Cut only after masking. A cut through an XML value can remove the closing
// tag that the engine's redactor needs. Leave existing placeholders intact.
func rcaClipEvidence(value string, limit int, cut func(string, int) string) string {
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	masked, _ := redact.String(value)
	prefix := textutil.CutRunes(masked, limit)
	if i := strings.LastIndexByte(prefix, '['); i >= 0 && len(prefix)-i < len(redact.Placeholder) && strings.HasPrefix(masked[i:], redact.Placeholder) {
		limit = utf8.RuneCountInString(prefix[:i])
	}
	return cut(masked, limit)
}

// Layer metadata prefixes real evidence without consuming a protected slot.
// The legacy text is a compact version of the full ranking explanation.
func rcaEvidenceWithoutLayer(rows []rca.Evidence) ([]rca.Evidence, rca.Evidence) {
	kept := make([]rca.Evidence, 0, len(rows))
	var layer rca.Evidence
	for _, row := range rows {
		if row.Signal == "change" && len(row.Messages) == 1 {
			switch row.Messages[0].Code {
			case "layer_change", "layer_change_fallback":
				row.Text = "状态变化优先：变化不晚于依赖它的对象的症状；"
				layer = row
				continue
			case "layer_no_change":
				row.Text = "未见状态变化：排在有状态变化的候选之后；"
				layer = row
				continue
			}
		}
		kept = append(kept, row)
	}
	return kept, layer
}

func rcaPrefixLayer(rows []rca.Evidence, layer rca.Evidence) []rca.Evidence {
	if layer.Text == "" {
		return rows
	}
	if len(rows) == 0 {
		return append(rows, layer)
	}
	rows[0].Text = layer.Text + rows[0].Text
	rows[0].Messages = append(layer.Messages, rows[0].Messages...)
	return rows
}
