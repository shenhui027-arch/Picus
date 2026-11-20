package managed

import (
	"errors"
	"net/http"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const api = "/api/v1/managed"

func (m *Module) Register(r *httpapi.Router) {
	r.Handle("GET "+api+"/{kind}", "viewer", m.getOverview)
	r.Handle("POST "+api+"/targets", "admin", m.postTarget)
	r.Handle("PATCH "+api+"/targets/{id}", "admin", m.patchTarget)
	r.Handle("DELETE "+api+"/targets/{id}", "admin", m.removeTarget)
	r.Handle("POST "+api+"/targets/{id}/deliver", "admin", m.deliverNow)
	r.Handle("POST "+api+"/deliveries/{id}/approve", "admin", m.decision(true))
	r.Handle("POST "+api+"/deliveries/{id}/reject", "admin", m.decision(false))
}

func (m *Module) getOverview(w http.ResponseWriter, r *http.Request, user auth.User) {
	overview, err := m.overview(r.Context(), r.PathValue("kind"), user)
	m.answer(w, r, http.StatusOK, overview, err)
}

func (m *Module) postTarget(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body struct {
		Kind        string `json:"kind"`
		DeviceID    int64  `json:"device_id"`
		AutoApprove bool   `json:"auto_approve"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	target, err := m.createTarget(r.Context(), body.Kind, body.DeviceID, body.AutoApprove, user)
	m.answer(w, r, http.StatusCreated, target, err)
}

func (m *Module) patchTarget(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := httpapi.PathID(w, r, "id", "managed.not_found", "下发目标不存在")
	if !ok {
		return
	}
	var body struct {
		AutoApprove *bool `json:"auto_approve"`
		Enabled     *bool `json:"enabled"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	target, err := m.updateTarget(r.Context(), id, body.AutoApprove, body.Enabled, user)
	m.answer(w, r, http.StatusOK, target, err)
}

func (m *Module) removeTarget(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := httpapi.PathID(w, r, "id", "managed.not_found", "下发目标不存在")
	if !ok {
		return
	}
	err := m.deleteTarget(r.Context(), id, user)
	m.answer(w, r, http.StatusNoContent, nil, err)
}

func (m *Module) deliverNow(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := httpapi.PathID(w, r, "id", "managed.not_found", "下发目标不存在")
	if !ok {
		return
	}
	delivery, err := m.propose(r.Context(), id, user.Username, true)
	delivery.MayDecide = m.MayDecide(delivery, user)
	m.answer(w, r, http.StatusCreated, delivery, err)
}

// decision answers approve (true) or reject (false) of a pending delivery.
func (m *Module) decision(approve bool) func(http.ResponseWriter, *http.Request, auth.User) {
	return func(w http.ResponseWriter, r *http.Request, user auth.User) {
		id, ok := httpapi.PathID(w, r, "id", "managed.not_found", "下发记录不存在")
		if !ok {
			return
		}
		var body struct {
			Note string `json:"note"`
		}
		if !httpapi.ReadJSON(w, r, &body) {
			return
		}
		delivery, err := m.decide(r.Context(), id, user, approve, body.Note)
		m.answer(w, r, http.StatusOK, delivery, err)
	}
}

// answer writes value with status, a refusal as its code, and anything else as an internal error.
func (m *Module) answer(w http.ResponseWriter, r *http.Request, status int, value any, err error) {
	var failure *Error
	switch {
	case errors.As(err, &failure):
		httpapi.WriteErrorCode(w, failure.Status, failure.Code, failure.Message)
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
	case value == nil:
		w.WriteHeader(status)
	default:
		httpapi.WriteJSON(w, status, value)
	}
}
