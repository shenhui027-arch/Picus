package incidents

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

func (s *Service) Register(r *httpapi.Router) {
	r.HandlePublic("POST /api/v1/incidents/alertmanager", s.alertmanager)
	r.HandleAPIRead("/api/v1/incidents", auth.ScopeIncidents, s.list)
	// The literal path is more specific than {id}, so ServeMux routes it here and never to detail.
	r.Handle("GET /api/v1/incidents/ingest", "viewer", s.ingestStatus)
	r.Handle("GET /api/v1/incidents/summary", "viewer", s.summary)
	r.HandleAPIRead("/api/v1/incidents/groups", auth.ScopeIncidents, s.groups)
	r.HandleAPIRead("/api/v1/incidents/{id}", auth.ScopeIncidents, s.detail)
	for _, action := range []string{"acknowledge", "resolve", "close"} {
		r.Handle("POST /api/v1/incidents/{id}/"+action, "operator", func(w http.ResponseWriter, req *http.Request, user auth.User) {
			s.action(w, req, user, action)
		})
	}
	for _, action := range []string{"remove", "move", "primary"} {
		r.Handle("POST /api/v1/incidents/{id}/group/"+action, "operator", func(w http.ResponseWriter, req *http.Request, user auth.User) {
			s.groupAction(w, req, user, action)
		})
	}
}

// groups lists fault groups, newest activity first; the filters match like the incident list's,
// a group matching when any member has the status and its most severe member has the severity.
func (s *Service) groups(w http.ResponseWriter, r *http.Request, _ auth.User) {
	query := r.URL.Query()
	statuses, ok := splitAllowed(query.Get("status"), StatusFiring, StatusAcknowledged, StatusResolved, StatusClosed)
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "incidents.status_invalid", "status 取值不正确")
		return
	}
	severities, ok := splitAllowed(query.Get("severity"), "P1", "P2", "P3", "P4")
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "incidents.severity_invalid", "severity 取值不正确")
		return
	}
	page, ok := httpapi.PositiveInt(query.Get("page"), 1)
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "incidents.page_invalid", "page 必须是正整数")
		return
	}
	pageSize, ok := httpapi.PositiveInt(query.Get("page_size"), 20)
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "incidents.page_size_invalid", "page_size 必须是正整数")
		return
	}
	pageSize = min(pageSize, 100)
	items, total, err := s.listGroups(r.Context(), s.pool, groupFilter{
		statuses: statuses, severities: severities, limit: pageSize, offset: (page - 1) * pageSize,
	})
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

func (s *Service) groupAction(w http.ResponseWriter, r *http.Request, user auth.User, action string) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "incidents.not_found", "事件不存在")
		return
	}
	var body struct {
		GroupID int64 `json:"group_id"` // move only
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	var conflict conflictError
	switch err := s.regroup(r.Context(), id, action, body.GroupID, 0, user); {
	case errors.Is(err, errNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "incidents.not_found", "事件不存在")
	case errors.Is(err, errGroupNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "incidents.group_not_found", "故障组不存在")
	case errors.As(err, &conflict):
		httpapi.WriteErrorCode(w, http.StatusConflict, "incidents."+conflict.code, conflict.text)
	case err != nil:
		httpapi.Fail(s.log, w, r, err)
	default:
		s.writeDetail(w, r, id)
	}
}

func (s *Service) alertmanager(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Security.AlertWebhookToken == "" {
		httpapi.WriteErrorCode(w, http.StatusServiceUnavailable, "incidents.ingest_not_configured", "告警接入没有配置密钥")
		return
	}
	// Hashing first makes the comparison constant-time in the token's length too.
	got := sha256.Sum256([]byte(r.Header.Get("Authorization")))
	want := sha256.Sum256([]byte("Bearer " + s.cfg.Security.AlertWebhookToken))
	if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
		httpapi.WriteErrorCode(w, http.StatusUnauthorized, "incidents.ingest_token_invalid", "告警接入密钥不正确")
		return
	}

	// Not httpapi.ReadJSON: Alertmanager bodies can exceed 1 MiB and carry fields we do not read.
	var payload webhookPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&payload); err != nil {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "incidents.payload_invalid", "请求体不是合法的 Alertmanager 通知")
		return
	}
	for i := range payload.Alerts {
		alert := &payload.Alerts[i]
		if alert.Fingerprint == "" || (alert.Status != "firing" && alert.Status != "resolved") {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "incidents.alert_invalid", "告警缺少 fingerprint 或状态不正确")
			return
		}
		alert.Labels = orEmpty(alert.Labels)
		alert.Annotations = orEmpty(alert.Annotations)
	}
	payload.CommonLabels = orEmpty(payload.CommonLabels)

	if err := s.ingest(r.Context(), payload); err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ingestStatus tells the console whether alerts can arrive at all, without revealing the token.
func (s *Service) ingestStatus(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	httpapi.WriteJSON(w, http.StatusOK, map[string]bool{"configured": s.cfg.Security.AlertWebhookToken != ""})
}

func orEmpty(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, _ auth.User) {
	query := r.URL.Query()
	statuses, ok := splitAllowed(query.Get("status"), StatusFiring, StatusAcknowledged, StatusResolved, StatusClosed)
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "incidents.status_invalid", "status 取值不正确")
		return
	}
	severities, ok := splitAllowed(query.Get("severity"), "P1", "P2", "P3", "P4")
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "incidents.severity_invalid", "severity 取值不正确")
		return
	}
	page, ok := httpapi.PositiveInt(query.Get("page"), 1)
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "incidents.page_invalid", "page 必须是正整数")
		return
	}
	pageSize, ok := httpapi.PositiveInt(query.Get("page_size"), 20)
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "incidents.page_size_invalid", "page_size 必须是正整数")
		return
	}
	pageSize = min(pageSize, 100)

	offset := (page - 1) * pageSize
	var (
		items []Incident
		total int
		err   error
	)
	if query.Get("activity") == "active" {
		items, total, err = s.ActiveAlerts(r.Context(), severities, pageSize, offset)
	} else {
		items, total, err = listIncidents(r.Context(), s.pool, listFilter{
			statuses: statuses, severities: severities, limit: pageSize, offset: offset,
		})
	}
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

// splitAllowed parses a comma-separated filter; empty means no filter (nil).
func splitAllowed(raw string, allowed ...string) ([]string, bool) {
	if raw == "" {
		return nil, true
	}
	values := strings.Split(raw, ",")
	for _, v := range values {
		if !slices.Contains(allowed, v) {
			return nil, false
		}
	}
	return values, true
}

func (s *Service) detail(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "incidents.not_found", "事件不存在")
		return
	}
	s.writeDetail(w, r, id)
}

func (s *Service) writeDetail(w http.ResponseWriter, r *http.Request, id int64) {
	inc, err := getIncident(r.Context(), s.pool, id)
	if errors.Is(err, errNotFound) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "incidents.not_found", "事件不存在")
		return
	}
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	timeline, err := listTimeline(r.Context(), s.pool, id)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	alerts, err := listAlerts(r.Context(), s.pool, id)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	group, err := s.groupOf(r.Context(), s.pool, id)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	route, err := s.LocalRoute(r.Context(), id)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"incident": inc, "timeline": timeline, "group": group, "alerts": alerts, "alert_route": route,
	})
}

func (s *Service) action(w http.ResponseWriter, r *http.Request, user auth.User, action string) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "incidents.not_found", "事件不存在")
		return
	}
	var body struct {
		Note          string `json:"note"`
		Takeover      bool   `json:"takeover"`       // acknowledge only
		ConfirmFiring bool   `json:"confirm_firing"` // resolve only
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	note := strings.TrimSpace(body.Note)
	if utf8.RuneCountInString(note) > 500 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "incidents.note_too_long", "备注最多 500 字")
		return
	}
	var conflict conflictError
	switch err := s.act(r.Context(), id, action, user, note, body.Takeover, body.ConfirmFiring); {
	case errors.Is(err, errNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "incidents.not_found", "事件不存在")
	case errors.As(err, &conflict):
		if conflict.params != nil {
			httpapi.WriteErrorParams(w, http.StatusConflict, "incidents."+conflict.code, conflict.text, conflict.params)
		} else {
			httpapi.WriteErrorCode(w, http.StatusConflict, "incidents."+conflict.code, conflict.text)
		}
	case err != nil:
		httpapi.Fail(s.log, w, r, err)
	default:
		s.writeDetail(w, r, id)
	}
}
