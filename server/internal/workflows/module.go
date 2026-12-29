package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/actioncatalog"
	"picus/internal/actions"
	"picus/internal/agent"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/llm"
	"picus/internal/notify"
	"picus/internal/pages"
	"picus/internal/skills"
)

// What this module needs of the others. The concrete modules satisfy these.

// Models is the part of llm.Service used by the AI step.
type Models interface {
	Default(ctx context.Context, purpose string) (llm.Client, llm.Model, error)
}

// Runner is the part of agent.Engine used by the AI step.
type Runner interface {
	Run(ctx context.Context, req agent.Request) (agent.Result, error)
}

// Skills is the part of skills.Module the AI step uses. A skill's own tools stay out of workflows;
// attachments are read only through a read-only tool bound to that skill.
type Skills interface {
	ForWorkflow(ctx context.Context, name string, callable func(string) bool) (skills.WorkflowSkill, error)
	WorkflowGaps(ctx context.Context, callable func(string) bool) (map[string][]skills.Gap, error)
}

// Actions is the approval gate: a propose step only files a request and reads how it ended.
type Actions interface {
	Catalog() []actioncatalog.Action
	ProposeFromWorkflow(ctx context.Context, p actions.Proposal, o actions.Origin) (actions.Request, bool, error)
	Request(ctx context.Context, id int64) (actions.Request, error)
}

// Notifier is the part of notify.Service used by the notify step.
type Notifier interface {
	UseWorkflowDeadline(func(context.Context, pgx.Tx, int64, int64) (*time.Time, error))
	Channels(ctx context.Context) ([]notify.ChannelRef, error)
	LockChannelStates(ctx context.Context, tx pgx.Tx, ids []int64) (map[int64]bool, error)
	SendTo(ctx context.Context, tx pgx.Tx, out notify.Outgoing) ([]int64, error)
	Deliveries(ctx context.Context, ids []int64) ([]notify.DeliveryState, error)
	// Abandon stops deliveries in tx and returns the locked outcomes. A run ID
	// also covers manual retries belonging to steps that already finished.
	Abandon(ctx context.Context, tx pgx.Tx, runID int64, ids []int64, reason string) ([]notify.DeliveryState, error)
}

// Incidents is the part of incidents.Service used by triggers.
type Incidents interface {
	Incident(ctx context.Context, id int64) (incidents.Incident, error)
	OnChange(hook incidents.Hook)
}

// Deps is everything New needs besides the pool, the queue and the log.
type Deps struct {
	Tools  []agent.Tool // agenttools.Builtin: what a query step may call, and the AI step's built-in tools
	Skills Skills
	// SiteNotes gives the section of the site notes for the system prompt of an AI step; nil gives none.
	SiteNotes func(context.Context) string
	Models    Models
	Runner    Runner
	Actions   Actions
	// MCPWriteTools builds approval-gated external MCP write tools for a workflow propose step;
	// nil disables MCP write proposals in workflows.
	MCPWriteTools func(ctx context.Context, origin actions.Origin, ask string) ([]agent.Tool, error)
	Withdraw      func(ctx context.Context, tx pgx.Tx, actor, originKind string, originID int64, reason string) error
	// WithdrawOne cancels one pending request of the run (a step that timed out); actions.WithdrawOne.
	WithdrawOne    func(ctx context.Context, tx pgx.Tx, actor, originKind string, originID, requestID int64, reason string) (bool, error)
	Notifier       Notifier
	Incidents      Incidents
	PublicURL      string // for the link in notifications; may be empty
	ReportLanguage string // site default for AI steps
	Pages          *pages.Service
	Timezone       string
}

// Run statuses.
const (
	RunQueued      = "queued"
	RunRunning     = "running"
	RunWaiting     = "waiting"
	RunSucceeded   = "succeeded"
	RunFailed      = "failed"
	RunInterrupted = "interrupted"
	RunSkipped     = "skipped"
	RunCancelled   = "cancelled"
)

// Step statuses.
const (
	StepPending         = "pending"
	StepRunning         = "running"
	StepSucceeded       = "succeeded"
	StepFailed          = "failed"
	StepSkipped         = "skipped"
	StepWaitingApproval = "waiting_approval"
	StepUnknown         = "unknown"
)

// Reason codes of runs and steps (the console translates "workflows.reason.<code>" with reason_params):
//
//	runs:  concurrency_limit, interrupted, cancelled, step_failed {step}, step_unknown {step}
//	steps: upstream (skipped: nothing that leads here ran), branch (skipped: the condition went the
//	       other way), run_ended (skipped: the run ended first), interrupted, timeout,
//	       unresolved_ref {ref}, truncated_ref {ref}, bad_input {field}, tool_error {message}, output_unreadable,
//	       no_model, model_error {code, params} (when known), agent_stopped {reason}, agent_cancelled, skill_unavailable {skill},
//	       no_channel, delivery_failed, delivery_unknown,
//	       proposal_refused {code, param?, reason?}, rejected, expired, cancelled, approval_timeout,
//	       action_failed, action_unknown, internal
//
// tool_error.message is data supplied by the tool. Model errors carry a localizable model failure
// reason when available. Other reason parameters carry codes or identify fields, references and steps.
// AI step output can also include skill_gaps, worded as "workflows.skillGap.<code>" with their params.

// Workflow is a workflow as the console lists it.
type Workflow struct {
	ID          int64      `json:"id"`
	Name        string     `json:"name"`
	PresetKey   string     `json:"preset_key,omitempty"`
	Description string     `json:"description"`
	Enabled     bool       `json:"enabled"`
	EnabledBy   string     `json:"enabled_by"`
	Version     int        `json:"version"`
	Trigger     Trigger    `json:"trigger"` // of the current version
	StepCount   int        `json:"step_count"`
	NextRunAt   *time.Time `json:"next_run_at"`
	LastRun     *RunBrief  `json:"last_run"`
	CreatedBy   string     `json:"created_by"`
	UpdatedBy   string     `json:"updated_by"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	// Set by get only.
	Definition *Definition `json:"definition,omitempty"`
	// enabledByID is whom automatic runs file proposals for.
	enabledByID *int64
}

// RunBrief is the latest run of a workflow.
type RunBrief struct {
	ID        int64     `json:"id"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

// Version is one saved version, without its definition in lists.
type Version struct {
	Version     int         `json:"version"`
	CreatedBy   string      `json:"created_by"`
	CreatedAt   time.Time   `json:"created_at"`
	Definition  *Definition `json:"definition,omitempty"`
	createdByID *int64
}

// Run is one run. Trigger is what started it (see triggerPayload).
type Run struct {
	ID           int64           `json:"id"`
	WorkflowID   int64           `json:"workflow_id"`
	WorkflowName string          `json:"workflow_name"`
	Version      int             `json:"version"`
	TriggerKind  string          `json:"trigger_kind"`
	Trigger      json.RawMessage `json:"trigger"`
	Status       string          `json:"status"`
	ReasonCode   string          `json:"reason_code"`
	ReasonParams map[string]any  `json:"reason_params"`
	TriggeredBy  string          `json:"triggered_by"`
	CreatedAt    time.Time       `json:"created_at"`
	StartedAt    *time.Time      `json:"started_at"`
	FinishedAt   *time.Time      `json:"finished_at"`
	// Set by the run detail only: the definition of its version and its steps in definition order.
	Definition *Definition `json:"definition,omitempty"`
	Steps      []RunStep   `json:"steps,omitempty"`

	onBehalfOf      string
	onBehalfOfID    *int64
	delegationEpoch int64
	author          string
	authorID        *int64
}

// RunStep is the record of one step of a run: what it was given and what it produced.
type RunStep struct {
	StepID          string          `json:"step_id"`
	Type            string          `json:"type"`
	Name            string          `json:"name"`
	Status          string          `json:"status"`
	Input           json.RawMessage `json:"input"`            // null until the step starts; capped like output
	Output          json.RawMessage `json:"output"`           // null until it produces something
	OutputTruncated bool            `json:"output_truncated"` // any output path lost data
	ReasonCode      string          `json:"reason_code"`
	ReasonParams    map[string]any  `json:"reason_params"`
	Attempt         int             `json:"attempt"`
	DurationMS      *int            `json:"duration_ms,omitempty"`
	StartedAt       *time.Time      `json:"started_at"`
	FinishedAt      *time.Time      `json:"finished_at"`

	wait     *waitState
	deadline *time.Time
	cut      [][]string // paths relative to output; an empty path marks the whole output
}

// waitState is what a started step waits for; the tick settles it (engine.go).
type waitState struct {
	Kind       string    `json:"kind"`                 // "sleep", "approval" or "delivery"
	Until      time.Time `json:"until,omitzero"`       // sleep
	RequestID  int64     `json:"request_id,omitempty"` // approval
	Deliveries []int64   `json:"deliveries,omitempty"` // delivery
}

// triggerPayload is workflow_runs.trigger and the "trigger" root of references.
type triggerPayload struct {
	Type     string              `json:"type"`
	Event    string              `json:"event,omitempty"` // incident: created, reopened, resolved
	By       string              `json:"by,omitempty"`    // manual: username
	Inputs   map[string]string   `json:"inputs,omitempty"`
	Incident *incidents.Incident `json:"incident,omitempty"`
}

// A running driver owns its step snapshots, including any external waits. The
// periodic tick asks it to check those waits while other steps are executing.
type runDriver struct {
	cancel context.CancelFunc
	tick   chan struct{}
}

// Module serves /api/v1/workflows and runs the workflows.
type Module struct {
	pool  *pgxpool.Pool
	queue *jobs.Queue
	deps  Deps
	log   *slog.Logger

	// Runs are driven under ctx, outside the job that started them; Stop cancels it and waits.
	ctx        context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup
	slots      chan struct{}        // one token per run being driven, at most maxDriving
	mu         sync.Mutex           // serializes admission with Stop and WaitGroup.Wait
	drivers    map[int64]*runDriver // protected by mu; one driver per claimed run
	nextRepair time.Time            // protected by mu; the first tick checks for lost work
	// Proposals open their own transactions. Do not hold a pool connection while waiting for
	// one; this lock serializes filing with cancellation, deletion and interruption instead.
	proposalMu    sync.RWMutex
	statsLocation *time.Location
}

// SetStatsLocation sets the calendar for dashboard queries before serving.
func (m *Module) SetStatsLocation(loc *time.Location) { m.statsLocation = loc }

// New registers the jobs (advance, tick) and the periodic tick, and hooks incident changes, so it
// must run before the queue starts.
func New(pool *pgxpool.Pool, queue *jobs.Queue, deps Deps, log *slog.Logger) *Module {
	if log == nil {
		log = slog.Default()
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Module{pool: pool, queue: queue, deps: deps, log: log,
		ctx: ctx, cancel: cancel, slots: make(chan struct{}, maxDriving), drivers: map[int64]*runDriver{}}
	jobs.AddWorker[advanceArgs](queue, advanceWorker{m: m})
	jobs.AddWorker[tickArgs](queue, tickWorker{m: m})
	queue.AddPeriodic(tickInterval, tickArgs{})
	if deps.Notifier != nil {
		deps.Notifier.UseWorkflowDeadline(deliveryDeadline)
	}
	if deps.Incidents != nil {
		deps.Incidents.OnChange(m.onIncidentChange)
	}
	return m
}

// Stop ends the runs being driven: each still running is recorded as interrupted (interruptRun).
func (m *Module) Stop(ctx context.Context) {
	m.mu.Lock()
	m.cancel()
	m.mu.Unlock()
	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// cancelDriver is called only after a run cancellation or workflow deletion commits.
func (m *Module) cancelDriver(runID int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if driver := m.drivers[runID]; driver != nil {
		driver.cancel()
	}
}

func (m *Module) callable(name string) bool {
	for _, tool := range m.deps.Tools {
		if tool.Name == name && workflowUser.Can(tool.MinRole) {
			return true
		}
	}
	return false
}

func (m *Module) definitionCatalog() Catalog {
	cat := Catalog{Tools: map[string]bool{}, MCPWriteTools: map[string]bool{}, Channels: map[int64]bool{}}
	for _, tool := range m.queryTools() {
		if workflowUser.Can(tool.MinRole) {
			cat.Tools[tool.Name] = true
		}
	}
	return cat
}

func (m *Module) loadMCPWriteTools(ctx context.Context, cat *Catalog) error {
	if m.deps.MCPWriteTools == nil {
		return nil
	}
	callCtx, cancel := context.WithTimeout(ctx, saveTimeout)
	defer cancel()
	tools, err := m.deps.MCPWriteTools(callCtx, actions.Origin{Kind: actions.OriginWorkflow}, "")
	if err != nil {
		return fmt.Errorf("read workflow mcp write tools: %w", err)
	}
	if cat.MCPWriteTools == nil {
		cat.MCPWriteTools = map[string]bool{}
	}
	for _, tool := range tools {
		cat.MCPWriteTools[tool.Name] = true
	}
	return nil
}

// catalog reads what definitions may refer to right now.
func (m *Module) catalog(ctx context.Context) (Catalog, error) {
	cat := m.definitionCatalog()
	if m.deps.Notifier != nil {
		callCtx, cancel := context.WithTimeout(ctx, saveTimeout)
		defer cancel()
		channels, err := m.deps.Notifier.Channels(callCtx)
		if err != nil {
			return cat, fmt.Errorf("read workflow channels: %w", err)
		}
		for _, channel := range channels {
			cat.Channels[channel.ID] = channel.Enabled
		}
	}
	if err := m.loadMCPWriteTools(ctx, &cat); err != nil {
		return cat, err
	}
	return cat, nil
}

var (
	_ httpapi.Module  = (*Module)(nil)
	_ httpapi.Stopper = (*Module)(nil)
)
