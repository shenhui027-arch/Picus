package investigate

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/llm"
)

// One investigation per fault group. Automatic investigations are started for a fault group, not for
// each of its incidents: one report after a short wait for related alerts to arrive. The budget
// and the concurrency therefore count groups. What happens when an incident joins depends on
// where the group's investigation is:
//   - none yet: the group is admitted (enabled, severity by the group's most severe member, not only
//     flapping members, a model, the hourly budget) and queued after the convergence wait, giving
//     groups made up of flapping members time to recover;
//   - waiting or running: nothing is queued; a running one is told about the new member, as data;
//   - finished: arriving members are shown as outside the report's coverage.
//
// A reopened incident whose group has no investigation waiting or running is admitted again: the
// earlier investigation was of an earlier episode. Manual investigations are not limited by any of
// this but get the same group context.

const (
	// DefaultConvergenceWait and DefaultConvergenceWaitP1 apply unless SetGrouping says otherwise.
	DefaultConvergenceWait   = 45 * time.Second
	DefaultConvergenceWaitP1 = 20 * time.Second
	DefaultImpactObjects     = 3
	DefaultImpactSeverity    = "P2"

	// reasonConverging is the reason code of a group investigation waiting for related alerts.
	reasonConverging = "converging"

	// paramAdmitted says on an automatic report which rule let it in: admittedSeverity (the group's
	// severity is on), admittedImpact (it reaches an entry service, paramImpact holds how),
	// admittedObjects (it spans paramObjects distinct objects) or admittedPersist (persist.go).
	paramAdmitted    = "admitted"
	paramImpact      = "impact"
	paramObjects     = "objects"
	admittedSeverity = "severity"
	admittedImpact   = "impact_severity"
	admittedObjects  = "impact_objects"
	admittedPersist  = "persist_after"
	// admittedEscalated: a member more severe than any the group's finished investigation covered
	// joined afterwards; paramEscalatedFrom is that investigation, paramEscalatedBy the member.
	admittedEscalated  = "escalated"
	paramEscalatedFrom = "escalated_from"
	paramEscalatedBy   = "escalated_by"
)

// SetGrouping sets the convergence waits. Call it before the queue starts.
func (m *Module) SetGrouping(wait, waitP1 time.Duration) {
	m.convergence, m.convergenceP1 = max(wait, 0), max(waitP1, 0)
}

// groupReport is an automatic report of a group or its members.
type groupReport struct {
	ID         int64
	IncidentID int64
	Status     string
	CreatedAt  time.Time
	FinishedAt *time.Time
	GroupID    int64
	Object     string // what the report concluded is at fault; "" without a root cause
}

func (r groupReport) active() bool {
	return r.Status == StatusQueued || r.Status == StatusInvestigating
}

// groupReports lists automatic reports, newest first. Reports belong to the group
// they were queued for; reports with no group or a deleted group follow their incident's current
// group only if created at or after it started. A zero groupID looks up reports by incident only.
func groupReports(ctx context.Context, db llm.Querier, groupID int64, incidentIDs []int64) ([]groupReport, error) {
	rows, err := db.Query(ctx, `SELECT id, incident_id, status, created_at, finished_at, group_id, COALESCE(object, '') FROM investigation_reports
		WHERE trigger = 'auto' AND CASE WHEN $2::bigint = 0 THEN incident_id = ANY($1)
		ELSE group_id = $2 OR (incident_id IN (SELECT m.incident_id FROM fault_group_members m WHERE m.group_id = $2)
			AND (group_id = 0 OR NOT EXISTS (SELECT 1 FROM fault_groups g WHERE g.id = investigation_reports.group_id))
			AND investigation_reports.created_at >= (SELECT started_at FROM fault_groups WHERE id = $2)) END
		ORDER BY id DESC`, incidentIDs, groupID)
	if err != nil {
		return nil, fmt.Errorf("list group reports: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[groupReport])
	if err != nil {
		return nil, fmt.Errorf("list group reports: %w", err)
	}
	return out, nil
}

// reportGroupID reads the group a report was queued for.
func reportGroupID(ctx context.Context, db llm.Querier, reportID int64) (int64, error) {
	var groupID int64
	if err := db.QueryRow(ctx, `SELECT group_id FROM investigation_reports WHERE id = $1`, reportID).Scan(&groupID); err != nil {
		return 0, fmt.Errorf("read report group: %w", err)
	}
	return groupID, nil
}

// reportGroup is the group a group investigation is of: the one it was queued for, or (that group
// merged away, or none recorded) the one its incident is in now. tx may be nil.
func (m *Module) reportGroup(ctx context.Context, tx pgx.Tx, report Report) (*incidents.Group, error) {
	var db llm.Querier = m.pool
	if tx != nil {
		db = tx
	}
	gid, err := reportGroupID(ctx, db, report.ID)
	if err != nil {
		return nil, err
	}
	var g *incidents.Group
	if tx != nil {
		g, err = m.incidents.GroupByIDIn(ctx, tx, gid)
	} else {
		g, err = m.incidents.GroupByID(ctx, gid)
	}
	if err != nil || g != nil {
		return g, err
	}
	if tx != nil {
		return m.incidents.GroupIn(ctx, tx, report.IncidentID)
	}
	return m.incidents.GroupOf(ctx, report.IncidentID)
}

func memberIDs(g *incidents.Group) []int64 {
	out := make([]int64, 0, len(g.Members))
	for _, m := range g.Members {
		out = append(out, m.ID)
	}
	return out
}

func member(g *incidents.Group, id int64) *incidents.GroupMember {
	for i := range g.Members {
		if g.Members[i].ID == id {
			return &g.Members[i]
		}
	}
	return nil
}

// investigationTarget is the member a group investigation runs on: the primary unless it ended
// before the member going on (the trigger, else another) began this round, then that member. A
// primary still in an earlier round would anchor the investigation to that round's times.
func investigationTarget(g *incidents.Group, trigger int64) int64 {
	going := func(gm *incidents.GroupMember) bool {
		return gm != nil && (gm.Status == incidents.StatusFiring || gm.Status == incidents.StatusAcknowledged)
	}
	primary := member(g, g.PrimaryID)
	if primary == nil || going(primary) {
		return g.PrimaryID
	}
	current := member(g, trigger)
	for i := 0; !going(current) && i < len(g.Members); i++ {
		current = &g.Members[i]
	}
	if !going(current) || current.EpisodeStartedAt == nil || primary.ResolvedAt == nil || !primary.ResolvedAt.Before(*current.EpisodeStartedAt) {
		return g.PrimaryID
	}
	return current.ID
}

// onGroupChange is onChange for an incident opened, reopened or regrouped: it runs inside the
// transaction that made the change, so it only writes rows and queues jobs.
func (m *Module) onGroupChange(ctx context.Context, tx pgx.Tx, change incidents.Change) error {
	inc := change.Incident
	var group *incidents.Group
	if m.incidents != nil {
		g, err := m.incidents.GroupIn(ctx, tx, inc.ID)
		if err != nil {
			return err
		}
		group = g
	}
	if group == nil || len(group.Members) == 0 {
		// Without a group (not expected): the incident is its own.
		group = &incidents.Group{PrimaryID: inc.ID, Severity: inc.Severity,
			Members: []incidents.GroupMember{{Incident: inc}}}
	}
	if group.PrimaryID == 0 {
		group.PrimaryID = inc.ID
	}
	reports, err := groupReports(ctx, tx, group.ID, []int64{inc.ID})
	if err != nil {
		return err
	}
	if change.Kind == incidents.ChangeRegrouped {
		reports = slices.DeleteFunc(reports, func(r groupReport) bool {
			return r.IncidentID == inc.ID && r.GroupID != group.ID
		})
	}
	if i := slices.IndexFunc(reports, groupReport.active); i >= 0 {
		active := reports[i]
		// The investigated incident itself coming back is a new episode the run has not seen either.
		if active.Status == StatusInvestigating && (active.IncidentID != inc.ID || change.Kind == incidents.ChangeReopened) {
			return m.queue.InsertTx(ctx, tx, groupNoteArgs{ReportID: active.ID, IncidentID: inc.ID, Reopened: change.Kind == incidents.ChangeReopened}, insertOpts)
		}
		// A member that does not flap ends the wait for the flapping ones to recover.
		if active.Status == StatusQueued && !allFlapping(group) {
			_, err := tx.Exec(ctx, `UPDATE investigation_reports SET retry_at = LEAST(retry_at, $2) WHERE id = $1 AND status = 'queued'`,
				active.ID, time.Now().Add(m.wait(group)))
			return err
		}
		return nil
	}
	// An arrival in an already investigated group stays outside that report's coverage, unless the
	// fault escalated: it is more severe than every member that report covered, which is investigated
	// again. A reopened incident in a group that had ended starts a new fault episode.
	var extra map[string]any
	if slices.ContainsFunc(reports, func(r groupReport) bool { return r.Status != StatusSkipped }) &&
		(change.Kind != incidents.ChangeReopened || othersGoingOn(group, inc.ID)) {
		from, ok := escalated(group, reports, inc)
		if !ok {
			return nil
		}
		extra = map[string]any{paramAdmitted: admittedEscalated, paramEscalatedFrom: from, paramEscalatedBy: inc.ID}
	}
	gm := member(group, inc.ID)
	if gm == nil {
		gm, err = m.incidents.GroupMemberIn(ctx, tx, group.ID, inc.ID)
		if err != nil || gm == nil {
			return err
		}
	}
	episodeStart := gm.StartedAt
	if gm.EpisodeStartedAt != nil {
		episodeStart = *gm.EpisodeStartedAt
	}
	return m.admit(ctx, tx, group, inc.ID, episodeStart, extra)
}

// escalated reports whether inc, going on, escalates the fault past the group's latest finished
// investigation, and which investigation that was. Only a member that investigation did not cover
// (it joined after it finished) can: one more severe than every member it covered, or one as severe
// as the most severe of them on another instance of a component it covered while one of them still
// goes on, the fault spreading as when a second node of a quorum goes down. Callers and callees
// alerting in turn are the fault's propagation, not a spread, and the object the report already
// named as the cause is explained.
func escalated(g *incidents.Group, reports []groupReport, inc incidents.Incident) (int64, bool) {
	if inc.Status != incidents.StatusFiring && inc.Status != incidents.StatusAcknowledged {
		return 0, false
	}
	i := slices.IndexFunc(reports, func(r groupReport) bool { return r.Status != StatusSkipped && r.FinishedAt != nil })
	if i < 0 {
		return 0, false
	}
	last := reports[i]
	covered := ""
	objects := map[[2]string]bool{}
	services := map[string]bool{}
	goingOn := false
	for _, gm := range g.Members {
		if gm.JoinedAt.After(*last.FinishedAt) {
			continue
		}
		if gm.ID == inc.ID {
			return 0, false // it was covered: coming back is the same fault
		}
		if covered == "" || gm.Severity < covered {
			covered = gm.Severity
		}
		objects[[2]string{gm.ObjectKind, gm.Object}] = true
		if svc := strings.ToLower(strings.TrimSpace(gm.Service)); svc != "" {
			services[svc] = true
		}
		goingOn = goingOn || gm.Status == incidents.StatusFiring || gm.Status == incidents.StatusAcknowledged
	}
	if covered == "" {
		return 0, false
	}
	if inc.Severity < covered {
		return last.ID, true
	}
	explained := last.Object != "" && (sameObject(last.Object, inc.Object) ||
		strings.HasPrefix(strings.ToLower(last.Object), strings.ToLower(inc.Object)+"@"))
	spread := inc.Severity == covered && goingOn && inc.Object != "" && !explained &&
		!objects[[2]string{inc.ObjectKind, inc.Object}] && services[strings.ToLower(strings.TrimSpace(inc.Service))]
	return last.ID, spread
}

// allFlapping says whether every member of the group flaps: it is investigated only once its round
// outlasts what its flapping rounds lasted.
func allFlapping(g *incidents.Group) bool {
	return len(g.Members) > 0 && !slices.ContainsFunc(g.Members, func(gm incidents.GroupMember) bool { return !gm.Flapping.Flapping })
}

// othersGoingOn says whether a member of the group other than id is still firing or acknowledged.
func othersGoingOn(g *incidents.Group, id int64) bool {
	return slices.ContainsFunc(g.Members, func(gm incidents.GroupMember) bool {
		return gm.ID != id && (gm.Status == incidents.StatusFiring || gm.Status == incidents.StatusAcknowledged)
	})
}

// activeSeverity is the most severe level among the members still going on (the group's own when none
// is): a P1 that recovered does not make a later P3 of its group a P1 fault.
func activeSeverity(g *incidents.Group) string {
	severity := ""
	for _, gm := range g.Members {
		if gm.Status != incidents.StatusFiring && gm.Status != incidents.StatusAcknowledged {
			continue
		}
		if severity == "" || gm.Severity < severity {
			severity = gm.Severity
		}
	}
	if severity == "" {
		return g.Severity
	}
	return severity
}

// effectiveSeverity is activeSeverity, raised to the impact severity when the group reaches its users.
func (m *Module) effectiveSeverity(g *incidents.Group) string {
	severity := activeSeverity(g)
	if g.Impact != nil && m.impactSeverity != "" {
		return min(severity, m.impactSeverity)
	}
	return severity
}

// admit queues an automatic investigation or records why the trigger's episode was skipped.
// extra, when set, says why a group already investigated is admitted again (admittedEscalated).
func (m *Module) admit(ctx context.Context, tx pgx.Tx, group *incidents.Group, trigger int64, episodeStart time.Time, extra map[string]any) error {
	settings, err := loadSettings(ctx, tx)
	if err != nil {
		return err
	}
	var code, reason string
	skipParams := "{}"
	episode := episodeStart.UTC().Format(time.RFC3339Nano)
	severity := activeSeverity(group)
	admittedBySeverity := slices.Contains(settings.Severities, severity)
	admittedByImpact := !admittedBySeverity && slices.Contains(settings.Severities, m.effectiveSeverity(group))
	// The same alert back on its own soon after an investigation found it reflects no fault: the
	// answer would be the same. An escalation, or other members going on, is investigated as usual.
	var noFault *noFaultReport
	if settings.Enabled && extra == nil && !othersGoingOn(group, trigger) {
		if noFault, err = recentNoFault(ctx, tx, trigger); err != nil {
			return err
		}
	}
	switch {
	case !settings.Enabled:
		code, reason = "disabled", "自动调查已整体关闭，所以没有自动调查。需要时可以点「发起调查」"
	case !admittedBySeverity && !admittedByImpact && !m.wide(group):
		format := "%s 级别的事件没有开启自动调查，所以没有自动调查。需要时可以点「发起调查」"
		if m.impactSeverity != "" {
			format = "%s 级别的事件没有开启自动调查，组里也没有看到影响入口服务的迹象，所以没有自动调查。需要时可以点「发起调查」"
			skipParams = `{"variant":"impact"}`
		}
		code, reason = "severity_off", fmt.Sprintf(format, severity)
		if m.persistAfter > 0 && persistable(severity, settings.Severities) {
			variant := "persist"
			format = "%s 级别的事件没有开启自动调查；持续 %d 分钟仍未恢复时会按故障组自动调查。需要时可以点「发起调查」"
			if m.impactSeverity != "" {
				variant = "impact_persist"
				format = "%s 级别的事件没有开启自动调查，组里也没有看到影响入口服务的迹象；持续 %d 分钟仍未恢复时会按故障组自动调查。需要时可以点「发起调查」"
			}
			minutes := int(m.persistAfter / time.Minute)
			reason = fmt.Sprintf(format, severity, minutes)
			encoded, _ := json.Marshal(map[string]any{"variant": variant, paramPersistMinutes: minutes})
			skipParams = string(encoded)
		}
	case noFault != nil:
		minutes := max(int(time.Since(noFault.finishedAt)/time.Minute), 1)
		code = "recent_no_fault"
		reason = fmt.Sprintf("这条告警 %d 分钟前刚调查过，结论是没有故障（报告 #%d），所以这次没有自动调查。需要时可以点「发起调查」", minutes, noFault.id)
		encoded, _ := json.Marshal(map[string]any{"report": noFault.id, "minutes": minutes})
		skipParams = string(encoded)
	default:
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(autoLock)); err != nil {
			return err
		}
		if settings, err = loadSettings(ctx, tx); err != nil {
			return err
		}
		if settings.UsedThisHour >= settings.MaxPerHour {
			code, reason = "storm", fmt.Sprintf("最近一小时自动调查已达 %d 次上限，所以没有自动调查。需要时可以点「发起调查」", settings.MaxPerHour)
			break
		}
		var earliest time.Time
		params := map[string]any{}
		if allFlapping(group) {
			earliest = episodeStart.Add(group.FlappingDuration)
			params["flapping_trigger"] = trigger
			params["episode_started_at"] = episode
		}
		switch {
		case admittedBySeverity:
			params[paramAdmitted] = admittedSeverity
		case admittedByImpact:
			params[paramAdmitted] = admittedImpact
			params[paramImpact] = group.Impact
		default:
			params[paramAdmitted] = admittedObjects
			params[paramObjects] = objectCount(group)
		}
		maps.Copy(params, extra)
		_, err = m.queueGroup(ctx, tx, group, trigger, params, earliest)
		return err
	}
	// Group changes are serialized. The episode also identifies a skip when the alert clock is ahead.
	_, err = tx.Exec(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, reason_code, reason, language, reason_params, created_at)
		SELECT $1, 'auto', 'skipped', $3, $4, $5, jsonb_build_object('episode_started_at', $6::text) || $7::jsonb, clock_timestamp()
		WHERE NOT EXISTS (SELECT 1 FROM investigation_reports
		                   WHERE incident_id = $1 AND (reason_params->>'episode_started_at' = $6
		                        OR reason_params->>'episode_started_at' IS NULL AND created_at >= $2))`,
		trigger, episodeStart, code, reason, m.language, episode, skipParams)
	return err
}

// noFaultQuiet is how long an investigation that found an alert reflects no fault keeps the same
// alert, back on its own, from being investigated automatically again.
const noFaultQuiet = 2 * time.Hour

type noFaultReport struct {
	id         int64
	finishedAt time.Time
}

// EffectiveVerdictSQL keeps candidates and confirmed conclusions. Apply it after
// choosing the latest finished AI report so rejection cannot revive an older verdict.
const EffectiveVerdictSQL = `status IN ('awaiting_review', 'confirmed')`

// recentNoFault returns the incident's latest finished AI report only if its
// no-fault finding is still effective and within noFaultQuiet.
func recentNoFault(ctx context.Context, tx pgx.Tx, incidentID int64) (*noFaultReport, error) {
	var r noFaultReport
	err := tx.QueryRow(ctx, `SELECT id, finished_at FROM (
		SELECT id, finished_at, status, no_fault FROM investigation_reports
		WHERE incident_id = $1 AND manual_review IS NULL
		  AND finished_at > now() - make_interval(secs => $2) AND finished_at <= now()
		ORDER BY finished_at DESC, id DESC LIMIT 1
	) latest WHERE `+EffectiveVerdictSQL+` AND no_fault <> ''`, incidentID, noFaultQuiet.Seconds()).Scan(&r.id, &r.finishedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// wait is how long the group's investigation waits for related alerts.
func (m *Module) wait(group *incidents.Group) time.Duration {
	if activeSeverity(group) == "P1" {
		return m.convergenceP1
	}
	return m.convergence
}

// queueGroup queues a group investigation to start after the convergence wait and no earlier than earliest.
// It returns false when the target already has one waiting or running (a person's, which then covers the group).
// The insert must not fail on that: it runs in the incident's transaction.
func (m *Module) queueGroup(ctx context.Context, tx pgx.Tx, group *incidents.Group, trigger int64, params map[string]any, earliest time.Time) (queued bool, err error) {
	at := time.Now().Add(m.wait(group))
	if earliest.After(at) {
		at = earliest
	}
	if params == nil {
		params = map[string]any{}
	}
	params["group"] = group.ID
	encoded, _ := json.Marshal(params)
	target := investigationTarget(group, trigger)
	var id int64
	err = tx.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, reason_code, language, retry_at, reason_params, group_id)
		VALUES ($1, 'auto', 'queued', $2, $3, $4, $5, $6)
		ON CONFLICT (incident_id) WHERE status IN ('queued', 'investigating') DO NOTHING RETURNING id`,
		target, reasonConverging, m.language, at, string(encoded), group.ID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("queue group investigation: %w", err)
	}
	return true, m.queue.InsertTx(ctx, tx, runArgs{ReportID: id}, &jobs.InsertOpts{MaxAttempts: insertOpts.MaxAttempts, ScheduledAt: at})
}

// over says whether what an automatic investigation would look at has ended: the incident, or, for
// one in a fault group, every incident of the group.
func over(d incidentDetail) bool {
	status := d.Incident.Status
	if d.Group != nil {
		status = d.Group.Status
	}
	return status == incidents.StatusResolved || status == incidents.StatusClosed
}

// repoint moves a waiting group investigation to the group's primary when it changed during the
// wait, unless the new primary already has an investigation waiting or running.
func repoint(ctx context.Context, db llm.Querier, r Report, primaryID int64) error {
	if primaryID == 0 || primaryID == r.IncidentID {
		return nil
	}
	_, err := db.Exec(ctx, `UPDATE investigation_reports SET incident_id = $2 WHERE id = $1 AND status = 'queued'
		AND NOT EXISTS (SELECT 1 FROM investigation_reports o WHERE o.incident_id = $2 AND o.status IN ('queued', 'investigating'))`,
		r.ID, primaryID)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return nil
	}
	if err != nil {
		return fmt.Errorf("move investigation %d to the group's primary: %w", r.ID, err)
	}
	return nil
}

// addSystemSteer queues what the system learned for the run of the report.
func (m *Module) addSystemSteer(reportID int64, note string, incidentID int64, episode time.Time) {
	m.mu.Lock()
	s := m.steering[reportID]
	if s != nil {
		s.noted = append(s.noted, notedEpisode{line: note, incidentID: incidentID, episode: episode})
	}
	m.mu.Unlock()
	if s != nil {
		s.steering.AddSystem(note)
	}
}

// SetImpactObjects sets how many distinct objects a fault group must span to be investigated whatever
// its severity (0: severity alone decides). Call it before the queue starts.
func (m *Module) SetImpactObjects(n int) { m.impactObjects = max(n, 0) }

// SetImpactSeverity sets the severity a fault group reaching its users (incidents.Group.Impact) is
// investigated at when its own is lower; "" turns that off. Call it before the queue starts.
func (m *Module) SetImpactSeverity(severity string) { m.impactSeverity = severity }

// objectCount counts distinct objects, falling back to services or incident IDs.
func objectCount(group *incidents.Group) int {
	objects := map[string]bool{}
	for _, gm := range group.Members {
		key := gm.ObjectKind + ":" + strings.ToLower(gm.Object)
		if gm.Object == "" {
			key = "service:" + strings.ToLower(gm.Service)
			if gm.Service == "" {
				key = fmt.Sprintf("incident:%d", gm.ID)
			}
		}
		objects[key] = true
	}
	return len(objects)
}

// wide says whether the group spans enough distinct objects to be investigated even when none of its
// incidents is severe enough on its own: many low-severity alerts on different objects at once
// (latency, backlog, host load) are often one real fault.
func (m *Module) wide(group *incidents.Group) bool {
	return m.impactObjects > 0 && objectCount(group) >= m.impactObjects
}

// escalationNote tells a run admitted because the fault escalated what the group's earlier
// investigation concluded and which member it did not cover, so it explains the escalation rather
// than repeating that conclusion. Empty for any other run or when the earlier report cannot be read.
func (m *Module) escalationNote(ctx context.Context, reportID int64, d incidentDetail) string {
	report, err := getReport(ctx, m.pool, reportID)
	if err != nil || report.ReasonParams[paramAdmitted] != admittedEscalated {
		return ""
	}
	fromID, _ := report.ReasonParams[paramEscalatedFrom].(float64)
	byID, _ := report.ReasonParams[paramEscalatedBy].(float64)
	earlier, err := getReport(ctx, m.pool, int64(fromID))
	if err != nil {
		m.log.Warn("read earlier investigation for escalation", "report", reportID, "earlier", int64(fromID), "error", err)
		return ""
	}
	conclusion := cmp.Or(strings.TrimSpace(earlier.RootCause), strings.TrimSpace(earlier.NoFault), "没有结论")
	by := fmt.Sprintf("#%d", int64(byID))
	if d.Group != nil {
		if gm := member(d.Group, int64(byID)); gm != nil {
			by = memberLine(d.Group, *gm, m.loc)
		}
	}
	return fmt.Sprintf("本组的上一次调查（#%d）已经结束，结论是：%s\n"+
		"那次调查结束后，故障升级或扩散，组里并入了它没有覆盖的事件：%s\n"+
		"故障在升级。这次要查清升级的原因和过程（例如更多节点失效、失去多数、影响扩大），不要只复述上一次的结论。",
		earlier.ID, conclusion, by)
}

type incidentStatusBatch struct {
	Statuses map[int64]string `json:"statuses"`
	Reasons  map[int64]string `json:"reasons,omitempty"`
}

// incidentStatuses prefers the latest own report, otherwise the latest covering group investigation.
func (m *Module) incidentStatuses(ctx context.Context, ids []int64) (incidentStatusBatch, error) {
	batch := incidentStatusBatch{Statuses: make(map[int64]string, len(ids)), Reasons: make(map[int64]string)}
	if len(ids) == 0 {
		return batch, nil
	}
	// As in groupReports, a report follows its incident after its original group disappears
	// only if it was created during the current group. Pending incidents have no own reports, so
	// the latest candidate can be shared across all pending incidents of that group.
	rows, err := m.pool.Query(ctx, `
		WITH own AS (
			SELECT requested.incident_id, latest.status, latest.reason_code
			FROM (SELECT DISTINCT unnest($1::bigint[]) AS incident_id) requested
			LEFT JOIN LATERAL (
				SELECT status, reason_code FROM investigation_reports
				WHERE incident_id = requested.incident_id ORDER BY id DESC LIMIT 1
			) latest ON true
		), pending AS (
			SELECT own.incident_id, gm.group_id, gm.joined_at
			FROM own JOIN fault_group_members gm ON gm.incident_id = own.incident_id
			WHERE $2::boolean AND own.status IS NULL AND gm.group_id <> 0
			  AND EXISTS (SELECT 1 FROM fault_group_members other
			              WHERE other.group_id = gm.group_id AND other.incident_id <> gm.incident_id)
		), group_reports AS (
			SELECT g.id AS group_id, g.primary_incident_id, last.id AS report_id
			FROM (SELECT DISTINCT group_id FROM pending) needed
			JOIN fault_groups g ON g.id = needed.group_id
			CROSS JOIN LATERAL (
				(SELECT id FROM investigation_reports
				 WHERE group_id = g.id AND group_id <> 0 AND trigger = 'auto' AND status <> $3
				 ORDER BY id DESC LIMIT 1)
				UNION ALL
				SELECT last_member.id FROM fault_group_members gm
				CROSS JOIN LATERAL (
					SELECT r.id FROM investigation_reports r
					WHERE r.incident_id = gm.incident_id AND r.trigger = 'auto' AND r.status <> $3
					  AND r.created_at >= g.started_at
					  AND (r.group_id = 0 OR NOT EXISTS (SELECT 1 FROM fault_groups old WHERE old.id = r.group_id))
					ORDER BY r.id DESC LIMIT 1
				) last_member
				WHERE gm.group_id = g.id
				ORDER BY id DESC LIMIT 1
			) last
		)
		SELECT incident_id, status, reason_code, NULL::timestamptz, NULL::jsonb, NULL::timestamptz, NULL::timestamptz
		FROM own WHERE status IS NOT NULL
		UNION ALL
		SELECT pending.incident_id, r.status, r.reason_code, r.started_at,
		       jsonb_build_object($4::text, r.reason_params -> $4::text, $5::text, r.reason_params -> $5::text),
		       pending.joined_at, COALESCE(
		           (SELECT e.started_at FROM incident_episodes e WHERE e.incident_id = pending.incident_id
		            ORDER BY e.id DESC LIMIT 1), i.started_at)
		FROM group_reports g
		JOIN investigation_reports r ON r.id = g.report_id
		JOIN pending ON pending.group_id = g.group_id
		JOIN incidents i ON i.id = pending.incident_id
		-- The primary is always present. Only other callers need GroupOf's member limit.
		WHERE i.id = g.primary_incident_id OR i.id IN (
			SELECT member.id FROM fault_group_members gm JOIN incidents member ON member.id = gm.incident_id
			WHERE gm.group_id = g.group_id
			ORDER BY (member.id IS NOT DISTINCT FROM g.primary_incident_id) DESC, member.started_at, member.id
			LIMIT 1000
		)`,
		ids, m.incidents != nil, StatusSkipped, paramSeen, paramSeenEpisodes)
	if err != nil {
		return incidentStatusBatch{}, fmt.Errorf("list investigation statuses: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var gm incidents.GroupMember
		var report Report
		var joinedAt *time.Time
		if err := rows.Scan(&gm.ID, &report.Status, &report.ReasonCode, &report.StartedAt, &report.ReasonParams, &joinedAt, &gm.EpisodeStartedAt); err != nil {
			return incidentStatusBatch{}, fmt.Errorf("list investigation statuses: %w", err)
		}
		if joinedAt != nil {
			gm.JoinedAt = *joinedAt
			if !looked(report, gm) {
				continue
			}
		}
		batch.Statuses[gm.ID] = report.Status
		if report.Status == StatusInconclusive && report.ReasonCode != "" {
			batch.Reasons[gm.ID] = report.ReasonCode
		}
	}
	if err := rows.Err(); err != nil {
		return incidentStatusBatch{}, fmt.Errorf("list investigation statuses: %w", err)
	}
	return batch, nil
}
