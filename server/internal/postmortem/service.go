package postmortem

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/incidents"
	"picus/internal/investigate"
	"picus/internal/knowledge"
	"picus/internal/llm"
	"picus/internal/pages"
	"picus/internal/textutil"
	"picus/internal/workflows"
)

// What the module needs from the others; each is the exported side of that module.
type Incidents interface {
	Incident(ctx context.Context, id int64) (incidents.Incident, error)
	IncidentIn(ctx context.Context, tx pgx.Tx, id int64) (incidents.Incident, error)
	Timeline(ctx context.Context, id int64) ([]incidents.TimelineEntry, error)
}

type Investigations interface {
	Conclusion(ctx context.Context, incidentID int64, match func(investigate.Report) bool) (investigate.Report, bool, error)
	ConclusionIn(ctx context.Context, tx pgx.Tx, incidentID int64, match func(investigate.Report) bool) (investigate.Report, bool, error)
	Corrections(ctx context.Context, incidentID int64) ([]investigate.Correction, error)
}

type Actions interface {
	ForIncident(ctx context.Context, incidentID int64) ([]actions.Request, error)
	ForIncidentIn(ctx context.Context, tx pgx.Tx, incidentID int64) ([]actions.Request, error)
}

type Workflows interface {
	RunsForIncident(ctx context.Context, incidentID int64) ([]workflows.Run, error)
	RunsForIncidentIn(ctx context.Context, tx pgx.Tx, incidentID int64) ([]workflows.Run, error)
}

type Topology interface {
	Impact(ctx context.Context, user auth.User, node string) (json.RawMessage, error)
}

type Knowledge interface {
	SaveCase(ctx context.Context, user auth.User, in knowledge.CaseInput) (knowledge.Document, error)
	CaseOf(ctx context.Context, incidentID, postmortemID int64) (knowledge.Document, bool, error)
}

type Models interface {
	Default(ctx context.Context, purpose string) (llm.Client, llm.Model, error)
	HasDefault(ctx context.Context, db llm.Querier, purpose string) (bool, error)
}

type Deps struct {
	Incidents      Incidents
	Investigations Investigations
	Actions        Actions
	Workflows      Workflows
	Topology       Topology
	Knowledge      Knowledge
	Models         Models
	Location       *time.Location
}

const maxConcurrentDrafts = 2

// Module serves /api/v1/postmortems.
type Module struct {
	pool       *pgxpool.Pool
	deps       Deps
	log        *slog.Logger
	draftSlots chan struct{}
	mu         sync.Mutex
	drafting   map[int64]struct{}
	pages      *pages.Service // nil: no report pages are published
	language   string         // the site's report language, for pages
}

func New(pool *pgxpool.Pool, deps Deps, log *slog.Logger) *Module {
	return &Module{
		pool: pool, deps: deps, log: log, draftSlots: make(chan struct{}, maxConcurrentDrafts),
		drafting: make(map[int64]struct{}),
	}
}

// refusal is a request the state of things does not allow; the code is what the console translates.
type refusal struct {
	status     int
	code, text string
}

func (e refusal) Error() string { return e.text }

var (
	errIncidentNotFound = refusal{http.StatusNotFound, "postmortem.incident_not_found", "事件不存在"}
	errPostmortemGone   = refusal{http.StatusNotFound, "postmortem.not_found", "复盘不存在"}
	errIncidentOpen     = refusal{http.StatusConflict, "postmortem.incident_open", "事件恢复或关闭后才能复盘"}
	errExists           = refusal{http.StatusConflict, "postmortem.exists", "这个事件已经有复盘了"}
	errConflict         = refusal{http.StatusConflict, "postmortem.conflict", "复盘已被其他人修改，请重新载入后再操作"}
	errRootCause        = refusal{http.StatusBadRequest, "postmortem.root_cause_required", "根因不能为空"}
	errAINeedsConfirm   = refusal{http.StatusBadRequest, "postmortem.ai_needs_confirm", "已确认的复盘不能再有待确认的 AI 内容"}
	errAlreadyConfirmed = refusal{http.StatusConflict, "postmortem.already_confirmed", "复盘已经确认"}
	errConfirmedNoDraft = refusal{http.StatusConflict, "postmortem.confirmed_no_draft", "已确认的复盘不能再由 AI 起草"}
	errNoModel          = refusal{http.StatusConflict, "postmortem.model_not_configured", "没有可用的模型，请先在设置里配置"}
	errDraftFailed      = refusal{http.StatusBadGateway, "postmortem.draft_failed", "AI 起草失败，请稍后重试"}
	errNotConfirmed     = refusal{http.StatusConflict, "postmortem.not_confirmed", "复盘确认后才能存为案例"}
	errCaseVersion      = refusal{http.StatusConflict, "postmortem.case_version_conflict", "已有更新的案例版本"}
)

func invalid(text string) refusal {
	return refusal{http.StatusBadRequest, "postmortem.invalid", text}
}

func actor(user auth.User) string {
	if user.DisplayName != "" {
		return user.DisplayName
	}
	return user.Username
}

func target(p Postmortem) string { return fmt.Sprintf("postmortem:%d incident:%d", p.ID, p.IncidentID) }

func eligible(inc incidents.Incident) bool {
	return inc.Status == incidents.StatusResolved || inc.Status == incidents.StatusClosed
}

func (m *Module) incident(ctx context.Context, id int64) (incidents.Incident, error) {
	return incidentResult(m.deps.Incidents.Incident(ctx, id))
}

func (m *Module) incidentIn(ctx context.Context, tx pgx.Tx, id int64) (incidents.Incident, error) {
	return incidentResult(m.deps.Incidents.IncidentIn(ctx, tx, id))
}

// lockIncident prevents the incident from reopening until the transaction ends.
func lockIncident(ctx context.Context, tx pgx.Tx, id int64, exclusive bool) error {
	query := `SELECT id FROM incidents WHERE id = $1 FOR SHARE`
	if exclusive {
		query = `SELECT id FROM incidents WHERE id = $1 FOR UPDATE`
	}
	var lockedID int64
	err := tx.QueryRow(ctx, query, id).Scan(&lockedID)
	if errors.Is(err, pgx.ErrNoRows) {
		return errIncidentNotFound
	}
	return err
}

// lockEligibleEpisodes checks eligibility after locking the incident. Creation takes an
// exclusive lock to serialize the existence check for incidents without episodes.
func (m *Module) lockEligibleEpisodes(ctx context.Context, tx pgx.Tx, id int64, exclusive bool) (incidents.Incident, []episode, error) {
	if err := lockIncident(ctx, tx, id, exclusive); err != nil {
		return incidents.Incident{}, nil, err
	}
	inc, err := m.incidentIn(ctx, tx, id)
	if err != nil {
		return inc, nil, err
	}
	if !eligible(inc) {
		return inc, nil, errIncidentOpen
	}
	episodes, err := readEpisodes(ctx, tx, id)
	return inc, episodes, err
}

func episodeMatches(episodes []episode, latestID int64, previous bool) bool {
	if latestID == 0 {
		return len(episodes) <= 1 && !previous
	}
	return latestID == latestEpisodeID(episodes)
}

func incidentResult(inc incidents.Incident, err error) (incidents.Incident, error) {
	if errors.Is(err, incidents.ErrNotFound) {
		return inc, errIncidentNotFound
	}
	return inc, err
}

// present puts the times of a postmortem in the site zone.
func (m *Module) present(p Postmortem) Postmortem {
	loc := m.deps.Location
	p.CreatedAt, p.UpdatedAt = p.CreatedAt.In(loc), p.UpdatedAt.In(loc)
	if p.ConfirmedAt != nil {
		at := p.ConfirmedAt.In(loc)
		p.ConfirmedAt = &at
	}
	p.ActionItems = slices.Clone(p.ActionItems)
	identifyLegacy(p.ActionItems)
	p.Timeline = slices.Clone(p.Timeline)
	for i := range p.Timeline {
		p.Timeline[i].At = p.Timeline[i].At.In(loc)
	}
	return p
}

func (m *Module) view(ctx context.Context, user auth.User, incidentID int64, sel selection) (View, error) {
	var v View
	err := pgx.BeginTxFunc(ctx, m.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		v, err = m.readView(ctx, tx, incidentID, sel)
		return err
	})
	if err != nil {
		return View{}, err
	}
	if p := v.Postmortem; p != nil {
		if doc, ok, err := m.deps.Knowledge.CaseOf(ctx, incidentID, p.ID); err != nil {
			return View{}, err
		} else if ok {
			v.Case = &CaseRef{
				DocumentID: doc.ID, Title: doc.Title, SavedAt: doc.ImportedAt,
				Stale: doc.CaseVersion == nil || *doc.CaseVersion != p.Version,
			}
		}
	}
	if v.Eligible && (v.SelectedEpisodeID == nil || *v.SelectedEpisodeID == v.LatestEpisodeID) {
		if v.AI.ModelConfigured, err = m.modelConfigured(ctx); err != nil {
			return View{}, err
		}
	}
	return v, nil
}

// readView keeps the selected episode and the bounds of its materials in the same snapshot.
func (m *Module) readView(ctx context.Context, tx pgx.Tx, incidentID int64, sel selection) (View, error) {
	inc, err := m.incidentIn(ctx, tx, incidentID)
	if err != nil {
		return View{}, err
	}
	summaries, err := readEpisodeSummaries(ctx, tx, incidentID)
	if err != nil {
		return View{}, err
	}
	summary, err := selectSummary(summaries, sel)
	if err != nil {
		return View{}, err
	}
	episodes, err := readEpisodes(ctx, tx, incidentID)
	if err != nil {
		return View{}, err
	}
	selected := episodeIndex(episodes, summary.EpisodeID)
	readOnly := selected < 0 && (len(episodes) > 0 || len(summaries) > 1)
	v := View{
		History:         []HistoryItem{},
		Eligible:        eligible(inc) && !readOnly && (selected < 0 || episodes[selected].EndedAt != nil),
		LatestEpisodeID: latestEpisodeID(episodes), SelectedEpisodeID: summary.EpisodeID, Episodes: summaries,
		Impact: m.impact(episodeIncident(inc, episodes, selected)), Disposal: emptyDisposal(),
	}
	for i := range v.Episodes {
		v.Episodes[i].StartedAt = inZone(v.Episodes[i].StartedAt, m.deps.Location)
		v.Episodes[i].EndedAt = inZone(v.Episodes[i].EndedAt, m.deps.Location)
	}
	if summary.PostmortemID != nil {
		p, err := get(ctx, tx, *summary.PostmortemID)
		if errors.Is(err, errNotFound) {
			return View{}, errPostmortemGone
		}
		if err != nil {
			return View{}, err
		}
		pm := m.present(p)
		v.Postmortem = &pm
		if selected >= 0 {
			v.Observations = observeActions(pm.ActionItems, episodes[selected+1:], selected+2,
				pm.Status == StatusConfirmed, time.Now().In(m.deps.Location))
		}
		if v.Page, err = m.pageRef(ctx, tx, p.ID); err != nil {
			return View{}, err
		}
		if !readOnly {
			d := episodeDurations(pm.Timeline, inc, episodes, selected, m.deps.Location)
			v.Durations = &d
		}
	}
	if readOnly {
		return v, nil
	}
	if selected >= 0 {
		v.History, err = readHistory(ctx, tx, incidentID, episodes[selected].ID, inc.Service, episodes[selected].StartedAt, m.deps.Location)
		if err != nil {
			return View{}, err
		}
	}
	report, err := m.conclusion(ctx, tx, incidentID, episodes, selected)
	if err != nil {
		return View{}, err
	}
	if report != nil {
		v.Investigation = &Investigation{ReportID: report.ID, Status: report.Status, RootCause: report.RootCause, NoFault: report.NoFault, Object: report.Object, ModelName: report.ModelName}
	}
	if v.Disposal, err = m.disposalIn(ctx, tx, incidentID, episodes, selected); err != nil {
		return View{}, err
	}
	return v, nil
}

func selectSummary(summaries []EpisodeSummary, sel selection) (EpisodeSummary, error) {
	switch {
	case sel.EpisodeID != 0:
		for _, summary := range summaries {
			if summary.EpisodeID != nil && *summary.EpisodeID == sel.EpisodeID {
				return summary, nil
			}
		}
	case sel.PostmortemID != 0:
		for _, summary := range summaries {
			if summary.PostmortemID != nil && *summary.PostmortemID == sel.PostmortemID {
				return summary, nil
			}
		}
	default:
		for _, summary := range slices.Backward(summaries) {
			if summary.EpisodeID != nil {
				return summary, nil
			}
		}
		if len(summaries) == 1 {
			return summaries[0], nil
		}
		return EpisodeSummary{}, nil
	}
	return EpisodeSummary{}, errPostmortemGone
}

func (m *Module) conclusion(ctx context.Context, tx pgx.Tx, incidentID int64, episodes []episode, selected int) (*investigate.Report, error) {
	var match func(investigate.Report) bool
	if len(episodes) != 0 {
		if selected < 0 {
			return nil, nil
		}
		match = func(report investigate.Report) bool {
			return investigationEpisode(episodes, &report) == selected
		}
	}
	if tx == nil {
		return conclusionResult(m.deps.Investigations.Conclusion(ctx, incidentID, match))
	}
	return conclusionResult(m.deps.Investigations.ConclusionIn(ctx, tx, incidentID, match))
}

func conclusionResult(report investigate.Report, ok bool, err error) (*investigate.Report, error) {
	if err != nil || !ok {
		return nil, err
	}
	return &report, nil
}

func (m *Module) impact(inc incidents.Incident) Impact {
	loc := m.deps.Location
	out := Impact{StartedAt: inc.StartedAt.In(loc)}
	end := inc.ResolvedAt
	if end == nil {
		end = inc.ClosedAt
	}
	if end != nil {
		at := end.In(loc)
		seconds := int64(at.Sub(inc.StartedAt).Seconds())
		out.EndedAt, out.DurationSeconds = &at, &seconds
	}
	return out
}

func emptyDisposal() Disposal {
	return Disposal{Actions: []DisposalAction{}, WorkflowRuns: []DisposalRun{}}
}

// disposalIn lists what was done during the selected episode. An action's title is its catalog id.
func (m *Module) disposalIn(ctx context.Context, tx pgx.Tx, incidentID int64, episodes []episode, selected int) (Disposal, error) {
	var requests []actions.Request
	var runs []workflows.Run
	var err error
	if tx == nil {
		requests, err = m.deps.Actions.ForIncident(ctx, incidentID)
	} else {
		requests, err = m.deps.Actions.ForIncidentIn(ctx, tx, incidentID)
	}
	if err != nil {
		return Disposal{}, err
	}
	if tx == nil {
		runs, err = m.deps.Workflows.RunsForIncident(ctx, incidentID)
	} else {
		runs, err = m.deps.Workflows.RunsForIncidentIn(ctx, tx, incidentID)
	}
	if err != nil {
		return Disposal{}, err
	}
	d := emptyDisposal()
	loc := m.deps.Location
	for _, r := range requests {
		if !inEpisode(episodes, selected, r.CreatedAt) {
			continue
		}
		d.Actions = append(d.Actions, DisposalAction{
			ID: r.ID, Action: r.Action, Title: r.Action, DeviceName: r.DeviceName, Status: r.Status, Source: r.Source,
			RequestedByName: r.RequestedByName, DecidedByName: r.DecidedByName, CreatedAt: r.CreatedAt.In(loc), FinishedAt: inZone(r.FinishedAt, loc),
		})
	}
	for _, r := range runs {
		if !inEpisode(episodes, selected, r.CreatedAt) {
			continue
		}
		d.WorkflowRuns = append(d.WorkflowRuns, DisposalRun{
			ID: r.ID, WorkflowID: r.WorkflowID, WorkflowName: r.WorkflowName, Status: r.Status, TriggerKind: r.TriggerKind,
			TriggeredBy: r.TriggeredBy, CreatedAt: r.CreatedAt.In(loc), FinishedAt: inZone(r.FinishedAt, loc),
		})
	}
	return d, nil
}

func inZone(t *time.Time, loc *time.Location) *time.Time {
	if t == nil {
		return nil
	}
	in := t.In(loc)
	return &in
}

// modelConfigured: a model for investigations or for chat is enough to draft with.
func (m *Module) modelConfigured(ctx context.Context) (bool, error) {
	for _, purpose := range []string{llm.PurposeInvestigation, llm.PurposeChat} {
		ok, err := m.deps.Models.HasDefault(ctx, m.pool, purpose)
		if err != nil || ok {
			return ok, err
		}
	}
	return false, nil
}

const (
	maxServices     = 20
	maxTimelineText = 500
)

// create opens the postmortem of a resolved or closed incident, with the incident's timeline and
// the services it touched filled in.
func (m *Module) create(ctx context.Context, user auth.User, incidentID, latestEpisodeID, episodeID int64) (Postmortem, error) {
	inc, err := m.incident(ctx, incidentID)
	if err != nil {
		return Postmortem{}, err
	}
	if !eligible(inc) {
		return Postmortem{}, errIncidentOpen
	}
	entries, err := m.deps.Incidents.Timeline(ctx, incidentID)
	if err != nil {
		return Postmortem{}, err
	}
	services := m.affectedServices(ctx, user, inc)

	var p Postmortem
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		_, episodes, err := m.lockEligibleEpisodes(ctx, tx, incidentID, true)
		if err != nil {
			return err
		}
		selected := len(episodes) - 1
		if episodeID != 0 {
			selected = episodeIndex(episodes, &episodeID)
			if selected < 0 {
				return errPostmortemGone
			}
		}
		if !episodeMatches(episodes, latestEpisodeID, false) {
			return errConflict
		}
		var boundEpisodeID *int64
		if selected >= 0 {
			if episodes[selected].EndedAt == nil {
				return errIncidentOpen
			}
			boundEpisodeID = &episodes[selected].ID
		} else {
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM postmortems WHERE incident_id = $1 AND episode_id IS NULL)`, incidentID).Scan(&exists); err != nil {
				return err
			}
			if exists {
				return errExists
			}
		}
		timeline := make([]TimelineItem, 0, min(len(entries), maxTimelineItems))
		// The history comes newest first; a postmortem reads oldest first.
		for _, e := range slices.Backward(entries) {
			if !inEpisode(episodes, selected, e.At) {
				continue
			}
			text := strings.TrimSpace(e.Line())
			if text == "" {
				continue
			}
			item := TimelineItem{At: e.At, Text: text, Phase: autoPhase(e), Source: e.Kind}
			if e.Kind == "human" {
				item.Actor = e.Actor
			}
			if tooLong(text, maxTimelineText) {
				item.Text = textutil.CutRunes(text, maxTimelineText)
				item.Truncated = true
			}
			timeline = append(timeline, item)
		}
		if len(timeline) > maxTimelineItems {
			const head, tail = 60, 139
			omitted := TimelineItem{At: timeline[head].At, Omitted: len(timeline) - head - tail}
			timeline = append(append(timeline[:head], omitted), timeline[len(timeline)-tail:]...)
		}
		if p, err = insert(ctx, tx, incidentID, boundEpisodeID, services, timeline, actor(user)); err != nil {
			return err
		}
		return auth.AuditIn(ctx, tx, user.Username, "postmortem.create", target(p))
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return Postmortem{}, errExists
	}
	if err != nil {
		return Postmortem{}, err
	}
	return m.present(p), nil
}

// affectedServices is the incident's own service and the services downstream of it, as the
// topology knows them. A topology that cannot say leaves just the incident's service.
func (m *Module) affectedServices(ctx context.Context, user auth.User, inc incidents.Incident) []string {
	services := []string{}
	if inc.Service == "" {
		return services
	}
	services = append(services, textutil.CutRunes(inc.Service, maxServiceRunes))
	raw, err := m.deps.Topology.Impact(ctx, user, inc.Service)
	if err != nil {
		m.log.Debug("postmortem: topology impact unavailable", "incident", inc.ID, "error", err)
		return services
	}
	var impact struct {
		Items []struct{ Name, Kind string } `json:"items"`
	}
	if err := json.Unmarshal(raw, &impact); err != nil {
		return services
	}
	for _, item := range impact.Items {
		name := strings.TrimSpace(item.Name)
		if item.Kind == "service" && name != "" && !slices.Contains(services, name) && len(services) < maxServices {
			services = append(services, textutil.CutRunes(name, maxServiceRunes))
		}
	}
	return services
}

const (
	maxSummaryRunes  = 2000
	maxLongRunes     = 4000
	maxServiceRunes  = 100
	maxServiceItems  = 30
	maxTimelineItems = 200
	maxActionItems   = 50
	maxEvidenceRunes = 500
	maxOwnerRunes    = 100
)

func tooLong(s string, n int) bool { return utf8.RuneCountInString(s) > n }

// check is the one place an Editable is validated.
func check(e *Editable) error {
	if err := checkReportFields(e); err != nil {
		return err
	}
	if tooLong(e.Summary, maxSummaryRunes) || tooLong(e.RootCause, maxLongRunes) || tooLong(e.Lessons, maxLongRunes) {
		return invalid("摘要最多 2000 字，根因和经验最多 4000 字")
	}
	if len(e.Services) > maxServiceItems {
		return invalid("服务最多 30 个")
	}
	for _, s := range e.Services {
		if tooLong(s, maxServiceRunes) {
			return invalid("服务名最多 100 字")
		}
	}
	if len(e.Timeline) > maxTimelineItems {
		return invalid("时间线最多 200 条")
	}
	for _, t := range e.Timeline {
		if t.Omitted != 0 {
			if t.At.IsZero() || t.Omitted < 0 || t.Text != "" || t.Actor != "" || t.Truncated {
				return invalid("时间线省略行需有时间和正整数省略条数")
			}
			continue
		}
		if t.At.IsZero() || t.Text == "" || tooLong(t.Text, maxTimelineText) {
			return invalid("时间线每条要有时间和 1 到 500 字的内容")
		}
	}
	if len(e.ActionItems) > maxActionItems {
		return invalid("后续改进最多 50 条")
	}
	for i := range e.ActionItems {
		a := &e.ActionItems[i]
		if a.Text == "" || tooLong(a.Text, maxTimelineText) || tooLong(a.Owner, maxOwnerRunes) || (a.Status != "open" && a.Status != "done") {
			return invalid("后续改进每条要有 1 到 500 字的内容、不超过 100 字的负责人，状态为 open 或 done")
		}
		a.Evidence = strings.TrimSpace(a.Evidence)
		if tooLong(a.Evidence, maxEvidenceRunes) {
			return invalid("完成证据最多 500 字")
		}
		if a.Status == "open" && a.Evidence != "" {
			return invalid("完成证据只能填在已完成的行动项上")
		}
	}
	for _, f := range e.AIFields {
		if f != fieldSummary && f != fieldRootCause && f != fieldLessons {
			return invalid("ai_fields 只能是 summary、root_cause、lessons")
		}
	}
	if e.Services == nil {
		e.Services = []string{}
	}
	if e.Timeline == nil {
		e.Timeline = []TimelineItem{}
	}
	if e.ActionItems == nil {
		e.ActionItems = []ActionItem{}
	}
	if e.AIFields == nil {
		e.AIFields = []string{}
	}
	return nil
}

// save replaces what a person may edit. A confirmed postmortem stays confirmed, so it keeps its
// root cause and holds no words nobody has read.
func (m *Module) save(ctx context.Context, user auth.User, id int64, e Editable) (Postmortem, error) {
	if err := check(&e); err != nil {
		return Postmortem{}, err
	}
	var p Postmortem
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		current, err := lock(ctx, tx, id)
		if err != nil {
			return err
		}
		if current.Version != e.Version {
			return errConflict
		}
		if err := lockIncident(ctx, tx, current.IncidentID, false); err != nil {
			return err
		}
		episodes, err := readEpisodes(ctx, tx, current.IncidentID)
		if err != nil {
			return err
		}
		if _, err := writableEpisode(ctx, tx, episodes, current); err != nil {
			return err
		}
		if current.Status == StatusConfirmed {
			if len(e.AIFields) > 0 {
				return errAINeedsConfirm
			}
			if strings.TrimSpace(e.RootCause) == "" {
				return errRootCause
			}
		}
		if err := prepareActions(ctx, tx, current, e.ActionItems, user, time.Now().UTC()); err != nil {
			return err
		}
		if p, err = update(ctx, tx, id, e, actor(user)); err != nil {
			return err
		}
		if err := auth.AuditDetailIn(ctx, tx, user.Username, "postmortem.update", target(p), map[string]any{"confirmed": p.Status == StatusConfirmed}); err != nil {
			return err
		}
		return m.publishPage(ctx, tx, p, user)
	})
	return m.finish(p, err)
}

func (m *Module) confirm(ctx context.Context, user auth.User, id, version, latestEpisodeID int64) (Postmortem, error) {
	var p Postmortem
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		current, err := lock(ctx, tx, id)
		if err != nil {
			return err
		}
		if current.Version != version {
			return errConflict
		}
		_, episodes, err := m.lockEligibleEpisodes(ctx, tx, current.IncidentID, false)
		if err != nil {
			return err
		}
		if !episodeMatches(episodes, latestEpisodeID, previousEpisode(episodes, current)) {
			return errConflict
		}
		if _, err := writableEpisode(ctx, tx, episodes, current); err != nil {
			return err
		}
		switch {
		case current.Status == StatusConfirmed:
			return errAlreadyConfirmed
		case strings.TrimSpace(current.RootCause) == "":
			return errRootCause
		}
		if p, err = confirm(ctx, tx, id, actor(user)); err != nil {
			return err
		}
		if err := auth.AuditDetailIn(ctx, tx, user.Username, "postmortem.confirm", target(p), map[string]any{"ai_fields": current.AIFields}); err != nil {
			return err
		}
		return m.publishPage(ctx, tx, p, user)
	})
	return m.finish(p, err)
}

// finish turns the transaction's outcome into the postmortem to return.
func (m *Module) finish(p Postmortem, err error) (Postmortem, error) {
	if errors.Is(err, errNotFound) {
		return Postmortem{}, errPostmortemGone
	}
	if err != nil {
		return Postmortem{}, err
	}
	return m.present(p), nil
}

// saveCase writes a confirmed postmortem into the knowledge base; saving again replaces the case.
func (m *Module) saveCase(ctx context.Context, user auth.User, id, version int64) (int64, error) {
	var in knowledge.CaseInput
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		p, err := lock(ctx, tx, id)
		if err != nil {
			return err
		}
		if p.Version != version {
			return errConflict
		}
		if p.Status != StatusConfirmed {
			return errNotConfirmed
		}
		inc, episodes, err := m.lockEligibleEpisodes(ctx, tx, p.IncidentID, false)
		if err != nil {
			return err
		}
		if previousEpisode(episodes, p) {
			return errConflict
		}
		selected, err := writableEpisode(ctx, tx, episodes, p)
		if err != nil {
			return err
		}
		d, err := m.disposalIn(ctx, tx, p.IncidentID, episodes, selected)
		if err != nil {
			return err
		}
		inc = episodeIncident(inc, episodes, selected)
		title, markdown := caseDocument(m.present(p), inc, m.impact(inc), d, m.deps.Location)
		in = knowledge.CaseInput{IncidentID: p.IncidentID, PostmortemID: p.ID, Version: p.Version, Title: title, Markdown: markdown}
		return nil
	})
	if errors.Is(err, errNotFound) {
		return 0, errPostmortemGone
	}
	if err != nil {
		return 0, err
	}

	_, err = m.deps.Knowledge.SaveCase(ctx, user, in)
	if errors.Is(err, knowledge.ErrCaseVersionConflict) {
		return 0, errCaseVersion
	}
	return in.IncidentID, err
}
