package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
)

// Execer is what a connection pool and a transaction have in common, so runs can be deleted in
// the transaction that deletes whatever owns them.
type Execer = auth.Execer

// writeTimeout bounds one write of the run record. Writes are detached from the context of the
// caller: a run that is cancelled must still record how it ended.
const writeTimeout = 5 * time.Second

func detached(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
}

// clean makes text storable in PostgreSQL, which rejects NUL and invalid UTF-8 in TEXT.
func clean(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "�"), "\x00", "")
}

func argsParam(raw json.RawMessage) any {
	if raw == nil {
		return nil
	}
	return clean(string(raw))
}

func (e *Engine) insertRun(ctx context.Context, req Request, started time.Time) (int64, error) {
	if e.mem != nil {
		return e.mem.insertRun(), nil
	}
	ctx, cancel := detached(ctx)
	defer cancel()
	var userID *int64
	if req.User.ID != 0 {
		userID = &req.User.ID
	}
	var modelID *int64
	if req.ModelID > 0 {
		modelID = &req.ModelID
	}
	var id int64
	err := e.pool.QueryRow(ctx,
		`INSERT INTO agent_runs (kind, user_id, username, model_name, model_id, status, started_at)
		 VALUES ($1, $2, $3, $4, $5, 'running', $6) RETURNING id`,
		req.Kind, userID, clean(req.User.Username), clean(req.ModelName), modelID, started).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("create agent run: %w", err)
	}
	return id, nil
}

func (e *Engine) finishRun(ctx context.Context, res Result, ended time.Time) error {
	if e.mem != nil {
		return nil
	}
	ctx, cancel := detached(ctx)
	defer cancel()
	parts, err := json.Marshal(storedUsageContext{res.ContextParts, res.cacheReadComplete, &res.UsageCoverage})
	if err != nil {
		return fmt.Errorf("finish agent run: %w", err)
	}
	_, err = e.pool.Exec(ctx,
		`UPDATE agent_runs SET status = $2, stop_reason = $3, error = $4, steps = $5, tool_calls = $6,
		        input_tokens = $7, output_tokens = $8, ended_at = $9, context_tokens = $10, context_parts = $11,
		        cache_read_tokens = $12
		  WHERE id = $1`,
		res.RunID, res.Status, res.StopReason, clean(res.Error), res.Steps, res.ToolCalls,
		res.Usage.InputTokens, res.Usage.OutputTokens, ended, res.ContextTokens, string(parts), res.Usage.CacheRead)
	if err != nil {
		return fmt.Errorf("finish agent run: %w", err)
	}
	return nil
}

func (e *Engine) insertStep(ctx context.Context, s *Step) error {
	if e.mem != nil {
		e.mem.insertStep(s)
		return nil
	}
	ctx, cancel := detached(ctx)
	defer cancel()
	err := e.pool.QueryRow(ctx,
		`INSERT INTO agent_steps (run_id, seq, parent_step_id, kind, name, arguments, text, summary, result,
		                          truncated, status, error, ref, started_at, duration_ms)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15) RETURNING id`,
		s.RunID, s.Seq, s.ParentStepID, s.Kind, clean(s.Name), argsParam(s.Arguments), clean(s.Text), clean(s.Summary),
		clean(s.Result), s.Truncated, s.Status, clean(s.Error), s.Ref, s.StartedAt, s.DurationMS).Scan(&s.ID)
	if err != nil {
		return fmt.Errorf("record agent step: %w", err)
	}
	return nil
}

func (e *Engine) updateStep(ctx context.Context, s Step) error {
	if e.mem != nil {
		s.Thought = s.Reasoning != nil
		e.mem.updateStep(s)
		return nil
	}
	ctx, cancel := detached(ctx)
	defer cancel()
	reasoningText, reasoningState := ReasoningParams(s.Reasoning)
	var spanStart, spanEnd *time.Time
	if s.Span != nil {
		spanStart, spanEnd = &s.Span.Start, &s.Span.End
	}
	var targets any
	if s.Targets != nil {
		encoded, err := json.Marshal(s.Targets)
		if err != nil {
			return fmt.Errorf("marshal agent step targets: %w", err)
		}
		targets = encoded
	}
	args := append([]any{s.ID, clean(s.Text), clean(s.Summary), clean(s.Result), s.Truncated, s.Status, clean(s.Error), s.Ref, s.DurationMS,
		clean(s.FullResult), reasoningText, reasoningState}, append(usageParams(s.Usage),
		s.Retries, s.Concluded, s.Approval, s.Redacted, s.Origin, s.Observation, spanStart, spanEnd, targets, s.Presentation, clean(s.ErrorCode))...)
	tag, err := e.pool.Exec(ctx,
		`UPDATE agent_steps SET text = $2, summary = $3, result = $4, truncated = $5, status = $6, error = $7,
		        ref = $8, duration_ms = $9, full_result = NULLIF($10, ''), reasoning_text = $11, reasoning_state = $12,
		        stop_reason = $13, stop_reason_raw = $14, input_tokens = $15, output_tokens = $16, cache_read_tokens = $17,
		        cache_write_tokens = $18, thinking_tokens = $19, context_parts = $20::jsonb, tool_calls = $21,
		        retries = $22, concluded = $23, approval = $24, redacted = $25, origin = $26, observation = $27,
		        span_start = $28, span_end = $29, targets = $30::jsonb, presentation = $31::jsonb,
		        error_code = NULLIF($32, '')
		  WHERE id = $1`, args...)
	if err != nil {
		return fmt.Errorf("update agent step: %w", err)
	}
	if tag.RowsAffected() == 0 && s.Kind == StepTool && s.Name == DisplayToolName {
		return fmt.Errorf("update display step: %w", pgx.ErrNoRows)
	}
	return nil
}

// MarkInterrupted closes the record of runs that were still going when the server last stopped:
// nothing is running them any more, and left as "running" they would look alive for ever. Call
// it once at startup, before any run begins.
func (e *Engine) MarkInterrupted(ctx context.Context) error {
	if e.mem != nil {
		return nil // nothing outlives the process
	}
	const reason = "服务重启时这次运行还没有结束，已中断。已取得的步骤保留。"
	if _, err := e.pool.Exec(ctx,
		`UPDATE agent_steps SET status = 'error', error = $1, error_code = 'interrupted'
		  WHERE status = 'running' AND run_id IN (SELECT id FROM agent_runs WHERE status = 'running')`, reason); err != nil {
		return fmt.Errorf("close interrupted agent steps: %w", err)
	}
	if _, err := e.pool.Exec(ctx,
		`UPDATE agent_runs SET status = 'failed', stop_reason = $1, error = $2,
		        (tool_calls, input_tokens, output_tokens, cache_read_tokens, ended_at, context_parts) = (
		            SELECT count(*) FILTER (WHERE kind = 'tool'), COALESCE(sum(input_tokens), 0),
		                   COALESCE(sum(output_tokens), 0), sum(cache_read_tokens),
		                   COALESCE(max(started_at + duration_ms * interval '1 millisecond'), agent_runs.started_at),
		                   agent_runs.context_parts || jsonb_build_object('cache_read_complete',
		                       COALESCE(bool_and(cache_read_tokens IS NOT NULL AND
		                           (context_parts->'cache_read_complete') IS NOT DISTINCT FROM 'true'::jsonb)
		                           FILTER (WHERE input_tokens > 0), false),
		                       'usage_coverage', jsonb_build_object(
		                           'reported_calls', COALESCE(sum(COALESCE((context_parts #>> '{usage_coverage,reported_calls}')::bigint,
		                               CASE WHEN input_tokens > 0 THEN 1 ELSE 0 END)) FILTER (WHERE kind = 'model'), 0),
		                           'missing_calls', COALESCE(sum(COALESCE((context_parts #>> '{usage_coverage,missing_calls}')::bigint,
		                               CASE WHEN input_tokens > 0 THEN 0 ELSE 1 END)) FILTER (WHERE kind = 'model'), 0),
		                           'estimated_input_tokens', COALESCE(sum((context_parts #>> '{usage_coverage,estimated_input_tokens}')::bigint)
		                               FILTER (WHERE kind = 'model'), 0)))
		              FROM agent_steps WHERE run_id = agent_runs.id)
		  WHERE status = 'running'`,
		StopInterrupted, reason); err != nil {
		return fmt.Errorf("close interrupted agent runs: %w", err)
	}
	return nil
}

// Steps returns the recorded steps of a run in the order they happened, those of the specialists
// included (their ParentStepID points at the delegate step they ran under).
func (e *Engine) Steps(ctx context.Context, runID int64) ([]Step, error) {
	if e.mem != nil {
		return e.mem.list(runID), nil
	}
	return e.listSteps(ctx, false, `WHERE run_id = $1 ORDER BY seq`, runID)
}

// listSteps returns the steps a WHERE ... ORDER BY clause picks, with their result text but not
// the reasoning, nor the whole result. With detail, a concluded step comes with it, as its result is
// only the sentence the model was given and the detail is what people read: for the few steps a page
// asks for by ID or tool; a list of a whole run leaves it for Step, as one row is opened.
func (e *Engine) listSteps(ctx context.Context, detail bool, where string, args ...any) ([]Step, error) {
	full, display := "''", "NULL::jsonb"
	if detail {
		display = stepPresentationColumn
		full = "CASE WHEN concluded THEN COALESCE(full_result, '') ELSE '' END"
	}
	rows, err := e.pool.Query(ctx,
		`SELECT id, run_id, seq, parent_step_id, kind, name, arguments, text, summary, result, truncated, concluded, approval,
		        status, error, ref, origin, observation, span_start, span_end, targets, started_at, duration_ms,
		        `+full+`, `+stepUsageColumns+`, NULL::text, NULL::bytea, `+display+`,
		        (reasoning_text IS NOT NULL OR reasoning_state IS NOT NULL)
		   FROM agent_steps `+where, args...)
	if err != nil {
		return nil, fmt.Errorf("list agent steps: %w", err)
	}
	steps, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Step, error) {
		return scanStep(row)
	})
	if err != nil {
		return nil, fmt.Errorf("list agent steps: %w", err)
	}
	return steps, nil
}

// StepQuery picks some steps of a run for a page that shows them, so a long run is never sent
// whole: the steps with the given IDs, else the newest Limit successful calls of Tool, else a page
// of the run as it went: the newest Limit steps not taken under a delegate step, before seq Before
// when it is set, each with the steps taken under it.
type StepQuery struct {
	IDs    []int64
	Tool   string
	Before int
	Limit  int
}

// StepPage is what a StepQuery found, in the order the steps were taken.
type StepPage struct {
	Items []Step `json:"items"`
	// Total counts every step of the run.
	Total int `json:"total"`
	// HasMore says older steps of the same kind remain past Limit.
	HasMore bool `json:"has_more"`
}

// FindSteps answers q about run runID.
func (e *Engine) FindSteps(ctx context.Context, runID int64, q StepQuery) (StepPage, error) {
	if e.mem != nil {
		return StepPage{}, errMemory
	}
	var page StepPage
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM agent_steps WHERE run_id = $1`, runID).Scan(&page.Total); err != nil {
		return StepPage{}, fmt.Errorf("count agent steps: %w", err)
	}
	var err error
	switch {
	case q.IDs != nil:
		page.Items, err = e.listSteps(ctx, true, `WHERE run_id = $1 AND id = ANY($2) ORDER BY seq`, runID, q.IDs)
	case q.Tool != "":
		page.Items, err = e.listSteps(ctx, true, `WHERE run_id = $1 AND kind = $2 AND name = $3 AND status = $4 ORDER BY seq DESC LIMIT $5`,
			runID, StepTool, q.Tool, StepOK, q.Limit+1)
		if len(page.Items) > q.Limit {
			page.Items, page.HasMore = page.Items[:q.Limit], true
		}
		slices.Reverse(page.Items)
	default:
		var top []int64
		rows, qerr := e.pool.Query(ctx, `SELECT id FROM agent_steps WHERE run_id = $1 AND parent_step_id IS NULL AND ($2 = 0 OR seq < $2)
			ORDER BY seq DESC LIMIT $3`, runID, q.Before, q.Limit+1)
		if qerr != nil {
			return StepPage{}, fmt.Errorf("page agent steps: %w", qerr)
		}
		if top, err = pgx.CollectRows(rows, pgx.RowTo[int64]); err != nil {
			return StepPage{}, fmt.Errorf("page agent steps: %w", err)
		}
		if len(top) > q.Limit {
			top, page.HasMore = top[:q.Limit], true
		}
		page.Items, err = e.listSteps(ctx, false, `WHERE id IN (
			WITH RECURSIVE tree AS (
				SELECT id FROM agent_steps WHERE id = ANY($1)
				UNION ALL
				SELECT s.id FROM agent_steps s JOIN tree ON s.parent_step_id = tree.id WHERE s.run_id = $2
			) SELECT id FROM tree) ORDER BY seq`, top, runID)
	}
	if err != nil {
		return StepPage{}, err
	}
	if page.Items == nil {
		page.Items = []Step{}
	}
	return page, nil
}

// ErrNoStep means the step asked for does not exist.
var ErrNoStep = errors.New("no such step")

// Summaries returns the steps of the given runs without their result text, ordered by run and seq.
func (e *Engine) Summaries(ctx context.Context, runIDs []int64) ([]Step, error) {
	if e.mem != nil {
		return nil, errMemory
	}
	return ReadSummaries(ctx, e.pool, runIDs)
}

// ReadSummaries reads step metadata on the caller's connection or transaction.
func ReadSummaries(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, runIDs []int64) ([]Step, error) {
	rows, err := q.Query(ctx,
		`SELECT id, run_id, seq, parent_step_id, kind, name, arguments, text, summary, '', truncated, concluded, approval,
		        status, error, ref, origin, observation, span_start, span_end, targets, started_at, duration_ms,
		        '', `+stepUsageColumns+`, NULL::text, NULL::bytea, NULL::jsonb,
		        (reasoning_text IS NOT NULL OR reasoning_state IS NOT NULL)
		   FROM agent_steps WHERE run_id = ANY($1) ORDER BY run_id, seq`, runIDs)
	if err != nil {
		return nil, fmt.Errorf("list agent step summaries: %w", err)
	}
	steps, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Step, error) {
		return scanStep(row)
	})
	if err != nil {
		return nil, fmt.Errorf("list agent step summaries: %w", err)
	}
	return steps, nil
}

// Step returns one step with its result. A missing step is ErrNoStep.
func (e *Engine) Step(ctx context.Context, id int64) (Step, error) {
	if e.mem != nil {
		if s, ok := e.mem.step(id); ok {
			return s, nil
		}
		return Step{}, ErrNoStep
	}
	return ReadStep(ctx, e.pool, id)
}

// ReadStep reads the masked result, including full_result, on the caller's transaction.
func ReadStep(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id int64) (Step, error) {
	s, err := scanStep(q.QueryRow(ctx,
		`SELECT id, run_id, seq, parent_step_id, kind, name, arguments, text, summary, result, truncated, concluded, approval,
		        status, error, ref, origin, observation, span_start, span_end, targets, started_at, duration_ms,
		        COALESCE(full_result, ''), `+stepUsageColumns+`, reasoning_text, reasoning_state, `+stepPresentationColumn+`,
		        (reasoning_text IS NOT NULL OR reasoning_state IS NOT NULL)
		   FROM agent_steps WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Step{}, ErrNoStep
	}
	if err != nil {
		return Step{}, fmt.Errorf("get agent step: %w", err)
	}
	return s, nil
}

// Only the masked RCA sidecar belongs to detailed investigation reads. The
// assistant owns its own presentation data and loads it under a separate policy.
const stepPresentationColumn = `CASE WHEN kind = 'tool' AND status = 'ok' AND name = 'get_rca_candidates' THEN presentation END`

// stepUsageColumns are the usage columns of a step and its retries, in the order scanStep reads them.
const stepUsageColumns = `stop_reason, stop_reason_raw, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, thinking_tokens, context_parts, tool_calls, retries, redacted`

// scanStep reads the step columns in query order, including reasoning (NULL where it is not loaded)
// and the flag that indicates whether any reasoning is stored.
func scanStep(row pgx.Row) (Step, error) {
	var s Step
	var args, reasoningText *string
	var spanStart, spanEnd *time.Time
	var contextParts, reasoningState, targets []byte
	var u StepUsage
	err := row.Scan(&s.ID, &s.RunID, &s.Seq, &s.ParentStepID, &s.Kind, &s.Name, &args, &s.Text, &s.Summary,
		&s.Result, &s.Truncated, &s.Concluded, &s.Approval, &s.Status, &s.Error, &s.Ref, &s.Origin, &s.Observation,
		&spanStart, &spanEnd, &targets, &s.StartedAt, &s.DurationMS, &s.FullResult,
		&u.StopReason, &u.StopReasonRaw, &u.InputTokens, &u.OutputTokens, &u.CacheReadTokens, &u.CacheWriteTokens, &u.ThinkingTokens,
		&contextParts, &u.ToolCalls, &s.Retries, &s.Redacted, &reasoningText, &reasoningState, &s.Presentation, &s.Thought)
	if err != nil {
		return s, err
	}
	if contextParts != nil {
		var stored storedUsageContext
		if err := json.Unmarshal(contextParts, &stored); err != nil {
			return s, err
		}
		u.ContextParts, u.cacheReadComplete, u.UsageCoverage = &stored.ContextParts, stored.CacheReadComplete, stored.UsageCoverage
	}
	if args != nil {
		s.Arguments = json.RawMessage(*args)
	}
	if spanStart != nil && spanEnd != nil {
		s.Span = &Span{Start: *spanStart, End: *spanEnd}
	}
	if targets != nil {
		if err := json.Unmarshal(targets, &s.Targets); err != nil {
			return s, err
		}
	}
	if s.Kind == StepModel {
		s.Usage = &u
	}
	s.Reasoning = ReasoningFrom(reasoningText, reasoningState)
	return s, nil
}

// Usage adds up the tokens of the given runs, and gives the context of the latest of them that
// has finished with a recorded context; a run with no context does not blank the previous one.
func (e *Engine) Usage(ctx context.Context, runIDs []int64) (Usage, error) {
	if e.mem != nil {
		return Usage{}, errMemory
	}
	var u Usage
	var parts []byte
	err := e.pool.QueryRow(ctx,
		`SELECT COALESCE(sum(input_tokens), 0), COALESCE(sum(output_tokens), 0),
		        COALESCE((array_agg(context_tokens ORDER BY id DESC) FILTER (WHERE status <> 'running' AND context_tokens > 0))[1], 0),
		        COALESCE((array_agg(context_parts ORDER BY id DESC) FILTER (WHERE status <> 'running' AND context_tokens > 0))[1], '{}')
		   FROM agent_runs WHERE id = ANY($1)`, runIDs).Scan(&u.InputTokens, &u.OutputTokens, &u.ContextTokens, &parts)
	if err != nil {
		return u, fmt.Errorf("sum agent run usage: %w", err)
	}
	if err := json.Unmarshal(parts, &u.ContextParts); err != nil {
		return u, fmt.Errorf("read agent context parts: %w", err)
	}
	return u, nil
}

// DeleteRuns removes runs and their steps through db, which may be the transaction deleting the
// conversation or report that owned them.
func (e *Engine) DeleteRuns(ctx context.Context, db Execer, runIDs []int64) error {
	if e.mem != nil {
		for _, id := range runIDs {
			e.Forget(id)
		}
		return nil
	}
	if len(runIDs) == 0 {
		return nil
	}
	if _, err := db.Exec(ctx, `DELETE FROM agent_runs WHERE id = ANY($1)`, runIDs); err != nil {
		return fmt.Errorf("delete agent runs: %w", err)
	}
	return nil
}

// PruneSteps deletes the steps of run runID except keep and the steps they were taken under, so
// what a kept step points back to stays whole. The run's own row and its totals stay.
func (e *Engine) PruneSteps(ctx context.Context, runID int64, keep []int64) (int64, error) {
	if e.mem != nil {
		return 0, errMemory
	}
	tag, err := e.pool.Exec(ctx, `DELETE FROM agent_steps WHERE run_id = $1 AND id NOT IN (
		WITH RECURSIVE kept AS (
			SELECT id, parent_step_id FROM agent_steps WHERE run_id = $1 AND id = ANY($2)
			UNION
			SELECT s.id, s.parent_step_id FROM agent_steps s JOIN kept ON s.id = kept.parent_step_id
		) SELECT id FROM kept)`, runID, keep)
	if err != nil {
		return 0, fmt.Errorf("prune agent steps: %w", err)
	}
	return tag.RowsAffected(), nil
}

// Thinking states of a model step, as the .../thinking routes give them.
const (
	thinkingSaved    = "saved"     // the text is given
	thinkingNotSaved = "not_saved" // too large to keep, or the turn kept none: nothing is stored
	thinkingHidden   = "hidden"    // the service gave its thinking only in a form people cannot read
)

// Thinking is the stored thinking of one model step as people may read it: its opaque state never
// leaves the server.
type Thinking struct {
	State string `json:"state"`
	Text  string `json:"text"`
}

// RunThinking gives the stored thinking of model step stepID of run runID; ErrNoStep when the run
// has no such model step.
func (e *Engine) RunThinking(ctx context.Context, runID, stepID int64) (Thinking, error) {
	if e.mem != nil {
		step, ok := e.mem.step(stepID)
		if !ok || step.RunID != runID || step.Kind != StepModel {
			return Thinking{}, ErrNoStep
		}
		if step.Reasoning == nil {
			return publicThinking(nil, false), nil
		}
		text := clean(step.Reasoning.Text)
		return publicThinking(&text, len(step.Reasoning.State) > 0), nil
	}
	var text *string
	var withState bool
	err := e.pool.QueryRow(ctx, `SELECT reasoning_text, reasoning_state IS NOT NULL FROM agent_steps
		WHERE id = $1 AND run_id = $2 AND kind = 'model'`, stepID, runID).Scan(&text, &withState)
	if errors.Is(err, pgx.ErrNoRows) {
		return Thinking{}, ErrNoStep
	}
	if err != nil {
		return Thinking{}, fmt.Errorf("get agent step thinking: %w", err)
	}
	return publicThinking(text, withState), nil
}

// publicThinking is what people see of a stored thinking: its text, or why there is none.
func publicThinking(text *string, withState bool) Thinking {
	switch {
	case text != nil && *text != "":
		return Thinking{State: thinkingSaved, Text: *text}
	case withState:
		return Thinking{State: thinkingHidden}
	default:
		return Thinking{State: thinkingNotSaved}
	}
}
