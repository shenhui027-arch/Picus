package imbot

import (
	"context"
	"crypto/aes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"picus/internal/incidents"
)

type wecom struct {
	cfg       config
	client    *http.Client
	tokens    tokenCache
	updateMu  sync.Mutex
	usedCodes map[[32]byte]time.Time
}

var _ connector = (*wecom)(nil)

type connWecomResponse struct {
	Code *int   `json:"errcode"`
	Msg  string `json:"errmsg"`
}

func connWecomExpired(code int) bool {
	// These token error codes still need verification against the live platform.
	return code == 40001 || code == 40014 || code == 42001
}

func connWecomAuth(code int) bool {
	switch code {
	case 40001, 40002, 40013, 40014, 41001, 41002, 41004, 42001:
		return true
	default:
		return false
	}
}

func (c *wecom) accessToken(ctx context.Context) (string, error) {
	return c.tokens.get(ctx, c.fetchToken)
}

func (c *wecom) fetchToken(ctx context.Context) (string, time.Duration, error) {
	if c.cfg.AppID == "" || c.cfg.AppSecret == "" {
		return "", 0, failure(reasonIncomplete, "")
	}
	address, err := connURL(c.cfg.BaseURL, "https://qyapi.weixin.qq.com", "/cgi-bin/gettoken", url.Values{"corpid": {c.cfg.AppID}, "corpsecret": {c.cfg.AppSecret}})
	if err != nil {
		return "", 0, err
	}
	body, _, err := connCall(ctx, c.client, http.MethodGet, address, nil, nil)
	if err != nil {
		return "", 0, err
	}
	var response struct {
		connWecomResponse
		Token  string `json:"access_token"`
		Expire int64  `json:"expires_in"`
	}
	if json.Unmarshal(body, &response) != nil || response.Code == nil {
		return "", 0, failure(reasonProtocol, "")
	}
	if *response.Code != 0 {
		reason := reasonRejected
		if connWecomAuth(*response.Code) {
			reason = reasonAuth
		}
		return "", 0, connFailure(c.cfg, reason, strconv.Itoa(*response.Code), response.Msg, response.Token)
	}
	if response.Token == "" || response.Expire <= 0 || response.Expire > 86400 {
		return "", 0, failure(reasonProtocol, "")
	}
	return response.Token, time.Duration(response.Expire) * time.Second, nil
}

func (c *wecom) api(ctx context.Context, method, path string, query url.Values, payload, result any, secrets ...string) error {
	for attempt := 0; attempt < 2; attempt++ {
		token, err := c.accessToken(ctx)
		if err != nil {
			return err
		}
		values := make(url.Values, len(query)+1)
		for key, value := range query {
			values[key] = value
		}
		values.Set("access_token", token)
		address, err := connURL(c.cfg.BaseURL, "https://qyapi.weixin.qq.com", path, values)
		if err != nil {
			return err
		}
		body, status, callErr := connCall(ctx, c.client, method, address, nil, payload)
		var response connWecomResponse
		parseErr := json.Unmarshal(body, &response)
		if (response.Code != nil && connWecomExpired(*response.Code)) || status == http.StatusUnauthorized {
			c.tokens.drop(token)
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
			if connWecomAuth(*response.Code) {
				reason = reasonAuth
			}
			return connFailure(c.cfg, reason, strconv.Itoa(*response.Code), response.Msg, append(secrets, token)...)
		}
		if result != nil && json.Unmarshal(body, result) != nil {
			return failure(reasonProtocol, "")
		}
		return nil
	}
	return failure(reasonAuth, "")
}

func (c *wecom) check(ctx context.Context) error {
	_, err := c.accessToken(ctx)
	return err
}

func (c *wecom) displayName(ctx context.Context, userID string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var response struct {
		Name string `json:"name"`
	}
	if userID == "" || c.api(ctx, http.MethodGet, "/cgi-bin/user/get", url.Values{"userid": {userID}}, nil, &response) != nil {
		return "", nil
	}
	return connCut(response.Name, 64), nil
}

func (c *wecom) run(context.Context, handler, func()) error {
	return failure(reasonNoStream, "")
}

func connWecomUser(user string) bool {
	if user == "" || strings.EqualFold(user, "@all") {
		return false
	}
	for _, r := range user {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("_.-@", r) {
			return false
		}
	}
	return true
}

func (c *wecom) messageBody(to target, kind string, content any) (map[string]any, error) {
	if to.Chat != "" {
		return nil, failure(reasonRejected, "wecom has no group target")
	}
	if !connWecomUser(to.User) {
		return nil, failure(reasonRejected, "")
	}
	agent, err := strconv.ParseInt(c.cfg.AgentID, 10, 64)
	if err != nil || agent <= 0 {
		return nil, failure(reasonIncomplete, "")
	}
	return map[string]any{"touser": to.User, "agentid": agent, "msgtype": kind, kind: content}, nil
}

type connWecomSendResponse struct {
	InvalidUser    string `json:"invaliduser"`
	UnlicensedUser string `json:"unlicenseduser"`
	ResponseCode   string `json:"response_code"`
}

func (c *wecom) send(ctx context.Context, to target, kind string, content any) (string, error) {
	payload, err := c.messageBody(to, kind, content)
	if err != nil {
		return "", err
	}
	var response connWecomSendResponse
	if err := c.api(ctx, http.MethodPost, "/cgi-bin/message/send", nil, payload, &response); err != nil {
		return "", err
	}
	if response.InvalidUser != "" || response.UnlicensedUser != "" {
		return "", failure(reasonRejected, "")
	}
	return response.ResponseCode, nil
}

func (c *wecom) sendText(ctx context.Context, to target, text string) error {
	// Entity rendering in application text still needs live verification.
	var part strings.Builder
	parts := []string{}
	for _, r := range text {
		unit := string(r)
		switch r {
		case '&':
			unit = "&amp;"
		case '<':
			unit = "&lt;"
		case '>':
			unit = "&gt;"
		}
		if part.Len()+len(unit) > 2048 {
			parts = append(parts, part.String())
			part.Reset()
		}
		part.WriteString(unit)
	}
	parts = append(parts, part.String())
	for i, part := range parts {
		if _, err := c.send(ctx, to, "text", map[string]string{"content": part}); err != nil {
			if i > 0 {
				return sendStageError{error: err, partial: true}
			}
			return err
		}
	}
	return nil
}

func connWecomCard(c card, task string) map[string]any {
	rows := make([]any, 0, 6)
	var overflow []string
	for i, field := range c.Fields {
		if i < 6 {
			rows = append(rows, map[string]any{"keyname": field.Label, "value": field.Value, "type": 0})
		} else {
			overflow = append(overflow, field.Label+"："+field.Value)
		}
	}
	if c.Text != "" {
		overflow = append(overflow, c.Text)
	}
	if c.RelatedFault != "" {
		overflow = append(overflow, c.RelatedFault)
	}
	if c.Footer != "" {
		overflow = append(overflow, c.Footer)
	}
	color := 0
	if c.Tone == "red" {
		color = 2
	} else if c.Tone == "green" {
		color = 3
	}
	result := map[string]any{
		"card_type": "text_notice", "task_id": task, "source": map[string]any{"desc": "Picus", "desc_color": color},
		"main_title": map[string]string{"title": connCut(c.Title, 36)},
	}
	if len(rows) > 0 {
		result["horizontal_content_list"] = rows
	}
	if len(overflow) > 0 {
		result["sub_title_text"] = strings.Join(overflow, "\n\n")
	}
	var jumps []map[string]any
	if c.AnalysisLink != "" {
		jumps = append(jumps, map[string]any{"type": 1, "title": c.AnalysisLabel, "url": c.AnalysisLink})
	}
	if link := incidents.SafeLink(c.RunbookLink); link != "" {
		jumps = append(jumps, map[string]any{"type": 1, "title": c.RunbookLabel, "url": link})
	}
	if len(jumps) > 0 {
		result["jump_list"] = jumps
	}
	if c.Link != "" {
		result["card_action"] = map[string]any{"type": 1, "url": c.Link}
	} else if len(c.Buttons) == 0 {
		// A no-jump text_notice action (type 0) has not been verified on a live platform.
		result["card_action"] = map[string]int{"type": 0}
	}
	if len(c.Buttons) > 0 {
		result["card_type"] = "button_interaction"
		buttons := make([]any, 0, len(c.Buttons))
		for i, button := range c.Buttons {
			if i == 6 {
				break
			}
			style := 1
			if button.Style == "danger" {
				style = 2
			}
			// Button style colors (1/2) still need live verification.
			buttons = append(buttons, map[string]any{"text": button.Label, "key": button.Token, "type": 0, "style": style})
		}
		result["button_list"] = buttons
	}
	return result
}

func (c *wecom) sendCard(ctx context.Context, to target, card card, key string) (string, string, error) {
	code, err := c.send(ctx, to, "template_card", connWecomCard(card, key))
	if err != nil {
		return "", "", err
	}
	return key, code, nil
}

func (c *wecom) updateCard(ctx context.Context, ref, aux string, card card) error {
	return c.updateWithCode(ctx, ref, aux, card, "")
}

func (c *wecom) updateWithCode(ctx context.Context, ref, code string, card card, user string) error {
	if code == "" {
		return errNotUpdatable
	}
	if !connLock(ctx, &c.updateMu) {
		return failure(reasonUnreachable, "")
	}
	defer c.updateMu.Unlock()
	now, hash := time.Now(), sha256.Sum256([]byte(code))
	for key, expires := range c.usedCodes {
		if now.After(expires) {
			delete(c.usedCodes, key)
		}
	}
	if _, used := c.usedCodes[hash]; used {
		return errNotUpdatable
	}
	agent, err := strconv.ParseInt(c.cfg.AgentID, 10, 64)
	if err != nil || agent <= 0 {
		return failure(reasonIncomplete, "")
	}
	payload := map[string]any{"agentid": agent, "response_code": code, "template_card": connWecomCard(card, ref)}
	if user != "" {
		if !connWecomUser(user) {
			return failure(reasonRejected, "")
		}
		payload["userids"] = []string{user}
	} else {
		// atall=1 updates only this task's recipients; its wire type needs live verification.
		payload["atall"] = 1
	}
	var response connWecomSendResponse
	if err := c.api(ctx, http.MethodPost, "/cgi-bin/message/update_template_card", nil, payload, &response, code); err != nil {
		return err
	}
	if response.InvalidUser != "" {
		return failure(reasonRejected, "")
	}
	if c.usedCodes == nil {
		c.usedCodes = make(map[[32]byte]time.Time)
	}
	c.usedCodes[hash] = now.Add(72 * time.Hour)
	return nil
}

func (c *wecom) decrypt(encrypted string) ([]byte, error) {
	if len(c.cfg.EncryptKey) != 43 {
		return nil, failure(reasonIncomplete, "")
	}
	key, err := base64.StdEncoding.DecodeString(c.cfg.EncryptKey + "=")
	if err != nil || len(key) != 32 {
		return nil, failure(reasonProtocol, "")
	}
	data, err := base64.StdEncoding.DecodeString(encrypted)
	if err != nil {
		return nil, failure(reasonProtocol, "")
	}
	// WeCom pads to 32 bytes even though AES itself has 16-byte blocks.
	plain, err := connCBCDecrypt(key, key[:aes.BlockSize], data, 32)
	if err != nil || len(plain) < 20 {
		return nil, failure(reasonProtocol, "")
	}
	length := uint64(binary.BigEndian.Uint32(plain[16:20]))
	if length > uint64(len(plain)-20) {
		return nil, failure(reasonProtocol, "")
	}
	end := 20 + int(length)
	if !connEqual(string(plain[end:]), c.cfg.AppID) {
		return nil, failure(reasonAuth, "")
	}
	return plain[20:end], nil
}

func (c *wecom) verify(signature, timestamp, nonce, encrypted string) (time.Time, bool) {
	at, valid := connTime(timestamp)
	if c.cfg.VerifyToken == "" || nonce == "" || encrypted == "" || !valid {
		return time.Time{}, false
	}
	values := []string{c.cfg.VerifyToken, timestamp, nonce, encrypted}
	sort.Strings(values)
	sum := sha1.Sum([]byte(strings.Join(values, "")))
	return at, connEqualHex(signature, sum[:])
}

func (c *wecom) callback(w http.ResponseWriter, r *http.Request, h handler) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		connRefuse(w)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	query := r.URL.Query()
	encrypted := query.Get("echostr")
	if r.Method == http.MethodPost {
		body, err := connRead(r.Body)
		if err != nil {
			connRefuse(w)
			return
		}
		var envelope struct {
			Encrypt string `xml:"Encrypt"`
		}
		if xml.Unmarshal(body, &envelope) != nil {
			connRefuse(w)
			return
		}
		encrypted = envelope.Encrypt
	}
	at, verified := c.verify(query.Get("msg_signature"), query.Get("timestamp"), query.Get("nonce"), encrypted)
	if !verified {
		connRefuse(w)
		return
	}
	if r.Method == http.MethodPost {
		// A signed POST is acknowledged even when decryption, parsing or freshness rejects it.
		defer w.WriteHeader(http.StatusOK)
	} else if !connInWindow(at) {
		connRefuse(w)
		return
	}
	plain, err := c.decrypt(encrypted)
	if err != nil {
		if r.Method == http.MethodGet {
			connRefuse(w)
		}
		return
	}
	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(plain)
		return
	}
	var event struct {
		ToUser       string `xml:"ToUserName"`
		FromUser     string `xml:"FromUserName"`
		AgentID      string `xml:"AgentID"`
		MsgType      string `xml:"MsgType"`
		MsgID        string `xml:"MsgId"`
		CreateTime   string `xml:"CreateTime"`
		Content      string `xml:"Content"`
		Event        string `xml:"Event"`
		EventKey     string `xml:"EventKey"`
		TaskID       string `xml:"TaskId"`
		ResponseCode string `xml:"ResponseCode"`
	}
	if xml.Unmarshal(plain, &event) != nil || event.ToUser != c.cfg.AppID || !connWecomUser(event.FromUser) || (event.AgentID != "" && event.AgentID != c.cfg.AgentID) {
		return
	}
	var eventID string
	if event.MsgType == "text" {
		eventID = event.MsgID
	} else if event.MsgType == "event" && event.Event == "template_card_event" && event.EventKey != "" && event.CreateTime != "" && event.TaskID != "" {
		eventID = event.FromUser + ":" + event.CreateTime + ":" + event.EventKey + ":" + event.TaskID
	} else {
		return
	}
	if eventID == "" || !h.fresh(ctx, WeCom, eventID, at) {
		return
	}
	if event.MsgType == "text" {
		h.message(inMessage{Platform: WeCom, UserID: event.FromUser, Mentioned: true, Text: event.Content})
	} else {
		result := h.action(ctx, inAction{Platform: WeCom, UserID: event.FromUser, Token: event.EventKey, MessageRef: event.TaskID})
		if result.Card != nil {
			// The callback response code is assumed to update only the clicking user; verify live.
			_ = c.updateWithCode(ctx, event.TaskID, event.ResponseCode, *result.Card, event.FromUser)
		}
		if result.Toast != "" {
			_ = c.sendText(ctx, target{User: event.FromUser}, result.Toast)
		}
	}
}
