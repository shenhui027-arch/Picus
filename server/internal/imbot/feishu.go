package imbot

import (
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
	cfg       config
	client    *http.Client
	tokens    tokenCache
	mu        sync.Mutex
	botOpenID string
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
	return f.tokens.get(ctx, f.fetchToken)
}

func (f *feishu) fetchToken(ctx context.Context) (string, time.Duration, error) {
	if f.cfg.AppID == "" || f.cfg.AppSecret == "" {
		return "", 0, failure(reasonIncomplete, "")
	}
	address, err := connURL(f.cfg.BaseURL, "https://open.feishu.cn", "/open-apis/auth/v3/tenant_access_token/internal", nil)
	if err != nil {
		return "", 0, err
	}
	body, _, err := connCall(ctx, f.client, http.MethodPost, address, nil, map[string]string{"app_id": f.cfg.AppID, "app_secret": f.cfg.AppSecret})
	if err != nil {
		return "", 0, err
	}
	var response struct {
		connFeishuResponse
		Token  string `json:"tenant_access_token"`
		Expire int64  `json:"expire"`
	}
	if json.Unmarshal(body, &response) != nil || response.Code == nil {
		return "", 0, failure(reasonProtocol, "")
	}
	if *response.Code != 0 {
		reason := reasonRejected
		if connFeishuAuth(*response.Code) {
			reason = reasonAuth
		}
		return "", 0, connFailure(f.cfg, reason, strconv.Itoa(*response.Code), response.Msg, response.Token)
	}
	if response.Token == "" || response.Expire <= 0 || response.Expire > 86400 {
		return "", 0, failure(reasonProtocol, "")
	}
	return response.Token, time.Duration(response.Expire) * time.Second, nil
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
		if expired || status == http.StatusUnauthorized {
			f.tokens.drop(token)
			if attempt == 0 {
				continue
			}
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

func (f *feishu) displayName(ctx context.Context, userID string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var response struct {
		Data struct {
			User struct {
				Name string `json:"name"`
			} `json:"user"`
		} `json:"data"`
	}
	if userID == "" || f.api(ctx, http.MethodGet, "/open-apis/contact/v3/users/"+url.PathEscape(userID), url.Values{"user_id_type": {"open_id"}}, nil, &response) != nil {
		return "", nil
	}
	return connCut(response.Data.User.Name, 64), nil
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
	if id == "" {
		return
	}
	if !connLock(ctx, &f.mu) {
		return
	}
	f.botOpenID = id
	f.mu.Unlock()
}

func (f *feishu) send(ctx context.Context, to target, kind string, content any, key string) (string, error) {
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
	var response struct {
		Data struct {
			MessageID string `json:"message_id"`
		} `json:"data"`
	}
	err = f.api(ctx, http.MethodPost, "/open-apis/im/v1/messages", url.Values{"receive_id_type": {idType}}, map[string]string{
		"receive_id": id, "msg_type": kind, "content": string(encoded), "uuid": key,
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
	key, err := connUUID()
	if err != nil {
		return err
	}
	return f.sendTextOnce(ctx, to, text, key)
}

func (f *feishu) sendTextOnce(ctx context.Context, to target, text, deliveryID string) error {
	// Entity handling in text messages still needs live verification.
	text = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(text)
	_, err := f.send(ctx, to, "text", map[string]string{"text": text}, deliveryID)
	return err
}

func (f *feishu) sendCard(ctx context.Context, to target, c card, key string) (string, string, error) {
	ref, err := f.send(ctx, to, "interactive", connFeishuCard(c), key)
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
	if link := connMarkdownLink(c.RunbookLabel, c.RunbookLink); link != "" {
		elements = append(elements, map[string]any{"tag": "div", "text": map[string]string{"tag": "lark_md", "content": link}})
	}
	if c.RelatedFault != "" {
		line := connFeishuMD(c.RelatedFault)
		if link := connMarkdownLink(c.AnalysisLabel, c.AnalysisLink); link != "" {
			line += "，" + link
		}
		elements = append(elements, map[string]any{"tag": "div", "text": map[string]string{"tag": "lark_md", "content": line}})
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

type connFeishuMessage struct {
	UserID      string
	ChatID      string
	ChatType    string
	MessageType string
	Content     string
	MentionIDs  []string
}

func (f *feishu) message(ctx context.Context, event connFeishuMessage, h handler) error {
	if event.MessageType != "text" {
		return nil
	}
	if event.UserID == "" || (event.ChatType != "p2p" && event.ChatType != "group") {
		return failure(reasonProtocol, "")
	}
	var content struct {
		Text string `json:"text"`
	}
	if json.Unmarshal([]byte(event.Content), &content) != nil {
		return failure(reasonProtocol, "")
	}
	if !connLock(ctx, &f.mu) {
		return nil
	}
	botID := f.botOpenID
	f.mu.Unlock()
	if botID == "" {
		lookupCtx, lookupCancel := context.WithTimeout(ctx, 750*time.Millisecond)
		f.loadBot(lookupCtx)
		lookupCancel()
		if !connLock(ctx, &f.mu) {
			return nil
		}
		botID = f.botOpenID
		f.mu.Unlock()
	}
	group := event.ChatType == "group"
	mentioned := !group
	if group && botID != "" {
		for _, id := range event.MentionIDs {
			if id == botID {
				mentioned = true
				break
			}
		}
	}
	chatID := ""
	if group {
		chatID = event.ChatID
		if chatID == "" {
			return failure(reasonProtocol, "")
		}
	}
	h.message(inMessage{Platform: Feishu, UserID: event.UserID, ChatID: chatID,
		Group: group, Mentioned: mentioned, Text: strings.TrimSpace(connFeishuMention.ReplaceAllString(content.Text, ""))})
	return nil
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
	if !valid || envelope.Header.EventID == "" || envelope.Header.EventType == "" {
		return nil, failure(reasonProtocol, "")
	}
	if !h.fresh(ctx, Feishu, envelope.Header.EventID, at) {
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
		if event.Sender.SenderType == "bot" {
			return nil, nil
		}
		message := connFeishuMessage{UserID: event.Sender.SenderID.OpenID, ChatID: event.Message.ChatID,
			ChatType: event.Message.ChatType, MessageType: event.Message.MessageType, Content: event.Message.Content}
		for _, mention := range event.Message.Mentions {
			message.MentionIDs = append(message.MentionIDs, mention.ID.OpenID)
		}
		return nil, f.message(ctx, message, h)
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
			return nil, failure(reasonProtocol, "")
		}
		result := h.action(ctx, inAction{Platform: Feishu, UserID: event.Operator.OpenID, Token: event.Action.Value.Token, MessageRef: event.Context.MessageID})
		response := map[string]any{}
		if result.Toast != "" {
			response["toast"] = map[string]string{"type": "info", "content": result.Toast}
		}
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
		} else {
			return nil, failure(reasonProtocol, "")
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
	if err != nil || !json.Valid(plain) {
		return nil, failure(reasonProtocol, "")
	}
	return plain, nil
}

func (f *feishu) callback(w http.ResponseWriter, r *http.Request, h handler) {
	if r.Method != http.MethodPost {
		connRefuse(w)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2500*time.Millisecond)
	defer cancel()
	body, err := connRead(r.Body)
	if err != nil {
		connRefuse(w)
		return
	}
	timestamp, nonce := r.Header.Get("X-Lark-Request-Timestamp"), r.Header.Get("X-Lark-Request-Nonce")
	at, valid := connTime(timestamp)
	signature := sha256.New()
	signature.Write([]byte(timestamp + nonce + f.cfg.EncryptKey))
	signature.Write(body)
	if f.cfg.EncryptKey == "" || nonce == "" || !valid || !connInWindow(at) || !connEqualHex(r.Header.Get("X-Lark-Signature"), signature.Sum(nil)) {
		connRefuse(w)
		return
	}
	plain, err := f.decrypt(body)
	if err != nil {
		connRefuse(w)
		return
	}
	var envelope connFeishuEvent
	if json.Unmarshal(plain, &envelope) != nil {
		connRefuse(w)
		return
	}
	token := envelope.Header.Token
	if envelope.Type == "url_verification" {
		token = envelope.Token
	}
	if f.cfg.VerifyToken != "" && !connEqual(token, f.cfg.VerifyToken) {
		connRefuse(w)
		return
	}
	if envelope.Type == "url_verification" {
		if envelope.Challenge == "" || !h.fresh(ctx, Feishu, "verify:"+r.Header.Get("X-Lark-Signature"), at) {
			connRefuse(w)
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]string{"challenge": envelope.Challenge})
		return
	}
	response, err := f.event(ctx, plain, h)
	if err != nil {
		connRefuse(w)
		return
	}
	if response == nil {
		response = map[string]any{}
	}
	httpapi.WriteJSON(w, http.StatusOK, response)
}
