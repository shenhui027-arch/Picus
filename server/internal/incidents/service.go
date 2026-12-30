package incidents

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/config"
)

// Service receives alerts, merges them into incidents and runs the people-facing actions.
type Service struct {
	pool               *pgxpool.Pool
	cfg                config.Config
	fusion             config.Fusion
	topology           Topology   // nil: relations in the topology are unknown
	alertRules         AlertRules // nil: alerts are placed at their startsAt
	delays             atomic.Pointer[ruleDelays]
	log                *slog.Logger
	hooks              []Hook
	regroupHooks       []Hook
	amConfigured       func() bool
	amKick             func()
	suppressionRefresh chan struct{}
}

func New(pool *pgxpool.Pool, authService *auth.Service, cfg config.Config, log *slog.Logger) *Service {
	fusion := cfg.Fusion
	if fusion.Threshold == 0 { // a configuration not read from a file (tests)
		fusion = config.Defaults().Fusion
	}
	if cfg.Notifications.ResolveStabilityWindow == 0 {
		cfg.Notifications = config.Defaults().Notifications
	}
	tryEnv.Store(&tryEnvironment{cfg: fusion})
	return &Service{pool: pool, cfg: cfg, fusion: fusion, log: log, suppressionRefresh: make(chan struct{}, 1)}
}

// UseTopology lets fault groups see how the objects of incidents relate. Call it at startup.
func (s *Service) UseTopology(t Topology) {
	s.topology = t
	tryEnv.Store(&tryEnvironment{cfg: s.fusion, topology: t})
}

// OnChange registers a hook. Call it at startup, before the server takes requests.
func (s *Service) OnChange(hook Hook) { s.hooks = append(s.hooks, hook) }

// OnRegroup registers a hook run when a person moves an incident between fault groups (Change of kind
// ChangeRegrouped, the incident as it is afterwards), inside that transaction. Call it at startup.
func (s *Service) OnRegroup(hook Hook) { s.regroupHooks = append(s.regroupHooks, hook) }

// conflictError is an action the incident's state does not allow; its text is shown to the user
// and its code lets the console translate it.
type conflictError struct {
	code, text string
	params     map[string]any
}

func (e conflictError) Error() string { return e.text }

// ingest applies one Alertmanager notification. Each group key commits on its own, so a failure
// leaves earlier groups applied; Alertmanager retries the whole body and the repeats are no-ops.
func (s *Service) ingest(ctx context.Context, payload webhookPayload) error {
	var local, external, shadow []webhookAlert
	for _, alert := range payload.Alerts {
		if alert.Labels[labelShadow] == "true" {
			shadow = append(shadow, alert)
			continue
		}
		if _, ok := alert.Labels[LabelPicusKey]; ok {
			local = append(local, alert)
		} else {
			external = append(external, alert)
		}
	}
	if err := s.recordShadow(ctx, shadow); err != nil {
		return err
	}
	if err := s.routeBack(ctx, local); err != nil {
		return err
	}
	if len(external) == 0 {
		return nil
	}
	payload.Alerts = external
	// The topology is read before any transaction: reading it borrows another connection, which must
	// not happen while this one holds the fault groups' lock. Even a body of recoveries only may open
	// an incident (a recovery that overtook its firing), so it is always read.
	f := s.fuser(ctx)
	for _, group := range payload.groups() {
		if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			return s.ingestGroup(ctx, tx, f, payload, group)
		}); err != nil {
			return fmt.Errorf("group %q: %w", group.key, err)
		}
	}
	return nil
}

// ingestRun is one group key of a notification being applied, inside its transaction.
//
// Which notification came first is decided by the alerts' own times (startsAt, endsAt), never by
// the order they arrive in: every firing of an alert (a generation: fingerprint and startsAt) is kept
// in incident_alert_generations with when it ended. A late delivery can supply an end that was
// missing or inferred; a round ends at the latest end of every generation it took in.
type ingestRun struct {
	s       *Service
	tx      pgx.Tx
	payload webhookPayload
	group   alertGroup
	f       fuser

	inc      Incident // the group key's incident that is not closed, once found
	before   Incident // the incident at the start of this notification, if the same one
	found    bool
	received time.Time

	changes     []Change   // changes made while the alerts were applied (a round ended on the way)
	changeKind  ChangeKind // ChangeCreated or ChangeReopened, when the incident was opened or reopened
	newTriggers int        // accepted starts not yet counted in a cycle
	recovered   bool       // a firing alert of the incident recovered
	reportedEnd time.Time  // earliest explicit end to check against generations received earlier
}

func (s *Service) ingestGroup(ctx context.Context, tx pgx.Tx, f fuser, payload webhookPayload, group alertGroup) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, group.key); err != nil {
		return fmt.Errorf("lock group key: %w", err)
	}
	inc, found, err := lockOpenIncident(ctx, tx, group.key)
	if err != nil {
		return err
	}
	var received time.Time
	if err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&received); err != nil {
		return fmt.Errorf("read notification receipt time: %w", err)
	}
	group.orderReported(received)
	r := &ingestRun{s: s, tx: tx, payload: payload, group: group, f: f, inc: inc, before: inc, found: found, received: received}
	for _, alert := range group.alerts {
		// A historical incident may already have handled this firing.
		completePast := r.found && alert.Status == "resolved" && alert.reportedTimes(received) &&
			r.inc.StartedAt.Sub(alert.EndsAt.Truncate(time.Microsecond)) > s.fusion.Window
		historical, err := historicalHasAlert(ctx, tx, r.inc.ID, group.key, alert.Fingerprint, alert.StartsAt, completePast)
		if err != nil {
			return err
		}
		if historical {
			if err := r.recoverHistorical(ctx, alert); err != nil {
				return err
			}
			continue
		}
		if alert.Status == "resolved" {
			err = r.recover(ctx, alert, completePast)
		} else {
			_, err = r.fire(ctx, alert)
		}
		if err != nil {
			return err
		}
	}
	if err := r.flush(ctx); err != nil {
		return err
	}
	return s.emit(ctx, tx, r.changes)
}

// flush finishes the changes of the current incident before emitting them or moving to another incident.
func (r *ingestRun) flush(ctx context.Context) error {
	var err error
	// Establish ownership before constructing any cycle changes. An escalation
	// in this body may belong to the newly separated interval.
	if !r.reportedEnd.IsZero() {
		end := r.reportedEnd
		r.reportedEnd = time.Time{}
		if err := r.correctRecurrence(ctx, end); err != nil {
			return err
		}
	}
	if r.changeKind != "" {
		if err := r.s.fuse(ctx, r.tx, r.f, r.inc.ID, r.changeKind == ChangeReopened); err != nil {
			return err
		}
		if r.inc, err = getIncident(ctx, r.tx, r.inc.ID); err != nil {
			return err
		}
		r.changes = append(r.changes, Change{Kind: r.changeKind, Incident: r.inc})
		r.changeKind = ""
	}

	if r.newTriggers > 0 {
		r.changes, err = r.s.recordCycleTriggers(ctx, r.tx, r.inc.ID, r.before, r.newTriggers, false, r.changes)
		if err != nil {
			return err
		}
		// received_at defaults to the transaction timestamp. Do not backfill
		// unrelated legacy generations whose original cycle is unknown.
		if _, err := r.tx.Exec(ctx, `UPDATE incident_alert_generations SET cycle_id=$2
			WHERE incident_id=$1 AND cycle_id IS NULL AND received_at=transaction_timestamp()`,
			r.inc.ID, r.changes[len(r.changes)-1].Cycle.ID); err != nil {
			return fmt.Errorf("bind alert generations to cycle: %w", err)
		}
		r.newTriggers = 0
	}

	if r.found && r.recovered {
		r.recovered = false
		return r.endRoundIfRecovered(ctx)
	}
	return nil
}

// fire takes in a firing of the alert (alert.Status is not read) and reports whether it was a new
// generation. A repeated firing only refreshes last_seen_at.
func (r *ingestRun) fire(ctx context.Context, alert webhookAlert) (bool, error) {
	tx, payload, group := r.tx, r.payload, r.group
	startedAt := alert.startedAt(r.received).Truncate(time.Microsecond)
	if !r.found {
		return r.open(ctx, alert, startedAt)
	}

	id := r.inc.ID
	kind, supersedes, err := classifyFiring(ctx, tx, id, alert)
	if err != nil {
		return false, err
	}
	switch kind {
	case firingStale:
		return false, nil
	case firingRepeat:
		return false, touchIncident(ctx, tx, id)
	}
	if r.inc.Status == StatusResolved || r.recovered {
		ended, err := incidentRecoveredAt(ctx, tx, r.inc)
		if err != nil {
			return false, err
		}
		if ended != nil && startedAt.Sub(*ended) > r.s.fusion.Window {
			if err := r.flush(ctx); err != nil {
				return false, err
			}
			r.before = Incident{}
			return r.open(ctx, alert, startedAt)
		}
	}

	params := map[string]any{"alert": alert.name()}
	if supersedes {
		// The old generation ended by the new start. Close its round first if it was the last firing.
		if err := supersedeGenerations(ctx, tx, id, alert.Fingerprint, alert.StartsAt, startedAt); err != nil {
			return false, err
		}
		if _, err := resolveAlert(ctx, tx, id, alert); err != nil {
			return false, err
		}
		if err := addTimelineAt(ctx, tx, id, "alert", "", TimelineAlertRecovered, params, "", nil, &r.received); err != nil {
			return false, err
		}
		if err := r.endRoundIfRecovered(ctx); err != nil {
			return false, err
		}
	}

	if err := upsertFiringAlert(ctx, tx, id, alert); err != nil {
		return false, err
	}
	title, translation := payload.incidentTitle(group, alert)
	if err := countFiring(ctx, tx, id, alert.severity(), title, payload.description(group, alert), translation, alert.Labels["severity"]); err != nil {
		return false, err
	}
	if err := addTimelineAt(ctx, tx, id, "alert", "", TimelineAlertFired, params, alert.Annotations["summary"], nil, &r.received); err != nil {
		return false, err
	}
	if r.inc.Status == StatusResolved {
		if err := addTimelineAt(ctx, tx, id, "system", "", TimelineReopened, nil, "", nil, &r.received); err != nil {
			return false, err
		}
		if err := startEpisode(ctx, tx, id, startedAt); err != nil {
			return false, err
		}
		r.inc.Status = StatusFiring
		r.changeKind = ChangeReopened
	}
	if err := addGeneration(ctx, tx, id, alert); err != nil {
		return false, err
	}
	r.newTriggers++
	return true, nil
}

func (r *ingestRun) open(ctx context.Context, alert webhookAlert, startedAt time.Time) (bool, error) {
	tx, payload, group := r.tx, r.payload, r.group
	title, translation := payload.incidentTitle(group, alert)
	id, err := createIncident(ctx, tx, Incident{
		GroupKey: group.key, Title: title, TitleTranslation: translation, Description: payload.description(group, alert),
		Severity: alert.severity(), Service: alert.service(), Labels: openingLabels(payload.labels(group), alert), StartedAt: startedAt,
		Rule: group.rule, ObjectKind: group.object.Kind, Object: group.object.Name,
	})
	if err != nil {
		return false, err
	}
	if err := upsertFiringAlert(ctx, tx, id, alert); err != nil {
		return false, err
	}
	if err := addGeneration(ctx, tx, id, alert); err != nil {
		return false, err
	}
	if err := addTimelineAt(ctx, tx, id, "alert", "", TimelineAlertCreated, map[string]any{"alert": alert.name()}, alert.Annotations["summary"], nil, &r.received); err != nil {
		return false, err
	}
	r.inc = Incident{ID: id, Status: StatusFiring}
	r.found = true
	r.changeKind = ChangeCreated
	r.newTriggers++
	return true, nil
}

// recover takes in a recovery of the alert. A recovery of a generation the incident does not hold
// yet, newer than the one it holds, is a recovery that overtook its firing: the firing is taken in
// first, then the recovery. A complete older interval beyond the window is
// recorded as history without opening a live alert or investigation.
func (r *ingestRun) recover(ctx context.Context, alert webhookAlert, completePast bool) error {
	if alert.reconciledAt != nil {
		// The reconciler read a snapshot before this transaction. Only recover a firing still held.
		if !r.found {
			return nil
		}
		kind, _, err := classifyFiring(ctx, r.tx, r.inc.ID, alert)
		if err != nil || kind != firingRepeat {
			return err
		}
	}
	var (
		known, changed, corrected bool
		episodeID                 *int64
		err                       error
	)
	if r.found {
		if r.before.AlertCount+r.newTriggers > 1 {
			if protected, err := r.protectRecurrence(ctx, r.inc.ID, alert); err != nil || protected {
				return err
			}
		}
		known, changed, corrected, episodeID, err = endGeneration(ctx, r.tx, r.inc.ID, alert, r.received)
		if err != nil {
			return err
		}
	}
	if !known {
		if r.found {
			kind, _, err := classifyFiring(ctx, r.tx, r.inc.ID, alert)
			if err != nil {
				return err
			}
			// An older recovery may be our first evidence of a separate
			// incident. A still-held legacy firing must first recover in place.
			if kind != firingRepeat && completePast {
				return r.recordPastRecurrence(ctx, alert)
			}
			switch kind {
			case firingStale:
				return nil
			case firingRepeat:
				// The incident holds this firing without its generation (taken in by an older
				// version): record it, then recover it as usual.
				if err := addGeneration(ctx, r.tx, r.inc.ID, alert); err != nil {
					return err
				}
			default:
				if _, err := r.fire(ctx, alert); err != nil {
					return err
				}
			}
		} else if _, err := r.fire(ctx, alert); err != nil {
			return err
		}
		_, changed, corrected, episodeID, err = endGeneration(ctx, r.tx, r.inc.ID, alert, r.received)
		if err != nil {
			return err
		}
	}

	wasFiring, err := resolveAlert(ctx, r.tx, r.inc.ID, alert)
	if err != nil {
		return err
	}
	if wasFiring {
		code := TimelineAlertRecovered
		params := map[string]any{"alert": alert.name()}
		if alert.reconciledAt != nil {
			code = TimelineAlertReconciled
			params["fingerprint"] = alert.Fingerprint
			params["starts_at"] = alert.StartsAt.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
			params["reconciled_at"] = alert.reconciledAt.UTC().Truncate(time.Microsecond)
		}
		if err := addTimelineAt(ctx, r.tx, r.inc.ID, "alert", "", code, params, "", alert.reconciledAt, &r.received); err != nil {
			return err
		}
		r.recovered = true
	}
	if changed {
		if r.before.ID == r.inc.ID && r.before.AlertCount+r.newTriggers > 1 && alert.reportedTimes(r.received) &&
			(r.reportedEnd.IsZero() || alert.EndsAt.Before(r.reportedEnd)) {
			r.reportedEnd = alert.EndsAt.Truncate(time.Microsecond)
		}
		return r.refreshRecovery(ctx, r.inc.ID, alert, corrected, episodeID)
	}
	return nil
}

func (r *ingestRun) recoverHistorical(ctx context.Context, alert webhookAlert) error {
	if alert.Status != "resolved" || alert.reconciledAt != nil || !alert.hasReportedEnd(r.received) {
		return nil
	}
	id, readOnly, err := lockHistoricalRecovery(ctx, r.tx, r.inc.ID, r.group.key, alert)
	if err != nil || id == 0 {
		return err
	}
	if protected, err := r.protectRecurrence(ctx, id, alert); err != nil || protected || readOnly {
		return err
	}
	_, changed, corrected, episodeID, err := endGeneration(ctx, r.tx, id, alert, r.received)
	if err != nil || !changed {
		return err
	}
	if err := r.refreshRecovery(ctx, id, alert, corrected, episodeID); err != nil {
		return err
	}
	if !alert.reportedTimes(r.received) {
		return nil
	}
	history := ingestRun{s: r.s, tx: r.tx, f: r.f, group: r.group, inc: Incident{ID: id}, received: r.received}
	return history.correctRecurrence(ctx, alert.EndsAt.Truncate(time.Microsecond))
}

func (r *ingestRun) refreshRecovery(ctx context.Context, id int64, alert webhookAlert, corrected bool, episodeID *int64) error {
	if corrected {
		if err := correctReconciledTimeline(ctx, r.tx, id, alert, r.received); err != nil {
			return err
		}
	}
	if episodeID != nil {
		return refreshEpisodeEnd(ctx, r.tx, *episodeID, r.received)
	}
	return nil
}

// endRoundIfRecovered ends the incident's round when no alert of it fires any more and it is still
// firing or acknowledged (a person who resolved it ended the round already).
func (r *ingestRun) endRoundIfRecovered(ctx context.Context) error {
	inc, err := getIncident(ctx, r.tx, r.inc.ID)
	if err != nil {
		return err
	}
	r.inc = inc
	if (inc.Status != StatusFiring && inc.Status != StatusAcknowledged) || inc.FiringCount != 0 {
		return nil
	}
	return r.endRound(ctx)
}

// endRound resolves the incident because its alerts all recovered: the round ends at the latest end
// of the generations it took in.
func (r *ingestRun) endRound(ctx context.Context) error {
	tx := r.tx
	episodeID, reconciledEnd, inferred, err := endEpisodeByAlerts(ctx, tx, r.inc.ID, r.received)
	if err != nil {
		return err
	}
	if err := setStatusAt(ctx, tx, r.inc.ID, StatusResolved, reconciledEnd); err != nil {
		return err
	}
	if err := r.s.startCycleResolution(ctx, tx, r.inc.ID, false, false); err != nil {
		return err
	}
	code := TimelineAutoResolved
	var params map[string]any
	if inferred {
		code = TimelineAutoReconciled
	}
	if reconciledEnd != nil {
		params = map[string]any{"episode_id": episodeID, "previous_status": r.inc.Status}
	}
	if err := addTimelineAt(ctx, tx, r.inc.ID, "system", "", code, params, "", reconciledEnd, &r.received); err != nil {
		return err
	}
	inc, err := getIncident(ctx, tx, r.inc.ID)
	if err != nil {
		return err
	}
	r.inc = inc
	r.changes = append(r.changes, Change{Kind: ChangeResolved, Incident: inc})
	return nil
}

func (s *Service) emit(ctx context.Context, tx pgx.Tx, changes []Change) error {
	for _, change := range changes {
		for _, hook := range s.hooks {
			if err := hook(ctx, tx, change); err != nil {
				return fmt.Errorf("hook for %s incident %d: %w", change.Kind, change.Incident.ID, err)
			}
		}
	}
	return nil
}

type actionInput struct {
	Note             string `json:"note"`
	Takeover         bool   `json:"takeover"`
	ExpectedAssignee string `json:"expected_assignee"` // username shown in the takeover confirmation
	ConfirmFiring    bool   `json:"confirm_firing"`    // resolve only
}

// act runs a person's action ("acknowledge", "resolve" or "close") on an incident.
func (s *Service) act(ctx context.Context, id int64, action string, user auth.User, input actionInput) error {
	actor := cmp.Or(user.DisplayName, user.Username)
	audit := "incident." + action
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		inc, err := lockIncident(ctx, tx, id)
		if err != nil {
			return err
		}
		if cardCycleID, ok := ctx.Value(AlertCycle{}).(int64); ok {
			cycleID, _, err := activeCycle(ctx, tx, id)
			if err != nil {
				return err
			}
			if cycleID != cardCycleID {
				return errNotFound
			}
		}
		var code string
		var params map[string]any
		var auditDetail map[string]any
		var changes []Change
		switch action {
		case "acknowledge":
			if inc.Status == StatusClosed {
				return conflictError{code: "closed_cannot_acknowledge", text: "事件已关闭，不能认领"}
			}
			code = TimelineAcknowledged
			// Check the confirmed identity against the locked row. A stale takeover must never
			// turn into a first claim or acknowledge a later reopening on a retry.
			switch inc.Assignee {
			case "":
				if input.Takeover || input.ExpectedAssignee != "" {
					return conflictError{code: "assignee_cleared", text: "事件当前无人认领，请重新认领"}
				}
			case user.Username:
				// A reopened incident keeps its assignee and fires again; acknowledging it is
				// the only re-acknowledge that changes anything.
				if inc.Status != StatusFiring || input.Takeover || (input.ExpectedAssignee != "" && input.ExpectedAssignee != user.Username) {
					return conflictError{code: "already_assignee", text: "你已经是这个事件的负责人"}
				}
			default:
				previous := cmp.Or(inc.AssigneeName, inc.Assignee)
				if !input.Takeover || input.ExpectedAssignee != inc.Assignee {
					return conflictError{
						code: "assigned_to_other", text: "事件已由 " + previous + " 认领，要接手请确认",
						params: map[string]any{"assignee": inc.Assignee, "assignee_name": previous},
					}
				}
				code, params = TimelineTakenOver, map[string]any{"previous": previous}
				audit = "incident.takeover"
				auditDetail = map[string]any{"previous_assignee": inc.Assignee, "assignee": user.Username}
			}
			status := inc.Status
			if status == StatusFiring {
				status = StatusAcknowledged
			}
			if err := setAssignee(ctx, tx, id, status, user.Username, actor); err != nil {
				return err
			}
		case "resolve":
			switch inc.Status {
			case StatusResolved:
				return conflictError{code: "already_resolved", text: "事件已经是已恢复状态"}
			case StatusClosed:
				return conflictError{code: "closed_cannot_resolve", text: "事件已关闭，不能标记为已恢复"}
			}
			// Count after locking the incident, so a webhook that committed while we waited is visible.
			var firing int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM incident_alerts WHERE incident_id = $1 AND status = 'firing'`, id).Scan(&firing); err != nil {
				return fmt.Errorf("count firing alerts: %w", err)
			}
			code = TimelineMarkedResolved
			if firing > 0 {
				params = map[string]any{"count": firing}
				if !input.ConfirmFiring {
					return conflictError{code: "alerts_still_firing", text: fmt.Sprintf("仍有 %d 条告警在触发，请确认是否标记恢复", firing), params: params}
				}
				code = TimelineMarkedResolvedWhileFiring
			}
			if err := endEpisode(ctx, tx, id, time.Time{}, endedByManual); err != nil {
				return err
			}
			if err := setStatus(ctx, tx, id, StatusResolved); err != nil {
				return err
			}
			if err := s.endLocalAlerts(ctx, tx, id, true); err != nil {
				return err
			}
			if err := s.startCycleResolution(ctx, tx, id, false, firing > 0); err != nil {
				return err
			}
		case "close":
			if inc.Status == StatusClosed {
				return conflictError{code: "already_closed", text: "事件已经关闭"}
			}
			if err := endEpisode(ctx, tx, id, time.Time{}, endedByManual); err != nil {
				return err
			}
			if err := setStatus(ctx, tx, id, StatusClosed); err != nil {
				return err
			}
			if err := s.endLocalAlerts(ctx, tx, id, true); err != nil {
				return err
			}
			if err := closeCycle(ctx, tx, id); err != nil {
				return err
			}
			code = TimelineClosed
		default:
			return fmt.Errorf("unknown action %q", action)
		}
		if err := addTimeline(ctx, tx, id, "human", actor, code, params, input.Note); err != nil {
			return err
		}
		if err := auth.AuditDetailIn(ctx, tx, user.Username, audit, fmt.Sprintf("incident:%d", id), auditDetail); err != nil {
			return err
		}
		if action == "resolve" {
			if inc, err = getIncident(ctx, tx, id); err != nil {
				return err
			}
			changes = append(changes, Change{Kind: ChangeResolved, Incident: inc})
		}
		return s.emit(ctx, tx, changes)
	})
}
