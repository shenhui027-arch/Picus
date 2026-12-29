package notify

import (
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const (
	maxNameLength = 100
	maxURLLength  = 2048
)

var kinds = map[string]bool{kindDingTalk: true, kindFeishu: true, kindWeCom: true, kindWebhook: true, kindIMBot: true, kindEmail: true}

// Register adds the channel reference and admin notification routes.
func (s *Service) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/notify/channel-names", "viewer", s.listChannelNames)
	r.Handle("GET /api/v1/notify/channels", "admin", s.listChannels)
	r.Handle("POST /api/v1/notify/channels", "admin", s.createChannelHandler)
	r.Handle("PUT /api/v1/notify/channels/{id}", "admin", s.updateChannelHandler)
	r.Handle("DELETE /api/v1/notify/channels/{id}", "admin", s.deleteChannelHandler)
	r.Handle("POST /api/v1/notify/channels/{id}/test", "admin", s.testChannel)
	r.Handle("GET /api/v1/notify/deliveries", "admin", s.listDeliveries)
	r.Handle("GET /api/v1/notify/deliveries/summary", "admin", s.deliveriesSummary)
	r.Handle("POST /api/v1/notify/deliveries/{id}/retry", "admin", s.retryDelivery)
}

func (s *Service) listChannelNames(w http.ResponseWriter, r *http.Request, _ auth.User) {
	view, err := s.PolicyChannels(r.Context())
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": view.Items, "truncated": view.Truncated})
}

func (s *Service) listChannels(w http.ResponseWriter, r *http.Request, _ auth.User) {
	items, err := s.channels(r.Context(), 0)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

type emailInput = emailSettings

type channelRequest struct {
	Name        string      `json:"name"`
	Kind        string      `json:"kind"`
	URL         string      `json:"url"`
	Secret      string      `json:"secret"`
	ClearSecret bool        `json:"clear_secret"`
	Enabled     *bool       `json:"enabled"`
	Email       *emailInput `json:"email"`
}

func (s *Service) createChannelHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body channelRequest
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	if code, message := validInput(&body, true, false); code != "" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, code, message)
		return
	}
	var id int64
	err := pgx.BeginFunc(r.Context(), s.pool, func(tx pgx.Tx) error {
		var err error
		id, err = s.createChannel(r.Context(), tx, channelInput{
			Name: body.Name, Kind: body.Kind, URL: body.URL, Secret: body.Secret, Enabled: body.Enabled, Email: body.Email,
		}, user.Username, nil)
		return err
	})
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
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	body.Kind = "" // the stored kind is immutable
	if body.URL != "" {
		err := s.pool.QueryRow(r.Context(), `SELECT kind FROM notify_channels WHERE id = $1`, id).Scan(&body.Kind)
		if errors.Is(err, pgx.ErrNoRows) {
			err = errNotFound
		}
		if s.failed(w, r, err) {
			return
		}
	}
	if code, message := validInput(&body, false, false); code != "" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, code, message)
		return
	}
	err := s.updateChannel(r.Context(), id, channelInput{
		Name: body.Name, URL: body.URL, Secret: body.Secret, ClearSecret: body.ClearSecret, Enabled: body.Enabled, Email: body.Email,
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
	var body struct {
		ConfirmedAttempts *int `json:"confirmed_attempts"`
	}
	if r.ContentLength != 0 && !httpapi.ReadJSON(w, r, &body) {
		return
	}
	if s.failed(w, r, s.retry(r.Context(), id, user.Username, body.ConfirmedAttempts)) {
		return
	}
	s.writeDelivery(w, r, http.StatusOK, id)
}

// validInput validates and normalizes the channel request before it is stored.
func validInput(body *channelRequest, creating, allowMissingURL bool) (code, message string) {
	if creating {
		switch {
		case !kinds[body.Kind]:
			return "notify.kind_invalid", "渠道类型必须是 dingtalk、feishu、wecom、webhook、imbot 或 email"
		case body.Kind == kindEmail && body.Email == nil:
			return "notify.email_required", "请填写邮件渠道设置"
		case body.Kind != kindEmail && body.URL == "" && !allowMissingURL:
			return "notify.url_required", "请填写 Webhook 地址"
		case body.Kind != kindEmail && (!targetFits(body.Kind, body.URL) || body.Email != nil):
			return "notify.target_invalid", errTargetInvalid.Error()
		}
	}
	body.Name = strings.TrimSpace(body.Name)
	if body.Name == "" || utf8.RuneCountInString(body.Name) > maxNameLength {
		return "notify.name_invalid", fmt.Sprintf("渠道名称不能为空，且不超过 %d 个字", maxNameLength)
	}
	if body.Kind == kindEmail || body.Email != nil {
		if body.URL != "" {
			return "notify.url_invalid", "邮件渠道的 URL 必须为空"
		}
		if body.Email == nil {
			return "", ""
		}
		if code := body.Email.check(); code != "" {
			message := map[string]string{
				"notify.email_host_invalid":       "请填写有效的 SMTP 主机名或 IP 地址",
				"notify.email_port_invalid":       "SMTP 端口必须在 1–65535 之间",
				"notify.email_security_invalid":   "SMTP 加密方式必须是 none、starttls 或 tls",
				"notify.email_from_invalid":       "请填写有效的发件人地址",
				"notify.email_recipients_invalid": "请填写 1–50 个有效的收件人地址",
				"notify.email_language_invalid":   "邮件语言必须是 zh-CN、zh-TW 或 en，也可以留空",
			}[code]
			return code, message
		}
		seen := make(map[string]bool, len(body.Email.Recipients))
		recipients := make([]string, 0, len(body.Email.Recipients))
		for _, item := range body.Email.Recipients {
			addr, _ := mail.ParseAddress(item) // check validated every address
			key := strings.ToLower(addr.Address)
			if !seen[key] {
				recipients = append(recipients, addr.Address)
				seen[key] = true
			}
		}
		body.Email.Recipients = recipients
		return "", ""
	}
	if body.URL != "" {
		u, err := url.Parse(body.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != kindIMBot) || u.Host == "" || len(body.URL) > maxURLLength {
			return "notify.url_invalid", "Webhook 地址必须是 http 或 https 的完整地址"
		}
	}
	return "", ""
}

// failed answers for err and reports whether there was one.
func (s *Service) failed(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, errNameTaken):
		httpapi.WriteErrorCode(w, http.StatusConflict, "notify.name_taken", "已有同名的通知渠道")
	case errors.Is(err, errTargetInvalid):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "notify.target_invalid", errTargetInvalid.Error())
	case errors.Is(err, errNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "notify.not_found", "记录不存在")
	case errors.Is(err, errCredentialsLost):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "notify.credentials_lost", "这个渠道的凭据用当前主密钥解不开，请重新填写地址")
	case errors.Is(err, errRetryForbidden):
		httpapi.WriteErrorCode(w, http.StatusConflict, "notify.retry_forbidden", "这条投递已停止，不能重发")
	case errors.Is(err, errRetryConfirmationRequired):
		httpapi.WriteErrorCode(w, http.StatusConflict, "notify.retry_confirmation_required", "请核对最新投递记录，确认可能重复后再重发")
	case errors.Is(err, errNotFailed):
		httpapi.WriteErrorCode(w, http.StatusConflict, "notify.not_failed", "只有发送失败或接收结果未确认的记录可以重发")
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
	return httpapi.PathID(w, r, "id", "notify.not_found", "记录不存在")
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
