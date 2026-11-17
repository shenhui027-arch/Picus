package incidents

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/config"
)

// Service receives alerts, merges them into incidents and runs the people-facing actions.
type Service struct {
	pool  *pgxpool.Pool
	cfg   config.Config
	log   *slog.Logger
	hooks []Hook
}

func New(pool *pgxpool.Pool, authService *auth.Service, cfg config.Config, log *slog.Logger) *Service {
	return &Service{pool: pool, cfg: cfg, log: log}
}

// OnChange registers a hook. Call it at startup, before the server takes requests.
func (s *Service) OnChange(hook Hook) { s.hooks = append(s.hooks, hook) }

// conflictError is an action the incident's state does not allow; its text is shown to the user
// and its code lets the console translate it.
type conflictError struct{ code, text string }

func (e conflictError) Error() string { return e.text }

// ingest applies one Alertmanager notification. Each group key commits on its own, so a failure
// leaves earlier groups applied; Alertmanager retries the whole body and the repeats are no-ops.
func (s *Service) ingest(ctx context.Context, payload webhookPayload) error {
	for _, group := range payload.groups() {
		if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			return s.ingestGroup(ctx, tx, payload, group)
		}); err != nil {
			return fmt.Errorf("group %q: %w", group.key, err)
		}
	}
	return nil
}

func (s *Service) ingestGroup(ctx context.Context, tx pgx.Tx, payload webhookPayload, group alertGroup) error {
	// The legacy key also serialises groups sharing an incident opened before the upgrade.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, group.legacyKey); err != nil {
		return fmt.Errorf("lock group key: %w", err)
	}
	inc, found, err := lockOpenIncident(ctx, tx, group.key, group.legacyKey)
	if err != nil {
		return err
	}
	var changes []Change
	var changeKind ChangeKind
	recovered := false
	for _, alert := range group.alerts {
		if alert.Status == "resolved" {
			if !found {
				continue
			}
			wasFiring, err := resolveAlert(ctx, tx, inc.ID, alert)
			if err != nil {
				return err
			}
			if wasFiring {
				recovered = true
				if err := addTimeline(ctx, tx, inc.ID, "alert", "", alert.name()+TimelineRecoveredSuffix); err != nil {
					return err
				}
			}
			continue
		}

		// A closed incident already handled this firing, even if another incident is open.
		closed, err := closedHasAlert(ctx, tx, alert.Fingerprint, alert.StartsAt)
		if err != nil {
			return err
		}
		if closed {
			continue
		}
		if !found {
			id, err := createIncident(ctx, tx, Incident{
				GroupKey: group.key, Title: payload.title(alert), Description: payload.description(alert),
				Severity: alert.severity(), Service: alert.service(), Labels: payload.CommonLabels, StartedAt: alert.startedAt(time.Now()),
			})
			if err != nil {
				return err
			}
			if err := upsertFiringAlert(ctx, tx, id, alert); err != nil {
				return err
			}
			if err := addTimeline(ctx, tx, id, "alert", "", alert.firedText()+"，事件创建"); err != nil {
				return err
			}
			inc = Incident{ID: id, Status: StatusFiring}
			found = true
			changeKind = ChangeCreated
			continue
		}

		kind, err := classifyFiring(ctx, tx, inc.ID, alert)
		if err != nil {
			return err
		}
		if kind == firingStale {
			continue
		}
		if err := upsertFiringAlert(ctx, tx, inc.ID, alert); err != nil {
			return err
		}
		// A repeat never reopens: after someone marks the incident resolved, Alertmanager keeps
		// sending the same still-firing alert, and that must not pull the incident back.
		if kind == firingRepeat {
			if err := touchIncident(ctx, tx, inc.ID); err != nil {
				return err
			}
			continue
		}
		if err := countFiring(ctx, tx, inc.ID, alert.severity()); err != nil {
			return err
		}
		if err := addTimeline(ctx, tx, inc.ID, "alert", "", alert.firedText()); err != nil {
			return err
		}
		if inc.Status == StatusResolved {
			if err := addTimeline(ctx, tx, inc.ID, "system", "", TimelineReopened); err != nil {
				return err
			}
			inc.Status = StatusFiring
			changeKind = ChangeReopened
		}
	}

	if changeKind != "" {
		if inc, err = getIncident(ctx, tx, inc.ID); err != nil {
			return err
		}
		changes = append(changes, Change{Kind: changeKind, Incident: inc})
	}

	if found && recovered {
		if inc, err = getIncident(ctx, tx, inc.ID); err != nil {
			return err
		}
		if (inc.Status == StatusFiring || inc.Status == StatusAcknowledged) && inc.FiringCount == 0 {
			if err := setStatus(ctx, tx, inc.ID, StatusResolved); err != nil {
				return err
			}
			if err := addTimeline(ctx, tx, inc.ID, "system", "", TimelineAutoResolved); err != nil {
				return err
			}
			if inc, err = getIncident(ctx, tx, inc.ID); err != nil {
				return err
			}
			changes = append(changes, Change{Kind: ChangeResolved, Incident: inc})
		}
	}
	return s.emit(ctx, tx, changes)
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

// act runs a person's action ("acknowledge", "resolve" or "close") on an incident. takeover
// lets an acknowledge replace someone else as the assignee.
func (s *Service) act(ctx context.Context, id int64, action string, user auth.User, note string, takeover bool) error {
	actor := firstNonEmpty(user.DisplayName, user.Username)
	audit := "incident." + action
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		inc, err := lockIncident(ctx, tx, id)
		if err != nil {
			return err
		}
		var text string
		var changes []Change
		switch action {
		case "acknowledge":
			if inc.Status == StatusClosed {
				return conflictError{"closed_cannot_acknowledge", "事件已关闭，不能认领"}
			}
			text = TimelineAcknowledged
			switch inc.Assignee {
			case "":
			case user.Username:
				// A reopened incident keeps its assignee and fires again; acknowledging it is
				// the only re-acknowledge that changes anything.
				if inc.Status != StatusFiring {
					return conflictError{"already_assignee", "你已经是这个事件的负责人"}
				}
			default:
				// Explicit, so two people acknowledging at once cannot silently take it from each other.
				previous := firstNonEmpty(inc.AssigneeName, inc.Assignee)
				if !takeover {
					return conflictError{"assigned_to_other", "事件已由 " + previous + " 认领，要接手请确认"}
				}
				text = "从 " + previous + " " + TimelineTakenOver
				audit = "incident.takeover"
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
				return conflictError{"already_resolved", "事件已经是已恢复状态"}
			case StatusClosed:
				return conflictError{"closed_cannot_resolve", "事件已关闭，不能标记为已恢复"}
			}
			if err := setStatus(ctx, tx, id, StatusResolved); err != nil {
				return err
			}
			text = TimelineMarkedResolved
		case "close":
			if inc.Status == StatusClosed {
				return conflictError{"already_closed", "事件已经关闭"}
			}
			if err := setStatus(ctx, tx, id, StatusClosed); err != nil {
				return err
			}
			text = TimelineClosed
		default:
			return fmt.Errorf("unknown action %q", action)
		}
		if note != "" {
			text += "：" + note
		}
		if err := addTimeline(ctx, tx, id, "human", actor, text); err != nil {
			return err
		}
		if err := auth.AuditIn(ctx, tx, user.Username, audit, fmt.Sprintf("incident:%d", id)); err != nil {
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
