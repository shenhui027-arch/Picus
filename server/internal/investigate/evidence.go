package investigate

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/genui"
	"picus/internal/httpapi"
	"picus/internal/redact"
)

type evidenceDetailStep struct {
	Operation  json.RawMessage  `json:"operation,omitempty"`
	Messages   *rankingMessages `json:"rca_messages,omitempty"`
	ID         int64            `json:"id"`
	Ref        string           `json:"ref"`
	Name       string           `json:"name"`
	Arguments  json.RawMessage  `json:"arguments"`
	StartedAt  *time.Time       `json:"started_at,omitempty"`
	DurationMS int64            `json:"duration_ms"`
	Status     string           `json:"status"`
	Summary    string           `json:"summary"`
	Result     string           `json:"result"`
	FullResult string           `json:"full_result,omitempty"`
	Error      string           `json:"error,omitempty"`
	Concluded  bool             `json:"concluded"`
	Redacted   int              `json:"redacted,omitempty"`
	Truncated  bool             `json:"truncated"`
}

func (m *Module) evidenceDetail(w http.ResponseWriter, r *http.Request, _ auth.User) {
	w.Header().Set("Cache-Control", "private, no-store")
	id, ok := idParam(w, r.PathValue("id"), "investigate.report_not_found", "报告不存在")
	if !ok {
		return
	}
	const stepNotFound = "investigate.step_not_found"
	stepID, ok := idParam(w, r.PathValue("step"), stepNotFound, "步骤不存在")
	if !ok {
		return
	}
	ctx := r.Context()
	var runID *int64
	var evidence []Evidence
	err := m.pool.QueryRow(ctx, `SELECT run_id, evidence FROM investigation_reports WHERE id = $1`, id).Scan(&runID, &evidence)
	if errors.Is(err, pgx.ErrNoRows) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "investigate.report_not_found", "报告不存在")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	index := slices.IndexFunc(evidence, func(e Evidence) bool { return stepID > 0 && e.StepID == stepID })
	if runID == nil || index < 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, stepNotFound, "步骤不存在")
		return
	}
	citation := evidence[index]
	step, err := agent.ReadStep(ctx, m.pool, stepID)
	switch {
	case errors.Is(err, agent.ErrNoStep):
		summary, count := redact.String(citation.Finding)
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{
			"step":         evidenceDetailStep{ID: stepID, Ref: citation.Ref, Name: citation.Tool, Status: "unknown", Summary: summary, Redacted: count},
			"availability": "summary",
		})
		return
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
		return
	case step.RunID != *runID || step.Kind != agent.StepTool:
		httpapi.WriteErrorCode(w, http.StatusNotFound, stepNotFound, "步骤不存在")
		return
	}

	redacted := step.Redacted
	mask := func(text string) string {
		text, count := redact.String(text)
		redacted += count
		return text
	}
	args := json.RawMessage(mask(string(step.Arguments)))
	if len(args) == 0 {
		args = nil
	} else if !json.Valid(args) {
		args, _ = json.Marshal(string(args))
	}
	result, archive, cut := step.EvidenceResult(mask(step.Result), mask(step.FullResult))
	availability := "summary"
	switch {
	case cut:
		availability = "truncated"
	case archive != "" || result != "" && !step.HasResultArchive() && step.ResultContent() != "":
		availability = "full"
	}
	summary := mask(step.Summary)
	if summary == "" {
		summary = mask(citation.Finding)
	}
	errorText := mask(step.Error)
	var operation json.RawMessage
	if availability == "full" && step.Status == agent.StepOK {
		operation = genui.EvidenceOperation(step.Name, citation.Ref, step.StartedAt, cmp.Or(archive, result))
	}
	var messages *rankingMessages
	if availability == "full" && isCandidatesCall(step) {
		step.Presentation = json.RawMessage(mask(string(step.Presentation)))
		messages = candidateMessages(step)
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"step": evidenceDetailStep{
			ID: step.ID, Ref: step.Ref, Name: step.Name, Arguments: args,
			StartedAt: &step.StartedAt, DurationMS: step.DurationMS, Status: cmp.Or(step.Status, "unknown"),
			Summary: summary, Result: result, FullResult: archive, Error: errorText,
			Concluded: step.Concluded, Redacted: redacted, Truncated: cut, Messages: messages, Operation: operation,
		},
		"availability": availability,
	})
}
