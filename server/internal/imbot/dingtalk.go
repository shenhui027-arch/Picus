package imbot

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"picus/internal/httpapi"
)

const (
	connDingMessageTopic = "/v1.0/im/bot/messages/get"
	connDingCardTopic    = "/v1.0/card/instances/callback"
)

type dingtalk struct {
	cfg          config
	client       *http.Client
	mu           sync.Mutex
	token        string
	tokenExpires time.Time
}

var _ connector = (*dingtalk)(nil)

type connDingResponse struct {
	Code    json.RawMessage `json:"code"`
	Message string          `json:"message"`
	Success *bool           `json:"success"`
}

func connDingExpired(code string) bool {
	// Token-error aliases still need verification against the deployment's API version.
	switch strings.ToLower(code) {
	case "invalidaccesstoken", "accesstokenexpired", "invalidauthentication", "invalidauthentication.accesstokenexpired",
		"invalidauthentication.invalidaccesstoken", "invalidauthentication.expiredtoken", "40001", "40014", "42001":
		return true
	default:
		return false
	}
}

func connDingAuth(code string) bool {
	return connDingExpired(code) || strings.EqualFold(code, "invalidClientIdOrSecret") || strings.EqualFold(code, "InvalidCredentials")
}

func (d *dingtalk) accessToken(ctx context.Context) (string, error) {
	if !connLock(ctx, &d.mu) {
		return "", failure(reasonUnreachable, "")
	}
	defer d.mu.Unlock()
	if d.token != "" && time.Now().Before(d.tokenExpires.Add(-5*time.Minute)) {
		return d.token, nil
	}
	if d.cfg.AppID == "" || d.cfg.AppSecret == "" {
		return "", failure(reasonIncomplete, "")
	}
	address, err := connURL(d.cfg.BaseURL, "https://api.dingtalk.com", "/v1.0/oauth2/accessToken", nil)
	if err != nil {
		return "", err
	}
	body, _, err := connCall(ctx, d.client, http.MethodPost, address, nil, map[string]string{"appKey": d.cfg.AppID, "appSecret": d.cfg.AppSecret})
	if err != nil {
		return "", err
	}
	var response struct {
		connDingResponse
		Token  string `json:"accessToken"`
		Expire int64  `json:"expireIn"`
	}
	if json.Unmarshal(body, &response) != nil {
		return "", failure(reasonProtocol, "")
	}
	code := connCode(response.Code)
	if len(response.Code) > 0 && code == "" {
		return "", failure(reasonProtocol, "")
	}
	if (code != "" && code != "0") || (response.Success != nil && !*response.Success) {
		reason := reasonRejected
		if connDingAuth(code) {
			reason = reasonAuth
		}
		return "", connFailure(d.cfg, reason, code, response.Message, d.token, response.Token)
	}
	if response.Token == "" || response.Expire <= 0 || response.Expire > 86400 {
		return "", failure(reasonProtocol, "")
	}
	d.token, d.tokenExpires = response.Token, time.Now().Add(time.Duration(response.Expire)*time.Second)
	return d.token, nil
}

func (d *dingtalk) invalidate(ctx context.Context, token string) {
	if !connLock(ctx, &d.mu) {
		return
	}
	defer d.mu.Unlock()
	if d.token == token {
		d.token, d.tokenExpires = "", time.Time{}
	}
}

func (d *dingtalk) api(ctx context.Context, method, path string, payload, result any) error {
	for attempt := 0; attempt < 2; attempt++ {
		token, err := d.accessToken(ctx)
		if err != nil {
			return err
		}
		address, err := connURL(d.cfg.BaseURL, "https://api.dingtalk.com", path, nil)
		if err != nil {
			return err
		}
		body, status, callErr := connCall(ctx, d.client, method, address, http.Header{"X-Acs-Dingtalk-Access-Token": {token}}, payload)
		var response connDingResponse
		parseErr := json.Unmarshal(body, &response)
		code := connCode(response.Code)
		if attempt == 0 && (connDingExpired(code) || status == http.StatusUnauthorized) {
			d.invalidate(ctx, token)
			continue
		}
		if callErr != nil {
			return callErr
		}
		if parseErr != nil {
			return failure(reasonProtocol, "")
		}
		if len(response.Code) > 0 && code == "" {
			return failure(reasonProtocol, "")
		}
		if (code != "" && code != "0") || (response.Success != nil && !*response.Success) {
			reason := reasonRejected
			if connDingAuth(code) {
				reason = reasonAuth
			}
			return connFailure(d.cfg, reason, code, response.Message, token)
		}
		if result != nil && json.Unmarshal(body, result) != nil {
			return failure(reasonProtocol, "")
		}
		return nil
	}
	return failure(reasonAuth, "")
}

func (d *dingtalk) check(ctx context.Context) error {
	_, err := d.accessToken(ctx)
	return err
}

func (d *dingtalk) robotCode() string {
	if d.cfg.RobotCode != "" {
		return d.cfg.RobotCode
	}
	return d.cfg.AppID
}

func (d *dingtalk) sendMarkdown(ctx context.Context, to target, title, text string) error {
	param, _ := json.Marshal(map[string]string{"title": title, "text": text})
	payload := map[string]any{"robotCode": d.robotCode(), "msgKey": "sampleMarkdown", "msgParam": string(param)}
	path := "/v1.0/robot/oToMessages/batchSend"
	if to.Chat != "" {
		path = "/v1.0/robot/groupMessages/send"
		payload["openConversationId"] = to.Chat
	} else if to.User != "" {
		payload["userIds"] = []string{to.User}
	} else {
		return failure(reasonRejected, "")
	}
	var response struct {
		Invalid []string `json:"invalidStaffIdList"`
		Limited []string `json:"flowControlledStaffIdList"`
	}
	if err := d.api(ctx, http.MethodPost, path, payload, &response); err != nil {
		return err
	}
	if len(response.Invalid) > 0 || len(response.Limited) > 0 {
		return failure(reasonRejected, "")
	}
	return nil
}

func (d *dingtalk) sendText(ctx context.Context, to target, text string) error {
	title, _, _ := strings.Cut(text, "\n")
	if title == "" {
		title = "Picus"
	}
	return d.sendMarkdown(ctx, to, connCut(title, 100), connMarkdown(text))
}

func connDingParams(c card) map[string]string {
	params := map[string]string{
		"title": c.Title, "tone": c.Tone, "content": connCardContent(c), "footer": c.Footer,
		"link": c.Link, "link_text": c.LinkTo,
		"btn1_text": "", "btn1_token": "", "btn1_style": "",
		"btn2_text": "", "btn2_token": "", "btn2_style": "",
	}
	for i, button := range c.Buttons {
		if i >= 2 {
			break
		}
		prefix := "btn1_"
		if i == 1 {
			prefix = "btn2_"
		}
		params[prefix+"text"], params[prefix+"token"], params[prefix+"style"] = button.Label, button.Token, button.Style
	}
	return params
}

func (d *dingtalk) sendCard(ctx context.Context, to target, c card) (string, string, error) {
	ref, err := connUUID()
	if err != nil {
		return "", "", err
	}
	if d.cfg.CardTemplateID == "" || d.cfg.Mode == modeCallback {
		body := "### " + connMarkdown(c.Title) + "\n\n" + connCardContent(c)
		if c.Footer != "" {
			body += "\n\n" + connMarkdown(c.Footer)
		}
		if c.Link != "" {
			body += "\n\n" + connMarkdownLink(c.LinkTo, c.Link)
		}
		err := d.sendMarkdown(ctx, to, connCut(c.Title, 100), body)
		if err != nil {
			return "", "", err
		}
		return "text:" + ref, "", nil
	}
	payload := map[string]any{
		"cardTemplateId": d.cfg.CardTemplateID, "outTrackId": ref, "callbackType": "STREAM",
		"cardData": map[string]any{"cardParamMap": connDingParams(c)},
	}
	if to.Chat != "" {
		// Equivalence of conversationId and openConversationId needs live verification.
		payload["openSpaceId"] = "dtv1.card//IM_GROUP." + to.Chat
		payload["imGroupOpenSpaceModel"] = map[string]bool{"supportForward": true}
		payload["imGroupOpenDeliverModel"] = map[string]string{"robotCode": d.robotCode()}
	} else if to.User != "" {
		payload["openSpaceId"] = "dtv1.card//IM_ROBOT." + to.User
		payload["imRobotOpenSpaceModel"] = map[string]bool{"supportForward": true}
		payload["imRobotOpenDeliverModel"] = map[string]string{"spaceType": "IM_ROBOT"}
	} else {
		return "", "", failure(reasonRejected, "")
	}
	// Delivery-result fields and variable interpolation in button params need live verification.
	if err := d.api(ctx, http.MethodPost, "/v1.0/card/instances/createAndDeliver", payload, nil); err != nil {
		return "", "", err
	}
	return ref, "", nil
}

func (d *dingtalk) updateCard(ctx context.Context, ref, aux string, c card) error {
	if strings.HasPrefix(ref, "text:") {
		return nil
	}
	if ref == "" {
		return failure(reasonRejected, "")
	}
	return d.api(ctx, http.MethodPut, "/v1.0/card/instances", map[string]any{
		"outTrackId": ref, "cardData": map[string]any{"cardParamMap": connDingParams(c)},
		"cardUpdateOptions": map[string]bool{"updateCardDataByKey": true, "updatePrivateDataByKey": true},
	}, nil)
}

type connDingMessage struct {
	MsgType           string          `json:"msgtype"`
	MsgID             string          `json:"msgId"`
	CreateAt          json.RawMessage `json:"createAt"`
	ConversationType  string          `json:"conversationType"`
	ConversationID    string          `json:"conversationId"`
	ConversationTitle string          `json:"conversationTitle"`
	SenderStaffID     string          `json:"senderStaffId"`
	SenderNick        string          `json:"senderNick"`
	IsInAtList        bool            `json:"isInAtList"`
	Text              struct {
		Content string `json:"content"`
	} `json:"text"`
}

func (d *dingtalk) message(ctx context.Context, body []byte, id string, fallback time.Time, h handler) {
	var msg connDingMessage
	if json.Unmarshal(body, &msg) != nil || msg.MsgType != "text" || msg.SenderStaffID == "" {
		return
	}
	if msg.ConversationType != "1" && msg.ConversationType != "2" {
		return
	}
	if id == "" {
		id = msg.MsgID
	}
	at, valid := connJSONTime(msg.CreateAt)
	if !valid {
		at = fallback
	}
	if at.IsZero() || !h.fresh(ctx, DingTalk, id, at) {
		return
	}
	group := msg.ConversationType == "2"
	chatID := ""
	if group {
		chatID = msg.ConversationID
		h.seen(ctx, DingTalk, chatID, msg.ConversationTitle)
	}
	h.message(inMessage{Platform: DingTalk, UserID: msg.SenderStaffID, UserName: msg.SenderNick,
		ChatID: chatID, ChatName: msg.ConversationTitle, Group: group, Mentioned: !group || msg.IsInAtList, Text: strings.TrimSpace(msg.Text.Content)})
}

func (d *dingtalk) cardAction(ctx context.Context, data, id string, at time.Time, h handler) (map[string]any, string, string) {
	// The suggested empty response for an unchanged card has not been verified live.
	response := map[string]any{"response": map[string]any{}}
	var event struct {
		Type       string `json:"type"`
		OutTrackID string `json:"outTrackId"`
		UserID     string `json:"userId"`
		UserIDType int    `json:"userIdType"`
		Content    string `json:"content"`
	}
	if json.Unmarshal([]byte(data), &event) != nil || event.Type != "actionCallback" || event.UserID == "" || event.UserIDType != 1 {
		return response, "", ""
	}
	var content struct {
		Private struct {
			Params struct {
				Token string `json:"token"`
			} `json:"params"`
		} `json:"cardPrivateData"`
	}
	// Only the platform userId with userIdType=1 is trusted; its namespace needs live verification.
	if json.Unmarshal([]byte(event.Content), &content) != nil || content.Private.Params.Token == "" || at.IsZero() || !h.fresh(ctx, DingTalk, id, at) {
		return response, "", ""
	}
	result := h.action(ctx, inAction{Platform: DingTalk, UserID: event.UserID, Token: content.Private.Params.Token, MessageRef: event.OutTrackID})
	if result.Card != nil {
		response["response"] = map[string]any{
			"cardData":          map[string]any{"cardParamMap": connDingParams(*result.Card)},
			"cardUpdateOptions": map[string]bool{"updateCardDataByKey": true, "updatePrivateDataByKey": true},
		}
	}
	return response, event.UserID, result.Toast
}

func (d *dingtalk) callback(w http.ResponseWriter, r *http.Request, h handler) {
	if r.Method != http.MethodPost {
		httpapi.WriteErrorCode(w, http.StatusMethodNotAllowed, "imbot.method_invalid", "请求方法不支持")
		return
	}
	timestamp := r.Header.Get("timestamp")
	at, valid := connTime(timestamp)
	mac := hmac.New(sha256.New, []byte(d.cfg.AppSecret))
	mac.Write([]byte(timestamp + "\n" + d.cfg.AppSecret))
	expected := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if d.cfg.AppSecret == "" || !valid || !connInWindow(at) || !connEqual(r.Header.Get("sign"), expected) {
		httpapi.WriteErrorCode(w, http.StatusUnauthorized, "imbot.signature_invalid", "回调验证失败")
		return
	}
	body, err := connRead(r.Body)
	if err != nil || !json.Valid(body) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "imbot.callback_invalid", "回调内容无效")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2500*time.Millisecond)
	defer cancel()
	d.message(ctx, body, "", at, h)
	w.WriteHeader(http.StatusOK)
}

func (d *dingtalk) run(ctx context.Context, h handler, up func()) error {
	if d.cfg.AppID == "" || d.cfg.AppSecret == "" {
		return failure(reasonIncomplete, "")
	}
	address, err := connURL(d.cfg.BaseURL, "https://api.dingtalk.com", "/v1.0/gateway/connections/open", nil)
	if err != nil {
		return err
	}
	body, _, err := connCall(ctx, d.client, http.MethodPost, address, nil, map[string]any{
		"clientId": d.cfg.AppID, "clientSecret": d.cfg.AppSecret, "ua": "Picus/1.0", "extras": map[string]string{},
		"subscriptions": []map[string]string{
			{"type": "CALLBACK", "topic": connDingMessageTopic}, {"type": "CALLBACK", "topic": connDingCardTopic},
			{"type": "SYSTEM", "topic": "ping"}, {"type": "SYSTEM", "topic": "disconnect"},
		},
	})
	if err != nil {
		return err
	}
	var response struct {
		connDingResponse
		Endpoint string `json:"endpoint"`
		Ticket   string `json:"ticket"`
	}
	if json.Unmarshal(body, &response) != nil {
		return failure(reasonProtocol, "")
	}
	code := connCode(response.Code)
	if len(response.Code) > 0 && code == "" {
		return failure(reasonProtocol, "")
	}
	if (code != "" && code != "0") || (response.Success != nil && !*response.Success) {
		reason := reasonRejected
		if connDingAuth(code) {
			reason = reasonAuth
		}
		return connFailure(d.cfg, reason, code, response.Message, response.Ticket, response.Endpoint)
	}
	endpoint, err := url.Parse(response.Endpoint)
	if err != nil || endpoint.Host == "" || (endpoint.Scheme != "ws" && endpoint.Scheme != "wss") || response.Ticket == "" {
		return failure(reasonProtocol, "")
	}
	query := endpoint.Query()
	query.Set("ticket", response.Ticket)
	endpoint.RawQuery = query.Encode()
	dialCtx, dialCancel := context.WithTimeout(ctx, 10*time.Second)
	client := connClient(d.client)
	// Only the handshake is time-bounded, not the upgraded WebSocket connection.
	client.Timeout = 0
	ws, handshake, err := websocket.Dial(dialCtx, endpoint.String(), &websocket.DialOptions{HTTPClient: client})
	dialCancel()
	if err != nil {
		if handshake != nil {
			if handshake.StatusCode == http.StatusUnauthorized || handshake.StatusCode == http.StatusForbidden {
				return failure(reasonAuth, "")
			}
			return failure(reasonRejected, "HTTP "+strconv.Itoa(handshake.StatusCode))
		}
		return failure(reasonUnreachable, "")
	}
	ws.SetReadLimit(connBodyLimit)
	ctx, cancel := context.WithCancel(ctx)
	pingDone := make(chan struct{})
	go func() {
		defer close(pingDone)
		// Heartbeat timings are conservative defaults, not live-verified platform limits.
		ticker := time.NewTicker(45 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				pingCtx, pingCancel := context.WithTimeout(ctx, 5*time.Second)
				err := ws.Ping(pingCtx)
				pingCancel()
				if err != nil {
					cancel()
					ws.CloseNow()
					return
				}
			}
		}
	}()
	defer func() {
		cancel()
		ws.CloseNow()
		<-pingDone
	}()
	if up != nil {
		up()
	}
	for {
		readCtx, readCancel := context.WithTimeout(ctx, 120*time.Second)
		kind, body, err := ws.Read(readCtx)
		readCancel()
		if err != nil {
			return failure(reasonUnreachable, "")
		}
		if kind != websocket.MessageText {
			continue
		}
		var frame struct {
			Type    string            `json:"type"`
			Time    json.RawMessage   `json:"time"`
			Headers map[string]string `json:"headers"`
			Data    string            `json:"data"`
		}
		if json.Unmarshal(body, &frame) != nil {
			return failure(reasonProtocol, "")
		}
		at, valid := connTime(frame.Headers["time"])
		if !valid {
			at, _ = connJSONTime(frame.Time)
		}
		ackData, code, disconnect := "", http.StatusOK, false
		var toast, user string
		eventCtx, eventCancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		switch frame.Type {
		case "SYSTEM":
			ackData = frame.Data
			disconnect = frame.Headers["topic"] == "disconnect"
		case "CALLBACK":
			switch frame.Headers["topic"] {
			case connDingMessageTopic:
				d.message(eventCtx, []byte(frame.Data), frame.Headers["messageId"], at, h)
			case connDingCardTopic:
				result, toUser, content := d.cardAction(eventCtx, frame.Data, frame.Headers["messageId"], at, h)
				encoded, _ := json.Marshal(result)
				ackData, user, toast = string(encoded), toUser, content
			default:
				code = http.StatusNotFound
			}
		case "EVENT":
			ackData = `{"status":"SUCCESS","message":"success"}`
		default:
			code = http.StatusNotFound
		}
		eventCancel()
		ack, _ := json.Marshal(map[string]any{
			"code": code, "headers": map[string]string{"contentType": "application/json", "messageId": frame.Headers["messageId"]},
			"message": "ok", "data": ackData,
		})
		writeCtx, writeCancel := context.WithTimeout(ctx, 2*time.Second)
		err = ws.Write(writeCtx, websocket.MessageText, ack)
		writeCancel()
		if err != nil {
			return failure(reasonUnreachable, "")
		}
		if disconnect {
			return nil
		}
		// The ACK has no toast field; send feedback privately after acknowledging it.
		if toast != "" && user != "" {
			toastCtx, toastCancel := context.WithTimeout(ctx, 2*time.Second)
			_ = d.sendText(toastCtx, target{User: user}, toast)
			toastCancel()
		}
	}
}
