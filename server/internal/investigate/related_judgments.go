package investigate

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/textutil"
)

// Judgment is one stored judgment of an investigation about a concurrent incident, with what came of it.
type Judgment struct {
	ReportID   int64    `json:"report_id"`
	IncidentID int64    `json:"incident_id"`
	GroupID    int64    `json:"group_id"`
	InGroup    bool     `json:"in_group"` // was a member of the group when judged
	Relation   string   `json:"relation"`
	Reason     string   `json:"reason"`
	ReasonCode string   `json:"reason_code,omitempty"`
	Refs       []string `json:"refs"`
	// Effect is what the platform did: attached (put into the group), suggest_remove (a person is
	// asked to take it out), suggest_attach (judged related but in another fault; a person decides), or "".
	// suggest_attach also covers judgments of a relation without checkable evidence.
	Effect        string     `json:"effect"`
	Decision      string     `json:"decision"` // accepted, dismissed, reverted, or "" while nobody decided
	DecidedByName string     `json:"decided_by_name"`
	DecidedAt     *time.Time `json:"decided_at"`
	CreatedAt     time.Time  `json:"created_at"`
	// Incident is the incident as it is now, for the console; empty when it is gone.
	Incident *incidents.Incident `json:"incident,omitempty"`
}

// observedEvidence is the evidence an investigation observed for judging other related to the incident
// it investigates (investigated): the first of refs that cites a successful call of the run which, traced
// to the call that produced it (origin), observed the system (observes) and recorded targets for both
// incidents' objects (only other's, when investigated names none). A target with a conflicting known
// scope cannot corroborate that incident. With no corroboration the judgment stays a suggestion.
func observedEvidence(refs []string, byRef map[string]agent.Step, other, investigated incidents.Incident) *incidents.Reason {
	peer, main := incidentScope(other), incidentScope(investigated)
	if len(peer.names) == 0 {
		return nil
	}
	for _, ref := range refs {
		step, ok := byRef[ref]
		if !ok {
			continue
		}
		source, ok := origin(step, byRef)
		if !ok || !observes(source) || !peer.overlaps(source.Span) || !main.overlaps(source.Span) {
			continue
		}
		if source.Span == nil && (!peer.start.IsZero() || !main.start.IsZero()) {
			continue
		}
		if peer.matches(source.Targets) && (len(main.names) == 0 || main.matches(source.Targets)) {
			return &incidents.Reason{Code: incidents.EvidenceObserved, Params: map[string]any{"ref": ref, "tool": source.Name}}
		}
	}
	return nil
}

func observedInScope(source agent.Step, labels map[string]string, names []string) bool {
	return (EvidenceScope{names: names, labels: labels}).matches(source.Targets)
}

// pendingJudgments holds only decisions made from the run. Membership, any competing
// investigation and fusion evidence are checked again under the groups' lock at publication.
type pendingJudgments struct {
	groupID, investigated int64
	entries               []relatedEntry
	inGroup, attachable   map[int64]bool
	byRef                 map[string]agent.Step
	suggestOnly           bool
}

func prepareRelated(final json.RawMessage, steps []agent.Step, run *concurrentRun, suggestOnly bool) (pendingJudgments, []Gap) {
	entries := decodeRelated(final, run)
	view, ok := run.latest()
	known := run.shown()
	if !ok && len(known) == 0 {
		return pendingJudgments{}, nil
	}
	inGroup := map[int64]bool{}
	for _, a := range view.InGroup {
		inGroup[a.ID] = true
	}
	run.mu.Lock()
	for _, id := range run.injected {
		inGroup[id] = true
	}
	run.mu.Unlock()
	byRef, _ := citable(steps)
	seen := map[int64]bool{}
	valid := make([]relatedEntry, 0, len(entries))
	for _, e := range entries {
		if e.Batch && (e.IncidentID == 0 || e.Relation != RelationUnrelated && e.Relation != RelationUnknown || inGroup[e.IncidentID]) {
			continue
		}
		if seen[e.IncidentID] || !known[e.IncidentID] || e.IncidentID == view.Investigated {
			continue
		}
		if !slices.Contains(relations, e.Relation) || strings.TrimSpace(e.Reason) == "" ||
			slices.ContainsFunc(e.Refs, func(ref string) bool {
				_, ok := byRef[ref]
				return !ok
			}) {
			continue
		}
		seen[e.IncidentID] = true
		valid = append(valid, e)
	}
	var unaccounted, unaccountedOutside int
	missingMemberReasonCode := "not_accounted"
	if suggestOnly {
		missingMemberReasonCode = "not_assessed"
	}
	for id := range inGroup {
		if id != view.Investigated && !seen[id] {
			valid = append(valid, relatedEntry{IncidentID: id, Relation: RelationUnknown, ReasonCode: missingMemberReasonCode})
			unaccounted++
		}
	}
	for id := range run.shownOutside() {
		if id != view.Investigated && !seen[id] {
			valid = append(valid, relatedEntry{IncidentID: id, Relation: RelationUnknown, ReasonCode: "not_assessed"})
			unaccountedOutside++
		}
	}
	var gaps []Gap
	if unaccounted > 0 && !suggestOnly {
		gaps = append(gaps, Gap{Code: "group_unaccounted", Params: map[string]any{"count": unaccounted}})
	}
	if unaccountedOutside > 0 {
		gaps = append(gaps, Gap{Code: "outside_unaccounted", Params: map[string]any{"count": unaccountedOutside}})
	}
	attachable := map[int64]bool{}
	if !suggestOnly && view.GroupID != 0 {
		for _, e := range valid {
			if !inGroup[e.IncidentID] && (e.Relation == RelationCause || e.Relation == RelationSymptom) && run.prefetched(e.IncidentID) {
				attachable[e.IncidentID] = true
			}
		}
	}
	return pendingJudgments{
		groupID: view.GroupID, investigated: view.Investigated, entries: valid, inGroup: inGroup,
		attachable: attachable, byRef: byRef, suggestOnly: suggestOnly,
	}, gaps
}

// saveRelated commits judgments, any resulting moves and the covered reports with the
// investigation itself. For recovered drafts only the submitted judgments count as seen.
func (m *Module) saveRelated(ctx context.Context, tx pgx.Tx, reportID int64, p pendingJudgments, attach incidents.InvestigationAttach) ([]int64, error) {
	var investigated incidents.Incident
	episodes := map[int64]time.Time{}
	if attach != nil {
		var err error
		investigated, err = m.incidents.IncidentIn(ctx, tx, p.investigated)
		if err != nil && !errors.Is(err, incidents.ErrNotFound) {
			return nil, err
		}
		if len(p.attachable) > 0 {
			// Reopenings keep the incident ID. Check both current episodes under
			// the groups' lock, including a recurrence since the prefetch.
			ids := []int64{p.investigated}
			for id := range p.attachable {
				ids = append(ids, id)
			}
			rows, err := tx.Query(ctx, `SELECT incident_id, max(started_at) FROM incident_episodes
				WHERE incident_id = ANY($1) GROUP BY incident_id`, ids)
			if err != nil {
				return nil, fmt.Errorf("read related episodes: %w", err)
			}
			var id int64
			var at time.Time
			if _, err := pgx.ForEachRow(rows, []any{&id, &at}, func() error {
				episodes[id] = at
				return nil
			}); err != nil {
				return nil, fmt.Errorf("read related episodes: %w", err)
			}
			investigated.StartedAt = cmp.Or(episodes[p.investigated], investigated.StartedAt)
		}
	}
	var written []int64
	for _, e := range p.entries {
		id := e.IncidentID
		var inc incidents.Incident
		effect := ""
		switch {
		case p.groupID == 0:
		case p.inGroup[id] && e.Relation == RelationUnrelated:
			effect = "suggest_remove"
		case !p.inGroup[id] && (e.Relation == RelationCause || e.Relation == RelationSymptom):
			effect = "suggest_attach"
			if m.incidents != nil {
				var err error
				inc, err = m.incidents.IncidentIn(ctx, tx, id)
				if err != nil && !errors.Is(err, incidents.ErrNotFound) {
					return nil, err
				}
			}
		}
		refs, _ := json.Marshal(orEmpty(e.Refs))
		reason := textutil.ClipRunes(e.Reason, maxText)
		tag, err := tx.Exec(ctx, `INSERT INTO investigation_related (report_id, incident_id, group_id, in_group, relation, reason, reason_code, refs, effect, source_group)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) ON CONFLICT (report_id, incident_id) DO NOTHING`,
			reportID, id, p.groupID, p.inGroup[id], e.Relation, reason, e.ReasonCode, string(refs), effect, inc.GroupID)
		if err != nil {
			return nil, fmt.Errorf("save related judgment: %w", err)
		}
		if tag.RowsAffected() == 0 {
			continue // A judgment from an earlier version may already have been acted upon.
		}
		if p.suggestOnly && e.ReasonCode == "" {
			written = append(written, id)
		}
		if attach == nil || !p.attachable[id] || investigated.GroupID != p.groupID || inc.ID == 0 || inc.Status == incidents.StatusClosed {
			continue
		}
		inc.StartedAt = cmp.Or(episodes[id], inc.StartedAt)
		observed := observedEvidence(e.Refs, p.byRef, inc, investigated)
		if len(e.Refs) > 0 && observed == nil {
			// An uncorroborated citation stays a suggestion even if fusion
			// could otherwise attach the pair using topology alone.
			continue
		}
		// Serialize with claim: one active report per incident. Never move a running
		// automatic investigation or skip a manual one.
		var status string
		err = tx.QueryRow(ctx, `SELECT status FROM investigation_reports WHERE incident_id = $1
			AND trigger = 'auto' AND status IN ('queued', 'investigating') FOR UPDATE`, id).Scan(&status)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("lock related investigation: %w", err)
		}
		if status == StatusInvestigating {
			continue
		}
		fromGroup, evidence, err := attach(tx, id, p.groupID, reportID, e.Relation, observed)
		if err != nil {
			return nil, fmt.Errorf("attach incident judged related: %w", err)
		}
		if evidence == nil {
			continue
		}
		if err := auth.AuditDetailIn(ctx, tx, investigator.Username, "incident.group_attach_ai",
			fmt.Sprintf("incident:%d group:%d->%d", id, fromGroup, p.groupID),
			map[string]any{"report": reportID, "relation": e.Relation, "reason": reason, "evidence": evidence}); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE investigation_related SET effect = 'attached' WHERE report_id = $1 AND incident_id = $2`, reportID, id); err != nil {
			return nil, fmt.Errorf("mark related judgment attached: %w", err)
		}
		if status == StatusQueued {
			if _, err := tx.Exec(ctx, `UPDATE investigation_reports SET status = 'skipped', reason_code = 'covered', reason = $2, finished_at = now()
				WHERE incident_id = $1 AND trigger = 'auto' AND status = 'queued'`,
				id, fmt.Sprintf("已并入故障组 #%d，由该组的调查覆盖", p.groupID)); err != nil {
				return nil, fmt.Errorf("skip covered investigation: %w", err)
			}
		}
	}
	return written, nil
}

const judgmentColumns = `report_id, incident_id, group_id, in_group, relation, reason, reason_code, refs, effect, decision, decided_by_name, decided_at, created_at`

func scanJudgments(rows pgx.Rows) ([]Judgment, error) {
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Judgment, error) {
		var j Judgment
		var refs []byte
		err := row.Scan(&j.ReportID, &j.IncidentID, &j.GroupID, &j.InGroup, &j.Relation, &j.Reason, &j.ReasonCode, &refs, &j.Effect, &j.Decision, &j.DecidedByName, &j.DecidedAt, &j.CreatedAt)
		if err == nil {
			err = json.Unmarshal(refs, &j.Refs)
		}
		return j, err
	})
}

// Judgments lists the judgments made since a time, oldest first, with what people decided of them:
// the material a case library learns from.
func (m *Module) Judgments(ctx context.Context, since time.Time, limit int) ([]Judgment, error) {
	rows, err := m.pool.Query(ctx, `SELECT `+judgmentColumns+` FROM investigation_related WHERE created_at >= $1 ORDER BY created_at, report_id, incident_id LIMIT $2`, since, limit)
	if err != nil {
		return nil, fmt.Errorf("list judgments: %w", err)
	}
	out, err := scanJudgments(rows)
	if err != nil {
		return nil, fmt.Errorf("list judgments: %w", err)
	}
	return orEmpty(out), nil
}

// related answers GET {id}/related: the judgments of a report, with each incident as it is now.
func (m *Module) related(w http.ResponseWriter, r *http.Request, raw string) {
	id, ok := idParam(w, raw, "investigate.report_not_found", "报告不存在")
	if !ok {
		return
	}
	rows, err := m.pool.Query(r.Context(), `SELECT `+judgmentColumns+` FROM investigation_related WHERE report_id = $1 ORDER BY incident_id`, id)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	items, err := scanJudgments(rows)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	for i := range items {
		if m.incidents == nil {
			break
		}
		if inc, err := m.incidents.Incident(r.Context(), items[i].IncidentID); err == nil {
			items[i].Incident = &inc
		}
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": orEmpty(items)})
}

// judgments answers GET /judgments?since=RFC3339&limit=n.
func (m *Module) judgments(w http.ResponseWriter, r *http.Request, _ auth.User) {
	since := time.Now().Add(-30 * 24 * time.Hour)
	if raw := r.URL.Query().Get("since"); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "investigate.since_invalid", "since 应为 RFC3339 时间")
			return
		}
		since = t
	}
	limit := 500
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = min(n, 5000)
		}
	}
	items, err := m.Judgments(r.Context(), since, limit)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

// decide answers POST {id}/related/{incident}/{action}: a person accepts a proposal (takes the
// incident out of the group, or puts it in), dismisses it, or reverts an incident the investigation
// put into the group (takes it out again).
func (m *Module) decide(w http.ResponseWriter, r *http.Request, user auth.User, action string) {
	id, ok := idParam(w, r.PathValue("id"), "investigate.report_not_found", "报告不存在")
	if !ok {
		return
	}
	incidentID, ok := idParam(w, r.PathValue("incident"), "investigate.judgment_not_found", "没有这条判断")
	if !ok {
		return
	}
	ctx := context.WithoutCancel(r.Context())
	allowed := map[string][]string{"accept": {"suggest_remove", "suggest_attach"}, "dismiss": {"suggest_remove", "suggest_attach"}, "revert": {"attached"}}[action]
	decision := map[string]string{"accept": "accepted", "dismiss": "dismissed", "revert": "reverted"}[action]
	errStale := errors.New("这条建议记录不全，已过时，请重新判断")
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		// Publication takes the groups' lock before writing judgments. Take it in
		// the same order here when the decision also changes group membership.
		if m.incidents != nil && action != "dismiss" {
			if err := m.incidents.LockGroupsIn(ctx, tx); err != nil {
				return err
			}
		}
		var groupID, sourceGroup int64
		var effect string
		if err := tx.QueryRow(ctx, `SELECT group_id, source_group, effect FROM investigation_related
			WHERE report_id = $1 AND incident_id = $2 AND decision = '' AND effect = ANY($3) FOR UPDATE`,
			id, incidentID, allowed).Scan(&groupID, &sourceGroup, &effect); err != nil {
			return err
		}
		if action == "accept" && effect == "suggest_attach" && sourceGroup == 0 {
			return errStale
		}
		if m.incidents != nil && action != "dismiss" {
			var err error
			switch {
			case action == "accept" && effect == "suggest_attach":
				err = m.incidents.MoveToGroupIn(ctx, tx, incidentID, groupID, sourceGroup, user)
			default:
				err = m.incidents.RemoveFromGroupIn(ctx, tx, incidentID, groupID, user)
			}
			if err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE investigation_related SET decision = $3, decided_by_name = $4, decided_at = now()
			WHERE report_id = $1 AND incident_id = $2`,
			id, incidentID, decision, cmp.Or(user.DisplayName, user.Username)); err != nil {
			return err
		}
		return auth.AuditIn(ctx, tx, user.Username, "investigation.related_"+action, fmt.Sprintf("investigation:%d incident:%d", id, incidentID))
	})
	if errors.Is(err, errStale) {
		httpapi.WriteErrorCode(w, http.StatusConflict, "investigate.judgment_stale", err.Error())
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		httpapi.WriteErrorCode(w, http.StatusConflict, "investigate.judgment_decided", "这条判断已经处理过，或不能这样处理")
		return
	}
	if err != nil {
		if code, isConflict := incidents.ConflictCode(err); isConflict {
			httpapi.WriteErrorCode(w, http.StatusConflict, "incidents."+code, err.Error())
		} else if errors.Is(err, incidents.ErrNotFound) || errors.Is(err, incidents.ErrGroupNotFound) {
			httpapi.WriteErrorCode(w, http.StatusNotFound, "investigate.judgment_stale", "事件或故障组已不存在")
		} else {
			httpapi.Fail(m.log, w, r, err)
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
