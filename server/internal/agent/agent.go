// Package agent runs the tool-calling loop: it gives a model a fixed set of read-only tools,
// carries out the calls it asks for, and records every step so a run can be replayed. A
// coordinator may hand sub-tasks to specialists (SRE, network, database), which are the same loop
// with their own instructions and a subset of the tools.
//
// What the loop guarantees, whatever the model or the output of a tool says:
//   - the tools of a run are fixed when it starts; nothing a tool returns adds a tool or a permission;
//   - the tools of a run are those the role of the user allows, filtered once when the run starts;
//   - the arguments of every call are checked against the schema of what it calls before anything
//     is carried out, and the calls of a turn cut off at the output limit are not carried out;
//   - the total time of a run (its specialists included) is capped, as are each tool call and the
//     size of each tool result; a result cut short says so to the model;
//   - a model turn that fails for a passing reason is sent again, a few times, within that time.
//
// A run ends when the model stops calling tools, when its final tool passes its check,
// or when it reaches a limit.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"picus/internal/auth"
	"picus/internal/llm"
)

type runIDKey struct{}

// WithRunID marks ctx as that of a tool call in run id.
func WithRunID(ctx context.Context, id int64) context.Context {
	return context.WithValue(ctx, runIDKey{}, id)
}

// RunID returns the id of the run a tool is being called in; ok is false outside a run.
func RunID(ctx context.Context) (id int64, ok bool) {
	id, ok = ctx.Value(runIDKey{}).(int64)
	return id, ok
}

// Tool is something the model may call. Every tool in this milestone only reads.
type Tool struct {
	Name        string          // [a-zA-Z0-9_-], at most 64 characters, unique within a run
	Description string          // for the model: what it returns and when to use it
	Schema      json.RawMessage // JSON Schema of the arguments (an object)
	MinRole     string          // lowest role that may call it: "viewer", "operator" or "admin"
	// Source says where the tool comes from, for display: "builtin", "skill", or "mcp:<server name>".
	Source string
	// Capability names what the tool reads, for a caller that lets a person switch a whole kind of
	// reading off: CapabilityKnowledge for everything that reads the knowledge base, its code
	// repositories and their history included. "" for the rest.
	Capability string
	// Brief is the declaration of the tool: one sentence of at most 120 characters telling the
	// model when to use it and what it returns, enough to tell it from its neighbours and load it
	// by name. No parameters or usage details; those are in Description.
	Brief string
	// Category groups the tool for search_tools and the loadable list: what it reads (metrics,
	// logs, traces, topology, database, kubernetes, code, knowledge) or an MCP server's name.
	Category string
	// Tags are extra search words (synonyms, English and Chinese names) for search_tools.
	Tags []string
	// Resident lists the roles (RoleAssistant, RoleInvestigation) whose runs get the tool in full
	// on every turn. A run playing either role without being listed here sees only the Brief and
	// loads the tool with load_tools when it needs it; a run playing no role gets every tool in full.
	Resident []string
	// ReadOnly says a call only reads and may run alongside other calls. Mark dependencies on
	// state from other calls of the same turn with TurnState. The calls of a turn that are all
	// read-only run together (at most Engine.SetToolConcurrency at once); a single other call
	// makes the whole turn run one by one, in order. Unset, the safe default, means one by one.
	ReadOnly bool
	// TurnState is how a call relates to what the run keeps for its later calls and no check of the
	// engine sees: TurnStateSets for a call that sets it (load_skill marks a skill loaded for the run),
	// TurnStateNeeds for one that reads it (run_skill_tool needs its skill loaded). For the engine
	// only; the model never sees it. In a turn whose calls run at the same time, the calls that need
	// it start once every call that sets it has finished, whatever their order in the turn; the other
	// calls do not wait. "" is a call that neither sets nor needs any of it.
	TurnState TurnState
	// FilesApproval says a call only files a request that waits on a person's approval (an action, an
	// external write): its step records whether one was filed (Step.Approval), so people see it.
	FilesApproval bool
	// Digest, when set, boils a successful result down to what the model is given first, from its
	// content alone: a shorter content (statistics, the onset and end of a change, a few key points,
	// a count per kind), or a conclusion when the result is empty or shows nothing wrong, as
	// ToolResult.Conclusion would be. The whole content stays with the step for people and pages back
	// with read_result. ok false gives the content as it is. It is not asked for a result the tool
	// concluded itself. Reading the content only, it boils a replayed result down as a live one.
	Digest func(content string) (short, conclusion string, ok bool)
	// Run carries out one call. args is valid JSON. An error is shown to the model as a failed
	// call; return a *UserError for failures the model should read and react to (bad query, data
	// source down, nothing found) and any other error for the unexpected.
	Run func(ctx context.Context, user auth.User, args json.RawMessage) (ToolResult, error)
	// RunWithSteps replaces Run for a checked call that depends on earlier steps. It runs
	// serially and validates the raw arguments itself, including malformed submissions.
	RunWithSteps func(ctx context.Context, user auth.User, args json.RawMessage, steps []Step) (ToolResult, error)
	// Preview is the console display tool's pure projection of completed,
	// checked content. It cannot run a tool, create a step or consume a slot.
	Preview func(prefix string, steps []Step) json.RawMessage
}

// TurnState is Tool.TurnState.
type TurnState string

const (
	TurnStateSets  TurnState = "sets"
	TurnStateNeeds TurnState = "needs"
)

// CapabilityKnowledge marks the tools that read the knowledge base.
const CapabilityKnowledge = "knowledge"

// Roles a run plays, for Tool.Resident.
const (
	RoleAssistant     = "assistant"     // the conversation in the console
	RoleInvestigation = "investigation" // the automatic investigation of an incident
)

// ResidentFor reports whether a run playing role gets the tool in full on every turn.
func (t Tool) ResidentFor(role string) bool { return slices.Contains(t.Resident, role) }

// Span is the time a call's result covers, as the tool resolved it: the window a range query read,
// or, with Start equal to End, the one instant an instant query was evaluated at.
type Span struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// Instant reports whether the span is one point in time.
func (s Span) Instant() bool { return s.Start.Equal(s.End) }

// Target is one object a call observed, as the labels that name it and its scope
// ({"service":"api","namespace":"shop"}): read from what the data source returned for it (a
// series, a log stream, a trace's service) or, when what came back carries no such labels, from a
// positive selector that confined the call to it. A filter that leaves an object out, an echo of
// the arguments, a page note or a name inside a log line is none.
type Target struct {
	Labels map[string]string `json:"labels"`
}

// ToolResult is what a call produced.
type ToolResult struct {
	// Presentation is read-only evidence for the console, never tool output for the model.
	Presentation json.RawMessage
	Rejected     bool // Content is structured feedback for a rejected checked call.
	// RejectedResult overrides the recorded result of a rejected call with a diagnostic-only payload.
	RejectedResult string
	TextOnly       bool   // Finish the current reply with a tool-free model turn.
	FallbackText   string // Evidence summary to use if that turn produces no answer.
	Content        string // what the model reads: text or JSON; the detail when Conclusion is set
	Summary        string // one short line for people, e.g. "42 台主机，41 台在线"
	// Conclusion, when set, is all the model is given of the call: one sentence, decided by the tool
	// in code, saying that the query found nothing wrong (or found no data) and over what it looked:
	// what, which source, the time window, how many series, lines or traces. Content is then the
	// detail: kept with the step for people and for read_result, never sent to the model unasked.
	// A tool leaves it empty whenever it found something worth reading, or cannot tell.
	Conclusion string
	// ArchiveOnly keeps the detail of a conclusion out of read_result as well.
	ArchiveOnly bool
	// Observation is what the call observed of its target, for the checks of a report:
	// "" when it observed it (or the tool does not say); a code otherwise. A complete negative
	// result with data from the right scope leaves this empty. A query that returns no data is
	// ObservationNoData.
	Observation string
	// Span is the time the result covers; nil when the tool does not say, which a report reads as unknown.
	Span *Span
	// Targets is nil when the tool cannot tell what it observed, which a report reads as unknown.
	Targets []Target
	// EndRun ends the run after this call, as completed with the text so far: the tool handed the
	// turn back to the person (ask_user). Only the coordinator ends this way; calls the model asked
	// for in the same turn after this one are not carried out.
	EndRun bool
}

// ObservationAmbiguousScope means the call succeeded, but the target's name stands for services in
// several scopes, so its result bounds what was covered and observes nothing of the target.
const ObservationAmbiguousScope = "ambiguous_scope"

// ObservationNoData means the call came back empty: nothing was seen, which is not the same as
// seeing that nothing is wrong.
const ObservationNoData = "no_data"

// ObservationNotFound means a lookup by name found no record of the object in the platform.
// The object's absence is an observation, but does not show that the object is healthy.
const ObservationNotFound = "not_found"

// ObservationPartialScan means the call read only part of what it was asked and found nothing in
// what it read; the rest is unknown.
const ObservationPartialScan = "partial_scan"

// UserError is a tool failure with a message fit to show to the model and to people.
type UserError struct{ Message string }

func (e *UserError) Error() string { return e.Message }

// Limits bound one run, sub-tasks included. A zero field takes the default. MaxDuration and
// MaxFinalRejections stop a run. A single model call is bounded by its client (llm), and one that
// runs out is sent again like any passing failure.
type Limits struct {
	MaxDuration    time.Duration // wall-clock time of the whole run, the specialists' work included
	MaxResultBytes int           // size of one tool result as given to the model
	ToolTimeout    time.Duration // one tool call
	// MaxTurns includes every model attempt, including retries, specialists and the closing turn.
	// Zero defaults to no cap outside investigations.
	MaxTurns int
	// MaxTurnsPerSteer allows this many more evidence turns after a system note, then a closing turn.
	// A subsequent system note resets this allowance within MaxTurns.
	MaxTurnsPerSteer int
	// MaxFinalRejections is how many calls of the FinalTool may be sent back (by its schema or Check)
	// before the run ends as StopFinalRejected. A call sent back with the same arguments as the call
	// of the final tool before it, also sent back, ends the run at once: the model is not correcting itself.
	MaxFinalRejections int
	// MaxInputTokens is a soft budget of the input of the whole run, cached input included, the turns
	// of the specialists and every model retry counted. Missing input counts use the request estimate.
	// Past closeAtPercent the coordinator is told to conclude with the evidence it has and the gaps,
	// and other calls are no longer carried out (closing.go). A run with a FinalTool still without an
	// answer once all of it is spent ends as StopBudget. 0: no budget.
	MaxInputTokens int
}

// Run kinds.
const (
	KindChat          = "chat"
	KindInvestigation = "investigation"
	KindWorkflow      = "workflow"
)

// FinalTool makes a run end with a structured answer instead of free text: the model is told to
// finish by calling it, and the run ends when a call passes Check, with the arguments in
// Result.Final. A call that does not pass is answered with why, and the run goes on, within
// Limits.MaxFinalRejections and the time of the run.
type FinalTool struct {
	Name        string
	Description string
	Schema      json.RawMessage
	// Check validates the arguments (already checked against Schema) against the steps of the run
	// so far, so cited evidence can be matched to real calls. A non-nil error goes back to the model
	// as a failed call.
	Check func(args json.RawMessage, steps []Step) error
}

// Prefetch is a tool call the system itself makes when a run starts, before the model is asked
// anything: the result is recorded as an ordinary tool step with its own reference number and is
// put into the first message, so the model starts with evidence instead of spending turns on it.
type Prefetch struct {
	Name       string          // a tool of the run
	Arguments  json.RawMessage // a JSON object
	Tool       *Tool           // optional implementation available only for this prefetch
	KeepFields []string        // result fields to show first when the opening is over budget
}

// Request is one run.
type Request struct {
	Kind      string
	User      auth.User // who the run acts for; tools are filtered and checked against this role
	Model     llm.Client
	ModelID   int64
	ModelName string
	// PromptHash identifies the static instructions and tool definitions of an investigation.
	PromptHash string
	// Instructions is added to the system prompt of the coordinator: the task framing (an
	// incident to investigate, the list of skills, ...). It comes from the server, never from
	// tool output.
	Instructions string
	// History is the conversation so far, ending with the new user message.
	History []llm.Message
	Tools   []Tool
	// Role is what the run plays (RoleAssistant, RoleInvestigation), which decides the tools the
	// coordinator gets in full from the start (Tool.Resident); the others it loads by name. ""
	// gives the coordinator every tool in full. Specialists always get their tools in full.
	Role string
	// Resident, when not nil, names the tools of the run the coordinator gets in full from the start
	// in place of those Role makes resident; the others it loads by name. Investigations use the
	// same resident set across alerts so runs with the same available tools send the same
	// tools and a service's prompt cache serves them: unlike Role, it holds for a model whose service
	// caches the prefix (llm.StableTools), as loading one tool now and then costs less than sending
	// every tool on every turn. A model that checks its prefix (llm.FixedPrefix) still gets every tool.
	Resident []string
	// Loaded names tools loaded earlier in the same conversation (LoadedTools): they are in full
	// from the first turn. Names that are not loadable in this run are ignored.
	Loaded []string
	Final  *FinalTool
	Limits Limits
	// EvidenceHint may suggest one more check to the investigation coordinator after a
	// tool turn (nil submission) or before accepting a checked submission. Only a
	// nonempty hint consumes the run's one reminder. It never extends the budget.
	EvidenceHint func(steps []Step, submission json.RawMessage) string
	// Prefetch is carried out in order before the first model turn. Empty leaves the run as it was.
	Prefetch []Prefetch
	// PrefetchOnly records the opening evidence without asking a model.
	PrefetchOnly bool
	// RoutedSkills is the list of skill names shared with specialists. SkillRouteNote records
	// the selection in the run's steps before prefetch starts.
	RoutedSkills   []string
	SkillRouteNote string
	// AnswerLanguage is the per-investigation language instruction, also sent to specialists.
	AnswerLanguage string
	// Reasoning is the thinking effort asked of the model on every turn (llm.Request.Reasoning).
	Reasoning string
	// ContextWindow is the context size of the model in tokens; 0 when not known. Older tool results
	// are compressed as a request comes close to it.
	ContextWindow int
	// OnEvent, when not nil, receives progress as it happens. It is called from the goroutine
	// running the loop and must not block for long.
	OnEvent func(Event)
	// OnStart, when not nil, is called once after the run record exists and before the model is
	// first called, so the caller can link the run to what it belongs to while it is still going.
	OnStart func(runID int64)
	// Steering, when not nil, takes what a person adds while the run is going; the coordinator is
	// given it after the calls of a turn, before it is asked again. The caller closes it when Run returns.
	Steering *Steering
	// DelegateBrief, when set, is added to every task the coordinator delegates to a specialist: shared
	// background (an investigation's fault group) the specialist would otherwise not have.
	DelegateBrief string
	// NoDelegation keeps a bounded request with its coordinator.
	NoDelegation bool
}

// How a run ended.
const (
	StatusRunning   = "running"
	StatusCompleted = "completed" // the model finished (or called the final tool)
	StatusLimit     = "limit"     // it stopped short of a normal end; StopReason says why
	StatusFailed    = "failed"    // the model could not be reached or answered with an error
	StatusCancelled = "cancelled" // the caller cancelled
)

// Why a run stopped short of a normal end.
const (
	StopMaxDuration   = "max_duration"
	StopMaxTokens     = "max_tokens"      // the answer of the model (text, no calls) was cut off at its output limit
	StopModelError    = "model_error"     // the model call failed
	StopNoFinalAnswer = "no_final_answer" // a FinalTool was required and the model answered in text instead
	StopInterrupted   = "interrupted"     // the server stopped while the run was going
	StopUserCancelled = "user_cancelled"
	StopFinalRejected = "final_rejected" // calls of the FinalTool were sent back Limits.MaxFinalRejections times, or twice in a row with the same arguments
	StopBudget        = "token_budget"   // the run used up Limits.MaxInputTokens without a final answer
	StopMaxTurns      = "max_turns"      // the run used its last turn without a final answer
)

// ErrUserCancelled marks the explicit stop action as the cause of a run's cancellation.
var ErrUserCancelled = errors.New(StopUserCancelled)

// Result is the outcome of a run. Whatever the status, the steps taken so far are stored.
type Result struct {
	RunID       int64
	Status      string
	StopReason  string          // one of the Stop… constants, or "" for a normal end
	Text        string          // the last text of the model
	Final       json.RawMessage // the arguments of the final tool, when it was called and passed Check
	Error       string          // for people, when Status is failed
	ErrorReason llm.Reason      // the code of Error, when the platform knows one
	Steps       int             // model attempts, including retries and specialists
	ToolCalls   int             // calls of the coordinator and its specialists, refused ones and delegation included; not the final tool
	Duration    time.Duration
	Usage       llm.Usage
	// UsageCoverage keeps budget estimates separate from the reported Usage.
	UsageCoverage llm.UsageCounts
	// ExhaustedInputBudget is the input limit that stopped the run. Other
	// StopBudget causes, such as context exhaustion, leave it zero.
	ExhaustedInputBudget int `json:"-"`
	// ContextTokens is the input of the last model turn of the coordinator: the current size of the
	// context. ContextParts is what that request was made of. Both are zero when the provider does
	// not report usage.
	ContextTokens int
	ContextParts  ContextParts
	// Reasoning is the thinking of the coordinator turn that Text comes from, as the service returned
	// it (nil when there was none, or Text is what a failed turn streamed): what goes back with the reply.
	Reasoning *llm.Reasoning

	cacheReadComplete bool
}

// ContextParts is the size in bytes of each part of a model request. The parts do not overlap: they
// add up to the whole request. Prefetch is what the system looked up itself before the first turn
// (Request.Prefetch): it opens the run in the first user message, and so goes with every turn.
type ContextParts struct {
	System      int `json:"system"`       // the system prompt, the list of skills included
	Tools       int `json:"tools"`        // the tool definitions
	Prefetch    int `json:"prefetch"`     // the results of Request.Prefetch
	History     int `json:"history"`      // the rest of the messages: questions, answers, call arguments
	ToolResults int `json:"tool_results"` // the replies to tool calls
	Thinking    int `json:"thinking"`     // the thinking of earlier turns the history carries
}

func (p ContextParts) total() int {
	return p.System + p.Tools + p.Prefetch + p.History + p.ToolResults + p.Thinking
}

// Usage is the token use of a set of runs: the totals, and the context of the latest finished one.
type Usage struct {
	InputTokens   int
	OutputTokens  int
	ContextTokens int
	ContextParts  ContextParts
}

// Step kinds.
const (
	StepModel    = "model"    // one model turn; Text is what it said
	StepTool     = "tool"     // one tool call
	StepDelegate = "delegate" // a sub-task handed to a specialist; its own steps have ParentStepID set
)

// DisplayToolName identifies the console tool whose successful step is itself
// the deliverable. Publishing it requires a stored record for replay and selection.
const DisplayToolName = "show_ui"

// SkillRouteStepSummary identifies the opening system note that records skill routing.
const SkillRouteStepSummary = "技能路由"

// Step.Approval values.
const (
	ApprovalAwaiting = "awaiting"
	ApprovalNotFiled = "not_filed"
)

// Step statuses.
const (
	StepRunning = "running"
	StepOK      = "ok"
	StepError   = "error"  // the call failed; Error says why
	StepDenied  = "denied" // the tool is not in the run (which only holds what the role of the user allows)
)

// Step is one recorded step of a run, in the order they happened.
type Step struct {
	Presentation json.RawMessage `json:"-"` // only the owning surface may expose this evidence
	ID           int64           `json:"id"`
	RunID        int64           `json:"run_id"`
	Seq          int             `json:"seq"`
	ParentStepID *int64          `json:"parent_step_id"` // the delegate step this one ran under
	Kind         string          `json:"kind"`
	Name         string          `json:"name"`      // tool name, or the display name of the specialist
	Arguments    json.RawMessage `json:"arguments"` // tool or delegate arguments; null for model steps
	Text         string          `json:"text"`      // model steps: the text of that turn
	Summary      string          `json:"summary"`   // one line for people
	Result       string          `json:"result"`    // what the model was given (already cut to the limit)
	// FullResult is the whole result when the model was given only its head; loaded by Engine.Step
	// only, empty in lists.
	FullResult string `json:"full_result,omitempty"`
	Truncated  bool   `json:"truncated"`
	// Concluded is set when the model was given only the conclusion of the tool (ToolResult.Conclusion):
	// Result holds that sentence and FullResult the detail.
	Concluded bool `json:"concluded"`
	// Approval is set on a call of a tool that files approval requests (Tool.FilesApproval):
	// ApprovalAwaiting when the request was filed (or one was already waiting), ApprovalNotFiled when
	// the call failed. "" for every other step.
	Approval  string `json:"approval"`
	Status    string `json:"status"`
	Error     string `json:"error"`
	ErrorCode string `json:"error_code,omitempty"`
	// Ref is the handle ("E1", "E2", ...) of every tool call that was carried out, successful or
	// failed (Status says which), unique within the run. The model cites evidence by it, so every
	// cited fact, and every reported failure, maps back to a real call.
	Ref string `json:"ref"`
	// Origin is the ref of the call whose result this step stands for when the step was not carried
	// out but answered from that earlier call (reuse, closing.go): the same observation, not a new one.
	// "" for every step that was carried out.
	Origin string `json:"origin,omitempty"`
	// Observation comes from ToolResult.Observation on successful tool steps. Reused steps leave
	// it empty; reports follow Origin to read it from the original step.
	Observation string `json:"observation,omitempty"`
	// Span comes from ToolResult.Span on successful tool steps. Reused steps leave it nil;
	// reports follow Origin to read it from the original step.
	Span *Span `json:"span,omitempty"`
	// Targets comes from ToolResult.Targets on successful tool steps. Reused steps leave it nil;
	// reports follow Origin to read it from the original step.
	Targets    []Target  `json:"targets,omitempty"`
	StartedAt  time.Time `json:"started_at"`
	DurationMS int64     `json:"duration_ms"`
	// Usage is set on model steps: how the turn ended and what it cost.
	Usage *StepUsage `json:"usage,omitempty"`
	// Retries is how many times a model step was sent again after a passing failure or an empty
	// answer; 0 for every other step.
	Retries int `json:"retries"`
	// Redacted is how many credentials were masked in what the tool returned, before the model read
	// it and before it was stored (package redact).
	Redacted int `json:"redacted,omitempty"`
	// Thought only reports whether a model step has stored thinking. Its text is fetched on demand.
	Thought bool `json:"thought,omitempty"`
	// Reasoning is the thinking of a model step as stored (nil when there was none or it was too
	// large to keep); loaded by Engine.Step only. It never leaves the server: no JSON, no logs.
	Reasoning *llm.Reasoning `json:"-"`
}

// Event types.
const (
	EventText      = "text"       // Delta holds a piece of the text of the model
	EventThinking  = "thinking"   // Delta holds a piece of the model's thinking, not part of the answer
	EventStepStart = "step_start" // Step holds a tool or delegate step that began
	EventStepEnd   = "step_end"   // Step holds the same step, finished
	EventUIPreview = "ui_preview" // temporary, read-only content scoped to this model attempt
	EventNotice    = "notice"     // Message says a limit was hit, or that older results were compressed
	// EventRetry: a model call failed for a passing reason and is sent again after a wait. What it
	// had streamed (text and thinking) is void: Discard says whether there was text to take back.
	EventRetry = "retry"
)

// Event is progress reported while a run is going.
type Event struct {
	Preview json.RawMessage `json:"preview,omitempty"`
	Type    string          `json:"type"`
	Delta   string          `json:"delta,omitempty"`
	Step    *Step           `json:"step,omitempty"`
	Message string          `json:"message,omitempty"`
	// ParentStepID is set on text produced by a specialist, so a viewer can keep it apart from
	// the answer of the coordinator.
	ParentStepID *int64 `json:"parent_step_id,omitempty"`
	// Retry is set on EventRetry.
	Retry *Retry `json:"retry,omitempty"`
}

// Retry describes a model call about to be sent again.
type Retry struct {
	Attempt int   `json:"attempt"` // 1 for the first retry
	Max     int   `json:"max"`     // retries allowed for one turn
	WaitMS  int64 `json:"wait_ms"` // before the call is sent again
	Discard bool  `json:"discard"` // the failed call had streamed text, now void
	Empty   bool  `json:"empty"`   // the call came back with neither text nor a tool call, rather than failing

	// Kind identifies which part of the context was shortened before retrying.
	Kind string `json:"kind,omitempty"`
}
