package actions

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"picus/internal/actioncatalog"
	"picus/internal/auth"
	"picus/internal/httpapi"
)

func (m *Module) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/actions/catalog", "viewer", m.catalog)
	r.Handle("POST /api/v1/actions/preview", "viewer", m.preview)
	r.Handle("POST /api/v1/actions/requests", "operator", m.create)
	r.Handle("GET /api/v1/approvals", "viewer", m.list)
	r.Handle("GET /api/v1/approvals/stats", "viewer", m.stats)
	r.Handle("GET /api/v1/approvals/{id}", "viewer", m.detail)
	r.Handle("POST /api/v1/approvals/{id}/approve", "operator", func(w http.ResponseWriter, req *http.Request, user auth.User) {
		m.decideHTTP(w, req, user, true)
	})
	r.Handle("POST /api/v1/approvals/{id}/reject", "operator", func(w http.ResponseWriter, req *http.Request, user auth.User) {
		m.decideHTTP(w, req, user, false)
	})
	r.Handle("POST /api/v1/approvals/{id}/cancel", "operator", m.cancelHTTP)
}

func (m *Module) catalog(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": actioncatalog.List()})
}

func (m *Module) preview(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var body struct {
		Action string            `json:"action"`
		Params map[string]string `json:"params"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	_, steps, err := stepsFor(body.Action, body.Params)
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"steps": steps})
}

func (m *Module) create(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body struct {
		Action     string            `json:"action"`
		Params     map[string]string `json:"params"`
		DeviceID   int64             `json:"device_id"`
		Reason     string            `json:"reason"`
		IncidentID *int64            `json:"incident_id"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	p := Proposal{Action: body.Action, Params: body.Params, DeviceID: body.DeviceID, Reason: body.Reason}
	if body.IncidentID != nil {
		if *body.IncidentID <= 0 {
			m.writeError(w, r, refuse(http.StatusBadRequest, "incident_not_found", "事件不存在"))
			return
		}
		p.IncidentID = *body.IncidentID
	}
	id := user.ID
	req, _, err := m.propose(r.Context(), p, requester{name: user.Username, displayName: user.DisplayName, id: &id, delegationEpoch: user.DelegationEpoch}, "", nil)
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, m.View(r.Context(), req, user))
}

func (m *Module) list(w http.ResponseWriter, r *http.Request, user auth.User) {
	query := r.URL.Query()
	scope := query.Get("scope")
	if scope == "" {
		scope = "todo"
	}
	if scope != "todo" && scope != "waiting" && scope != "mine" && scope != "all" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "actions.scope_invalid", "scope 取值不正确")
		return
	}
	kind := query.Get("type")
	if kind != "" && kind != "action" && kind != "managed" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "actions.type_invalid", "type 取值不正确")
		return
	}
	page, ok := httpapi.PositiveInt(query.Get("page"), 1)
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "actions.page_invalid", "page 必须是正整数")
		return
	}
	pageSize, ok := httpapi.PositiveInt(query.Get("page_size"), 20)
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "actions.page_size_invalid", "page_size 必须是正整数")
		return
	}
	pageSize = min(pageSize, 100)
	items, counts, err := listRequests(r.Context(), m.pool, listFilter{
		scope: scope, kind: kind, username: user.Username, userID: user.ID, canDecide: user.Can("operator"), canManage: user.Can("admin"),
		selfApproval: m.selfApproval, limit: pageSize, offset: (page - 1) * pageSize,
	})
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	now := time.Now()
	m.markNoApprover(r.Context(), items, now)
	for i := range items {
		items[i] = m.forUser(items[i], user, now)
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": counts.total, "todo_count": counts.todo, "waiting_count": counts.waiting})
}

func (m *Module) detail(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	req, err := m.Request(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		m.writeError(w, r, errNotFoundAPI)
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, m.View(r.Context(), req, user))
}

func (m *Module) decideHTTP(w http.ResponseWriter, r *http.Request, user auth.User, approve bool) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Note string `json:"note"`
		// What the approver chooses for a terminal window; ignored otherwise.
		Root         *bool           `json:"root"`
		Minutes      *int            `json:"minutes"`
		Upload       *bool           `json:"upload"`
		Download     *bool           `json:"download"`
		MaxTransfers json.RawMessage `json:"max_transfers"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	choice := &TerminalChoice{Root: body.Root, Minutes: body.Minutes, Upload: body.Upload, Download: body.Download}
	if n := strings.TrimSpace(string(body.MaxTransfers)); n != "" && n != "null" {
		v, err := strconv.Atoi(n) // a whole number, nothing else
		if err != nil {
			m.writeError(w, r, errInvalidMaxTransfers)
			return
		}
		choice.MaxTransfers = &v
	}
	req, err := m.decide(r.Context(), id, user, approve, body.Note, choice)
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, m.View(r.Context(), req, user))
}

func (m *Module) cancelHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	req, err := m.cancel(r.Context(), id, user)
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, m.View(r.Context(), req, user))
}

// writeError answers with a refusal's code, or 500 for anything else.
func (m *Module) writeError(w http.ResponseWriter, r *http.Request, err error) {
	var e *Error
	if !errors.As(err, &e) {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	if params := e.Params(); params != nil {
		httpapi.WriteErrorParams(w, e.Status, "actions."+e.Code, e.Message, params)
		return
	}
	httpapi.WriteErrorCode(w, e.Status, "actions."+e.Code, e.Message)
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	return httpapi.PathID(w, r, "id", "actions.not_found", "审批单不存在")
}
