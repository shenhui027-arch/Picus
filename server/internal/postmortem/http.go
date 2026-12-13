package postmortem

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const maxStatusIDs = 100

func (m *Module) Register(r *httpapi.Router) {
	const base = "/api/v1/postmortems"
	r.Handle("GET "+base+"/status", "viewer", m.statuses)
	r.Handle("GET "+base+"/action-items", "viewer", m.actionItems)
	r.Handle("GET "+base+"/action-owners", "operator", m.actionOwners)
	r.Handle("GET "+base+"/incident/{incidentID}", "viewer", m.byIncident)
	r.Handle("POST "+base, "operator", m.handleCreate)
	r.Handle("PUT "+base+"/{id}", "operator", m.handlePut)
	r.Handle("POST "+base+"/{id}/confirm", "operator", m.handleConfirm)
	r.Handle("POST "+base+"/{id}/draft", "operator", m.handleDraft)
	r.Handle("POST "+base+"/{id}/case", "operator", m.handleCase)
}

// fail answers a refusal with its code and anything else as an internal error.
func (m *Module) fail(w http.ResponseWriter, r *http.Request, err error) {
	var refused refusal
	if errors.As(err, &refused) {
		httpapi.WriteErrorCode(w, refused.status, refused.code, refused.text)
		return
	}
	httpapi.Fail(m.log, w, r, err)
}

// idParam reads a path id; one that is no number is a postmortem or incident that does not exist.
func (m *Module) idParam(w http.ResponseWriter, r *http.Request, name string, missing refusal) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil {
		m.fail(w, r, missing)
		return 0, false
	}
	return id, true
}

func (m *Module) statuses(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ids := []int64{}
	for _, part := range strings.FieldsFunc(r.URL.Query().Get("incident_ids"), func(c rune) bool { return c == ',' }) {
		id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil || len(ids) == maxStatusIDs {
			m.fail(w, r, invalid("incident_ids 是最多 100 个事件编号，用逗号分隔"))
			return
		}
		ids = append(ids, id)
	}
	items, err := statuses(r.Context(), m.pool, ids)
	if err != nil {
		m.fail(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (m *Module) actionItems(w http.ResponseWriter, r *http.Request, user auth.User) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		m.fail(w, r, invalid("查询参数格式无效"))
		return
	}

	status := query.Get("status")
	switch status {
	case "", "open", "done", "overdue", "due_soon", "mine", "review_due", "review_overdue",
		"effective", "ineffective", "inconclusive", "recurring", "unavailable":
	default:
		m.fail(w, r, invalid("status 只能是 open、done、overdue、due_soon、mine、review_due、review_overdue、effective、ineffective、inconclusive、recurring、unavailable 或留空"))
		return
	}
	owner := strings.TrimSpace(query.Get("owner"))
	if tooLong(owner, maxOwnerRunes) {
		m.fail(w, r, invalid("owner 最多 100 字"))
		return
	}
	offset := 0
	if query.Has("offset") {
		offset, err = strconv.Atoi(query.Get("offset"))
		if err != nil || offset < 0 {
			m.fail(w, r, invalid("offset 要是非负整数"))
			return
		}
	}

	filter := actionFilter{
		Status: status, Owner: owner, Service: strings.TrimSpace(query.Get("service")),
		OwnerKind: query.Get("owner_kind"), Offset: offset, Today: time.Now().In(m.deps.Location),
	}
	if status == "mine" {
		username := strings.TrimSpace(user.Username)
		if query.Has("owner") || query.Has("owner_exact") || query.Has("owner_kind") || query.Has("owner_user_id") ||
			user.ID <= 0 || username == "" {
			m.fail(w, r, invalid("status=mine 需要登录用户，且不能指定 owner、owner_exact、owner_kind 或 owner_user_id"))
			return
		}
		filter.Status = "open"
		filter.Owner = username
		filter.UserID = user.ID
		filter.ExactOwner = true
	} else if query.Has("owner_exact") {
		switch query.Get("owner_exact") {
		case "true":
			if owner == "" {
				m.fail(w, r, invalid("owner_exact=true 需要指定 owner"))
				return
			}
			filter.ExactOwner = true
		case "false":
		default:
			m.fail(w, r, invalid("owner_exact 只能是 true 或 false"))
			return
		}
	}
	switch filter.OwnerKind {
	case "user", "team", "text":
		if !filter.ExactOwner {
			m.fail(w, r, invalid("owner_kind 需要指定 owner 和 owner_exact=true"))
			return
		}
	case "":
	default:
		m.fail(w, r, invalid("owner_kind 只能是 user、team、text 或留空"))
		return
	}
	if filter.OwnerKind == "user" {
		id, err := strconv.ParseUint(query.Get("owner_user_id"), 10, 63)
		if err != nil || id == 0 {
			m.fail(w, r, invalid("owner_kind=user 需要指定正整数 owner_user_id"))
			return
		}
		filter.OwnerUserID = int64(id)
	} else if query.Has("owner_user_id") {
		m.fail(w, r, invalid("owner_user_id 仅用于 owner_kind=user"))
		return
	}

	if err := parseActionDates(query, &filter); err != nil {
		m.fail(w, r, err)
		return
	}

	items, total, summary, err := readActionItems(r.Context(), m.pool, filter)
	if err != nil {
		m.fail(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "summary": summary})
}

func parseActionDates(query url.Values, filter *actionFilter) error {
	filter.DateField = "due"
	if query.Has("date_field") {
		if len(query["date_field"]) != 1 {
			return invalid("date_field 只能指定一次")
		}
		filter.DateField = query.Get("date_field")
		switch filter.DateField {
		case "due", "completed", "observation_end", "reviewed":
		default:
			return invalid("date_field 只能是 due、completed、observation_end 或 reviewed")
		}
	}
	for _, param := range []struct {
		name string
		date *string
	}{
		{"date_from", &filter.DateFrom},
		{"date_to", &filter.DateTo},
	} {
		if values := query[param.name]; len(values) != 0 {
			if len(values) != 1 || values[0] == "" || !validDue(values[0]) {
				return invalid(param.name + " 要是单个 YYYY-MM-DD 格式的日期")
			}
			*param.date = values[0]
		}
	}
	if filter.DateFrom != "" && filter.DateTo != "" && filter.DateFrom > filter.DateTo {
		return invalid("date_from 不能晚于 date_to")
	}
	return nil
}

func (m *Module) byIncident(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := m.idParam(w, r, "incidentID", errIncidentNotFound)
	if !ok {
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query["episode_id"])+len(query["postmortem_id"]) > 1 {
		m.fail(w, r, invalid("episode_id 或 postmortem_id 只能提供一个正整数"))
		return
	}

	var sel selection
	for _, param := range []struct {
		name string
		id   *int64
	}{
		{"episode_id", &sel.EpisodeID},
		{"postmortem_id", &sel.PostmortemID},
	} {
		if values := query[param.name]; len(values) != 0 {
			value, err := strconv.ParseInt(values[0], 10, 64)
			if err != nil || value <= 0 {
				m.fail(w, r, invalid(param.name+" 要是正整数"))
				return
			}
			*param.id = value
		}
	}
	m.writeView(w, r, user, id, sel, http.StatusOK)
}

func (m *Module) writeView(w http.ResponseWriter, r *http.Request, user auth.User, incidentID int64, sel selection, status int) {
	v, err := m.view(r.Context(), user, incidentID, sel)
	if err != nil {
		m.fail(w, r, err)
		return
	}
	httpapi.WriteJSON(w, status, v)
}

func (m *Module) handleCreate(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body struct {
		IncidentID      int64  `json:"incident_id"`
		LatestEpisodeID int64  `json:"latest_episode_id"`
		EpisodeID       *int64 `json:"episode_id"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	var episodeID int64
	if body.EpisodeID != nil {
		episodeID = *body.EpisodeID
		if episodeID <= 0 {
			m.fail(w, r, invalid("episode_id 要是正整数"))
			return
		}
	}
	p, err := m.create(r.Context(), user, body.IncidentID, body.LatestEpisodeID, episodeID)
	if err != nil {
		m.fail(w, r, err)
		return
	}
	m.writeView(w, r, user, body.IncidentID, selection{PostmortemID: p.ID}, http.StatusCreated)
}

// changed runs one change of a postmortem and answers with its view.
func (m *Module) changed(w http.ResponseWriter, r *http.Request, user auth.User, change func(id int64) (int64, error)) {
	id, ok := m.idParam(w, r, "id", errPostmortemGone)
	if !ok {
		return
	}
	incidentID, err := change(id)
	if err != nil {
		m.fail(w, r, err)
		return
	}
	m.writeView(w, r, user, incidentID, selection{PostmortemID: id}, http.StatusOK)
}

func (m *Module) handlePut(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body Editable
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	m.changed(w, r, user, func(id int64) (int64, error) {
		p, err := m.save(r.Context(), user, id, body)
		return p.IncidentID, err
	})
}

func (m *Module) handleConfirm(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body struct {
		Version         int64 `json:"version"`
		LatestEpisodeID int64 `json:"latest_episode_id"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	m.changed(w, r, user, func(id int64) (int64, error) {
		p, err := m.confirm(r.Context(), user, id, body.Version, body.LatestEpisodeID)
		return p.IncidentID, err
	})
}

func (m *Module) handleDraft(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body struct {
		Version int64 `json:"version"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	m.changed(w, r, user, func(id int64) (int64, error) {
		p, err := m.draft(r.Context(), user, id, body.Version)
		return p.IncidentID, err
	})
}

func (m *Module) handleCase(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body struct {
		Version int64 `json:"version"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	m.changed(w, r, user, func(id int64) (int64, error) {
		return m.saveCase(r.Context(), user, id, body.Version)
	})
}
