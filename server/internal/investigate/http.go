package investigate

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/llm"
)

const maxReviewNote = 500

var severities = []string{"P1", "P2", "P3", "P4"}

func (m *Module) Register(r *httpapi.Router) {
	const base = "/api/v1/investigations"
	r.Handle("GET "+base+"/status", "viewer", m.statuses)
	r.Handle("GET "+base+"/analytics", "viewer", m.getAnalytics)
	r.Handle("GET "+base+"/settings", "viewer", m.getSettings)
	r.Handle("GET "+base+"/tools", "viewer", m.listTools)
	r.Handle("PUT "+base+"/settings", "admin", m.putSettings)
	r.Handle("GET "+base+"/{id}", "viewer", m.get)
	// "incident/{incidentID}" and "{id}/steps" overlap (incident/steps), which ServeMux refuses to
	// register, so one route serves both.
	r.Handle("GET "+base+"/{a}/{b}", "viewer", m.getTwo)
	r.Handle("GET "+base+"/{id}/steps/{step}/thinking", "viewer", m.stepThinking)
	r.Handle("GET "+base+"/{id}/evidence/{step}", "viewer", m.evidenceDetail)
	r.Handle("POST "+base+"/incident/{incidentID}/run", "operator", m.run)
	r.Handle("POST "+base+"/{id}/confirm", "operator", func(w http.ResponseWriter, req *http.Request, user auth.User) {
		m.review(w, req, user, StatusConfirmed, "investigation.confirm")
	})
	r.Handle("POST "+base+"/{id}/reject", "operator", func(w http.ResponseWriter, req *http.Request, user auth.User) {
		m.review(w, req, user, StatusRejected, "investigation.reject")
	})
	r.Handle("POST "+base+"/{id}/unreview", "operator", m.undoReview)
	r.Handle("POST "+base+"/{id}/record-root-cause", "operator", m.recordRootCause)
	r.Handle("POST "+base+"/{id}/republish", "admin", m.republish)
	r.Handle("POST "+base+"/{id}/steer", "operator", m.steer)
	r.Handle("GET "+base+"/judgments", "viewer", m.judgments)
	for _, action := range []string{"accept", "dismiss", "revert"} {
		r.Handle("POST "+base+"/{id}/related/{incident}/"+action, "operator", func(w http.ResponseWriter, req *http.Request, user auth.User) {
			m.decide(w, req, user, action)
		})
	}
}

func (m *Module) listTools(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	tools := m.availableTools(ctx)
	type item struct {
		Name   string `json:"name"`
		Source string `json:"source"`
		Brief  string `json:"brief"`
	}
	items := make([]item, 0, len(tools))
	for _, tool := range tools {
		brief := tool.Brief
		if brief == "" {
			brief = agent.BriefOf(tool.Description)
		}
		items = append(items, item{Name: tool.Name, Source: tool.Source, Brief: brief})
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

// steer stores a clue for a running or retrying investigation and passes it to the current run,
// if there is one here. That run takes it before it asks the model again.
func (m *Module) steer(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := idParam(w, r.PathValue("id"), "investigate.not_found", "报告不存在")
	if !ok {
		return
	}
	var body struct {
		Content string `json:"content"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	content := strings.TrimSpace(body.Content)
	if content == "" || utf8.RuneCountInString(content) > agent.MaxSteerRunes {
		httpapi.WriteErrorParams(w, http.StatusBadRequest, "investigate.steer_invalid", fmt.Sprintf("补充的线索不能为空，且不超过 %d 个字", agent.MaxSteerRunes),
			map[string]any{"max": agent.MaxSteerRunes})
		return
	}
	who := user.DisplayName
	if who == "" {
		who = user.Username
	}
	note := SteerNote{At: time.Now(), Who: who, Text: content}.redacted()
	kept, full, err := m.keepSteer(r.Context(), id, user, note)
	switch {
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
	case kept:
		m.addSteer(id, note)
		w.WriteHeader(http.StatusAccepted)
	case full:
		httpapi.WriteErrorParams(w, http.StatusConflict, "investigate.steer_full",
			fmt.Sprintf("这份调查最多保留 %d 条、共 %d 字的补充线索，已经放不下这条了", maxSteerNotes, maxSteerNoteRunes),
			map[string]any{"max": maxSteerNotes, "chars": maxSteerNoteRunes})
	default:
		httpapi.WriteErrorCode(w, http.StatusConflict, "investigate.not_running", "这份调查现在没有在进行，不能补充线索")
	}
}

func idParam(w http.ResponseWriter, raw, code, message string) (int64, bool) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		httpapi.WriteErrorCode(w, http.StatusNotFound, code, message)
		return 0, false
	}
	return id, true
}

func target(r Report) string { return fmt.Sprintf("investigation:%d incident:%d", r.ID, r.IncidentID) }

func (m *Module) get(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := idParam(w, r.PathValue("id"), "investigate.report_not_found", "报告不存在")
	if !ok {
		return
	}
	report, err := getReport(r.Context(), m.pool, id)
	if errors.Is(err, errNotFound) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "investigate.report_not_found", "报告不存在")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	m.withRetry(&report)
	m.withActions(r.Context(), &report, user)
	httpapi.WriteJSON(w, http.StatusOK, report)
}

func (m *Module) getTwo(w http.ResponseWriter, r *http.Request, user auth.User) {
	switch a, b := r.PathValue("a"), r.PathValue("b"); {
	case a == "incident":
		m.forIncident(w, r, b, user)
	case b == "related":
		m.related(w, r, a)
	case b == "steps":
		m.steps(w, r, a)
	default:
		http.NotFound(w, r)
	}
}

func (m *Module) forIncident(w http.ResponseWriter, r *http.Request, raw string, user auth.User) {
	incidentID, ok := idParam(w, raw, "investigate.incident_not_found", "事件不存在")
	if !ok {
		return
	}
	ctx := r.Context()
	history, err := incidentHistory(ctx, m.pool, incidentID)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	var report *Report
	if len(history) > 0 {
		latest, err := getReport(ctx, m.pool, history[0].ID)
		if err != nil {
			httpapi.Fail(m.log, w, r, err)
			return
		}
		report = &latest
		m.withRetry(report)
		m.withActions(ctx, report, user)
	}
	settings, err := loadSettings(ctx, m.pool)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	configured, err := m.models.HasDefault(ctx, m.pool, llm.PurposeInvestigation)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	group, err := m.coverageOf(ctx, incidentID, report)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"report":  report,
		"group":   group,
		"history": orEmpty(history),
		"auto":    map[string]any{"enabled": settings.Enabled, "severities": settings.Severities, "model_configured": configured},
	})
}

// Pages of the steps of an investigation: a run that went on for long has thousands.
const (
	defaultStepPage = 200
	maxStepPage     = 1000
	maxStepIDs      = 200
)

// steps answers some steps of an investigation, never all of a long run: ids=1,2,3 gives those
// steps (the ones evidence points at); tool=name the newest successful calls of that tool; else a
// page of the run, the newest steps first and older ones with before (the seq of the oldest step a
// page holds). limit bounds the latter two. total counts every step of the run; has_more says older
// ones remain.
func (m *Module) steps(w http.ResponseWriter, r *http.Request, raw string) {
	id, ok := idParam(w, raw, "investigate.report_not_found", "报告不存在")
	if !ok {
		return
	}
	query := r.URL.Query()
	q := agent.StepQuery{Tool: query.Get("tool"), Limit: defaultStepPage}
	if query.Has("before") {
		value, err := strconv.Atoi(query.Get("before"))
		if err != nil || value <= 0 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "investigate.before_invalid", "before 必须是步骤序号")
			return
		}
		q.Before = value
	}
	if query.Has("limit") {
		value, err := strconv.Atoi(query.Get("limit"))
		if err != nil || value < 1 || value > maxStepPage {
			httpapi.WriteErrorParams(w, http.StatusBadRequest, "investigate.limit_invalid", fmt.Sprintf("limit 必须在 1 到 %d 之间", maxStepPage), map[string]any{"max": maxStepPage})
			return
		}
		q.Limit = value
	}
	if query.Has("ids") {
		q.IDs = []int64{}
		for _, part := range strings.Split(query.Get("ids"), ",") {
			value, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
			if err != nil || value <= 0 || len(q.IDs) == maxStepIDs {
				httpapi.WriteErrorParams(w, http.StatusBadRequest, "investigate.ids_invalid", fmt.Sprintf("ids 是逗号分隔的步骤 id，最多 %d 个", maxStepIDs), map[string]any{"max": maxStepIDs})
				return
			}
			q.IDs = append(q.IDs, value)
		}
	}
	runID, err := reportRunID(r.Context(), m.pool, id)
	if errors.Is(err, errNotFound) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "investigate.report_not_found", "报告不存在")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	page := agent.StepPage{Items: []agent.Step{}}
	if runID != nil {
		if page, err = m.runner.FindSteps(r.Context(), *runID, q); err != nil {
			httpapi.Fail(m.log, w, r, err)
			return
		}
	}
	if (q.Tool == candidatesTool || len(q.IDs) > 0) && slices.ContainsFunc(page.Items, isCandidatesCall) {
		// The latest fixed-window call can reuse A after an intervening B.
		// Resolve its exact source inside this run, without returning reasoning.
		if q.Tool == candidatesTool && q.IDs == nil && q.Limit == 1 && len(page.Items) == 1 && page.Items[0].Origin != "" {
			var sourceID int64
			err := m.pool.QueryRow(r.Context(), `SELECT COALESCE((SELECT id FROM agent_steps
    WHERE run_id = $1 AND ref = $2 AND name = $3 AND kind = 'tool' AND status = 'ok'
      AND seq < $4 ORDER BY seq DESC LIMIT 1), 0)`, *runID, page.Items[0].Origin, candidatesTool, page.Items[0].Seq).Scan(&sourceID)
			if err != nil {
				httpapi.Fail(m.log, w, r, err)
				return
			}
			if sourceID != 0 {
				source, err := m.runner.FindSteps(r.Context(), *runID, agent.StepQuery{IDs: []int64{sourceID}})
				if err != nil {
					httpapi.Fail(m.log, w, r, err)
					return
				}
				if len(source.Items) == 1 {
					page.Items = source.Items
				}
			}
		}
		type candidateStep struct {
			agent.Step
			Messages *rankingMessages `json:"rca_messages,omitempty"`
		}
		items := make([]candidateStep, len(page.Items))
		for i, step := range page.Items {
			items[i] = candidateStep{step, candidateMessages(step)}
		}
		httpapi.WriteJSON(w, http.StatusOK, struct {
			agent.StepPage
			Items []candidateStep `json:"items"`
		}{page, items})
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, page)
}

// stepThinking gives the stored thinking of one model turn of an investigation, on request: the
// step pages never carry it. 404 when the step is not a model step of the report's run.
func (m *Module) stepThinking(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := idParam(w, r.PathValue("id"), "investigate.report_not_found", "报告不存在")
	if !ok {
		return
	}
	stepID, ok := idParam(w, r.PathValue("step"), "investigate.step_not_found", "步骤不存在")
	if !ok {
		return
	}
	ctx := r.Context()
	runID, err := reportRunID(ctx, m.pool, id)
	if errors.Is(err, errNotFound) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "investigate.report_not_found", "报告不存在")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	if runID == nil {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "investigate.step_not_found", "步骤不存在")
		return
	}
	thinking, err := m.runner.RunThinking(ctx, *runID, stepID)
	if errors.Is(err, agent.ErrNoStep) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "investigate.step_not_found", "步骤不存在")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, thinking)
}

// run starts an investigation by hand, or a new one after an earlier one ended.
func (m *Module) run(w http.ResponseWriter, r *http.Request, user auth.User) {
	incidentID, ok := idParam(w, r.PathValue("incidentID"), "investigate.incident_not_found", "事件不存在")
	if !ok {
		return
	}
	ctx := r.Context()
	// Read as the person asking, so the incident has to exist and be visible to them.
	_, status, err := m.readIncident(ctx, user, incidentID)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	switch status {
	case http.StatusOK:
	case http.StatusNotFound:
		httpapi.WriteErrorCode(w, http.StatusNotFound, "investigate.incident_not_found", "事件不存在")
		return
	default:
		httpapi.Fail(m.log, w, r, fmt.Errorf("read incident %d: status %d", incidentID, status))
		return
	}
	// The language of the person who asked; a request that names none (an older console, an API call) gets the deployment's.
	var body struct {
		Language string `json:"language"`
	}
	// No body at all is an older caller, as before this field existed.
	if r.ContentLength != 0 && !httpapi.ReadJSON(w, r, &body) {
		return
	}
	if body.Language == "" {
		body.Language = m.language
	} else if !agent.KnownLanguage(body.Language) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "investigate.language_invalid", "language 只能是 zh-CN、zh-TW 或 en")
		return
	}
	report, err := m.startManual(ctx, user, incidentID, body.Language)
	if errors.Is(err, errNotFound) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "investigate.incident_not_found", "事件不存在")
		return
	}
	if errors.Is(err, errBusy) {
		httpapi.WriteErrorCode(w, http.StatusConflict, "investigate.busy", "这个事件已有一次调查在排队或进行中")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, report)
}

func (m *Module) startManual(ctx context.Context, user auth.User, incidentID int64, language string) (Report, error) {
	if err := m.recoverOrphans(ctx); err != nil {
		return Report{}, err
	}
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return Report{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after commit
	report, err := insertReport(ctx, tx, newReport{incidentID: incidentID, trigger: "manual", requestedBy: user.Username,
		requestedByID: user.ID, delegationEpoch: user.DelegationEpoch, status: StatusQueued, language: language})
	if err != nil {
		return report, err
	}
	if err := enqueueTx(ctx, m.queue, tx, report.ID); err != nil {
		return report, err
	}
	if err := auth.AuditIn(ctx, tx, user.Username, "investigation.run", target(report)); err != nil {
		return report, err
	}
	return report, tx.Commit(ctx)
}

// review confirms or rejects the conclusion of a report awaiting review.
func (m *Module) review(w http.ResponseWriter, r *http.Request, user auth.User, status, action string) {
	id, ok := idParam(w, r.PathValue("id"), "investigate.report_not_found", "报告不存在")
	if !ok {
		return
	}
	var body struct {
		Note string `json:"note"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	note := strings.TrimSpace(body.Note)
	if utf8.RuneCountInString(note) > maxReviewNote {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "investigate.invalid", fmt.Sprintf("备注最多 %d 字", maxReviewNote))
		return
	}
	report, err := m.setReview(r.Context(), user, id, status, action, note)
	switch {
	case errors.Is(err, errNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "investigate.report_not_found", "报告不存在")
	case errors.Is(err, errNotPending):
		httpapi.WriteErrorCode(w, http.StatusConflict, "investigate.not_pending", "只有「待确认」的报告可以确认或否定，这份报告的状态已经变了，请刷新")
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
	default:
		m.syncCase(r.Context(), user, report.ID)
		httpapi.WriteJSON(w, http.StatusOK, report)
	}
}

func (m *Module) setReview(ctx context.Context, user auth.User, id int64, status, action, note string) (Report, error) {
	inputs := m.reviewPageInputs(ctx, id)
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return Report{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after commit
	// The row lock makes a second review wait and then find the report no longer awaiting review.
	report, err := scanReport(tx.QueryRow(ctx,
		`UPDATE investigation_reports
		    SET status = $2, reviewed_by_name = $3, reviewed_at = now(), review_note = $4
		  WHERE id = $1 AND status = 'awaiting_review' RETURNING `+reportColumns,
		id, status, user.DisplayName, note))
	if errors.Is(err, errNotFound) {
		if _, err := getReport(ctx, tx, id); err != nil {
			return Report{}, err
		}
		return Report{}, errNotPending
	}
	if err != nil {
		return Report{}, err
	}
	if err := auth.AuditIn(ctx, tx, user.Username, action, target(report)); err != nil {
		return Report{}, err
	}
	if err := m.reviewPage(ctx, tx, report, user, inputs); err != nil {
		return Report{}, err
	}
	return report, tx.Commit(ctx)
}

func (m *Module) getSettings(w http.ResponseWriter, r *http.Request, _ auth.User) {
	settings, err := loadSettings(r.Context(), m.pool)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	settings.ReportLanguage = m.language
	httpapi.WriteJSON(w, http.StatusOK, settings)
}

func (m *Module) putSettings(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body struct {
		Enabled       *bool    `json:"enabled"`
		Severities    []string `json:"severities"`
		MaxConcurrent int      `json:"max_concurrent"`
		UseMCP        *bool    `json:"use_mcp"`
		MaxPerHour    int      `json:"max_per_hour"`
		AllowPropose  *bool    `json:"allow_propose"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	if body.Enabled == nil || body.Severities == nil || body.UseMCP == nil {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "investigate.invalid", "enabled、severities、use_mcp 都要填")
		return
	}
	var chosen []string
	for _, s := range severities {
		if slices.Contains(body.Severities, s) {
			chosen = append(chosen, s)
		}
	}
	if len(chosen) != len(body.Severities) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "investigate.invalid", "severities 只能是 P1、P2、P3、P4 中不重复的几项")
		return
	}
	if body.MaxConcurrent < 1 || body.MaxConcurrent > 8 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "investigate.invalid", "同时进行的调查数要在 1 到 8 之间")
		return
	}
	if body.MaxPerHour < 1 || body.MaxPerHour > 100 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "investigate.invalid", "每小时最多自动调查次数要在 1 到 100 之间")
		return
	}
	settings := Settings{Enabled: *body.Enabled, Severities: orEmpty(chosen), MaxConcurrent: body.MaxConcurrent,
		UseMCP: *body.UseMCP, MaxPerHour: body.MaxPerHour}
	err := func() error {
		tx, err := m.pool.Begin(r.Context())
		if err != nil {
			return err
		}
		defer tx.Rollback(r.Context()) //nolint:errcheck // a no-op after commit
		if err := tx.QueryRow(r.Context(),
			`SELECT allow_propose FROM investigation_settings WHERE id = 1 FOR UPDATE`).Scan(&settings.AllowPropose); err != nil {
			return err
		}
		if body.AllowPropose != nil {
			settings.AllowPropose = *body.AllowPropose
		}
		if _, err := tx.Exec(r.Context(),
			`UPDATE investigation_settings SET enabled = $1, severities = $2, max_concurrent = $3,
			 use_mcp = $4, max_per_hour = $5, allow_propose = $6 WHERE id = 1`,
			settings.Enabled, settings.Severities, settings.MaxConcurrent, settings.UseMCP, settings.MaxPerHour, settings.AllowPropose); err != nil {
			return err
		}
		if err := auth.AuditIn(r.Context(), tx, user.Username, "investigation.settings", "investigation_settings"); err != nil {
			return err
		}
		return tx.Commit(r.Context())
	}()
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	m.queueNext(r.Context())
	settings, err = loadSettings(r.Context(), m.pool)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	settings.ReportLanguage = m.language
	httpapi.WriteJSON(w, http.StatusOK, settings)
}

// statuses returns the list badges for one page of incidents.
func (m *Module) statuses(w http.ResponseWriter, r *http.Request, _ auth.User) {
	const maxIDs = 100
	var ids []int64
	if raw := r.URL.Query().Get("incident_ids"); raw != "" {
		for _, part := range strings.SplitN(raw, ",", maxIDs+1) {
			id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
			if err != nil || id <= 0 || len(ids) == maxIDs {
				httpapi.WriteErrorCode(w, http.StatusBadRequest, "investigate.incident_ids_invalid", "incident_ids 是逗号分隔的正整数，最多 100 个")
				return
			}
			ids = append(ids, id)
		}
	}
	batch, err := m.incidentStatuses(r.Context(), ids)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, batch)
}
