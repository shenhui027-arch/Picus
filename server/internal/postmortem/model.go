// Package postmortem is the review of a resolved incident: a postmortem people write (with a model's
// help), confirm, and save into the knowledge base as a case.
package postmortem

import "time"

// Postmortem statuses.
const (
	StatusDraft     = "draft"
	StatusConfirmed = "confirmed"
)

// The text fields a model may write; Postmortem.AIFields names those still holding its words.
const (
	fieldSummary   = "summary"
	fieldRootCause = "root_cause"
	fieldLessons   = "lessons"
)

// Timeline phases (报告体系重设计 §5.1 阶段条、§7.2): where an entry sits in the incident's life.
// "" is context that belongs to no phase. Only a person may mark PhaseOnset: the platform has no
// reliable fault onset (#495: an investigation's window_start is the window it looked at).
const (
	PhaseOnset    = "onset"    // 异常：最早的异常变化
	PhaseDetect   = "detect"   // 发现：告警触发、事件打开或重新打开
	PhaseDiagnose = "diagnose" // 定位：认领、接手、调查开始与得出结论
	PhaseMitigate = "mitigate" // 处置：审批动作、工作流执行
	PhaseRecover  = "recover"  // 恢复：告警全部恢复、人工标记恢复
	PhaseReview   = "review"   // 复盘：复盘确认
)

// Phases lists the phases in the order the phase bar draws them.
var Phases = []string{PhaseOnset, PhaseDetect, PhaseDiagnose, PhaseMitigate, PhaseRecover, PhaseReview}

type TimelineItem struct {
	At        time.Time `json:"at"`
	Text      string    `json:"text"`
	Actor     string    `json:"actor,omitempty"`
	Truncated bool      `json:"truncated,omitempty"`
	Omitted   int       `json:"omitted,omitempty"`
	// Phase is one of Phases or ""; entries saved before phases existed read as "".
	Phase string `json:"phase,omitempty"`
	// Source is where the entry came from: the incident timeline's kind (alert, system, human, ai);
	// "" for a line a person added in the postmortem.
	Source string `json:"source,omitempty"`
}

// Action item types (§5.1 表 3、§7.2): what an improvement does about the next incident.
const (
	ActionPrevent  = "prevent"  // 预防：消除根因或触发条件
	ActionMitigate = "mitigate" // 缓解：缩小影响、加快恢复
	ActionDetect   = "detect"   // 检测：更早、更准地发现
	ActionProcess  = "process"  // 流程：值守、变更、演练等流程改进
)

// ActionTypes lists the item types in display order.
var ActionTypes = []string{ActionPrevent, ActionMitigate, ActionDetect, ActionProcess}

type ActionItem struct {
	ID              string         `json:"id,omitempty"`
	OwnerKind       string         `json:"owner_kind,omitempty"` // user, team, or empty for free text
	OwnerUserID     int64          `json:"owner_user_id,omitempty"`
	CompletedAt     *time.Time     `json:"completed_at,omitempty"`
	ObservationDays int            `json:"observation_days,omitempty"`
	Effect          string         `json:"effect,omitempty"` // effective, ineffective, inconclusive
	EffectNote      string         `json:"effect_note,omitempty"`
	ReviewedAt      *time.Time     `json:"reviewed_at,omitempty"`
	ReviewedBy      string         `json:"reviewed_by,omitempty"`
	ReviewHistory   []ActionReview `json:"review_history,omitempty"`
	Text            string         `json:"text"`
	Owner           string         `json:"owner"`
	Status          string         `json:"status"` // "open" or "done"
	// Type is one of ActionTypes, or "" for items written before types existed.
	Type string `json:"type,omitempty"`
	// Due is the deadline as a calendar date (YYYY-MM-DD) in the site zone; "" when none was set.
	Due      string `json:"due,omitempty"`
	Evidence string `json:"evidence,omitempty"`
}

// ActionReview records a superseded review and the action as it was reviewed.
type ActionReview struct {
	Effect          string     `json:"effect"`
	EffectNote      string     `json:"effect_note"`
	ReviewedAt      *time.Time `json:"reviewed_at"`
	ReviewedBy      string     `json:"reviewed_by"`
	CompletedAt     *time.Time `json:"completed_at"`
	ObservationDays int        `json:"observation_days"`
	Text            string     `json:"text"`
	Evidence        string     `json:"evidence"`
}

type actionFilter struct {
	UserID        int64
	Status, Owner string
	Service       string
	OwnerKind     string
	OwnerUserID   int64
	ExactOwner    bool
	DateField     string
	DateFrom      string
	DateTo        string
	Today         time.Time
	Offset        int
}

type actionSummary struct {
	Total         int `json:"total"`
	ReviewDue     int `json:"review_due"`
	ReviewOverdue int `json:"review_overdue"`
	Effective     int `json:"effective"`
	Ineffective   int `json:"ineffective"`
	Inconclusive  int `json:"inconclusive"`
	Recurring     int `json:"recurring"`
	Unavailable   int `json:"unavailable"`
}

type recurrence struct {
	EpisodeID     int64      `json:"episode_id"`
	EpisodeNumber int        `json:"episode_number"`
	StartedAt     time.Time  `json:"started_at"`
	EndedAt       *time.Time `json:"ended_at"`
}

type observation struct {
	EndsAt        time.Time    `json:"ends_at"`
	Finished      bool         `json:"finished"`
	ReviewDue     bool         `json:"review_due"`
	ReviewOverdue bool         `json:"review_overdue"`
	Count         int          `json:"count"`
	LatestAt      *time.Time   `json:"latest_at,omitempty"`
	Recurrences   []recurrence `json:"recurrences"`
}

type actionRow struct {
	Observation   *observation `json:"observation,omitempty"`
	IncidentID    int64        `json:"incident_id"`
	PostmortemID  int64        `json:"postmortem_id"`
	EpisodeID     *int64       `json:"episode_id"`
	EpisodeNumber *int         `json:"episode_number"`
	Title         string       `json:"title"`
	Service       string       `json:"service"`
	Item          ActionItem   `json:"item"`
	Overdue       bool         `json:"overdue"`
	DueSoon       bool         `json:"due_soon"`
}

// Durations are the selected episode's timings, with incident-wide context.
type Durations struct {
	EpisodeNumber       int    `json:"episode_number"`
	EpisodeCount        int    `json:"episode_count"`
	IncidentSpanSeconds *int64 `json:"incident_span_seconds"`
	// OnsetAt is the earliest person-marked onset in this episode's pre-alert window.
	OnsetAt *time.Time `json:"onset_at"`
	// DetectedAt is when the episode opened: its first alert.
	DetectedAt time.Time `json:"detected_at"`
	// RecoveredAt is nil without a reliable recovery for this episode.
	RecoveredAt *time.Time `json:"recovered_at"`
	// DurationSeconds runs from DurationFrom (onset, else detected) to RecoveredAt.
	DurationSeconds *int64 `json:"duration_seconds"`
	DurationFrom    string `json:"duration_from"`   // "onset" | "detected"; "" without a duration
	DetectSeconds   *int64 `json:"detect_seconds"`  // onset → detected
	RecoverSeconds  *int64 `json:"recover_seconds"` // detected → recovered
}

// PageRef points at the published incident-postmortem page.
type PageRef struct {
	PageID  int64 `json:"page_id"`
	Version int   `json:"version"`
}

type Postmortem struct {
	ID              int64          `json:"id"`
	IncidentID      int64          `json:"incident_id"`
	EpisodeID       *int64         `json:"episode_id"`
	Status          string         `json:"status"`
	Version         int64          `json:"version"`
	Summary         string         `json:"summary"`
	Services        []string       `json:"services"`
	Timeline        []TimelineItem `json:"timeline"`
	RootCause       string         `json:"root_cause"`
	Lessons         string         `json:"lessons"`
	ActionItems     []ActionItem   `json:"action_items"`
	AIFields        []string       `json:"ai_fields"`
	CreatedByName   string         `json:"created_by_name"`
	CreatedAt       time.Time      `json:"created_at"`
	UpdatedByName   string         `json:"updated_by_name"`
	UpdatedAt       time.Time      `json:"updated_at"`
	ConfirmedByName string         `json:"confirmed_by_name"`
	ConfirmedAt     *time.Time     `json:"confirmed_at"`
}

// Editable is what a person may change; PUT replaces all of it.
type Editable struct {
	Version     int64          `json:"version"`
	Summary     string         `json:"summary"`
	Services    []string       `json:"services"`
	Timeline    []TimelineItem `json:"timeline"`
	RootCause   string         `json:"root_cause"`
	Lessons     string         `json:"lessons"`
	ActionItems []ActionItem   `json:"action_items"`
	AIFields    []string       `json:"ai_fields"`
}

// selection identifies the requested episode or postmortem. Zero means unspecified.
type selection struct {
	EpisodeID    int64
	PostmortemID int64
}

type EpisodeSummary struct {
	EpisodeID     *int64     `json:"episode_id"`
	EpisodeNumber *int       `json:"episode_number"`
	StartedAt     *time.Time `json:"started_at"`
	EndedAt       *time.Time `json:"ended_at"`
	PostmortemID  *int64     `json:"postmortem_id"`
	Status        *string    `json:"status"`
}

// HistoryItem is a confirmed earlier review. The incident or its service matches, not necessarily its cause.
type HistoryItem struct {
	IncidentID    int64        `json:"incident_id"`
	PostmortemID  int64        `json:"postmortem_id"`
	EpisodeID     int64        `json:"episode_id"`
	EpisodeNumber int          `json:"episode_number"`
	SameIncident  bool         `json:"same_incident"`
	Service       string       `json:"service"`
	Title         string       `json:"title"`
	StartedAt     time.Time    `json:"started_at"`
	RootCause     string       `json:"root_cause"`
	ActionItems   []ActionItem `json:"action_items"`
	Case          *CaseRef     `json:"case"`
}

type View struct {
	Observations      map[string]observation `json:"observations,omitempty"`
	History           []HistoryItem          `json:"history"`
	Postmortem        *Postmortem            `json:"postmortem"`
	Eligible          bool                   `json:"eligible"`
	LatestEpisodeID   int64                  `json:"latest_episode_id"`
	SelectedEpisodeID *int64                 `json:"selected_episode_id"`
	Episodes          []EpisodeSummary       `json:"episodes"`
	Impact            Impact                 `json:"impact"`
	Durations         *Durations             `json:"durations"` // nil without a postmortem
	Page              *PageRef               `json:"page"`      // the published postmortem report; nil before its first publication
	Investigation     *Investigation         `json:"investigation"`
	Disposal          Disposal               `json:"disposal"`
	Case              *CaseRef               `json:"case"`
	AI                AIState                `json:"ai"`
}

type Impact struct {
	StartedAt       time.Time  `json:"started_at"`
	EndedAt         *time.Time `json:"ended_at"`
	DurationSeconds *int64     `json:"duration_seconds"`
}

type Investigation struct {
	ReportID  int64  `json:"report_id"`
	Status    string `json:"status"`
	RootCause string `json:"root_cause"`
	NoFault   string `json:"no_fault"`
	Object    string `json:"object"`
	ModelName string `json:"model_name"`
}

type Disposal struct {
	Actions      []DisposalAction `json:"actions"`
	WorkflowRuns []DisposalRun    `json:"workflow_runs"`
}

type DisposalAction struct {
	ID              int64      `json:"id"`
	Action          string     `json:"action"`
	Title           string     `json:"title"`
	DeviceName      string     `json:"device_name"`
	Status          string     `json:"status"`
	Source          string     `json:"source"`
	RequestedByName string     `json:"requested_by_name"`
	DecidedByName   string     `json:"decided_by_name"`
	CreatedAt       time.Time  `json:"created_at"`
	FinishedAt      *time.Time `json:"finished_at"`
}

type DisposalRun struct {
	ID           int64      `json:"id"`
	WorkflowID   int64      `json:"workflow_id"`
	WorkflowName string     `json:"workflow_name"`
	Status       string     `json:"status"`
	TriggerKind  string     `json:"trigger_kind"`
	TriggeredBy  string     `json:"triggered_by"`
	CreatedAt    time.Time  `json:"created_at"`
	FinishedAt   *time.Time `json:"finished_at"`
}

type CaseRef struct {
	DocumentID int64     `json:"document_id"`
	Title      string    `json:"title"`
	SavedAt    time.Time `json:"saved_at"`
	Stale      bool      `json:"stale"` // the postmortem changed after the case was saved
}

type AIState struct {
	ModelConfigured bool `json:"model_configured"`
}
