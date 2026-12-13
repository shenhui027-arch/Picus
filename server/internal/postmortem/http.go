package postmortem

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const maxStatusIDs = 100

func (m *Module) Register(r *httpapi.Router) {
	const base = "/api/v1/postmortems"
	r.Handle("GET "+base+"/status", "viewer", m.statuses)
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

func (m *Module) byIncident(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := m.idParam(w, r, "incidentID", errIncidentNotFound)
	if !ok {
		return
	}
	m.writeView(w, r, user, id, http.StatusOK)
}

func (m *Module) writeView(w http.ResponseWriter, r *http.Request, user auth.User, incidentID int64, status int) {
	v, err := m.view(r.Context(), user, incidentID)
	if err != nil {
		m.fail(w, r, err)
		return
	}
	httpapi.WriteJSON(w, status, v)
}

func (m *Module) handleCreate(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body struct {
		IncidentID      int64 `json:"incident_id"`
		LatestEpisodeID int64 `json:"latest_episode_id"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	if _, err := m.create(r.Context(), user, body.IncidentID, body.LatestEpisodeID); err != nil {
		m.fail(w, r, err)
		return
	}
	m.writeView(w, r, user, body.IncidentID, http.StatusCreated)
}

// changed runs one change of a postmortem and answers with the view of its incident.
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
	m.writeView(w, r, user, incidentID, http.StatusOK)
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
