package investigate

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/llm"
)

// Low-severity incidents that stay unresolved. A fault group skipped as severity_off is investigated
// automatically, once, when an incident it was skipped for stays unresolved persistAfter: a backlog
// or a slow leak raises only warnings, and fires on. The incident must be below every severity
// automatic investigation is on for but above P4, the informational level (persistable). Flapping
// does not add up: an incident that recovers and fires again starts a new episode. The group is
// not investigated again when an investigation of it is waiting or running, or one that was not
// skipped was made after the skip; the investigation is an automatic one, under the hourly budget.

const (
	// DefaultPersistAfter applies unless SetPersistAfter says otherwise.
	DefaultPersistAfter = 15 * time.Minute
	// persistInterval is how often incidents that stay unresolved are looked for.
	persistInterval = time.Minute
	// persistBatch bounds the incidents one look handles.
	persistBatch = 50
	// lowestSeverity is the informational level: never investigated for staying unresolved.
	lowestSeverity = "P4"

	// paramPersisted (the incident that stayed unresolved) and paramPersistMinutes (for how long, in
	// whole minutes) mark a report the rule queued; saveFinished keeps them (triggerParams).
	paramPersisted      = "persisted"
	paramPersistMinutes = "persist_minutes"
	// paramPersistChecked marks a severity_off skip the rule has dealt with: "queued" or "covered".
	paramPersistChecked = "persist_checked"

	// TimelineInvestigationPersisted is the line on the incident that stayed unresolved: {severity,
	// minutes, group}.
	TimelineInvestigationPersisted = "investigation_persisted"
)

// triggerParams record why the report was admitted and are kept when it finishes.
var triggerParams = []string{paramAdmitted, paramImpact, paramObjects, paramPersisted, paramPersistMinutes}

func init() {
	incidents.RegisterTimelineLine(TimelineInvestigationPersisted, func(params map[string]any) string {
		return fmt.Sprintf("%s 事件持续 %s 分钟未恢复，按故障组 #%s 发起自动调查",
			incidents.ParamText(params["severity"]), incidents.ParamText(params["minutes"]), incidents.ParamText(params["group"]))
	})
}

// SetPersistAfter sets how long a low-severity incident must stay unresolved before its fault group is
// investigated automatically (0: never). Call it before the queue starts.
func (m *Module) SetPersistAfter(d time.Duration) { m.persistAfter = max(d, 0) }

// persistable says whether an incident of severity is investigated once it stays unresolved: less
// severe than every severity in on (none: nothing is), and not the lowest level.
func persistable(severity string, on []string) bool {
	if len(on) == 0 || severity == lowestSeverity {
		return false
	}
	for _, enabled := range on {
		if severity <= enabled {
			return false
		}
	}
	return true
}

type persistArgs struct{}

func (persistArgs) Kind() string { return "investigation_persist" }

type persistWorker struct{ m *Module }

func (w persistWorker) Work(ctx context.Context, _ *jobs.Job[persistArgs]) error {
	return w.m.persisted(ctx)
}

// persisted looks for the severity_off skips whose incident stayed unresolved persistAfter, and
// settles each in a transaction of its own (persistOne); a failure is logged and the rest go on.
func (m *Module) persisted(ctx context.Context) error {
	if m.persistAfter == 0 || m.incidents == nil {
		return nil
	}
	settings, err := loadSettings(ctx, m.pool)
	if err != nil {
		return err
	}
	if !settings.Enabled {
		return nil
	}
	var levels []string
	for _, level := range []string{"P1", "P2", "P3"} {
		if persistable(level, settings.Severities) {
			levels = append(levels, level)
		}
	}
	if len(levels) == 0 {
		return nil
	}

	rows, err := m.pool.Query(ctx, `SELECT r.id, i.id, ep.started_at, r.created_at
		FROM incidents i
		CROSS JOIN LATERAL (SELECT COALESCE((SELECT e.started_at FROM incident_episodes e WHERE e.incident_id = i.id ORDER BY e.id DESC LIMIT 1), i.started_at) AS started_at) ep
		JOIN investigation_reports r ON r.incident_id = i.id AND r.trigger = 'auto' AND r.status = 'skipped' AND r.reason_code = 'severity_off'
		  AND (r.reason_params->>'episode_started_at')::timestamptz = ep.started_at AND NOT r.reason_params ? 'persist_checked'
		WHERE i.status IN ('firing', 'acknowledged') AND i.severity = ANY($1) AND ep.started_at <= now() - make_interval(secs => $2)
		ORDER BY ep.started_at, i.id LIMIT $3`, levels, m.persistAfter.Seconds(), persistBatch)
	if err != nil {
		return fmt.Errorf("list unresolved low-severity incidents: %w", err)
	}
	skips, err := pgx.CollectRows(rows, pgx.RowToStructByPos[persistSkip])
	if err != nil {
		return fmt.Errorf("list unresolved low-severity incidents: %w", err)
	}
	for _, s := range skips {
		if err := m.persistOne(ctx, s); err != nil {
			m.log.Warn("investigate an incident that stayed unresolved", "incident", s.IncidentID, "error", err)
		}
	}
	return nil
}

// persistOne settles one skip: the group is investigated, or the skip is marked covered. It changes
// nothing when the incident moved on (recovered, or a new episode) or the investigation cannot be
// queued yet (disabled, no model, hourly budget used up): the next look tries again.
func (m *Module) persistOne(ctx context.Context, skip persistSkip) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if err := m.incidents.LockGroupsIn(ctx, tx); err != nil {
			return err
		}
		var locked int
		err := tx.QueryRow(ctx, `SELECT 1 FROM investigation_reports WHERE id = $1 AND NOT reason_params ? 'persist_checked' FOR UPDATE`, skip.ReportID).Scan(&locked)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		group, err := m.incidents.GroupIn(ctx, tx, skip.IncidentID)
		if err != nil {
			return err
		}
		if group == nil || len(group.Members) == 0 {
			return nil
		}
		if group.PrimaryID == 0 {
			group.PrimaryID = skip.IncidentID
		}
		gm := member(group, skip.IncidentID)
		if gm == nil || (gm.Status != incidents.StatusFiring && gm.Status != incidents.StatusAcknowledged) {
			return nil
		}
		episode := gm.StartedAt
		if gm.EpisodeStartedAt != nil {
			episode = *gm.EpisodeStartedAt
		}
		if !episode.Equal(skip.Episode) {
			return nil
		}
		settings, err := loadSettings(ctx, tx)
		if err != nil {
			return err
		}
		if !persistable(gm.Severity, settings.Severities) {
			return nil
		}

		ids := memberIDs(group)
		reports, err := groupReports(ctx, tx, group.ID, ids)
		if err != nil {
			return err
		}
		covered := slices.ContainsFunc(reports, func(r groupReport) bool {
			return r.active() || (r.Status != StatusSkipped && r.CreatedAt.After(skip.CreatedAt))
		})
		if !covered {
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM investigation_reports
				WHERE incident_id = ANY($1) AND trigger = 'manual' AND (status IN ('queued', 'investigating') OR status <> 'skipped' AND created_at > $2))`,
				ids, skip.CreatedAt).Scan(&covered); err != nil {
				return err
			}
		}

		var queued bool
		var minutes int
		if !covered {
			if !settings.Enabled {
				return nil
			}
			ok, err := m.models.HasDefault(ctx, tx, llm.PurposeInvestigation)
			if err != nil || !ok {
				return err
			}
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(autoLock)); err != nil {
				return err
			}
			settings, err = loadSettings(ctx, tx)
			if err != nil {
				return err
			}
			if !settings.Enabled || settings.UsedThisHour >= settings.MaxPerHour {
				return nil
			}
			minutes = int(time.Since(skip.Episode) / time.Minute)
			queued, err = m.queueGroup(ctx, tx, group, skip.IncidentID, "auto",
				map[string]any{paramAdmitted: admittedPersist, paramPersisted: skip.IncidentID, paramPersistMinutes: minutes}, time.Time{})
			if err != nil {
				return err
			}
		}

		checked := "covered"
		if queued {
			checked = "queued"
		}
		if _, err := tx.Exec(ctx, `UPDATE investigation_reports SET reason_params = reason_params || jsonb_build_object('persist_checked', $2::text) WHERE id = $1`,
			skip.ReportID, checked); err != nil {
			return err
		}
		if queued {
			return m.incidents.NoteIn(ctx, tx, skip.IncidentID, TimelineInvestigationPersisted,
				map[string]any{"severity": gm.Severity, "minutes": minutes, "group": group.ID})
		}
		return nil
	})
}

// persistSkip is a severity_off skip whose incident stayed unresolved, as persisted found it.
type persistSkip struct {
	ReportID   int64
	IncidentID int64
	Episode    time.Time // the episode it was skipped for, still going on
	CreatedAt  time.Time // of the skip
}
