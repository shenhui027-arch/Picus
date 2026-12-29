// Package managed delivers files the platform generates (the custom alert rules, the Alertmanager
// configuration) to a Prometheus or an Alertmanager outside the platform, through the Edge on that
// machine (edgeproto managed.write). Each delivery is approved by a person, or automatically when
// the target says so, and every step is audited.
package managed

import (
	"context"
	"time"

	"picus/internal/actions"
)

// Kinds of targets: one per kind of generated file. They are the edgeproto Managed* targets.
const (
	KindPrometheusRules = "prometheus_rules"
	KindAlertmanager    = "alertmanager"
)

// Delivery statuses.
const (
	StatusPending    = "pending"             // waits for a person
	StatusApproved   = "approved"            // queued to run
	StatusRunning    = "running"             // sent to the Edge
	StatusApplied    = "applied"             // the Edge wrote and reloaded
	StatusFailed     = "failed"              // see ResultCode
	StatusUnknown    = actions.StatusUnknown // no confirmed outcome from the Edge
	StatusRejected   = "rejected"            // a person said no
	StatusSuperseded = "superseded"          // a newer delivery of the same target replaced it before it ran
	StatusCancelled  = "cancelled"           // the target or the user's grant was revoked before dispatch
)

// Source produces the file a kind of target should hold.
type Source interface {
	// Ready says whether this kind can be delivered now: "" when it can, otherwise a refusal code
	// (without the "managed." prefix) and its Chinese message.
	Ready(ctx context.Context) (code, message string)
	// Content is the whole file. It may hold secrets (the Alertmanager webhook token): it is stored
	// sealed and never logged.
	Content(ctx context.Context) ([]byte, error)
}

// SourceFuncs adapts two functions to Source.
type SourceFuncs struct {
	ReadyFunc   func(ctx context.Context) (code, message string)
	ContentFunc func(ctx context.Context) ([]byte, error)
}

func (f SourceFuncs) Ready(ctx context.Context) (string, string)  { return f.ReadyFunc(ctx) }
func (f SourceFuncs) Content(ctx context.Context) ([]byte, error) { return f.ContentFunc(ctx) }

// Target is one machine a kind of file is delivered to.
type Target struct {
	ID          int64     `json:"id"`
	Kind        string    `json:"kind"`
	DeviceID    int64     `json:"device_id"`
	DeviceName  string    `json:"device_name"`
	Online      bool      `json:"online"`
	Path        string    `json:"path"`       // where the Edge writes, from its facts; "" when it no longer reports one
	Capability  DeviceCap `json:"capability"` // as the Edge reports it now
	AutoApprove bool      `json:"auto_approve"`
	Enabled     bool      `json:"enabled"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedBy   string    `json:"updated_by"`
	UpdatedAt   time.Time `json:"updated_at"`
	// AppliedSHA256 is the digest of the last applied delivery, "" when none.
	AppliedSHA256 string `json:"applied_sha256"`
}

// DeviceCap is a device's capability for a kind, as the console shows it.
type DeviceCap struct {
	State  string `json:"state"` // ok, degraded, unavailable; "missing" when the Edge does not report it
	Reason string `json:"reason,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// Candidate is a device that could become a target of a kind.
type Candidate struct {
	DeviceID   int64     `json:"device_id"`
	Name       string    `json:"name"`
	Online     bool      `json:"online"`
	Path       string    `json:"path"`
	Capability DeviceCap `json:"capability"`
	// Supported is true when the Edge speaks the managed feature (when online) and reports the
	// capability granted; only such devices can be chosen.
	Supported bool `json:"supported"`
}

// Delivery is one proposal to write a target's file.
type Delivery struct {
	ID             int64      `json:"id"`
	TargetID       int64      `json:"target_id"`
	Kind           string     `json:"kind"`
	DeviceID       int64      `json:"device_id"`
	DeviceName     string     `json:"device_name"`
	SHA256         string     `json:"sha256"`
	Size           int        `json:"size"`
	Status         string     `json:"status"`
	Trigger        string     `json:"trigger"` // change (a saved rule or policy), manual (deliver now)
	RequestedBy    string     `json:"requested_by"`
	RequestedByID  *int64     `json:"-"`
	DesiredVersion int64      `json:"-"`
	RequestedAt    time.Time  `json:"requested_at"`
	DecidedBy      string     `json:"decided_by,omitempty"`
	DecidedAt      *time.Time `json:"decided_at,omitempty"`
	DecisionNote   string     `json:"decision_note,omitempty"`
	AutoApproved   bool       `json:"auto_approved"`
	SelfApproval   bool       `json:"self_approval"`
	ResultCode     string     `json:"result_code,omitempty"`
	ResultMessage  string     `json:"result_message,omitempty"`
	PreviousSHA256 string     `json:"previous_sha256,omitempty"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
	// StartedBeforeDisable marks a delivery that had already started when the target was disabled.
	// Its result is recorded as usual, without an automatic rollback.
	StartedBeforeDisable bool `json:"started_before_disable"`
	// MayDecide is whether the asking user may approve or reject it now (pending, admin, not barred
	// by the self-approval rule).
	MayDecide bool `json:"may_decide"`
}

// Overview is GET /api/v1/managed/{kind}: everything the console's delivery panel shows.
type Overview struct {
	Kind string `json:"kind"`
	// Ready is "" when this kind can be delivered now, otherwise the code (with the "managed."
	// prefix) and Message why not; the panel keeps the download.
	Ready        string      `json:"ready"`
	Message      string      `json:"message,omitempty"`
	Targets      []Target    `json:"targets"`
	Candidates   []Candidate `json:"candidates"`
	Deliveries   []Delivery  `json:"deliveries"` // the latest 10 of this kind, newest first
	Pending      int         `json:"pending"`
	SelfApproval bool        `json:"self_approval"` // whether the requester may decide their own delivery
}
