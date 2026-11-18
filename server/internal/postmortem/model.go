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

type TimelineItem struct {
	At        time.Time `json:"at"`
	Text      string    `json:"text"`
	Actor     string    `json:"actor,omitempty"`
	Truncated bool      `json:"truncated,omitempty"`
	Omitted   int       `json:"omitted,omitempty"`
}

type ActionItem struct {
	Text   string `json:"text"`
	Owner  string `json:"owner"`
	Status string `json:"status"` // "open" or "done"
}

type Postmortem struct {
	ID              int64          `json:"id"`
	IncidentID      int64          `json:"incident_id"`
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

type View struct {
	Postmortem    *Postmortem    `json:"postmortem"`
	Eligible      bool           `json:"eligible"`
	Impact        Impact         `json:"impact"`
	Investigation *Investigation `json:"investigation"`
	Disposal      Disposal       `json:"disposal"`
	Case          *CaseRef       `json:"case"`
	AI            AIState        `json:"ai"`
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
