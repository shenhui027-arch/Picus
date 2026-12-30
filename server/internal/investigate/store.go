package investigate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"picus/internal/llm"
)

var (
	errNotFound   = errors.New("report not found")
	errNotPending = errors.New("report is not pending")
	errBusy       = errors.New("an investigation of this incident is queued or running")
)

// Settings say which new incidents are investigated automatically and how many at once.
type Settings struct {
	Enabled        bool     `json:"enabled"`
	Severities     []string `json:"severities"`
	MaxConcurrent  int      `json:"max_concurrent"`
	UseMCP         bool     `json:"use_mcp"`      // whether investigations get the external MCP tools
	MaxPerHour     int      `json:"max_per_hour"` // automatic investigations started in any hour, at most
	AllowPropose   bool     `json:"allow_propose"`
	ReportLanguage string   `json:"report_language,omitempty"`
	// UsedThisHour is read-only: automatic investigations of the last hour that count against
	// MaxPerHour, each once however often it was queued again. Skips and early failures are
	// exempt before a retry, as are algorithm-only reports due to a missing model.
	UsedThisHour int `json:"used_this_hour"`
}

// budgetExempt are the reason codes of the failures that come before the first request to the model
// (investigate: the incident could not be read, no model is set), so cost nothing.
var budgetExempt = []string{"incident_unreadable", "no_model"}

func loadSettings(ctx context.Context, db llm.Querier) (Settings, error) {
	var s Settings
	err := db.QueryRow(ctx, `SELECT enabled, severities, max_concurrent, use_mcp, max_per_hour, allow_propose,
		(SELECT count(*) FROM investigation_reports
		  WHERE trigger = 'auto' AND (status <> 'skipped' OR model_retries > 0)
		    AND NOT (status = 'failed' AND reason_code = ANY($1) AND model_retries = 0)
		    AND NOT (mode = 'algorithm_only' AND reason_code = 'no_model')
		    AND created_at > now() - interval '1 hour')
		FROM investigation_settings WHERE id = 1`, budgetExempt).
		Scan(&s.Enabled, &s.Severities, &s.MaxConcurrent, &s.UseMCP, &s.MaxPerHour, &s.AllowPropose, &s.UsedThisHour)
	if err != nil {
		return s, fmt.Errorf("read investigation settings: %w", err)
	}
	return s, nil
}

// reportColumns are the columns of a report as scanReport reads them. tool_calls and duration_ms
// are stored for the last attempt; the runs of the earlier ones add theirs (a run the server
// stopped under has no end, so it lasts until the end of its last step), and the tokens of all
// attempts are added up from their runs. The table is named in full, so the columns can follow the
// RETURNING of an INSERT or UPDATE too.
const reportColumns = `id, incident_id, trigger, requested_by, status, reason_code, reason, model_name, prompt_hash, run_id,
	root_cause, candidate, refutation, headline, refutation_checks, ruled_out, object, window_start, window_end, evidence, gaps, system_gaps, actions,
	tool_calls + (SELECT COALESCE(sum(ar.tool_calls), 0)::int FROM agent_runs ar WHERE ar.id = ANY(investigation_reports.earlier_runs)),
	duration_ms + (SELECT COALESCE(sum(extract(epoch FROM COALESCE(ar.ended_at,
	                   (SELECT max(s.started_at + s.duration_ms * interval '1 millisecond') FROM agent_steps s WHERE s.run_id = ar.id),
	                   ar.started_at) - ar.started_at) * 1000), 0)::bigint
	                 FROM agent_runs ar WHERE ar.id = ANY(investigation_reports.earlier_runs)),
	created_at, started_at, finished_at, reviewed_by_name, reviewed_at, review_note, trace_resume, language, truncated_fields, reason_params, process_purged_at,
	model_retries, retry_at, earlier_runs, steer_notes, rca_agreement, rca_top_object, no_fault,
	mode, manual_review IS NOT NULL,
	(SELECT COALESCE(sum(ar.input_tokens), 0)::bigint FROM agent_runs ar WHERE ar.id = ANY(array_append(investigation_reports.earlier_runs, investigation_reports.run_id))),
	(SELECT COALESCE(sum(ar.output_tokens), 0)::bigint FROM agent_runs ar WHERE ar.id = ANY(array_append(investigation_reports.earlier_runs, investigation_reports.run_id))),
	(SELECT CASE WHEN count(*) FILTER (WHERE ar.input_tokens > 0 AND (ar.cache_read_tokens IS NULL OR
	                 (ar.context_parts->'cache_read_complete') IS DISTINCT FROM 'true'::jsonb)) = 0
	             THEN (sum(ar.cache_read_tokens) FILTER (WHERE ar.input_tokens > 0))::bigint END
	 FROM agent_runs ar WHERE ar.id = ANY(array_append(investigation_reports.earlier_runs, investigation_reports.run_id)))`

func scanReport(row pgx.Row) (Report, error) {
	var r Report
	var ruledOut, evidence, gaps, systemGaps, actions, traceResume, truncated, reasonParams, steerNotes []byte
	err := row.Scan(&r.ID, &r.IncidentID, &r.Trigger, &r.RequestedBy, &r.Status, &r.ReasonCode, &r.Reason, &r.ModelName, &r.PromptHash, &r.RunID,
		&r.RootCause, &r.Candidate, &r.Refutation, &r.Headline, &r.RefutationChecks, &ruledOut, &r.Object, &r.WindowStart, &r.WindowEnd, &evidence, &gaps, &systemGaps, &actions, &r.ToolCalls, &r.DurationMS,
		&r.CreatedAt, &r.StartedAt, &r.FinishedAt, &r.ReviewedByName, &r.ReviewedAt, &r.ReviewNote, &traceResume, &r.Language, &truncated, &reasonParams, &r.ProcessPurgedAt,
		&r.ModelRetries, &r.RetryAt, &r.EarlierRuns, &steerNotes, &r.Agreement, &r.TopObject, &r.NoFault,
		&r.Mode, &r.ManualRootCause, &r.InputTokens, &r.OutputTokens, &r.CacheReadTokens)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, errNotFound
	}
	if err != nil {
		return r, err
	}
	for _, part := range []struct {
		raw  []byte
		into any
	}{{ruledOut, &r.RuledOut}, {evidence, &r.Evidence}, {gaps, &r.Gaps}, {systemGaps, &r.SystemGaps}, {actions, &r.Actions}, {traceResume, &r.TraceResume}, {truncated, &r.TruncatedFields}, {reasonParams, &r.ReasonParams}, {steerNotes, &r.SteerNotes}} {
		if err := json.Unmarshal(part.raw, part.into); err != nil {
			return r, fmt.Errorf("decode report %d: %w", r.ID, err)
		}
	}
	// Redact suggestions in older reports on read without rewriting the stored report.
	redactActionCommands(r.Actions)
	return r, nil
}

func getReport(ctx context.Context, db llm.Querier, id int64) (Report, error) {
	return scanReport(db.QueryRow(ctx, `SELECT `+reportColumns+` FROM investigation_reports WHERE id = $1`, id))
}

// Step lookups do not need the report document or the aggregates over earlier attempts.
func reportRunID(ctx context.Context, db llm.Querier, id int64) (*int64, error) {
	var runID *int64
	err := db.QueryRow(ctx, `SELECT run_id FROM investigation_reports WHERE id = $1`, id).Scan(&runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNotFound
	}
	return runID, err
}

// newReport records a report that waits to run (queued) or that never will (skipped).
type newReport struct {
	incidentID      int64
	trigger         string
	requestedBy     string
	requestedByID   int64
	delegationEpoch int64
	status          string
	reasonCode      string
	reason          string
	language        string // what the report is to be written in
}

func insertReport(ctx context.Context, tx pgx.Tx, n newReport) (Report, error) {
	r, err := scanReport(tx.QueryRow(ctx,
		`INSERT INTO investigation_reports (incident_id, trigger, requested_by, status, reason_code, reason, language, requested_by_id, delegation_epoch)
		 SELECT i.id, $2, $3, $4, $5, $6, $7, NULLIF($8::bigint, 0), $9 FROM (SELECT id FROM incidents WHERE id = $1 FOR KEY SHARE) i
		 RETURNING `+reportColumns,
		n.incidentID, n.trigger, n.requestedBy, n.status, n.reasonCode, n.reason, n.language, n.requestedByID, n.delegationEpoch))
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return r, errBusy
	}
	return r, err
}

// claim moves a queued report to investigating, once its retry is due. Only one caller can win it.
func claim(ctx context.Context, db llm.Querier, id int64) (incidentID int64, ok bool, err error) {
	err = db.QueryRow(ctx,
		`UPDATE investigation_reports SET status = 'investigating', started_at = now()
		  WHERE id = $1 AND status = 'queued' AND (retry_at IS NULL OR retry_at <= now()) RETURNING incident_id`, id).Scan(&incidentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return incidentID, err == nil, err
}

// finished is everything a run leaves on its report.
type finished struct {
	outcome
	related    pendingJudgments
	modelName  string
	promptHash string
	runID      *int64
	priorRunID *int64
	mode       string
	toolCalls  int
	durationMS int64
}

// saveFinished stores the outcome of a run on its report. Text fields are cut to the width a report
// keeps here, as they are stored, and every field cut is listed in truncated_fields.
func saveFinished(ctx context.Context, db llm.Querier, id int64, f finished) error {
	truncated := append(slices.Clone(f.truncated), clipFields(&f.outcome)...)
	evidence, _ := json.Marshal(orEmpty(f.evidence))
	gaps, _ := json.Marshal(orEmpty(f.gaps))
	systemGaps, _ := json.Marshal(orEmpty(f.systemGaps))
	actions, _ := json.Marshal(orEmpty(f.actions))
	ruledOut, _ := json.Marshal(orEmpty(f.ruledOut))
	traceResume, _ := json.Marshal(orEmpty(f.traceResume))
	truncatedFields, _ := json.Marshal(orEmpty(truncated))
	reasonParams, _ := json.Marshal(f.reasonParams)
	if f.reasonParams == nil {
		reasonParams = []byte("{}")
	}
	_, err := db.Exec(ctx,
		`UPDATE investigation_reports
		    SET status = $2, reason_code = $3, reason = $4, model_name = $5, run_id = COALESCE($6, run_id),
		        root_cause = $7, object = $8, window_start = $9, window_end = $10,
		        evidence = $11, gaps = $12, actions = $13, tool_calls = $14, duration_ms = $15,
		        candidate = $16, refutation = $17, ruled_out = $18, trace_resume = $19, truncated_fields = $20,
		        reason_params = (SELECT COALESCE(jsonb_object_agg(key, value), '{}'::jsonb) FROM jsonb_each(investigation_reports.reason_params) WHERE key = ANY($26)) || $21::jsonb,
		        rca_agreement = $22, rca_top_object = $23, no_fault = $24,
		        system_gaps = $25, headline = $27, refutation_checks = $28, prompt_hash = $29, finished_at = clock_timestamp(),
		        mode = $30, earlier_runs = CASE WHEN $31::bigint IS NULL THEN earlier_runs ELSE array_append(earlier_runs, $31) END
		  WHERE id = $1`,
		id, f.status, f.reasonCode, f.reason, f.modelName, f.runID,
		f.rootCause, f.object, f.windowStart, f.windowEnd,
		string(evidence), string(gaps), string(actions), f.toolCalls, f.durationMS,
		f.candidate, f.refutation, string(ruledOut), string(traceResume), string(truncatedFields), string(reasonParams), f.agreement, f.topObject, f.noFault, string(systemGaps), triggerParams,
		f.headline, orEmpty(f.refutationChecks), f.promptHash, f.mode, f.priorRunID)
	if err != nil {
		return fmt.Errorf("save investigation report %d: %w", id, err)
	}
	return nil
}

func orEmpty[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}

// historyItem is one past investigation of an incident, for the list beside the report.
type historyItem struct {
	ReasonCode string    `json:"reason_code,omitempty"`
	ID         int64     `json:"id"`
	Status     string    `json:"status"`
	Trigger    string    `json:"trigger"`
	CreatedAt  time.Time `json:"created_at"`
}

func incidentHistory(ctx context.Context, db llm.Querier, incidentID int64) ([]historyItem, error) {
	rows, err := db.Query(ctx,
		`SELECT reason_code, id, status, trigger, created_at FROM investigation_reports WHERE incident_id = $1 ORDER BY id DESC`, incidentID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[historyItem])
}
