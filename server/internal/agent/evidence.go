package agent

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Citable identifies completed tool calls with a run-local reference.
func (s Step) Citable() bool { return s.Kind == StepTool && s.Status == StepOK && s.Ref != "" }

// EvidenceOrigin follows reused results and result pages to the original tool call.
func EvidenceOrigin(step Step, byRef map[string]Step) (Step, bool) {
	first := step
	seen := map[string]bool{step.Ref: true}
	for {
		ref := step.Origin
		if ref == "" {
			if step.Name != readResultToolName {
				return step, true
			}
			var args struct{ Ref string }
			if json.Unmarshal(step.Arguments, &args) != nil {
				return first, false
			}
			ref = args.Ref
		}
		next, ok := byRef[ref]
		if !ok || seen[ref] {
			return first, false
		}
		seen[ref] = true
		step = next
	}
}

// ResultContent returns the masked payload. Older steps with short results stored only the
// framed result sent to the model.
func (s Step) ResultContent() string {
	if s.FullResult != "" {
		return s.FullResult
	}
	if s.Truncated || s.Concluded {
		return ""
	}
	prefix := fmt.Sprintf(msgToolResult, s.Ref, s.Name, s.Ref, "")
	return strings.TrimPrefix(s.Result, prefix)
}
