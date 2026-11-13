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

var kinds = map[string]bool{kindDingTalk: true, kindFeishu: true, kindWeCom: true, kindWebhook: true, kindIMBot: true}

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
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "notify.kind_invalid", "渠道类型必须是 dingtalk、feishu、wecom、webhook 或 imbot")
		return
	}
	if body.URL == "" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "notify.url_required", "请填写 Webhook 地址")
		return
	}
	if !targetFits(body.Kind, body.URL) {
		s.failed(w, r, errTargetInvalid)
		return
	}
	if !validInput(w, body) {
		return
	}
	id, err := s.createChannel(r.Context(), channelInput{
		Name: strings.TrimSpace(body.Name), Kind: body.Kind, URL: body.URL, Secret: body.Secret, Enabled: body.Enabled,
	}, user.Username)
	if s.failed(w, r, err) {
		return
	}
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
	}, user.Username)
	if s.failed(w, r, err) {
		return
	}
	s.writeChannel(w, r, http.StatusOK, id)
}

func (s *Service) deleteChannelHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if s.failed(w, r, s.deleteChannel(r.Context(), id, user.Username)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) testChannel(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	deliveryID, err := s.sendTest(r.Context(), id, user.Username)
	if s.failed(w, r, err) {
		return
	}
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
	if s.failed(w, r, s.retry(r.Context(), id, user.Username)) {
		return
	}
	s.writeDelivery(w, r, http.StatusOK, id)
}

// validInput checks what create and update share. An empty URL is allowed here: update reads it as "keep".
func validInput(w http.ResponseWriter, body channelRequest) bool {
	name := strings.TrimSpace(body.Name)
	if name == "" || utf8.RuneCountInString(name) > maxNameLength {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "notify.name_invalid", fmt.Sprintf("渠道名称不能为空，且不超过 %d 个字", maxNameLength))
		return false
	}
	if body.URL != "" {
		u, err := url.Parse(body.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != kindIMBot) || u.Host == "" || len(body.URL) > maxURLLength {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "notify.url_invalid", "Webhook 地址必须是 http 或 https 的完整地址")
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
		httpapi.WriteErrorCode(w, http.StatusConflict, "notify.name_taken", "已有同名的通知渠道")
	case errors.Is(err, errTargetInvalid):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "notify.target_invalid", "这类渠道的地址不对：IM 机器人渠道要选择机器人会话，其它渠道要填 http 或 https 地址")
	case errors.Is(err, errNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "notify.not_found", "记录不存在")
	case errors.Is(err, errCredentialsLost):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "notify.credentials_lost", "这个渠道的凭据用当前主密钥解不开，请重新填写地址")
	case errors.Is(err, errNotFailed):
		httpapi.WriteErrorCode(w, http.StatusConflict, "notify.not_failed", "只有发送失败的记录可以重发")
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

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "notify.not_found", "记录不存在")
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
				httpapi.WriteErrorCode(w, http.StatusBadRequest, "notify.page_invalid", "分页参数不合法")
				return 0, 0, false
			}
			*target = n
		}
	}
	return page, size, true
}
