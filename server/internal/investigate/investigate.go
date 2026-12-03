// Package investigate investigates incidents with the agent and keeps the root cause reports.
//
// A report is only ever a candidate: the model has to submit its conclusion through submit_report,
// every piece of evidence it cites must be a real successful tool call of the run, and a person
// confirms or rejects it. At the budget or rejection limit, a readable draft can become a report
// when the only gap is the evidence for ruling out the first candidate.
package investigate

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/datasources"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/investigate/toolsets"
	"picus/internal/jobs"
	"picus/internal/llm"
	"picus/internal/pages"
)

// Models is the part of llm.Service this package uses.
type Models interface {
	Default(ctx context.Context, purpose string) (llm.Client, llm.Model, error)
	HasDefault(ctx context.Context, db llm.Querier, purpose string) (bool, error)
}

// Runner is the part of agent.Engine this package uses.
type Runner interface {
	Run(ctx context.Context, req agent.Request) (agent.Result, error)
	Steps(ctx context.Context, runID int64) ([]agent.Step, error)
	FindSteps(ctx context.Context, runID int64, q agent.StepQuery) (agent.StepPage, error)
	PruneSteps(ctx context.Context, runID int64, keep []int64) (int64, error)
	RunThinking(ctx context.Context, runID, stepID int64) (agent.Thinking, error)
}

// investigator is who an investigation acts for: a viewer; each tool enforces its own permissions.
var investigator = auth.User{Username: "picus-investigator", DisplayName: "事件调查员", Role: "viewer"}

const saveTimeout = 10 * time.Second

// Module serves /api/v1/investigations and runs the investigations.
type Module struct {
	pool            *pgxpool.Pool
	models          Models
	runner          Runner
	toolbox         agent.Toolbox
	api             http.Handler
	queue           *jobs.Queue
	pages           *pages.Service
	pageTopology    func(context.Context, pgx.Tx, incidents.Incident, time.Time, time.Time) (json.RawMessage, bool, error)
	pageSources     *datasources.Service
	log             *slog.Logger
	limits          agent.Limits
	rules           AlertRules // see SetAlertRules
	changeHistory   *agent.Tool
	changeLookback  time.Duration
	tcpTargets      tcpTargetLookup
	tcpHistory      tcpHistoryLookup
	transportScript transportScript
	tcpContainer    tcpContainerLookup
	loc             *time.Location
	language        string // of automatic investigations, and of manual ones that named none
	proposals       func(reportID, incidentID int64, requestedBy string) []agent.Tool
	actionReader    ActionReader
	cases           CaseStore  // where reviewed reports are kept; nil keeps none
	caseSync        sync.Mutex // one review, undo or case save at a time: see syncCase
	// siteNotes gives the section of the site notes for the system prompt; nil gives none.
	siteNotes func(context.Context) string
	retention time.Duration // how long the process of a finished investigation is kept; see purge.go

	concludedHooks []ConcludedHook

	// An investigation failed by a passing model failure is queued again maxRetries times at most,
	// first after retryBackoff; see retry.go.
	maxRetries   int
	retryBackoff time.Duration
	// Investigations by fault group (group.go): the incidents module, the waits for related alerts
	// before a group's investigation starts, and how often a finished one may be followed up.
	incidents                  *incidents.Service
	convergence, convergenceP1 time.Duration
	maxFollowups               int
	impactObjects              int           // see SetImpactObjects
	impactSeverity             string        // see SetImpactSeverity
	persistAfter               time.Duration // see SetPersistAfter
	// noConcurrentPrefetch leaves the concurrent alerts tool (and so its prefetch) out of the run;
	// only tests written before that prefetch set it.
	noConcurrentPrefetch bool

	mu      sync.Mutex
	running int            // investigations running in this process; the deployment is a single process
	active  map[int64]bool // reports claimed by this process
	// retrying holds, by report, the retry the model call of a running investigation waits for.
	// Only this process runs the investigation, and a restart ends it, so it is not stored.
	retrying map[int64]agent.Retry
	// steering holds, by report, what people add to the investigation running in this process.
	steering map[int64]*steerSession
	runs     map[int64]*concurrentRun // concurrent alerts and injected members of each running report

	// Investigations run under ctx, outside the job that started them; Stop cancels it and waits.
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New registers the investigation job, so it must run before the queue starts. api is an
// httpapi.ReadOnly handler that serves the incidents module.
func New(pool *pgxpool.Pool, models Models, runner Runner, toolbox agent.Toolbox, api http.Handler, queue *jobs.Queue, log *slog.Logger) *Module {
	toolsets.UseTools(func(ctx context.Context) []agent.Tool {
		tools, _, _ := toolbox.Collect(ctx)
		return tools
	})
	m := &Module{
		pool: pool, models: models, runner: runner, toolbox: toolbox, api: api, queue: queue, log: log,
		limits: agent.DefaultLimits(agent.KindInvestigation), loc: time.Local, language: agent.DefaultLanguage,
		active: map[int64]bool{}, retrying: map[int64]agent.Retry{}, steering: map[int64]*steerSession{},
		runs: map[int64]*concurrentRun{}, retention: defaultRetention,
		maxRetries: DefaultModelRetries, retryBackoff: DefaultModelRetryBackoff,
		convergence: DefaultConvergenceWait, convergenceP1: DefaultConvergenceWaitP1, maxFollowups: DefaultMaxFollowups, impactObjects: DefaultImpactObjects,
		impactSeverity: DefaultImpactSeverity,
		persistAfter:   DefaultPersistAfter,
	}
	m.ctx, m.cancel = context.WithCancel(context.Background())
	jobs.AddWorker(queue, worker{m: m})
	jobs.AddWorker(queue, groupNoteWorker{m: m})
	jobs.AddWorker[purgeArgs](queue, purgeWorker{m: m})
	queue.AddPeriodic(purgeInterval, purgeArgs{})
	jobs.AddWorker[sweepArgs](queue, sweepWorker{m: m})
	queue.AddPeriodic(sweepInterval, sweepArgs{})
	jobs.AddWorker[persistArgs](queue, persistWorker{m: m})
	queue.AddPeriodic(persistInterval, persistArgs{})
	return m
}

// Stop ends the investigations in flight: each is queued again while it has retries left (see
// retry.go), and otherwise recorded as failed because the server stopped, with the evidence it had
// gathered, to be started again by a person.
func (m *Module) Stop(ctx context.Context) {
	m.cancel()
	done := make(chan struct{})
	go func() { m.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// SetLocation sets the time zone in which the incident's times are written for the model (the
// site's time zone). Call it before the queue starts.
func (m *Module) SetLocation(loc *time.Location) { m.loc = loc }

// SetChangeHistory adds the read-only change metadata tool to investigations.
func (m *Module) SetChangeHistory(tool agent.Tool, lookback time.Duration) {
	m.changeHistory, m.changeLookback = &tool, lookback
}

// SetRetention sets how long the process of a finished investigation is kept. Call it before the queue starts.
func (m *Module) SetRetention(d time.Duration) {
	if d > 0 {
		m.retention = d
	}
}

// SetReportRejections sets how many submitted reports an investigation may have sent back before it
// stops with what it has (agent.Limits.MaxFinalRejections; 0 keeps the default). Call it before the queue starts.
func (m *Module) SetReportRejections(n int) { m.limits.MaxFinalRejections = n }

// SetTokenBudget sets the soft budget of the input tokens of an investigation (agent.Limits.MaxInputTokens).
func (m *Module) SetTokenBudget(n int) { m.limits.MaxInputTokens = n }

// minBudgetShare is the share of the budget a run gets at least, however much the earlier attempts of
// its report spent: a retry still has room to conclude.
// Follow-up reports took about 120k–130k input tokens (five turns). With a 500k budget, one fifth
// reached the 80% closing threshold around turn three, leaving little room for a failed call or
// rejection. One third leaves about two more turns and raises the worst-case group cost from
// 1.4 to about 1.67 times the budget.
const minBudgetShare = 3

// remainingBudget is the budget of the next run of report reportID: the investigation budget less
// what its earlier attempts spent (Report.InputTokens), at least 1/minBudgetShare of it.
func (m *Module) remainingBudget(ctx context.Context, reportID int64) int {
	budget := m.limits.MaxInputTokens
	report, err := getReport(ctx, m.pool, reportID)
	if err != nil {
		m.log.Warn("read investigation token usage", "report", reportID, "error", err)
		return budget
	}
	return max(budget-int(report.InputTokens), budget/minBudgetShare)
}

// SetLanguage sets the language reports are written in when no person asked for one.
func (m *Module) SetLanguage(language string) { m.language = language }

// SetActionProposals sets the builder of the action tools of an investigation that may propose
// actions: the proposal tool, and the one that reads what became of them. Call it before the queue
// starts.
func (m *Module) SetActionProposals(build func(reportID, incidentID int64, requestedBy string) []agent.Tool) {
	m.proposals = build
}

// Watch starts an investigation, when the settings allow it, for every new fault group (group.go).
// Call it before the queue starts.
func (m *Module) Watch(incidentService *incidents.Service) {
	m.incidents = incidentService
	incidentService.OnChange(m.onChange)
	incidentService.OnRegroup(m.onChange)
}

const autoLock = 0x70_69_63_75_73_69_6e_76 // "picusinv": serializes automatic investigation admission.

// onChange runs inside the transaction that opened, reopened or regrouped the incident: it only
// writes rows and queues jobs.
func (m *Module) onChange(ctx context.Context, tx pgx.Tx, change incidents.Change) error {
	if change.Kind != incidents.ChangeCreated && change.Kind != incidents.ChangeReopened && change.Kind != incidents.ChangeRegrouped {
		return nil
	}
	return m.onGroupChange(ctx, tx, change)
}

// MarkInterrupted is called once at startup, after the queue started: reports that were being
// investigated when the server last stopped are queued again while they have retries left, as a run
// the server stops is (retry.go), and failed otherwise (nothing runs them any more); then every
// report queued is queued again, at the time its retry is due, since its job may have been dropped
// while it waited for a free slot. A duplicate job does nothing: only one job can claim a report.
func (m *Module) MarkInterrupted(ctx context.Context) error {
	queued, err := queuedReports(ctx, m.pool)
	if err != nil {
		return err
	}
	if err := m.recoverOrphans(ctx); err != nil {
		return err
	}
	for _, q := range queued {
		if q.RetryAt != nil && q.RetryAt.After(time.Now()) {
			err = enqueueAt(ctx, m.queue, q.ID, *q.RetryAt)
		} else {
			err = enqueue(ctx, m.queue, q.ID)
		}
		if err != nil {
			return fmt.Errorf("queue investigation %d: %w", q.ID, err)
		}
	}
	return nil
}

// recoverOrphans handles reports whose investigation no longer has an owner in this process.
func (m *Module) recoverOrphans(ctx context.Context) error {
	type interrupted struct {
		ID    int64
		RunID *int64
	}
	var failed []interrupted
	err := func() error {
		// A claim cannot change the ownership of a report while it is being recovered.
		m.mu.Lock()
		defer m.mu.Unlock()
		rows, err := m.pool.Query(ctx, `SELECT id FROM investigation_reports WHERE status = 'investigating'`)
		if err != nil {
			return fmt.Errorf("list investigating reports: %w", err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return fmt.Errorf("list investigating reports: %w", err)
		}
		ids = slices.DeleteFunc(ids, func(id int64) bool { return m.active[id] })
		if len(ids) == 0 {
			return nil
		}
		return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
			if err := m.requeueInterrupted(ctx, tx, ids); err != nil {
				return err
			}
			rows, err := tx.Query(ctx,
				`UPDATE investigation_reports
				    SET status = 'failed', reason_code = 'interrupted', reason = '服务重启中断，可重新分析', finished_at = now()
				  WHERE status = 'investigating' AND id = ANY($1) RETURNING id, run_id`, ids)
			if err == nil {
				failed, err = pgx.CollectRows(rows, pgx.RowToStructByPos[interrupted])
			}
			if err != nil {
				return fmt.Errorf("fail interrupted investigations: %w", err)
			}
			return nil
		})
	}()
	if err != nil {
		return err
	}
	for _, r := range failed {
		if r.RunID == nil {
			continue
		}
		steps, err := m.runner.Steps(ctx, *r.RunID)
		if err != nil {
			return err
		}
		// What the run left: the last readable draft and the tool calls, as for a run that failed.
		var out outcome
		fromDraft(&out, steps)
		truncated := append(out.truncated, clipFields(&out)...)
		evidence, _ := json.Marshal(orEmpty(out.evidence))
		gaps, _ := json.Marshal(orEmpty(out.gaps))
		systemGaps, _ := json.Marshal(orEmpty(out.systemGaps))
		truncatedFields, _ := json.Marshal(orEmpty(truncated))
		if _, err := m.pool.Exec(ctx, `UPDATE investigation_reports SET evidence = $2, gaps = $3, system_gaps = $4, truncated_fields = $5 WHERE id = $1`,
			r.ID, string(evidence), string(gaps), string(systemGaps), string(truncatedFields)); err != nil {
			return fmt.Errorf("keep evidence of interrupted investigation %d: %w", r.ID, err)
		}
	}
	return nil
}

// start carries out the job of one report: it claims the report and sets its investigation going.
// A job that finds every slot taken leaves its report queued and ends: when a running
// investigation ends it queues the oldest waiting report again.
// Startup database failures are returned to the queue for retry.
func (m *Module) start(ctx context.Context, reportID int64) error {
	ok, err := m.acquire(ctx)
	if err != nil || !ok {
		return err
	}
	report, err := getReport(ctx, m.pool, reportID)
	if err != nil {
		m.release()
		return err
	}
	if report.Trigger == "auto" || report.Trigger == triggerFollowup {
		memberFollowup := report.ReasonParams["why"] == whyUnexplained
		detail, status, err := m.readIncident(ctx, investigator, report.IncidentID)
		if !memberFollowup && err == nil && status < http.StatusInternalServerError && report.Status == StatusQueued {
			if id, ok := report.ReasonParams["group"].(float64); ok && id != 0 && (detail.Group == nil || detail.Group.ID != int64(id)) {
				var group *incidents.Group
				group, err = m.incidents.GroupByID(ctx, int64(id))
				if err == nil && group != nil && group.PrimaryID != 0 && group.PrimaryID != report.IncidentID {
					err = repoint(ctx, m.pool, report, group.PrimaryID)
					if err == nil {
						report, err = getReport(ctx, m.pool, reportID)
					}
					if err == nil {
						detail, status, err = m.readIncident(ctx, investigator, report.IncidentID)
					}
				}
			}
		}
		if err == nil && status >= http.StatusInternalServerError {
			err = fmt.Errorf("read incident %d: HTTP %d", report.IncidentID, status)
		}
		if err != nil {
			m.release()
			return err
		}
		if !memberFollowup && status == http.StatusOK && report.Status == StatusQueued && detail.Group != nil {
			if err := repoint(ctx, m.pool, report, investigationTarget(detail.Group, report.IncidentID)); err != nil {
				m.release()
				return err
			}
		}
		ended := over(detail)
		if status == http.StatusOK && (ended || superseded(ctx, m.pool, report, detail, m.log)) {
			reason, code := "事件已恢复或已关闭，没有调查。需要时可以点「重新分析」", "incident_over"
			var triggerID *int64
			if !ended {
				reason, code = "两个故障组合并了，由同组更早排队的调查覆盖", "merged"
			} else if trigger, ok := report.ReasonParams["flapping_trigger"].(float64); ok && report.ReasonCode == reasonConverging && detail.Group != nil {
				episode, _ := report.ReasonParams["episode_started_at"].(string)
				if gm := member(detail.Group, int64(trigger)); gm != nil && gm.Status == incidents.StatusResolved &&
					gm.EpisodeStartedAt != nil && gm.EpisodeStartedAt.UTC().Format(time.RFC3339Nano) == episode {
					code, reason = "flapping", "这是反复触发又很快自愈的告警，单独出现时不自动调查。需要时可以点「发起调查」"
					triggerID = &gm.ID
				}
			}
			params := "{}"
			if code == "incident_over" && detail.Group != nil && detail.Group.MemberCount > 1 {
				reason = "故障组内的事件已全部恢复或关闭，没有调查。需要时可以点「重新分析」"
				params = `{"variant":"group"}`
			}
			if _, err := m.pool.Exec(ctx,
				`UPDATE investigation_reports SET status = 'skipped', reason_code = $2, reason = $3, finished_at = now(),
				                                 incident_id = COALESCE($4, incident_id), reason_params = reason_params || $5::jsonb
				 WHERE id = $1 AND status = 'queued'`, reportID, code, reason, triggerID, params); err != nil {
				m.release()
				return err
			}
			m.release()
			m.queueNext(ctx)
			return nil
		}
	}
	m.mu.Lock()
	if m.active[reportID] {
		m.mu.Unlock()
		m.release()
		return nil
	}
	incidentID, ok, err := claim(ctx, m.pool, reportID)
	if ok {
		m.active[reportID] = true
	}
	m.mu.Unlock()
	if err != nil || !ok {
		m.release()
		return err
	}
	m.queueNext(ctx)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.investigate(m.ctx, reportID, incidentID)
		m.mu.Lock()
		delete(m.active, reportID)
		m.mu.Unlock()
		m.release()
		if m.ctx.Err() == nil { // not while stopping: what is still queued is queued again at startup
			m.queueNext(m.ctx)
		}
	}()
	return nil
}

func (m *Module) acquire(ctx context.Context) (bool, error) {
	settings, err := loadSettings(ctx, m.pool)
	if err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running >= settings.MaxConcurrent {
		return false, nil
	}
	m.running++
	return true, nil
}

func (m *Module) release() {
	m.mu.Lock()
	m.running--
	m.mu.Unlock()
}

// follow keeps what the model call of a running investigation waits for: a retry sets it, and it
// goes as soon as the model answers (writes, thinks or starts a tool call) or the run ends (end).
func (m *Module) follow(reportID int64, e agent.Event, end bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case end:
		delete(m.retrying, reportID)
	case e.Type == agent.EventRetry && e.Retry != nil:
		m.retrying[reportID] = *e.Retry
	case e.Type == agent.EventText || e.Type == agent.EventThinking || e.Type == agent.EventStepStart || e.Type == agent.EventStepEnd:
		delete(m.retrying, reportID)
	}
}

// steerSession tracks the opening clues and the live clues in delivery order.
type steerSession struct {
	steering *agent.Steering
	snapshot []SteerNote // nil until the opening read completes
	notes    []SteerNote // buffered while snapshot is nil, delivered thereafter
}

// openSteering starts taking clues for the report while its run goes.
func (m *Module) openSteering(reportID int64) *steerSession {
	s := &steerSession{steering: &agent.Steering{}}
	m.mu.Lock()
	m.steering[reportID] = s
	m.mu.Unlock()
	return s
}

// closeSteering stops taking clues for the report and returns those its run never took, as they
// came (who, when, what). The run takes clues in order, so these are the last ones passed.
func (m *Module) closeSteering(reportID int64) []SteerNote {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.steering[reportID]
	delete(m.steering, reportID)
	if s == nil {
		return nil
	}
	untaken := s.steering.Close()
	return slices.Clone(s.notes[len(s.notes)-min(len(untaken), len(s.notes)):])
}

// addSteer hands a stored clue to the opening snapshot or the live queue.
func (m *Module) addSteer(reportID int64, note SteerNote) bool {
	note.At = note.At.UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.steering[reportID]
	if s == nil {
		return false
	}
	if slices.Contains(s.snapshot, note) {
		return true
	}
	if s.snapshot != nil && !s.steering.Add(note.String()) {
		return false
	}
	s.notes = append(s.notes, note)
	return true
}

func (m *Module) openRun(reportID int64) *concurrentRun {
	run := &concurrentRun{}
	m.mu.Lock()
	m.runs[reportID] = run
	m.mu.Unlock()
	return run
}

func (m *Module) closeRun(reportID int64) {
	m.mu.Lock()
	delete(m.runs, reportID)
	m.mu.Unlock()
}

// inject records, for the run of the report, an incident a system note passed to it: it may be
// judged and must be accounted for.
func (m *Module) inject(reportID, incidentID int64) {
	m.mu.Lock()
	run := m.runs[reportID]
	m.mu.Unlock()
	if run != nil {
		run.inject(incidentID)
	}
}

// withRetry adds to a report the retry its run waits for, if any.
func (m *Module) withRetry(r *Report) {
	if r == nil || r.Status != StatusInvestigating {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if retry, ok := m.retrying[r.ID]; ok {
		r.Retry = &retry
	}
}

func (m *Module) queueNext(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
	defer cancel()
	if err := m.recoverOrphans(ctx); err != nil {
		m.log.Error("recover orphaned investigations", "error", err)
	}
	var id int64
	err := m.pool.QueryRow(ctx, `SELECT id FROM investigation_reports
		WHERE status = 'queued' AND (retry_at IS NULL OR retry_at <= now()) ORDER BY id LIMIT 1`).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return
	}
	if err == nil {
		err = enqueue(ctx, m.queue, id)
	}
	if err != nil {
		m.log.Error("queue next investigation", "error", err)
	}
}

// investigate runs one claimed report to its end and records the outcome, whatever happens.
func (m *Module) investigate(ctx context.Context, reportID, incidentID int64) {
	started := time.Now()
	var f finished
	var session *steerSession
	var late []SteerNote
	var pageInputs reportPageInputs
	var pageRule reportPageRule
	var modelFailureParams map[string]any
	defer func() {
		if f.runID == nil {
			f.durationMS = time.Since(started).Milliseconds()
		}
		saveBase := context.WithoutCancel(ctx)
		if cause := retryCause(f.outcome, ctx.Err() != nil); cause != "" {
			saveCtx, cancel := context.WithTimeout(saveBase, saveTimeout)
			used, queued, err := m.requeue(saveCtx, reportID, cause, f.reason, modelFailureParams, f.runID)
			cancel()
			if err != nil {
				m.log.Error("queue investigation again", "report", reportID, "error", err)
			}
			if queued {
				return
			}
			if used > 0 {
				// The failure stands, saying how often it was tried again.
				f.reason += fmt.Sprintf("（已自动重试 %d 次）", used)
				f.reasonParams = withParam(f.reasonParams, "requeued", used)
			}
		}
		save := func(saveCtx context.Context) error {
			return pgx.BeginFunc(saveCtx, m.pool, func(tx pgx.Tx) error {
				// The groups' lock before the report's row, as every change of the groups takes them.
				if m.incidents != nil {
					if err := m.incidents.LockGroupsIn(saveCtx, tx); err != nil {
						return err
					}
				}
				// Hold the report through saveFinished. A prior commit may have succeeded despite an error.
				var stored []SteerNote
				err := tx.QueryRow(saveCtx, `SELECT steer_notes FROM investigation_reports WHERE id = $1 AND status = 'investigating' FOR UPDATE`, reportID).Scan(&stored)
				if errors.Is(err, pgx.ErrNoRows) {
					return nil
				}
				if err != nil {
					return fmt.Errorf("read final clues of investigation %d: %w", reportID, err)
				}
				clues := slices.Clone(late)
				for _, note := range stored {
					note.At = note.At.UTC()
					if session == nil || (!slices.Contains(session.snapshot, note) && !slices.Contains(session.notes, note)) {
						clues = append(clues, note)
					}
				}
				out := f
				if len(clues) > 0 {
					said := make([]string, len(clues))
					for i, n := range clues {
						said[i] = n.String()
					}
					out.systemGaps = append(slices.Clone(f.systemGaps), Gap{Code: "late_clues", Params: map[string]any{"clues": said}})
				}
				if err := saveFinished(saveCtx, tx, reportID, out); err != nil {
					return err
				}
				if err := pgx.BeginFunc(saveCtx, tx, func(tx pgx.Tx) error {
					return m.anchorToPrimary(saveCtx, tx, reportID)
				}); err != nil {
					m.log.Warn("anchor investigation to the group's primary", "report", reportID, "error", err)
				}
				if err := pgx.BeginFunc(saveCtx, tx, func(tx pgx.Tx) error {
					_, err := m.escalateFollowup(saveCtx, tx, reportID)
					return err
				}); err != nil {
					m.log.Warn("escalate unexplained follow-up", "report", reportID, "error", err)
				}
				if m.pages != nil && reportPageStatus(out.status) {
					report, err := getReport(saveCtx, tx, reportID)
					if err != nil {
						return err
					}
					actor := "system"
					if report.RequestedBy != "" {
						actor = report.RequestedBy
					}
					if err := m.publishReportPage(saveCtx, tx, report, pageInputs, "finished", actor, nil, pageRule); err != nil {
						return err
					}
				}
				return m.concluded(saveCtx, tx, reportID)
			})
		}
		var err error
		for attempt := range 3 {
			if attempt > 0 {
				time.Sleep(2 * time.Second)
			}
			saveCtx, cancel := context.WithTimeout(saveBase, saveTimeout)
			err = save(saveCtx)
			if err == nil && f.runID != nil {
				m.lateJoiners(saveCtx, reportID) // members that joined while it ran but were never passed to it (group.go)
			}
			cancel()
			if err == nil {
				return
			}
		}
		m.log.Error("record investigation outcome", "report", reportID, "error", err)
	}()
	failWithParams := func(code, reason string, params map[string]any) {
		f.outcome = outcome{status: StatusFailed, reasonCode: code, reason: reason, reasonParams: params}
	}
	fail := func(code, reason string) {
		failWithParams(code, reason, nil)
	}

	detail, status, err := m.readIncident(ctx, investigator, incidentID)
	if err != nil || status != http.StatusOK {
		if err != nil {
			m.log.Error("read incident for investigation", "incident", incidentID, "error", err)
		}
		if status == http.StatusNotFound {
			failWithParams("incident_unreadable", "事件已不存在，没有调查", map[string]any{"variant": "gone"})
		} else {
			fail("incident_unreadable", "读不到事件详情，没有调查。可以稍后重新分析")
		}
		return
	}
	client, model, err := m.models.Default(ctx, llm.PurposeInvestigation)
	noModel := errors.Is(err, llm.ErrNoModel)
	if err != nil && !noModel {
		m.log.Error("load investigation model", "error", err)
		fail("internal", "服务器内部错误")
		return
	}
	f.modelName = model.Name

	var tools []agent.Tool
	var notes string
	var skillRoute SkillRoute
	var problems []error
	if noModel {
		// The model-free path doesn't need to connect to external tool sources.
		for _, source := range m.toolbox {
			if builtin, ok := source.(agent.Static); ok {
				tools = append(tools, builtin...)
			}
		}
	} else {
		tools, notes, skillRoute, problems = CollectTools(ctx, m.toolbox, detail.Incident)
	}
	settings, err := loadSettings(ctx, m.pool)
	if err != nil {
		m.log.Error("read investigation settings", "report", reportID, "error", err)
		fail("internal", "服务器内部错误")
		return
	}
	if !settings.UseMCP {
		tools = slices.DeleteFunc(tools, func(tool agent.Tool) bool {
			return strings.HasPrefix(tool.Source, "mcp:")
		})
	}
	tools = append(tools, agenttools.TCPInfo(m.api), agenttools.DiskUsage(m.api))
	if m.changeHistory != nil {
		tools = append(tools, *m.changeHistory)
	}
	proposing := !noModel && settings.AllowPropose && m.proposals != nil
	if proposing {
		report, err := getReport(ctx, m.pool, reportID)
		if err != nil {
			m.log.Error("read investigation report for proposals", "report", reportID, "error", err)
			fail("internal", "服务器内部错误")
			return
		}
		tools = append(tools, m.proposals(reportID, incidentID, report.RequestedBy)...)
	}
	for _, p := range problems {
		m.log.Warn("tool source unavailable for investigation", "report", reportID, "error", p)
	}

	// The fault group, and for a follow-up the investigation it follows (group.go); the concurrent
	// alerts, looked up before the model is first asked (related.go).
	groupText, base := m.groupContext(ctx, reportID, detail)
	var corrections []Correction
	if !noModel {
		corrections, err = m.corrections(ctx, incidentID, detail.Group, true)
		if err != nil {
			m.log.Error("read prior investigation corrections", "report", reportID, "error", err)
			fail("internal", "服务器内部错误")
			return
		}
	}
	run := m.openRun(reportID)
	defer m.closeRun(reportID)
	if !m.noConcurrentPrefetch {
		tools = append(tools, m.concurrentAlertsTool(detail.Incident, anchor(detail.Incident, detail.Timeline), run, base))
	}
	defer m.follow(reportID, agent.Event{}, true)
	session = m.openSteering(reportID)
	defer func() {
		late = m.closeSteering(reportID)
	}()
	language := m.language
	current, err := getReport(ctx, m.pool, reportID)
	if err != nil {
		m.log.Error("read claimed investigation", "report", reportID, "error", err)
		fail("internal", "服务器内部错误")
		return
	}
	if agent.KnownLanguage(current.Language) {
		language = current.Language
	}
	openingNotes := current.SteerNotes
	for i := range openingNotes {
		openingNotes[i].At = openingNotes[i].At.UTC()
	}
	// Clues arriving during the read have been buffered. Send only those outside the snapshot.
	m.mu.Lock()
	session.snapshot = orEmpty(openingNotes)
	session.notes = slices.DeleteFunc(session.notes, func(note SteerNote) bool {
		return slices.Contains(session.snapshot, note)
	})
	for _, note := range session.notes {
		session.steering.Add(note.String())
	}
	m.mu.Unlock()
	var recorded bool
	limits := m.limits
	if limits.MaxInputTokens > 0 {
		limits.MaxInputTokens = m.remainingBudget(ctx, reportID)
		if base != nil {
			spent, err := m.roundSpent(ctx, reportID)
			if err != nil {
				m.log.Warn("read investigation round token usage", "report", reportID, "error", err)
			} else {
				limits.MaxInputTokens = max(limits.MaxInputTokens-spent, m.limits.MaxInputTokens/minBudgetShare)
			}
		}
	}
	rule, uniqueRule := m.alertRule(ctx, cmp.Or(detail.Incident.Rule, detail.Incident.Labels["alertname"]))
	if uniqueRule {
		pageRule = reportPageRule{name: rule.Name, expr: rule.Query, labels: rule.Labels}
	}
	var tcpPrefetch []agent.Prefetch
	if (base == nil || noModel) && m.tcpTargets != nil {
		tcpPrefetch = m.transportPrefetch(ctx, detail.Incident, rule.Query, transportFaultStart(detail, time.Duration(rule.Duration*float64(time.Second))))
	}
	setup := Setup{Incident: detail.Incident, Timeline: detail.Timeline, Alerts: detail.Alerts, Context: groupText, Corrections: corrections, DelegateBrief: delegateBrief(detail), Tools: tools, Notes: notes, SkillRoute: &skillRoute, ProposeActions: proposing,
		Language: language, Started: started, RuleWait: time.Duration(rule.Duration * float64(time.Second)), ChangeLookback: m.changeLookback, TCPPrefetch: tcpPrefetch, Location: m.loc, Limits: limits, SiteNotes: m.notesSection(ctx), Concurrent: run, Followup: base}
	var req agent.Request
	if noModel {
		req = algorithmRequest(setup)
	} else {
		req = NewRequest(setup)
	}
	f.promptHash = req.PromptHash
	req.Model, req.ModelName, req.ContextWindow, req.Steering = client, model.Name, model.ContextWindow, session.steering
	req.OnEvent = func(e agent.Event) {
		m.follow(reportID, e, false)
		// The run is linked to its report at its first step, so its steps can be followed
		// while it goes and kept as evidence if the server stops mid-run.
		if recorded || e.Step == nil {
			return
		}
		recorded = true
		linkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
		defer cancel()
		if _, err := m.pool.Exec(linkCtx, `UPDATE investigation_reports SET run_id = $2, model_name = $3, prompt_hash = $4 WHERE id = $1`, reportID, e.Step.RunID, f.modelName, f.promptHash); err != nil {
			m.log.Warn("link investigation run", "report", reportID, "error", err)
		}
	}
	req.History[0].Text += earlierClues(openingNotes, m.loc)
	runCtx := agenttools.WithRCAAlert(agenttools.WithIncident(ctx, incidentID), detail.Incident)
	res, err := m.runner.Run(runCtx, req)
	if err != nil {
		m.log.Error("start investigation run", "report", reportID, "error", err)
		fail("internal", "服务器内部错误")
		return
	}

	algorithmReason := ""
	if noModel {
		algorithmReason = "no_model"
	} else if ctx.Err() == nil && res.Status == agent.StatusFailed && transientModelFailure(res.ErrorReason.Code) && current.ModelRetries >= m.maxRetries {
		if base != nil && m.tcpTargets != nil {
			setup.TCPPrefetch = m.transportPrefetch(ctx, detail.Incident, rule.Query, transportFaultStart(detail, setup.RuleWait))
		}
		fallback := algorithmRequest(setup)
		if evidence, err := m.runner.Run(runCtx, fallback); err == nil && evidence.Status != agent.StatusCancelled && evidence.ErrorReason.Code != "store_failed" {
			priorRunID := res.RunID
			f.priorRunID = &priorRunID
			res = evidence
			f.modelName, f.promptHash = "", fallback.PromptHash
			algorithmReason = "model_unavailable"
		} else {
			m.log.Warn("record algorithm-only evidence", "report", reportID, "error", err, "result", evidence.ErrorReason.Code)
		}
	}

	modelFailureParams = res.ErrorReason.Params
	stepsCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
	steps, err := m.runner.Steps(stepsCtx, res.RunID)
	cancel()
	if err != nil {
		m.log.Error("read investigation steps", "run", res.RunID, "error", err)
		fail("evidence_unreadable", "调查已结束，但读取步骤记录失败，无法核对依据，请重新分析")
	} else {
		var suggestOnly bool
		if algorithmReason != "" && res.Status != agent.StatusCancelled && res.ErrorReason.Code != "store_failed" {
			f.mode = "algorithm_only"
			f.outcome = algorithmOutcome(res, steps, algorithmReason)
		} else {
			f.outcome, res, steps, suggestOnly = settleRun(res, steps, run)
			base.supplement(&f.outcome, res, detail.Group, m.loc)
		}
		if m.pages != nil && reportPageStatus(f.status) {
			pageCtx, done := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
			pageInputs.steps = m.completePageSteps(pageCtx, steps, f.outcome)
			done()
			report := Report{ID: reportID, Evidence: f.evidence, WindowStart: f.windowStart, WindowEnd: f.windowEnd}
			pageInputs.charts, _ = m.reportChartSources(context.WithoutCancel(ctx), report, pageInputs.steps, nil)
			pageInputs.visuals = m.reportPageVisuals(context.WithoutCancel(ctx), report, pageInputs.charts)
		}
		finalForSeen := res.Final
		if suggestOnly {
			finalForSeen = nil
		}
		seen := seenMembers(detail, steps, run, finalForSeen)
		if res.Final != nil {
			saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
			unaccounted, unaccountedOutside, written := m.saveRelated(saveCtx, reportID, res.Final, steps, run, suggestOnly)
			cancel()
			if unaccounted > 0 && !suggestOnly {
				f.systemGaps = append(f.systemGaps, Gap{Code: "group_unaccounted", Params: map[string]any{"count": unaccounted}})
			}
			if unaccountedOutside > 0 {
				f.systemGaps = append(f.systemGaps, Gap{Code: "outside_unaccounted", Params: map[string]any{"count": unaccountedOutside}})
			}
			if len(written) > 0 {
				seen = append(seen, written...)
				slices.Sort(seen)
				seen = slices.Compact(seen)
			}
		}
		f.reasonParams = withParam(f.reasonParams, paramSeen, seen)
		if detail.Group != nil {
			f.reasonParams = withParam(f.reasonParams, paramInvestigationPrimary, detail.Group.PrimaryID)
		}
	}
	if len(problems) > 0 {
		f.systemGaps = append([]Gap{{Code: "tools_missing"}}, f.systemGaps...)
	}
	runID := res.RunID
	f.runID, f.toolCalls, f.durationMS = &runID, res.ToolCalls, res.Duration.Milliseconds()
}

// anchorToPrimary moves a finished group-wide report to the current primary when the run saw it,
// keeping the incident it actually investigated in its reason params. tx holds the groups' lock.
func (m *Module) anchorToPrimary(ctx context.Context, tx pgx.Tx, reportID int64) error {
	if m.incidents == nil {
		return nil
	}
	report, err := getReport(ctx, tx, reportID)
	if err != nil || (report.Trigger != "auto" && report.Trigger != triggerFollowup) || report.ReasonParams["why"] == whyUnexplained {
		return err
	}
	group, err := m.reportGroup(ctx, tx, report)
	if err != nil || group == nil {
		return err
	}
	primary := member(group, group.PrimaryID)
	if primary == nil || group.PrimaryID == report.IncidentID || !looked(report, *primary) {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE investigation_reports SET incident_id = $2,
		reason_params = reason_params || jsonb_build_object('investigated', $3::bigint) WHERE id = $1`,
		reportID, group.PrimaryID, report.IncidentID); err != nil {
		return fmt.Errorf("anchor investigation %d to the group's primary: %w", reportID, err)
	}
	return nil
}

type incidentDetail struct {
	Incident incidents.Incident        `json:"incident"`
	Timeline []incidents.TimelineEntry `json:"timeline"`
	Alerts   []incidents.Alert         `json:"alerts"`
	Group    *incidents.Group          `json:"group"`
}

// readIncident reads an incident through the in-process read-only API, as user.
func (m *Module) readIncident(ctx context.Context, user auth.User, id int64) (incidentDetail, int, error) {
	var detail incidentDetail
	req, err := http.NewRequestWithContext(httpapi.WithUser(ctx, user), http.MethodGet, "/api/v1/incidents/"+strconv.FormatInt(id, 10), nil)
	if err != nil {
		return detail, 0, err
	}
	rec := httptest.NewRecorder()
	m.api.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		return detail, rec.Code, nil
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		return detail, 0, fmt.Errorf("decode incident %d: %w", id, err)
	}
	return detail, http.StatusOK, nil
}

// traceGaps records, whatever the model wrote, each version trace that stopped at a batch's end: an
// investigation has no one to confirm going on. The step's summary says so (the tool that writes it
// reads it back: agenttools.TraceStoppedAtBatch).
func traceGaps(steps []agent.Step) []Gap {
	var gaps []Gap
	for _, step := range steps {
		if step.Name != "trace_versions" {
			continue
		}
		if looked, ok := agenttools.TraceStoppedAtBatch(step.Summary); ok {
			gaps = append(gaps, Gap{Code: "version_trace", Params: map[string]any{"looked": looked}})
		}
	}
	return gaps
}

func traceResumes(steps []agent.Step) []TraceResume {
	resumes := []TraceResume{}
	seen := map[[2]string]bool{}
	for i := len(steps) - 1; i >= 0; i-- {
		step := steps[i]
		if step.Kind != agent.StepTool || step.Status != agent.StepOK || step.Name != "trace_versions" {
			continue
		}
		repo, direction, cursor, expires, looked, planned, ok := agenttools.TraceResume(step.Result)
		key := [2]string{repo, direction}
		if repo == "" || direction == "" || seen[key] {
			continue
		}
		seen[key] = true
		if ok {
			resumes = append(resumes, TraceResume{Repo: repo, Direction: direction, Cursor: cursor, ExpiresAt: expires, Looked: looked, Planned: planned})
		}
	}
	slices.Reverse(resumes)
	return resumes
}
