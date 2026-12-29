// Package actions is the approval gate for changes to managed hosts. Someone (a person or the AI)
// proposes one action of package actioncatalog for one device; nothing runs until a person
// approves it. By default, the requester and the originating workflow version's author cannot
// approve it. The approved request is run at most once through the device's Edge, and every step
// is written to the audit log in the transaction that makes it.
package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/actioncatalog"
	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/incidents"
	"picus/internal/jobs"
)

const (
	// requestTTL is how long a request waits for a decision.
	requestTTL = 24 * time.Hour
	// executeWindow is how long an approved request may wait to start. Past it the approval is
	// stale (the host may have changed), so the request expires instead of running.
	executeWindow = 10 * time.Minute
	maxReason     = 500 // characters
	maxNote       = 500 // characters
	// maxReasonFull bounds the whole reason kept of an automated proposal whose reason is longer than
	// maxReason (Request.ReasonFull).
	maxReasonFull = 8000 // characters
	// expireInterval is how often pending requests past their time are marked expired.
	expireInterval = time.Minute

	// The actor of what the platform does on its own, and of what the AI proposes on its own.
	actorSystem   = "system"
	actorAI       = "ai"
	actorWorkflow = "picus-workflow"
)

// Where an automated proposal came from.
const (
	OriginConversation  = "conversation"
	OriginInvestigation = "investigation"
	OriginWorkflow      = "workflow"
)

// SourceManaged identifies deliveries projected into the approval center by the store.
const SourceManaged = "managed"

// Devices is what this module needs of the devices module; *devices.Module satisfies it.
type Devices interface {
	Devices(ctx context.Context) ([]devices.Device, error)
	Call(ctx context.Context, deviceID int64, method string, params any) (json.RawMessage, error)
}

// Incidents is what this module needs of the incidents module; *incidents.Service satisfies it.
type Incidents interface {
	Incident(ctx context.Context, id int64) (incidents.Incident, error)
	OnHost(ctx context.Context, host string, since time.Time) ([]incidents.Incident, error)
}

// Module serves /api/v1/actions and /api/v1/approvals and runs approved requests.
type Module struct {
	pool  *pgxpool.Pool
	queue *jobs.Queue
	devs  Devices
	incs  Incidents
	log   *slog.Logger

	onTerminal TerminalApprovedHook // set by OnTerminalApproved
	// onChange / onChangeEnded are package changerun's hooks (changestep.go).
	onChange      ChangeApprovedHook
	onChangeEnded func(ctx context.Context, req Request)
	decideManaged func(context.Context, int64, auth.User, bool, string) error
	mcp           MCPExecutor
	onResult      func(ctx context.Context, req Request)
	// selfApproval lets a person decide their own requests (AllowSelfApproval); off by default.
	selfApproval  bool
	statsLocation *time.Location
}

// SetStatsLocation sets the calendar for dashboard queries before serving.
func (m *Module) SetStatsLocation(loc *time.Location) { m.statsLocation = loc }

// AllowSelfApproval lets the requester, or the author of the workflow that proposed a request,
// decide it as well; each such decision is marked self_approval in the request and its audit.
func (m *Module) AllowSelfApproval(on bool) { m.selfApproval = on }

// SelfApprovalAllowed reports whether the module allows users to decide their own requests.
func (m *Module) SelfApprovalAllowed() bool { return m.selfApproval }

// UseManagedDecisions routes decisions for projected deliveries to their owning module.
func (m *Module) UseManagedDecisions(decide func(context.Context, int64, auth.User, bool, string) error) {
	m.decideManaged = decide
}

// barred applies the managed role and self-approval requirements. A request for root and a
// change run's request always need another person to approve them.
func (m *Module) barred(r Request, user auth.User) bool {
	return (r.Source == SourceManaged && !r.CanDecideRole(user)) ||
		(isOwn(r, user) && (!m.selfApproval || TerminalRootAsked(r) || r.Source == SourceChangeRun))
}

func New(pool *pgxpool.Pool, queue *jobs.Queue, devs Devices, incs Incidents, log *slog.Logger) *Module {
	m := &Module{pool: pool, queue: queue, devs: devs, incs: incs, log: log}
	jobs.AddWorker[executeArgs](queue, executeWorker{m: m})
	jobs.AddWorker[expireArgs](queue, expireWorker{m: m})
	queue.AddPeriodic(expireInterval, expireArgs{})
	return m
}

// Error is a refusal the caller can act on: Code (without the "actions." prefix) is stable, Message
// is the Chinese fallback text, Param names the invalid parameter, Choices lists its allowed
// values when supplied, and Reason is the device's refusal code for "not_allowed_on_device".
type Error struct {
	Status  int
	Code    string
	Message string
	Param   string
	Reason  string
	Choices []int
}

func (e *Error) Error() string { return e.Message }

// Params returns the values for the translated error message, or nil when there are none.
func (e *Error) Params() map[string]any {
	params := map[string]any{}
	if e.Param != "" {
		params["param"] = e.Param
	}
	if e.Reason != "" {
		params["reason"] = e.Reason
	}
	if len(e.Choices) > 0 {
		params["choices"] = joinChoices(e.Choices)
	}
	if len(params) == 0 {
		return nil
	}
	return params
}

func joinChoices(choices []int) string {
	values := make([]string, len(choices))
	for i, choice := range choices {
		values[i] = strconv.Itoa(choice)
	}
	return strings.Join(values, "/")
}

func refuse(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

var (
	errForbidden           = refuse(http.StatusForbidden, "forbidden", "没有权限执行这个操作")
	errNotFoundAPI         = refuse(http.StatusNotFound, "not_found", "审批单不存在")
	errNotPending          = refuse(http.StatusConflict, "not_pending", "审批单已经处理过了")
	errExpired             = refuse(http.StatusConflict, "expired", "审批单已过期")
	errSelfApproval        = refuse(http.StatusForbidden, "self_approval", "不能审批自己发起的请求或自己编写的工作流提出的请求")
	errNoteRequired        = refuse(http.StatusBadRequest, "note_required", "拒绝时必须写明原因")
	errNoteTooLong         = refuse(http.StatusBadRequest, "note_too_long", "备注最多 500 字")
	errTerminalConsoleOnly = refuse(http.StatusForbidden, "terminal_console_only", "终端申请只能在控制台审批")
	errCannotCancel        = refuse(http.StatusForbidden, "cannot_cancel", "只有发起人、批准人或管理员可以撤回")
)

// Proposal is an action someone wants run. Proposing only files a pending request: nothing runs
// until a person approves it.
type Proposal struct {
	Action     string
	Params     map[string]string
	DeviceID   int64
	Reason     string
	IncidentID int64 // 0 = none
}

// Origin says where an AI or workflow proposal came from and whom it was working for. Author
// identifies the workflow version's author; only ProposeFromWorkflow stores it.
type Origin struct {
	Kind            string     // OriginConversation, OriginInvestigation or OriginWorkflow
	ID              int64      // the conversation, investigation report or workflow run
	OnBehalfOf      string     // username, "" = nobody
	OnBehalfOfID    int64      // 0 = unknown
	DelegationEpoch int64      // pinned when a conversation turn or workflow starts
	Automatic       bool       // an automatic trigger needs the enabler's admin grant
	Author          string     // username, "" = unknown
	AuthorID        int64      // 0 = unknown
	StepID          string     // workflow step, if any
	Deadline        *time.Time // workflow step deadline, if any
	IncidentID      int64      // optional incident link for automated proposals (0 = none)
}

// requester is who a request is filed for.
type requester struct {
	name, displayName string
	id                *int64
	delegationEpoch   int64
}

// CheckWorkflowDelegate is shared by the workflow's preflight and both proposal
// transactions. The latter hold the account lock until the request is committed.
func (o Origin) CheckWorkflowDelegate(ctx context.Context, db querier) error {
	role := "operator"
	if o.Automatic {
		role = "admin"
	}
	user := auth.User{ID: o.OnBehalfOfID, Username: o.OnBehalfOf, DelegationEpoch: o.DelegationEpoch}
	ok, err := user.CanDelegate(ctx, db, role)
	if err != nil {
		return err
	}
	if !ok {
		return ErrWorkflowDelegate
	}
	return nil
}

var ErrWorkflowDelegate = refuse(http.StatusForbidden, "on_behalf_restricted", "工作流的委托权限已失效")

func (o Origin) checkProposalDelegate(ctx context.Context, tx pgx.Tx, n *newRequest) error {
	switch o.Kind {
	case OriginWorkflow:
		return o.CheckWorkflowDelegate(ctx, tx)
	case OriginInvestigation:
		if o.OnBehalfOfID == 0 && o.OnBehalfOf != "" {
			// The durable manual report owns the grant, even on a later attempt.
			// Older reports recorded only a username and had epoch zero.
			err := tx.QueryRow(ctx, `SELECT COALESCE(r.requested_by_id, u.id), r.delegation_epoch
				FROM investigation_reports r LEFT JOIN users u ON u.username=r.requested_by
				WHERE r.id=$1 AND r.trigger='manual' AND r.requested_by=$2 AND (r.requested_by_id IS NOT NULL OR u.id IS NOT NULL)`,
				o.ID, o.OnBehalfOf).Scan(&o.OnBehalfOfID, &o.DelegationEpoch)
			if errors.Is(err, pgx.ErrNoRows) {
				return errForbidden
			}
			if err != nil {
				return err
			}
			n.requestedByID = &o.OnBehalfOfID
		}
		fallthrough
	case OriginConversation:
		if o.OnBehalfOfID != 0 || o.OnBehalfOf != "" {
			return lockOperator(ctx, tx, auth.User{ID: o.OnBehalfOfID, DelegationEpoch: o.DelegationEpoch})
		}
	}
	return nil
}

func lockOperator(ctx context.Context, tx pgx.Tx, user auth.User) error {
	ok, err := user.CanDelegate(ctx, tx, "operator")
	if err != nil {
		return err
	}
	if !ok {
		return errForbidden
	}
	return nil
}

// MaxReason is how many characters of a reason a request shows. An automated proposal with a longer
// reason is filed with the reason shortened to it and the full text bounded by MaxReasonFull.
const MaxReason = maxReason

// MaxReasonFull is how many characters of an automated proposal's reason are kept in Request.ReasonFull.
const MaxReasonFull = maxReasonFull

// ProposeFromAI files a pending request the AI suggests. A still-pending request for the same device, action and params is returned instead of a new one (existing = true).
//
// The requester is the person the AI worked for, so asking the AI to propose does not get around
// "the requester may not approve"; without one it is "ai". A reason past MaxReason is shortened,
// not refused: a model told to rewrite it may as well drop the proposal. The returned request says
// whether anyone can approve it (NoApprover). A refusal is an *Error.
func (m *Module) ProposeFromAI(ctx context.Context, p Proposal, o Origin) (req Request, existing bool, err error) {
	if o.Kind != OriginConversation && o.Kind != OriginInvestigation {
		return Request{}, false, fmt.Errorf("unknown proposal origin %q", o.Kind)
	}
	who := requester{name: actorAI}
	if o.OnBehalfOf != "" {
		who.name = o.OnBehalfOf
	}
	if o.OnBehalfOfID != 0 {
		id := o.OnBehalfOfID
		who.id = &id
	}
	return m.propose(ctx, p, who, "ai", &o)
}

// recentlyEnded is how long after an incident on a host ended a request from a conversation about that
// host is still taken to be its handling.
const recentlyEnded = 30 * time.Minute

// incidentOnDevice is the incident a conversation's request on the device is most likely handling,
// when the model did not name one: the only incident on the host still going on, or, when none is,
// the only one that ended within recentlyEnded. Several candidates leave the request unlinked: a
// wrong link would put the action in the wrong postmortem.
func (m *Module) incidentOnDevice(ctx context.Context, host string) (int64, bool) {
	if host == "" || m.incs == nil {
		return 0, false
	}
	found, err := m.incs.OnHost(ctx, host, time.Now().Add(-recentlyEnded))
	if err != nil {
		m.log.Warn("look for the incident a conversation request handles", "device", host, "error", err)
		return 0, false
	}
	var open []incidents.Incident
	for _, inc := range found {
		if inc.Status == incidents.StatusFiring || inc.Status == incidents.StatusAcknowledged {
			open = append(open, inc)
		}
	}
	if len(open) > 0 {
		found = open
	}
	if len(found) != 1 {
		return 0, false
	}
	return found[0].ID, true
}

// ProposeFromWorkflow files a candidate for approval on behalf of the run's requester.
// An identical pending request is reused only for the same run, step, requester and version author.
// The request expires no later than the step deadline. Neither person may decide it unless
// self-approval is enabled.
func (m *Module) ProposeFromWorkflow(ctx context.Context, p Proposal, o Origin) (Request, bool, error) {
	if o.Kind != OriginWorkflow {
		return Request{}, false, fmt.Errorf("unknown workflow proposal origin %q", o.Kind)
	}
	who := requester{name: actorWorkflow}
	if o.OnBehalfOf != "" {
		who.name = o.OnBehalfOf
	}
	if o.OnBehalfOfID != 0 {
		id := o.OnBehalfOfID
		who.id = &id
	}
	return m.propose(ctx, p, who, "workflow", &o)
}

// ErrNotFound means no action request has the requested id.
var ErrNotFound = errNotFound

// Request reads one action request, including its execution output.
func (m *Module) Request(ctx context.Context, id int64) (Request, error) {
	return scanRequestRow(m.pool.QueryRow(ctx, `SELECT `+approvalColumns(true)+` FROM approval_requests WHERE id = $1`, id), true)
}

// Pending lists the requests waiting for a decision, oldest first, without output.
func (m *Module) Pending(ctx context.Context) ([]Request, error) {
	rows, err := m.pool.Query(ctx, `SELECT `+approvalColumns(false)+` FROM approval_requests
		WHERE `+pendingApproval+` ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("list pending action requests: %w", err)
	}
	return pgx.CollectRows(rows, scanApproval)
}

// MayDecide reports whether the user's role and the self-approval setting allow them to decide r.
func (m *Module) MayDecide(r Request, user auth.User) bool {
	return user.Can("operator") && !m.barred(r, user)
}

// CanDecideRole reports whether the user's role lets them decide this kind of request.
func (r Request) CanDecideRole(user auth.User) bool {
	if r.Source == SourceManaged {
		return user.Can("admin")
	}
	return user.Can("operator")
}

// AwaitingDecision reports whether an approval is pending and its deadline, if any, has not passed.
func (r Request) AwaitingDecision(now time.Time) bool {
	return r.Status == StatusPending && (r.ExpiresAt.IsZero() || r.ExpiresAt.After(now))
}

// Decide approves or rejects a request for a person who is not at the console (the IM bot). It is
// the console's own path, with every check it makes; a refusal is an *Error.
func (m *Module) Decide(ctx context.Context, id int64, user auth.User, approve bool, note string) (Request, error) {
	if !user.Can("operator") {
		return Request{}, errForbidden
	}
	// These requests need the full details available only at the console.
	if req, err := getRequest(ctx, m.pool, id, false); err == nil && ConsoleOnly(req) {
		if req.Action == ActionTerminal {
			return Request{}, errTerminalConsoleOnly
		}
		return Request{}, refuse(http.StatusForbidden, "console_only", "这类请求只能在控制台审批")
	}
	return m.decide(ctx, id, user, approve, note, nil)
}

// Catalog is the fixed list of actions that can be proposed.
func (m *Module) Catalog() []actioncatalog.Action { return actioncatalog.List() }

// propose validates p and files it as a pending request. source is "ai", "workflow", or "" to choose between
// "manual" and "incident". With an automated origin, an identical pending request is returned
// instead of filing another (existing = true).
func (m *Module) propose(ctx context.Context, p Proposal, who requester, source string, origin *Origin) (Request, bool, error) {
	action, steps, err := stepsFor(p.Action, p.Params)
	if err != nil {
		return Request{}, false, err
	}
	if action.ChangeOnly {
		// Only a change run files these (FileChangeStep), with its operation id and expectations.
		return Request{}, false, refuse(http.StatusBadRequest, "change_only", "这个动作只能由技能运行发起")
	}
	reason := strings.TrimSpace(p.Reason)
	if reason == "" {
		return Request{}, false, refuse(http.StatusBadRequest, "reason_required", "请写明执行原因")
	}
	var reasonFull string
	if utf8.RuneCountInString(reason) > maxReason {
		// A person sees the limit as they type; automated proposals keep a bounded full reason.
		if source != "ai" && source != "workflow" {
			return Request{}, false, refuse(http.StatusBadRequest, "reason_too_long", "原因最多 500 字")
		}
		reasonFull = shorten(reason, maxReasonFull)
		reason = shorten(reason, maxReason)
	}
	device, found, err := m.device(ctx, p.DeviceID)
	if err != nil {
		return Request{}, false, err
	}
	if !found {
		return Request{}, false, refuse(http.StatusBadRequest, "device_not_found", "设备不存在")
	}
	params := map[string]string{}
	for k, v := range p.Params {
		params[k] = v
	}
	// An Edge that reports what its owner allows is asked first, so a request that could never run
	// does not wait for an approver. Scope can be absent until facts arrive. The Edge checks the grant itself.
	if scope := device.Facts.Scope; scope != nil {
		if code := scope.Check(action.ID, params); code != "" {
			return Request{}, false, &Error{Status: http.StatusBadRequest, Code: "not_allowed_on_device",
				Message: "这台设备不允许执行这个动作", Reason: code}
		}
	}
	var incidentID *int64
	if p.IncidentID != 0 {
		if _, err := m.incs.Incident(ctx, p.IncidentID); errors.Is(err, incidents.ErrNotFound) {
			return Request{}, false, refuse(http.StatusBadRequest, "incident_not_found", "事件不存在")
		} else if err != nil {
			return Request{}, false, fmt.Errorf("look up incident: %w", err)
		}
		incidentID = &p.IncidentID
	}
	if incidentID == nil && origin != nil && origin.Kind == OriginConversation {
		if id, ok := m.incidentOnDevice(ctx, device.Name); ok {
			incidentID = &id
		}
	}
	if source == "" {
		source = "manual"
		if incidentID != nil {
			source = "incident"
		}
	}
	n := newRequest{
		action: action.ID, risk: action.Risk, params: params, steps: steps, deviceID: device.ID,
		deviceName: device.Name, reason: reason, reasonFull: reasonFull, source: source, incidentID: incidentID,
		requestedBy: who.name, requestedByName: who.displayName, requestedByID: who.id,
	}
	if origin != nil {
		n.originKind = origin.Kind
		if origin.ID != 0 {
			id := origin.ID
			n.originID = &id
		}
		if source == "workflow" {
			n.originStepID = origin.StepID
			n.deadline = origin.Deadline
			n.originAuthor = origin.Author
			if origin.AuthorID != 0 {
				id := origin.AuthorID
				n.originAuthorID = &id
			}
		}
	}
	var req Request
	var existing bool
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if origin != nil {
			if err := origin.checkProposalDelegate(ctx, tx, &n); err != nil {
				return err
			}
		} else if who.id != nil {
			if err := lockOperator(ctx, tx, auth.User{ID: *who.id, Username: who.name, DelegationEpoch: who.delegationEpoch}); err != nil {
				return err
			}
		}
		if origin != nil {
			// Serialize the lookup and insert for proposals for the same device and action.
			key := "action_requests:" + strconv.FormatInt(device.ID, 10) + ":" + action.ID
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, key); err != nil {
				return fmt.Errorf("lock proposals: %w", err)
			}
			var err error
			if req, existing, err = findPending(ctx, tx, n); err != nil || existing {
				return err
			}
		}
		var err error
		if req, err = insertRequest(ctx, tx, n); err != nil {
			return err
		}
		detail := auditDetail(req, map[string]any{"source": req.Source})
		if req.OriginKind != "" {
			detail["origin_kind"] = req.OriginKind
			if req.OriginID != nil {
				detail["origin_id"] = *req.OriginID
			}
		}
		actor := who.name
		if source == "workflow" {
			actor = actorWorkflow
			detail["requested_by"] = req.RequestedBy
			detail["origin_author"] = req.OriginAuthor
		}
		return auth.AuditDetailIn(ctx, tx, actor, "action.request", target(req.ID), detail)
	})
	if err != nil {
		return Request{}, false, err
	}
	if origin != nil {
		// Automated proposals expose NoApprover to callers outside the HTTP request view.
		one := []Request{req}
		m.markNoApprover(ctx, one, time.Now())
		req = one[0]
	}
	return req, existing, nil
}

// shorten is s cut to at most limit characters, ending in "…" when anything was cut.
func shorten(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:limit-1])) + "…"
}

// markNoApprover flags pending requests that no enabled operator or administrator can decide under
// the current self-approval setting. The accounts are read once, and only when a request is pending.
// A failure to read them is logged and leaves the flag unset.
func (m *Module) markNoApprover(ctx context.Context, reqs []Request, now time.Time) {
	var approvers []auth.User
	loaded := false
	for i := range reqs {
		r := &reqs[i]
		if !r.AwaitingDecision(now) {
			continue
		}
		if !loaded {
			var err error
			if approvers, err = auth.Approvers(ctx, m.pool); err != nil {
				m.log.Warn("read approvers", "error", err)
				return
			}
			loaded = true
		}
		r.NoApprover = !slices.ContainsFunc(approvers, func(u auth.User) bool { return m.MayDecide(*r, u) })
	}
}

// stepsFor checks an action and its parameters and returns the steps they make.
func stepsFor(id string, params map[string]string) (actioncatalog.Action, []actioncatalog.Step, error) {
	action, ok := actioncatalog.Lookup(id)
	if !ok {
		return action, nil, refuse(http.StatusBadRequest, "unknown_action", "不支持的动作")
	}
	steps, err := actioncatalog.Steps(id, params)
	var paramErr *actioncatalog.ParamError
	if errors.As(err, &paramErr) {
		return action, nil, &Error{Status: http.StatusBadRequest, Code: "invalid_params", Message: "参数 " + paramErr.Param + " 不合法", Param: paramErr.Param}
	}
	return action, steps, err
}

func (m *Module) device(ctx context.Context, id int64) (devices.Device, bool, error) {
	list, err := m.devs.Devices(ctx)
	if err != nil {
		return devices.Device{}, false, fmt.Errorf("list devices: %w", err)
	}
	for _, d := range list {
		if d.ID == id {
			return d, true, nil
		}
	}
	return devices.Device{}, false, nil
}

func target(id int64) string { return "action_request:" + strconv.FormatInt(id, 10) }

// auditDetail is what every audit row of a request says about it, plus extra.
func auditDetail(r Request, extra map[string]any) map[string]any {
	params := r.Params
	if params == nil {
		params = map[string]string{}
	}
	detail := map[string]any{"device": r.DeviceName, "device_id": r.DeviceID, "action": r.Action, "params": params}
	if r.MCP != nil {
		detail = map[string]any{"action": r.Action, "server": r.MCP.Server, "tool": r.MCP.Tool, "arguments": maskArguments(r.MCP.Arguments)}
	}
	for k, v := range extra {
		detail[k] = v
	}
	return detail
}

// isOwn reports whether user is the requester or the workflow version's author. Either an id
// match or a username match counts, including after an account is renamed.
func isOwn(r Request, user auth.User) bool {
	return (r.RequestedByID != nil && *r.RequestedByID == user.ID) || r.RequestedBy == user.Username ||
		(user.ID != 0 && r.OriginAuthorID != nil && *r.OriginAuthorID == user.ID) ||
		(r.OriginAuthor != "" && r.OriginAuthor == user.Username)
}

// decide approves or rejects a pending request for user. Approving queues its execution in the
// same transaction, or for a terminal starts its window. choice is what the approver chose for a
// terminal window (nil = the defaults); other actions ignore it. A request found past its time is
// marked expired (and that committed) before the refusal.
func (m *Module) decide(ctx context.Context, id int64, user auth.User, approve bool, note string, choice *TerminalChoice) (Request, error) {
	if choice == nil {
		choice = &TerminalChoice{}
	}
	note = strings.TrimSpace(note)
	if !approve && note == "" {
		return Request{}, errNoteRequired
	}
	if utf8.RuneCountInString(note) > maxNote {
		return Request{}, errNoteTooLong
	}
	var req Request
	var refusal *Error
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if approve {
			// Change approvals touch both users, then the run, then the request.
			// Take administrators first, in the same order as auth.lockTarget.
			if _, err := tx.Exec(ctx, `SELECT u.id FROM users u JOIN action_requests a
				ON u.id IN (a.requested_by_id, $2) WHERE a.id=$1 AND a.source='change_run'
				ORDER BY (u.role='admin') DESC, u.id FOR SHARE OF u`, id, user.ID); err != nil {
				return err
			}
			if err := lockOperator(ctx, tx, user); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `SELECT r.id FROM change_runs r JOIN action_requests a ON a.origin_id=r.id
				WHERE a.id=$1 AND a.source='change_run' FOR UPDATE OF r`, id); err != nil {
				return err
			}
		}
		var err error
		req, err = getRequest(ctx, tx, id, true)
		if errors.Is(err, errNotFound) {
			refusal = errNotFoundAPI
			return nil
		}
		if err != nil {
			return err
		}
		if req.Status != StatusPending {
			refusal = errNotPending
			return nil
		}
		var expired bool
		if err := tx.QueryRow(ctx, `SELECT $1::timestamptz <= clock_timestamp()`, req.ExpiresAt).Scan(&expired); err != nil {
			return fmt.Errorf("check expiry: %w", err)
		}
		if expired {
			refusal = errExpired
			if req, err = setStatus(ctx, tx, id, StatusExpired, ""); err != nil {
				return err
			}
			return auth.AuditDetailIn(ctx, tx, actorSystem, "action.expire", target(id),
				auditDetail(req, map[string]any{"reason": "request_ttl"}))
		}
		if m.barred(req, user) {
			refusal = errSelfApproval
			return nil
		}
		status, auditAction := StatusRejected, "action.reject"
		if approve {
			status, auditAction = StatusApproved, "action.approve"
		}
		// An approved terminal is a window of its own length; anything else must start soon.
		window := executeWindow
		terminal := req.Action == ActionTerminal
		var terms *TerminalTerms
		if terminal && approve {
			if terms, refusal = choice.terms(req); refusal != nil {
				return nil
			}
			window = time.Duration(terms.Minutes) * time.Minute
		}
		if req, err = setDecision(ctx, tx, id, status, user.Username, user.ID, user.DisplayName, note, window, terms); err != nil {
			return err
		}
		extra := map[string]any{"requested_by": req.RequestedBy}
		if req.SelfApproval {
			extra["self_approval"] = true
		}
		if terms != nil {
			extra["root"], extra["minutes"] = terms.Root, terms.Minutes
			extra["upload"], extra["download"] = terms.Upload, terms.Download
			extra["max_transfers"] = terms.MaxTransfers
		}
		if err := auth.AuditDetailIn(ctx, tx, user.Username, auditAction, target(id), auditDetail(req, extra)); err != nil {
			return err
		}
		switch {
		case !approve:
			return nil
		case terminal:
			// The platform does not run a terminal: the window starts now, kept by package terminal.
			if m.onTerminal == nil {
				return errors.New("no terminal module to keep the window")
			}
			return m.onTerminal(ctx, tx, req, *terms)
		case req.Source == SourceChangeRun:
			// The change run dispatches its own step (it re-checks and claims it); never executeWorker.
			if m.onChange == nil {
				return errors.New("no change run module to dispatch the step")
			}
			return m.onChange(ctx, tx, req)
		}
		return m.queue.InsertTx(ctx, tx, executeArgs{RequestID: id}, executeOpts)
	})
	if err != nil {
		return Request{}, err
	}
	if refusal == errNotFoundAPI {
		managed, err := m.Request(ctx, id)
		if errors.Is(err, ErrNotFound) || (err == nil && managed.Source != SourceManaged) {
			return Request{}, errNotFoundAPI
		}
		if err != nil {
			return Request{}, err
		}
		if !managed.CanDecideRole(user) {
			return Request{}, errForbidden
		}
		if m.decideManaged == nil {
			return Request{}, errNotFoundAPI
		}
		if err := m.decideManaged(ctx, id, user, approve, note); err != nil {
			if errors.Is(err, ErrNotFound) {
				return Request{}, errNotFoundAPI
			}
			return Request{}, err
		}
		return m.Request(ctx, id)
	}
	if req.Status == StatusRejected && refusal == nil || req.Status == StatusExpired && refusal == errExpired {
		m.notify(ctx, id)
	}
	if refusal != nil {
		return Request{}, refusal
	}
	return req, nil
}

// mayCancel reports whether user may withdraw the request: its requester, the person who approved
// it, or an admin.
func mayCancel(r Request, user auth.User) bool {
	return (r.RequestedByID != nil && *r.RequestedByID == user.ID) || r.RequestedBy == user.Username ||
		(r.DecidedBy != "" && r.DecidedBy == user.Username) || user.Can("admin")
}

// cancel withdraws a request that has not started: pending, or approved and not yet claimed by the
// worker. The worker claims under the same row lock and only from approved, so a request withdrawn
// here is never sent to the Edge. An approved terminal is an open window: it is ended through
// package terminal, which also ends its sessions.
func (m *Module) cancel(ctx context.Context, id int64, user auth.User) (Request, error) {
	var req Request
	var refusal *Error
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		cur, err := getRequest(ctx, tx, id, true)
		switch {
		case errors.Is(err, errNotFound):
			refusal = errNotFoundAPI
			return nil
		case err != nil:
			return err
		case !mayCancel(cur, user):
			refusal = errCannotCancel
			return nil
		}
		req, err = scanRequest(tx.QueryRow(ctx,
			`UPDATE action_requests SET status = 'cancelled' WHERE id = $1 AND status IN ('pending', 'approved')
			 AND NOT (action = $2 AND status = 'approved') RETURNING `+selectColumns(true), id, ActionTerminal))
		if errors.Is(err, errNotFound) {
			refusal = errNotPending
			return nil
		}
		if err != nil {
			return fmt.Errorf("cancel action request: %w", err)
		}
		return auth.AuditDetailIn(ctx, tx, user.Username, "action.cancel", target(id),
			auditDetail(req, map[string]any{"requested_by": req.RequestedBy, "previous_status": cur.Status}))
	})
	if err != nil {
		return Request{}, err
	}
	if refusal != nil {
		return Request{}, refusal
	}
	m.notify(ctx, id)
	return req, nil
}

// endedColumns are what auditDetail needs of a request ended in bulk.
const endedColumns = `id, device_id, device_name, action, params, requested_by, external`

func collectEnded(rows pgx.Rows) ([]Request, error) {
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Request, error) {
		var r Request
		err := row.Scan(&r.ID, &r.DeviceID, &r.DeviceName, &r.Action, &r.Params, &r.RequestedBy, &r.MCP)
		return r, err
	})
}

// WithdrawRequestsOf settles change runs in the revocation transaction, including
// offline password resets where there is no module or post-commit notifier.
func WithdrawRequestsOf(onChange func(context.Context, pgx.Tx, Request) error) func(context.Context, pgx.Tx, string, string) error {
	return func(ctx context.Context, tx pgx.Tx, actor, username string) error {
		return withdrawRequests(ctx, tx, actor, username, onChange)
	}
}

func withdrawRequests(ctx context.Context, tx pgx.Tx, actor, username string, onChange func(context.Context, pgx.Tx, Request) error) error {
	// Only a real user grant is revocable. A system proposal with the same
	// display name has no requester ID. Lock runs before requests, as in dispatch.
	const owner = `(requested_by_id = (SELECT id FROM users WHERE username=$1) OR
		(requested_by_id IS NULL AND requested_by=$1 AND (source <> 'ai' OR
			(origin_kind='investigation' AND EXISTS (SELECT 1 FROM investigation_reports r
				WHERE r.id=action_requests.origin_id AND r.trigger='manual' AND r.requested_by=$1)))))`
	const affected = `((status='pending' AND ` + owner + `) OR
		(status='approved' AND action <> '` + ActionTerminal + `' AND (` + owner + ` OR
		decided_by_id = (SELECT id FROM users WHERE username=$1) OR (decided_by_id IS NULL AND decided_by=$1))))`
	if _, err := tx.Exec(ctx, `SELECT id FROM change_runs WHERE id IN
		(SELECT origin_id FROM action_requests WHERE source='change_run' AND `+affected+`)
		ORDER BY id FOR UPDATE`, username); err != nil {
		return fmt.Errorf("lock affected change runs: %w", err)
	}
	rows, err := tx.Query(ctx,
		`UPDATE action_requests SET status = 'cancelled', finished_at = now(),
			decided_by = CASE WHEN status = 'pending' THEN $2 ELSE decided_by END,
			decided_at = CASE WHEN status = 'pending' THEN now() ELSE decided_at END,
			error_code = CASE WHEN `+owner+` AND (SELECT disabled FROM users WHERE username = $1)
				THEN 'requester_disabled' ELSE 'user_revoked' END
		 WHERE `+affected+` RETURNING `+selectColumns(false), username, actor)
	if err != nil {
		return fmt.Errorf("withdraw action requests: %w", err)
	}
	ended, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Request, error) { return scanRequest(row) })
	if err != nil {
		return fmt.Errorf("withdraw action requests: %w", err)
	}
	for _, r := range ended {
		detail := map[string]any{"reason": r.ErrorCode, "requested_by": r.RequestedBy, "revoked_user": username, "previous_status": StatusPending}
		if r.ExecuteBy != nil {
			detail["previous_status"], detail["approved_by"] = StatusApproved, r.DecidedBy
		}
		if err := auth.AuditDetailIn(ctx, tx, actor, "action.cancel", target(r.ID), auditDetail(r, detail)); err != nil {
			return err
		}
		if r.Source == SourceChangeRun && onChange != nil {
			if err := onChange(ctx, tx, r); err != nil {
				return err
			}
		}
	}
	return nil
}

// WithdrawByOrigin cancels pending requests filed by this origin inside the transaction that
// ends its work. Approved requests retain their decision.
func WithdrawByOrigin(ctx context.Context, tx pgx.Tx, actor, originKind string, originID int64, reason string) error {
	rows, err := tx.Query(ctx, `UPDATE action_requests SET status = 'cancelled', decided_by = $3,
		decided_at = now(), error_code = $4 WHERE status = 'pending' AND origin_kind = $1 AND origin_id = $2
		RETURNING `+endedColumns, originKind, originID, actor, reason)
	if err != nil {
		return fmt.Errorf("withdraw origin action requests: %w", err)
	}
	ended, err := collectEnded(rows)
	if err != nil {
		return fmt.Errorf("withdraw origin action requests: %w", err)
	}
	for _, r := range ended {
		if err := auth.AuditDetailIn(ctx, tx, actor, "action.cancel", target(r.ID), auditDetail(r, map[string]any{
			"reason": reason, "requested_by": r.RequestedBy, "origin_kind": originKind, "origin_id": originID,
		})); err != nil {
			return err
		}
	}
	return nil
}

// expireDue marks every pending request past its time expired, auditing each.
func (m *Module) expireDue(ctx context.Context) error {
	var ended []Request
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`UPDATE action_requests SET status = 'expired'
			 WHERE id IN (SELECT id FROM action_requests WHERE status = 'pending' AND expires_at <= now() FOR UPDATE SKIP LOCKED)
			 RETURNING `+endedColumns)
		if err != nil {
			return fmt.Errorf("expire action requests: %w", err)
		}
		ended, err = collectEnded(rows)
		if err != nil {
			return fmt.Errorf("expire action requests: %w", err)
		}
		for _, r := range ended {
			if err := auth.AuditDetailIn(ctx, tx, actorSystem, "action.expire", target(r.ID),
				auditDetail(r, map[string]any{"reason": "request_ttl"})); err != nil {
				return err
			}
		}
		return finishElapsedTerminals(ctx, tx)
	})
	if err == nil {
		for _, req := range ended {
			m.notify(ctx, req.ID)
		}
	}
	return err
}

// View returns one request as the user sees it, including whether anyone can approve it and
// what the user may do with it. Use it for detail and mutation responses that return one request.
func (m *Module) View(ctx context.Context, r Request, user auth.User) Request {
	now := time.Now()
	one := []Request{r}
	m.markNoApprover(ctx, one, now)
	return m.forUser(one[0], user, now)
}

// forUser fills in what user may do with the request, and hides the output from viewers: what a
// command printed on a host can say more than the console otherwise shows them.
func (m *Module) forUser(r Request, user auth.User, now time.Time) Request {
	r.CanDecide = r.AwaitingDecision(now) && m.MayDecide(r, user)
	notStarted := r.Status == StatusPending || (r.Status == StatusApproved && r.Action != ActionTerminal)
	r.CanCancel = r.Source != SourceManaged && notStarted && user.Can("operator") && mayCancel(r, user)
	r.CanOpen = r.Action == ActionTerminal && r.Status == StatusApproved && r.ExecuteBy != nil && r.ExecuteBy.After(now) &&
		user.Can("operator") && r.RequestedByID != nil && *r.RequestedByID == user.ID
	if r.MCP != nil {
		// The connection fingerprint hashes credentials unsalted (the environment, the request
		// headers): a weak one could be guessed from it, so nobody is shown it.
		call := *r.MCP
		call.Connection = ""
		r.MCP = &call
	}
	if !user.Can("operator") {
		r.Output, r.OutputHidden = "", true
		r.ErrorText = ""
		if r.MCP != nil {
			r.Reason, r.ReasonFull, r.ReasonHidden = "", "", true
			call := *r.MCP
			call.Arguments = json.RawMessage(`null`)
			r.MCP = &call
		}
	}
	return r
}

// WithdrawOne is WithdrawByOrigin for one request of the origin: it cancels the request when it is
// still pending and says whether it did (false: it was decided meanwhile, or is another origin's).
func WithdrawOne(ctx context.Context, tx pgx.Tx, actor, originKind string, originID, requestID int64, reason string) (bool, error) {
	rows, err := tx.Query(ctx, `UPDATE action_requests SET status = 'cancelled', decided_by = $3,
		decided_at = now(), error_code = $4 WHERE id = $5 AND status = 'pending' AND origin_kind = $1 AND origin_id = $2
		RETURNING `+endedColumns, originKind, originID, actor, reason, requestID)
	if err != nil {
		return false, fmt.Errorf("withdraw action request: %w", err)
	}
	ended, err := collectEnded(rows)
	if err != nil {
		return false, fmt.Errorf("withdraw action request: %w", err)
	}
	for _, r := range ended {
		if err := auth.AuditDetailIn(ctx, tx, actor, "action.cancel", target(r.ID), auditDetail(r, map[string]any{
			"reason": reason, "requested_by": r.RequestedBy, "origin_kind": originKind, "origin_id": originID,
		})); err != nil {
			return false, err
		}
	}
	return len(ended) > 0, nil
}
