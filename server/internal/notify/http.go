package notify

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const (
	maxNameLength = 100
	maxURLLength  = 2048
)

var kinds = map[string]bool{kindDingTalk: true, kindFeishu: true, kindWeCom: true, kindWebhook: true}

// Register adds the admin-only channel and delivery routes.
func (s *Service) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/notify/channels", "admin", s.listChannels)
	r.Handle("POST /api/v1/notify/channels", "admin", s.createChannelHandler)
	r.Handle("PUT /api/v1/notify/channels/{id}", "admin", s.updateChannelHandler)
	r.Handle("DELETE /api/v1/notify/channels/{id}", "admin", s.deleteChannelHandler)
	r.Handle("POST /api/v1/notify/channels/{id}/test", "admin", s.testChannel)
	r.Handle("GET /api/v1/notify/deliveries", "admin", s.listDeliveries)
	r.Handle("POST /api/v1/notify/deliveries/{id}/retry", "admin", s.retryDelivery)
}

func (s *Service) listChannels(w http.ResponseWriter, r *http.Request, _ auth.User) {
	items, err := s.channels(r.Context(), 0)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

type channelRequest struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	URL         string `json:"url"`
	Secret      string `json:"secret"`
	ClearSecret bool   `json:"clear_secret"`
	Enabled     *bool  `json:"enabled"`
}

func (s *Service) createChannelHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body channelRequest
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	if !kinds[body.Kind] {
		httpapi.WriteError(w, http.StatusBadRequest, "渠道类型必须是 dingtalk、feishu、wecom 或 webhook")
		return
	}
	if body.URL == "" {
		httpapi.WriteError(w, http.StatusBadRequest, "请填写 Webhook 地址")
		return
	}
	if !validInput(w, body) {
		return
	}
	id, err := s.createChannel(r.Context(), channelInput{
		Name: strings.TrimSpace(body.Name), Kind: body.Kind, URL: body.URL, Secret: body.Secret, Enabled: body.Enabled,
	})
	if s.failed(w, r, err) {
		return
	}
	s.audit(r, user, "notify.channel.create", "notify_channel", id)
	s.writeChannel(w, r, http.StatusCreated, id)
}

func (s *Service) updateChannelHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body channelRequest
	if !httpapi.ReadJSON(w, r, &body) || !validInput(w, body) {
		return
	}
	err := s.updateChannel(r.Context(), id, channelInput{
		Name: strings.TrimSpace(body.Name), URL: body.URL, Secret: body.Secret, ClearSecret: body.ClearSecret, Enabled: body.Enabled,
	})
	if s.failed(w, r, err) {
		return
	}
	s.audit(r, user, "notify.channel.update", "notify_channel", id)
	s.writeChannel(w, r, http.StatusOK, id)
}

func (s *Service) deleteChannelHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if s.failed(w, r, s.deleteChannel(r.Context(), id)) {
		return
	}
	s.audit(r, user, "notify.channel.delete", "notify_channel", id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) testChannel(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	deliveryID, err := s.sendTest(r.Context(), id)
	if s.failed(w, r, err) {
		return
	}
	s.audit(r, user, "notify.channel.test", "notify_channel", id)
	s.writeDelivery(w, r, http.StatusOK, deliveryID)
}

func (s *Service) listDeliveries(w http.ResponseWriter, r *http.Request, _ auth.User) {
	page, size, ok := pageParams(w, r)
	if !ok {
		return
	}
	items, total, err := s.deliveries(r.Context(), 0, size, (page-1)*size)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

func (s *Service) retryDelivery(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if s.failed(w, r, s.retry(r.Context(), id)) {
		return
	}
	s.audit(r, user, "notify.delivery.retry", "notify_delivery", id)
	s.writeDelivery(w, r, http.StatusOK, id)
}

// validInput checks what create and update share. An empty URL is allowed here: update reads it as "keep".
func validInput(w http.ResponseWriter, body channelRequest) bool {
	name := strings.TrimSpace(body.Name)
	if name == "" || utf8.RuneCountInString(name) > maxNameLength {
		httpapi.WriteError(w, http.StatusBadRequest, fmt.Sprintf("渠道名称不能为空，且不超过 %d 个字", maxNameLength))
		return false
	}
	if body.URL != "" {
		u, err := url.Parse(body.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(body.URL) > maxURLLength {
			httpapi.WriteError(w, http.StatusBadRequest, "Webhook 地址必须是 http 或 https 的完整地址")
			return false
		}
	}
	return true
}

// failed answers for err and reports whether there was one.
func (s *Service) failed(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, errNameTaken):
		httpapi.WriteError(w, http.StatusConflict, "已有同名的通知渠道")
	case errors.Is(err, errNotFound):
		httpapi.WriteError(w, http.StatusNotFound, "记录不存在")
	case errors.Is(err, errCredentialsLost):
		httpapi.WriteError(w, http.StatusBadRequest, "这个渠道的凭据用当前主密钥解不开，请重新填写地址")
	case errors.Is(err, errNotFailed):
		httpapi.WriteError(w, http.StatusConflict, "只有发送失败的记录可以重发")
	default:
		httpapi.Fail(s.log, w, r, err)
	}
	return true
}

func (s *Service) writeChannel(w http.ResponseWriter, r *http.Request, status int, id int64) {
	items, err := s.channels(r.Context(), id)
	if err != nil || len(items) == 0 {
		httpapi.Fail(s.log, w, r, fmt.Errorf("reload channel %d: %w", id, err))
		return
	}
	httpapi.WriteJSON(w, status, items[0])
}

func (s *Service) writeDelivery(w http.ResponseWriter, r *http.Request, status int, id int64) {
	items, _, err := s.deliveries(r.Context(), id, 1, 0)
	if err != nil || len(items) == 0 {
		httpapi.Fail(s.log, w, r, fmt.Errorf("reload delivery %d: %w", id, err))
		return
	}
	httpapi.WriteJSON(w, status, items[0])
}

func (s *Service) audit(r *http.Request, user auth.User, action, target string, id int64) {
	if err := s.auth.Audit(r.Context(), user.Username, action, target+":"+strconv.FormatInt(id, 10)); err != nil {
		s.log.Error("write audit log", "action", action, "error", err)
	}
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteError(w, http.StatusNotFound, "记录不存在")
		return 0, false
	}
	return id, true
}

// pageParams reads page (default 1) and page_size (default 20, at most 100).
func pageParams(w http.ResponseWriter, r *http.Request) (page, size int, ok bool) {
	page, size = 1, 20
	query := r.URL.Query()
	for name, target := range map[string]*int{"page": &page, "page_size": &size} {
		if value := query.Get(name); value != "" {
			n, err := strconv.Atoi(value)
			if err != nil || n < 1 || (name == "page_size" && n > 100) {
				httpapi.WriteError(w, http.StatusBadRequest, "分页参数不合法")
				return 0, 0, false
			}
			*target = n
		}
	}
	return page, size, true
}
