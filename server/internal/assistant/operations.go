package assistant

import (
	"encoding/json"

	"picus/internal/agent"
	"picus/internal/genui"
)

// The caller resolves the evidence reference in this turn. Only the stored,
// masked result participates, never model-provided rows or client actions.
func operationData(kind string, step agent.Step) (json.RawMessage, error) {
	return genui.ProjectOperation(kind, step.Name, step.Ref, step.StartedAt, step.ResultContent())
}
