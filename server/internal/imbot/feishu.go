package imbot

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"picus/internal/httpapi"
)

type feishu struct {
	cfg          config
	client       *http.Client
	mu           sync.Mutex
	token        string
	tokenExpires time.Time
	botOpenID    string
	botOnce      sync.Once
}

var _ connector = (*feishu)(nil)

var connFeishuMention = regexp.MustCompile(`@_user_[0-9]+`)

type connFeishuResponse struct {
	Code *int            `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

func connFeishuAuth(code int) bool {
	// Auth-code classifications other than 99991663 still need live verification.
	switch code {
	case 10003, 10014, 99991661, 99991662, 99991663, 99991664:
		return true
	default:
		return false
	}
}

func (f *feishu) accessToken(ctx context.Context) (string, error) {
	if !connLock(ctx, &f.mu) {
		return "", failure(reasonUnreachable, "")
	}
	defer f.mu.Unlock()
	if f.token != "" && time.Now().Before(f.tokenExpires.Add(-5*time.Minute)) {
		return f.token, nil
	}
	if f.cfg.AppID == "" || f.cfg.AppSecret == "" {
		return "", failure(reasonIncomplete, "")
	}
	address, err := connURL(f.cfg.BaseURL, "https://open.feishu.cn", "/open-apis/auth/v3/tenant_access_token/internal", nil)
	if err != nil {
		return "", err
	}
	body, _, err := connCall(ctx, f.client, http.MethodPost, address, nil, map[string]string{"app_id": f.cfg.AppID, "app_secret": f.cfg.AppSecret})
	if err != nil {
		return "", err
	}
	var response struct {
		connFeishuResponse
		Token  string `json:"tenant_access_token"`
		Expire int64  `json:"expire"`
	}
	if json.Unmarshal(body, &response) != nil || response.Code == nil {
		return "", failure(reasonProtocol, "")
	}
	if *response.Code != 0 {
		reason := reasonRejected
		if connFeishuAuth(*response.Code) {
			reason = reasonAuth
		}
		return "", connFailure(f.cfg, reason, strconv.Itoa(*response.Code), response.Msg, response.Token, f.token)
	}
	if response.Token == "" || response.Expire <= 0 || response.Expire > 86400 {
		return "", failure(reasonProtocol, "")
	}
	f.token = response.Token
	f.tokenExpires = time.Now().Add(time.Duration(response.Expire) * time.Second)
	return f.token, nil
}

func (f *feishu) invalidate(ctx context.Context, token string) {
	if !connLock(ctx, &f.mu) {
		return
	}
	defer f.mu.Unlock()
	if f.token == token {
		f.token, f.tokenExpires = "", time.Time{}
	}
}

func (f *feishu) api(ctx context.Context, method, path string, query url.Values, payload, result any) error {
	for attempt := 0; attempt < 2; attempt++ {
		token, err := f.accessToken(ctx)
		if err != nil {
			return err
		}
		address, err := connURL(f.cfg.BaseURL, "https://open.feishu.cn", path, query)
		if err != nil {
			return err
		}
		body, status, callErr := connCall(ctx, f.client, method, address, http.Header{"Authorization": {"Bearer " + token}}, payload)
		var response connFeishuResponse
		parseErr := json.Unmarshal(body, &response)
		expired := response.Code != nil && *response.Code == 99991663
		if attempt == 0 && (expired || status == http.StatusUnauthorized) {
			f.invalidate(ctx, token)
			continue
		}
		if callErr != nil {
			return callErr
		}
		if parseErr != nil || response.Code == nil {
			return failure(reasonProtocol, "")
		}
		if *response.Code != 0 {
			reason := reasonRejected
			if connFeishuAuth(*response.Code) {
				reason = reasonAuth
			}
			return connFailure(f.cfg, reason, strconv.Itoa(*response.Code), response.Msg, token)
		}
		if result != nil && json.Unmarshal(body, result) != nil {
			return failure(reasonProtocol, "")
		}
		return nil
	}
	return failure(reasonAuth, "")
}

func (f *feishu) check(ctx context.Context) error {
	_, err := f.accessToken(ctx)
	return err
}

func (f *feishu) loadBot(ctx context.Context) {
	var response struct {
		Bot struct {
			OpenID string `json:"open_id"`
		} `json:"bot"`
		Data struct {
			Bot struct {
				OpenID string `json:"open_id"`
			} `json:"bot"`
		} `json:"data"`
	}
	if f.api(ctx, http.MethodGet, "/open-apis/bot/v3/info", nil, nil, &response) != nil {
		return
	}
	// The bot-info envelope has not been verified against a live platform.
	id := response.Bot.OpenID
	if id == "" {
		id = response.Data.Bot.OpenID
	}
	if !connLock(ctx, &f.mu) {
		return
	}
	f.botOpenID = id
	f.mu.Unlock()
}

func (f *feishu) send(ctx context.Context, to target, kind string, content any) (string, error) {
	id, idType := to.User, "open_id"
	if to.Chat != "" {
		id, idType = to.Chat, "chat_id"
	}
	if id == "" {
		return "", failure(reasonRejected, "")
	}
	encoded, err := json.Marshal(content)
	if err != nil {
		return "", failure(reasonProtocol, "")
	}
	uuid, err := connUUID()
	if err != nil {
		return "", err
	}
	var response struct {
		Data struct {
			MessageID string `json:"message_id"`
		} `json:"data"`
	}
	err = f.api(ctx, http.MethodPost, "/open-apis/im/v1/messages", url.Values{"receive_id_type": {idType}}, map[string]string{
		"receive_id": id, "msg_type": kind, "content": string(encoded), "uuid": uuid,
	}, &response)
	if err != nil {
		return "", err
	}
	if response.Data.MessageID == "" {
		return "", failure(reasonProtocol, "")
	}
	return response.Data.MessageID, nil
}

func (f *feishu) sendText(ctx context.Context, to target, text string) error {
	// Entity handling in text messages still needs live verification.
	text = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(text)
	_, err := f.send(ctx, to, "text", map[string]string{"text": text})
	return err
}

func (f *feishu) sendCard(ctx context.Context, to target, c card) (string, string, error) {
	ref, err := f.send(ctx, to, "interactive", connFeishuCard(c))
	return ref, "", err
}

func (f *feishu) updateCard(ctx context.Context, ref, aux string, c card) error {
	if ref == "" {
		return failure(reasonRejected, "")
	}
	encoded, _ := json.Marshal(connFeishuCard(c))
	return f.api(ctx, http.MethodPatch, "/open-apis/im/v1/messages/"+url.PathEscape(ref), nil, map[string]string{"content": string(encoded)}, nil)
}

func connFeishuMD(s string) string {
	var out strings.Builder
	for _, r := range s {
		if strings.ContainsRune("&<>*_[]~`", r) {
			fmt.Fprintf(&out, "&#%d;", r)
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

func connFeishuCard(c card) map[string]any {
	plain := func(s string) map[string]string { return map[string]string{"tag": "plain_text", "content": s} }
	var elements []any
	for _, field := range c.Fields {
		elements = append(elements, map[string]any{"tag": "div", "text": map[string]string{
			"tag": "lark_md", "content": "**" + connFeishuMD(field.Label) + "**：" + connFeishuMD(field.Value),
		}})
	}
	if c.Text != "" {
		elements = append(elements, map[string]any{"tag": "div", "text": map[string]string{"tag": "lark_md", "content": connFeishuMD(c.Text)}})
	}
	if c.Footer != "" {
		elements = append(elements, map[string]any{"tag": "note", "elements": []any{plain(c.Footer)}})
	}
	actions := make([]any, 0, len(c.Buttons)+1)
	// The 1.0-button to v2-callback pairing still needs live verification.
	for _, button := range c.Buttons {
		style := button.Style
		if style != "primary" && style != "danger" {
			style = "default"
		}
		actions = append(actions, map[string]any{"tag": "button", "text": plain(button.Label), "type": style, "value": map[string]string{"t": button.Token}})
	}
	if c.Link != "" {
		actions = append(actions, map[string]any{"tag": "button", "text": plain(c.LinkTo), "type": "default", "url": c.Link})
	}
	if len(actions) > 0 {
		elements = append(elements, map[string]any{"tag": "action", "actions": actions})
	}
	if elements == nil {
		elements = []any{}
	}
	tone := c.Tone
	switch tone {
	case "red", "orange", "yellow", "blue", "green", "grey":
	default:
		tone = "blue"
	}
	return map[string]any{
		"config": map[string]bool{"update_multi": true, "wide_screen_mode": true},
		"header": map[string]any{"template": tone, "title": plain(c.Title)}, "elements": elements,
	}
}

type connFeishuEvent struct {
	Type      string `json:"type"`
	Challenge string `json:"challenge"`
	Token     string `json:"token"`
	Header    struct {
		EventID    string `json:"event_id"`
		EventType  string `json:"event_type"`
		CreateTime string `json:"create_time"`
		AppID      string `json:"app_id"`
		Token      string `json:"token"`
	} `json:"header"`
	Event json.RawMessage `json:"event"`
}

func (f *feishu) event(ctx context.Context, body []byte, h handler) (map[string]any, error) {
	var envelope connFeishuEvent
	if json.Unmarshal(body, &envelope) != nil {
		return nil, failure(reasonProtocol, "")
	}
	if envelope.Header.AppID != "" && envelope.Header.AppID != f.cfg.AppID {
		return nil, failure(reasonAuth, "")
	}
	// Card timestamp precision is inconsistent in docs and has not been verified live.
	at, valid := connTime(envelope.Header.CreateTime)
	if !valid || !h.fresh(ctx, Feishu, envelope.Header.EventID, at) {
		return nil, nil
	}
	switch envelope.Header.EventType {
	case "im.message.receive_v1":
		var event struct {
			Sender struct {
				SenderID struct {
					OpenID string `json:"open_id"`
				} `json:"sender_id"`
				SenderType string `json:"sender_type"`
			} `json:"sender"`
			Message struct {
				ChatID      string `json:"chat_id"`
				ChatType    string `json:"chat_type"`
				MessageType string `json:"message_type"`
				Content     string `json:"content"`
				Mentions    []struct {
					ID struct {
						OpenID string `json:"open_id"`
					} `json:"id"`
				} `json:"mentions"`
			} `json:"message"`
		}
		if json.Unmarshal(envelope.Event, &event) != nil {
			return nil, failure(reasonProtocol, "")
		}
		if event.Message.MessageType != "text" || event.Sender.SenderID.OpenID == "" || event.Sender.SenderType == "bot" {
			return nil, nil
		}
		if event.Message.ChatType != "p2p" && event.Message.ChatType != "group" {
			return nil, nil
		}
		var content struct {
			Text string `json:"text"`
		}
		if json.Unmarshal([]byte(event.Message.Content), &content) != nil {
			return nil, failure(reasonProtocol, "")
		}
		group := event.Message.ChatType == "group"
		mentioned := !group
		if group && f.cfg.Mode == modeCallback {
			// Callback mode has no startup hook; learn the bot only after a verified, fresh event.
			f.botOnce.Do(func() {
				lookupCtx, lookupCancel := context.WithTimeout(ctx, 750*time.Millisecond)
				defer lookupCancel()
				f.loadBot(lookupCtx)
			})
		}
		if !connLock(ctx, &f.mu) {
			return nil, nil
		}
		botID := f.botOpenID
		f.mu.Unlock()
		for _, mention := range event.Message.Mentions {
			if botID == "" || mention.ID.OpenID == botID {
				mentioned = true
			}
		}
		chatID := ""
		if group {
			chatID = event.Message.ChatID
		}
		h.message(inMessage{Platform: Feishu, UserID: event.Sender.SenderID.OpenID, ChatID: chatID,
			Group: group, Mentioned: mentioned, Text: strings.TrimSpace(connFeishuMention.ReplaceAllString(content.Text, ""))})
	case "card.action.trigger":
		var event struct {
			Operator struct {
				OpenID string `json:"open_id"`
			} `json:"operator"`
			Action struct {
				Value struct {
					Token string `json:"t"`
				} `json:"value"`
			} `json:"action"`
			Context struct {
				MessageID string `json:"open_message_id"`
			} `json:"context"`
		}
		if json.Unmarshal(envelope.Event, &event) != nil {
			return nil, failure(reasonProtocol, "")
		}
		if event.Operator.OpenID == "" || event.Action.Value.Token == "" {
			return nil, nil
		}
		result := h.action(ctx, inAction{Platform: Feishu, UserID: event.Operator.OpenID, Token: event.Action.Value.Token, MessageRef: event.Context.MessageID})
		response := map[string]any{"toast": map[string]string{"type": "info", "content": result.Toast}}
		if result.Card != nil {
			response["card"] = map[string]any{"type": "raw", "data": connFeishuCard(*result.Card)}
		}
		return response, nil
	case "im.chat.member.bot.added_v1":
		var event struct {
			ChatID string `json:"chat_id"`
			Name   string `json:"name"`
		}
		if json.Unmarshal(envelope.Event, &event) != nil {
			return nil, failure(reasonProtocol, "")
		}
		if event.ChatID != "" {
			h.seen(ctx, Feishu, event.ChatID, event.Name)
		}
	}
	return nil, nil
}

func (f *feishu) decrypt(body []byte) ([]byte, error) {
	var envelope struct {
		Encrypt string `json:"encrypt"`
	}
	if json.Unmarshal(body, &envelope) != nil || envelope.Encrypt == "" {
		return nil, failure(reasonProtocol, "")
	}
	data, err := base64.StdEncoding.DecodeString(envelope.Encrypt)
	if err != nil || len(data) <= aes.BlockSize {
		return nil, failure(reasonProtocol, "")
	}
	key := sha256.Sum256([]byte(f.cfg.EncryptKey))
	plain, err := aesCBCDecrypt(key[:], data[:aes.BlockSize], data[aes.BlockSize:])
	if err == nil && json.Valid(plain) {
		return plain, nil
	}
	// The documented SDK-compatible padding fallback has not been live-verified.
	plain, err = connCBCPlain(key[:], data[:aes.BlockSize], data[aes.BlockSize:])
	if err == nil {
		first, last := bytes.IndexByte(plain, '{'), bytes.LastIndexByte(plain, '}')
		if first >= 0 && last >= first && json.Valid(plain[first:last+1]) {
			return plain[first : last+1], nil
		}
	}
	return nil, failure(reasonProtocol, "")
}

func (f *feishu) callback(w http.ResponseWriter, r *http.Request, h handler) {
	if r.Method != http.MethodPost {
		httpapi.WriteErrorCode(w, http.StatusMethodNotAllowed, "imbot.method_invalid", "请求方法不支持")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2500*time.Millisecond)
	defer cancel()
	body, err := connRead(r.Body)
	if err != nil {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "imbot.callback_invalid", "回调内容无效")
		return
	}
	timestamp, nonce := r.Header.Get("X-Lark-Request-Timestamp"), r.Header.Get("X-Lark-Request-Nonce")
	at, valid := connTime(timestamp)
	signature := sha256.New()
	signature.Write([]byte(timestamp + nonce + f.cfg.EncryptKey))
	signature.Write(body)
	if f.cfg.EncryptKey == "" || nonce == "" || !valid || !connInWindow(at) || !connEqualHex(r.Header.Get("X-Lark-Signature"), signature.Sum(nil)) {
		httpapi.WriteErrorCode(w, http.StatusUnauthorized, "imbot.signature_invalid", "回调验证失败")
		return
	}
	plain, err := f.decrypt(body)
	if err != nil {
		httpapi.WriteErrorCode(w, http.StatusUnauthorized, "imbot.callback_invalid", "回调验证失败")
		return
	}
	var envelope connFeishuEvent
	if json.Unmarshal(plain, &envelope) != nil {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "imbot.callback_invalid", "回调内容无效")
		return
	}
	token := envelope.Header.Token
	if envelope.Type == "url_verification" {
		token = envelope.Token
	}
	if f.cfg.VerifyToken != "" && !connEqual(token, f.cfg.VerifyToken) {
		httpapi.WriteErrorCode(w, http.StatusUnauthorized, "imbot.signature_invalid", "回调验证失败")
		return
	}
	if envelope.Type == "url_verification" {
		if envelope.Challenge == "" || !h.fresh(ctx, Feishu, "verify:"+r.Header.Get("X-Lark-Signature"), at) {
			httpapi.WriteErrorCode(w, http.StatusUnauthorized, "imbot.callback_expired", "回调已过期或重复")
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]string{"challenge": envelope.Challenge})
		return
	}
	response, err := f.event(ctx, plain, h)
	if err != nil {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "imbot.callback_invalid", "回调内容无效")
		return
	}
	if response == nil {
		response = map[string]any{}
	}
	httpapi.WriteJSON(w, http.StatusOK, response)
}
