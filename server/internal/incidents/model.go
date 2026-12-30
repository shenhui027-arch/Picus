// Package incidents turns alerts into incidents: alerts that share a group key are merged into
// one incident, which people acknowledge, resolve and close, and whose timeline records every step.
package incidents

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// The four states of an incident. An incident leaves "closed" never: an alert that fires for
// the same group key afterwards opens a new incident.
const (
	StatusFiring       = "firing"       // 进行中：告警在触发，还没有人认领
	StatusAcknowledged = "acknowledged" // 已认领
	StatusResolved     = "resolved"     // 已恢复：告警全部恢复，或有人标记恢复；再次触发会重开
	StatusClosed       = "closed"       // 已关闭
)

// AlertCycle is one alert's card: from its first trigger until it stays recovered for the stability window.
type AlertCycle struct {
	ID                       int64      `json:"id"`
	Status                   string     `json:"status"` // firing, resolving, resolved
	TriggerCount             int        `json:"trigger_count"`
	OpenedAt                 time.Time  `json:"opened_at"`
	LastTriggeredAt          time.Time  `json:"last_triggered_at"`
	ResolveAfter             *time.Time `json:"resolve_after"`
	ResolvedAt               *time.Time `json:"resolved_at"`
	ManualResolveWhileFiring bool       `json:"manual_resolve_while_firing,omitempty"`
}

// RelatedFault is the fault group an alert belongs to, when that group has an analysis.
type RelatedFault struct {
	GroupID          int64  `json:"group_id"`
	Title            string `json:"title"`
	ReportID         int64  `json:"report_id"`
	ReportIncidentID int64  `json:"report_incident_id"`
}

// Incident is one merged problem. Severity is "P1" (most severe) to "P4".
type Incident struct {
	ID       int64  `json:"id"`
	GroupKey string `json:"group_key"` // 归并键
	Title    string `json:"title"`
	TitleTranslation
	Description  string            `json:"description"`
	Severity     string            `json:"severity"`
	Status       string            `json:"status"`
	Service      string            `json:"service"`       // from the "service" label, else "job"; may be empty
	Assignee     string            `json:"assignee"`      // username; empty while nobody owns it
	AssigneeName string            `json:"assignee_name"` // display name at the time of acknowledging
	Labels       map[string]string `json:"labels"`
	Rule         string            `json:"rule"`        // the alert rule it is about; empty when it merges the old way
	ObjectKind   string            `json:"object_kind"` // what it is about (identity.go); empty when not known
	Object       string            `json:"object"`
	GroupID      int64             `json:"group_id"`     // its fault group; 0 only while it is being created
	AlertCount   int               `json:"alert_count"`  // how many times an alert fired into this incident
	FiringCount  int               `json:"firing_count"` // alerts firing right now
	Suppressed   bool              `json:"suppressed"`
	SilencedBy   []string          `json:"silenced_by,omitempty"`
	StartedAt    time.Time         `json:"started_at"`
	LastSeenAt   time.Time         `json:"last_seen_at"` // last time Alertmanager reported it firing
	ResolvedAt   *time.Time        `json:"resolved_at"`
	ClosedAt     *time.Time        `json:"closed_at"`
	Activity     *AlertCycle       `json:"activity,omitempty"`
	RelatedFault *RelatedFault     `json:"related_fault,omitempty"`
	RunbookURL   string            `json:"runbook_url,omitempty"` // only CardIncident and the notify hook fill it, from the highest-priority alert with a safe runbook
}

// TitleTranslation holds the message identifier and interpolation data for a system title.
type TitleTranslation struct {
	TitleKey    string            `json:"title_key,omitempty"`
	TitleParams map[string]string `json:"title_params,omitempty"`
}

// TimelineEntry is one line of an incident's history. A line the platform writes has a Code (the
// Timeline* constants) and its Params, which the console words; Text is then only what a person or
// monitoring wrote with it (a note, an alert's summary), often empty. A line without a code is shown
// as its Text, which the originating module supplies.
// Line is the line in Chinese, as the model and a postmortem read it.
type TimelineEntry struct {
	ID     int64          `json:"id"`
	At     time.Time      `json:"at"`
	Kind   string         `json:"kind"`  // "alert", "human", "system"; "ai" is reserved for the investigation
	Actor  string         `json:"actor"` // display name for "human" entries, empty otherwise
	Code   string         `json:"code,omitempty"`
	Params map[string]any `json:"params,omitempty"`
	Text   string         `json:"text"`

	ObservedAt       *time.Time        `json:"observed_at,omitempty"`
	PreviousVersions []TimelineVersion `json:"previous_versions,omitempty"` // oldest first
}

// TimelineVersion holds the fields a late recovery can correct on a timeline entry.
type TimelineVersion struct {
	At         time.Time `json:"at"`
	ObservedAt time.Time `json:"observed_at"`
	Code       string    `json:"code"`
}

// ChangeKind names the moments of an incident's life other modules may react to.
type ChangeKind string

const (
	ChangeCreated  ChangeKind = "created"  // a new incident was opened by an alert
	ChangeReopened ChangeKind = "reopened" // a resolved incident fired again
	ChangeResolved ChangeKind = "resolved" // its alerts all recovered, or someone marked it resolved

	ChangeCycleOpened  ChangeKind = "cycle_opened"
	ChangeCycleSettled ChangeKind = "cycle_settled"
	// A complete snapshot retracted the inferred recovery of the same cycle.
	ChangeCycleRecoveryRetracted ChangeKind = "cycle_recovery_retracted"
	// ChangeCycleTriggered is a further firing in an active cycle. Cycle carries the latest count.
	// Only notifications use it.
	ChangeCycleTriggered ChangeKind = "cycle_triggered"

	// ChangeRegrouped is a person's move of an incident into another fault group, or out of its group.
	// It goes to the regroup hooks only (OnRegroup), not to the change hooks: it is no news to notify.
	ChangeRegrouped ChangeKind = "regrouped"
)

// Change is what a Hook receives: what happened and the incident as it is afterwards.
type Change struct {
	Kind     ChangeKind
	Incident Incident
	Cycle    *AlertCycle
	// Escalated marks a strict severity increase within an existing alert cycle.
	Escalated bool
	// Quiet: the module that made the change asked for no notification (NewIncident.Quiet,
	// ResolveSystem); the notify hook skips it.
	Quiet bool
}

// Hook reacts to a Change. It runs inside the transaction that made the change, so it can queue
// durable follow-up work (a notification, later the AI investigation) atomically with it: do
// that with tx and return. A hook must not do slow work itself — it holds the incident's lock —
// and an error from it rolls the change back.
type Hook func(ctx context.Context, tx pgx.Tx, change Change) error
