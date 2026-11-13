package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	dingTopicBot  = "/v1.0/im/bot/messages/get"
	dingTopicCard = "/v1.0/card/instances/callback"
)

type dingWS struct {
	mu          sync.Mutex
	conn        *websocket.Conn
	tickets     map[string]time.Time
	wait        waiters
	subWarn     string
	lastPingErr string
}

func (d *dingWS) current() *websocket.Conn {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.conn
}

type dtFrame struct {
	SpecVersion string            `json:"specVersion"`
	Type        string            `json:"type"`
	Time        int64             `json:"time"`
	Headers     map[string]string `json:"headers"`
	Data        string            `json:"data"`
}

type dtAck struct {
	Code    int               `json:"code"`
	Headers map[string]string `json:"headers"`
	Message string            `json:"message"`
	Data    string            `json:"data"`
}

func (s *server) dingRoutes(m *http.ServeMux) {
	m.HandleFunc("POST /dingtalk/v1.0/oauth2/accessToken", s.dingToken)
	m.HandleFunc("POST /dingtalk/v1.0/gateway/connections/open", s.dingOpen)
	m.HandleFunc("GET /dingtalk/ws", s.dingSocket)
	m.HandleFunc("POST /dingtalk/v1.0/robot/groupMessages/send", s.dingGroupSend)
	m.HandleFunc("POST /dingtalk/v1.0/robot/oToMessages/batchSend", s.dingBatchSend)
	m.HandleFunc("POST /dingtalk/v1.0/card/instances/createAndDeliver", s.dingDeliver)
	m.HandleFunc("PUT /dingtalk/v1.0/card/instances", s.dingCardUpdate)
}

func dingFail(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"code": code, "message": msg, "requestid": rid("req", 6)})
}

func (s *server) dingToken(w http.ResponseWriter, r *http.Request) {
	s.st.stat("dingtalk", "token_requests", 1)
	var req struct {
		AppKey    string `json:"appKey"`
		AppSecret string `json:"appSecret"`
	}
	if err := readJSON(r, &req); err != nil {
		dingFail(w, 400, "invalidParameter", "body is not JSON")
		return
	}
	if req.AppKey != s.cfg.DingKey || req.AppSecret != s.cfg.DingSecret {
		s.st.stat("dingtalk", "token_failures", 1)
		dingFail(w, 400, "invalidClientIdOrSecret", "appKey or appSecret is invalid")
		return
	}
	writeJSON(w, 200, map[string]any{"accessToken": s.tok.issue("dingtalk"), "expireIn": 7200})
}

// dingAuth checks x-acs-dingtalk-access-token. Invalid tokens get HTTP 401 (the real status is unconfirmed).
func (s *server) dingAuth(w http.ResponseWriter, r *http.Request) bool {
	if !s.tok.valid("dingtalk", r.Header.Get("x-acs-dingtalk-access-token")) {
		s.st.stat("dingtalk", "auth_failures", 1)
		dingFail(w, 401, "InvalidAuthentication", "access token is missing or invalid")
		return false
	}
	return true
}

func (s *server) dingOpen(w http.ResponseWriter, r *http.Request) {
	s.st.stat("dingtalk", "open_requests", 1)
	var req struct {
		ClientID      string `json:"clientId"`
		ClientSecret  string `json:"clientSecret"`
		Subscriptions []struct {
			Type  string `json:"type"`
			Topic string `json:"topic"`
		} `json:"subscriptions"`
	}
	if err := readJSON(r, &req); err != nil {
		dingFail(w, 400, "invalidParameter", "body is not JSON")
		return
	}
	if req.ClientID != s.cfg.DingKey || req.ClientSecret != s.cfg.DingSecret {
		s.st.stat("dingtalk", "open_failures", 1)
		dingFail(w, 400, "invalidClientIdOrSecret", "clientId or clientSecret is invalid")
		return
	}
	var bot, card bool
	for _, sub := range req.Subscriptions {
		if sub.Type == "CALLBACK" && sub.Topic == dingTopicBot {
			bot = true
		}
		if sub.Type == "CALLBACK" && sub.Topic == dingTopicCard {
			card = true
		}
	}
	warn := ""
	if !bot || !card {
		warn = fmt.Sprintf("subscriptions miss a CALLBACK topic (bot=%v card=%v)", bot, card)
	}
	ticket := rid("tk_", 12)
	s.dw.mu.Lock()
	s.dw.tickets[ticket] = time.Now().Add(2 * time.Minute)
	s.dw.subWarn = warn
	s.dw.mu.Unlock()
	writeJSON(w, 200, map[string]any{"endpoint": s.wsBase() + "/dingtalk/ws", "ticket": ticket})
}

func (s *server) dingFrame(typ, topic, id, data string, at time.Time) []byte {
	b, _ := json.Marshal(dtFrame{SpecVersion: "1.0", Type: typ, Time: at.UnixMilli(), Data: data, Headers: map[string]string{
		"appId": s.cfg.DingKey, "connectionId": "conn-fakeim", "contentType": "application/json",
		"messageId": id, "time": strconv.FormatInt(at.UnixMilli(), 10), "topic": topic}})
	return b
}

// dingWSSend writes one frame and waits for the ack carrying the same messageId; a nil ack means no answer in time.
func (s *server) dingWSSend(frame []byte, id string) (*dtAck, error) {
	c := s.dw.current()
	if c == nil {
		return nil, errNoConn
	}
	ch := s.dw.wait.add(id)
	defer s.dw.wait.drop(id)
	if err := writeWS(c, websocket.MessageText, frame); err != nil {
		return nil, err
	}
	select {
	case p := <-ch:
		var a dtAck
		if json.Unmarshal(p, &a) != nil {
			return nil, fmt.Errorf("ack is not JSON")
		}
		return &a, nil
	case <-time.After(5 * time.Second):
		return nil, nil
	}
}

func (s *server) dingSocket(w http.ResponseWriter, r *http.Request) {
	ticket := r.URL.Query().Get("ticket")
	s.dw.mu.Lock()
	exp, ok := s.dw.tickets[ticket]
	delete(s.dw.tickets, ticket) // single use: every reconnect must open a new connection first
	s.dw.mu.Unlock()
	if !ok || time.Now().After(exp) {
		s.st.stat("dingtalk", "ticket_rejected", 1)
		http.Error(w, "invalid or used ticket", http.StatusForbidden)
		return
	}
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	c.SetReadLimit(8 << 20)
	s.dw.mu.Lock()
	old := s.dw.conn
	s.dw.conn = c
	s.dw.mu.Unlock()
	if old != nil {
		_ = old.Close(websocket.StatusGoingAway, "replaced")
	}
	s.st.stat("dingtalk", "ws_connects", 1)
	log.Printf("dingtalk ws connected")
	ctx, cancel := context.WithCancel(r.Context())
	defer func() {
		cancel()
		s.dw.mu.Lock()
		if s.dw.conn == c {
			s.dw.conn = nil
		}
		s.dw.mu.Unlock()
		_ = c.CloseNow()
		log.Printf("dingtalk ws closed")
	}()
	go s.dingPingLoop(ctx, c)
	for {
		typ, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			continue
		}
		var a dtAck
		if json.Unmarshal(data, &a) != nil {
			continue
		}
		s.dw.wait.done(a.Headers["messageId"], data)
	}
}

// dingPingLoop sends SYSTEM ping frames and checks that the answer echoes the data with code 200.
func (s *server) dingPingLoop(ctx context.Context, c *websocket.Conn) {
	t := time.NewTicker(time.Duration(s.cfg.DingPing) * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		id := rid("ping_", 6)
		data := `{"opaque":"` + id + `"}`
		ack, err := s.dingWSSend(s.dingFrame("SYSTEM", "ping", id, data, time.Now()), id)
		bad := ""
		switch {
		case err != nil:
			bad = err.Error()
		case ack == nil:
			bad = "no ping ack within 5s"
		case ack.Code != 200 || ack.Data != data:
			bad = fmt.Sprintf("ping ack wrong: code=%d data=%q", ack.Code, ack.Data)
		}
		s.dw.mu.Lock()
		s.dw.lastPingErr = bad
		s.dw.mu.Unlock()
		if bad == "" {
			s.st.stat("dingtalk", "ping_ok", 1)
		} else {
			s.st.stat("dingtalk", "ping_bad", 1)
			log.Printf("dingtalk ping: %s", bad)
		}
	}
}

func (s *server) dingBotData(r msgReq, id string) []byte {
	convID, convType := r.Chat, "2"
	if r.Chat == "" {
		convID, convType = "cid_p2p_"+r.User, "1"
	}
	name := r.Name
	if name == "" {
		name = r.User
	}
	text := r.Text
	d := map[string]any{
		"msgtype": "text", "msgId": id, "createAt": r.At.UnixMilli(), "conversationType": convType, "conversationId": convID,
		"senderId": "$:LWCP_v1:$" + rid("", 6), "senderStaffId": r.User, "senderNick": name, "senderCorpId": "ding-fake-corp",
		"isAdmin": false, "chatbotCorpId": "ding-fake-corp", "chatbotUserId": "$:LWCP_v1:$bot", "robotCode": s.cfg.DingRobot,
		"sessionWebhook": s.cfg.PublicURL + "/dingtalk/session-webhook", "sessionWebhookExpiredTime": time.Now().Add(time.Hour).UnixMilli(),
		"atUsers": []any{},
	}
	if convType == "2" {
		d["conversationTitle"] = r.ChatName
		d["isInAtList"] = r.Mention
		if r.Mention {
			text = "@Picus " + r.Text
			d["atUsers"] = []any{map[string]any{"dingtalkId": "$:LWCP_v1:$bot"}}
		}
	}
	d["text"] = map[string]any{"content": text}
	b, _ := json.Marshal(d)
	return b
}

func (s *server) dingBuildHTTP(data []byte, bad bool) *httpReq {
	ts := strconv.FormatInt(time.Now().UnixMilli(), 10)
	secret := s.cfg.DingSecret
	if bad {
		secret += "-forged"
	}
	return &httpReq{Path: "/api/v1/imbot/callback/dingtalk", Body: data,
		Header: map[string]string{"Content-Type": "application/json; charset=utf-8", "timestamp": ts, "sign": dingSign(ts, secret)}}
}

func (s *server) dingInject(r msgReq) (sendResult, error) {
	id := rid("msg", 8)
	data := s.dingBotData(r, id)
	if r.Via == "http" {
		req := s.dingBuildHTTP(data, false)
		s.st.putEvent(&sentEvent{ID: id, Platform: "dingtalk", Via: "http", Req: req})
		d, err := s.doHTTP(req)
		return d.result(id, "http"), err
	}
	frame := s.dingFrame("CALLBACK", dingTopicBot, id, string(data), r.At)
	s.st.putEvent(&sentEvent{ID: id, Platform: "dingtalk", Via: "ws", Frames: [][]byte{frame}, FrameID: id})
	ack, err := s.dingWSSend(frame, id)
	res := sendResult{EventID: id, Via: "ws"}
	if ack != nil {
		t := ack.Code == 200
		res.Acked, res.Code = &t, ack.Code
	}
	return res, err
}

func (s *server) dingClick(m message, b button, user string, via string) (clickOut, error) {
	id := rid("cb", 8)
	space := "dtv1.card//IM_ROBOT." + user
	if m.Chat != "" {
		space = "dtv1.card//IM_GROUP." + m.Chat
	}
	content, _ := json.Marshal(map[string]any{"cardPrivateData": map[string]any{
		"actionIds": []string{"btn" + strconv.Itoa(b.Index+1)}, "params": map[string]string{"token": b.Token}}})
	data, _ := json.Marshal(map[string]any{"type": "actionCallback", "outTrackId": m.ID, "corpId": "ding-fake-corp", "userId": user,
		"spaceId": space, "spaceType": "IM", "userIdType": 1, "extension": "{}", "content": string(content)})
	frame := s.dingFrame("CALLBACK", dingTopicCard, id, string(data), time.Now())
	s.st.putEvent(&sentEvent{ID: id, Platform: "dingtalk", Via: "ws", Frames: [][]byte{frame}, FrameID: id})
	ack, err := s.dingWSSend(frame, id)
	if err != nil {
		return clickOut{}, err
	}
	out := clickOut{}
	if ack == nil {
		return out, nil
	}
	out.Code, out.Acked = ack.Code, ack.Code == 200
	out.Response = rawOrNil([]byte(ack.Data))
	var resp struct {
		Response struct {
			CardData struct {
				CardParamMap map[string]any `json:"cardParamMap"`
			} `json:"cardData"`
			Options struct {
				ByKey bool `json:"updateCardDataByKey"`
			} `json:"cardUpdateOptions"`
		} `json:"response"`
	}
	if json.Unmarshal([]byte(ack.Data), &resp) == nil && len(resp.Response.CardData.CardParamMap) > 0 {
		params, bad := stringParams(resp.Response.CardData.CardParamMap)
		s.st.modify("dingtalk", m.ID, func(msg *message) {
			if bad != "" {
				msg.warn("callback cardParamMap " + bad)
			}
			applyDingParams(msg, params, resp.Response.Options.ByKey)
		})
		out.CardUpdated = true
	}
	return out, nil
}

// stringParams checks cardParamMap values are strings, as the platform requires.
func stringParams(in map[string]any) (map[string]string, string) {
	out := map[string]string{}
	bad := ""
	for k, v := range in {
		str, ok := v.(string)
		if !ok {
			bad = "value of " + k + " is not a string"
			b, _ := json.Marshal(v)
			str = string(b)
		}
		out[k] = str
	}
	return out, bad
}

// dingView maps the agreed template variables onto a view.
func dingView(p map[string]string) view {
	v := view{Title: p["title"], Tone: p["tone"], Footer: p["footer"], Link: p["link"]}
	f, text := splitFields(p["content"])
	v.Fields, v.Text = f, text
	for i := 1; i <= 6; i++ {
		k := "btn" + strconv.Itoa(i)
		if p[k+"_text"] == "" && p[k+"_token"] == "" {
			continue
		}
		v.Buttons = append(v.Buttons, button{Index: len(v.Buttons), Text: p[k+"_text"], Token: p[k+"_token"], Style: p[k+"_style"]})
	}
	return v
}

// applyDingParams updates the card's variables, merging by key or replacing the whole map.
func applyDingParams(m *message, upd map[string]string, merge bool) {
	next := map[string]string{}
	if merge {
		for k, v := range m.Params {
			next[k] = v
		}
	}
	for k, v := range upd {
		next[k] = v
	}
	m.Params = next
	m.apply(dingView(next))
	m.Raw, _ = json.Marshal(next)
	m.Updates++
}

func (s *server) dingGroupSend(w http.ResponseWriter, r *http.Request) {
	if !s.dingAuth(w, r) {
		return
	}
	s.st.stat("dingtalk", "send_requests", 1)
	var req struct {
		RobotCode          string `json:"robotCode"`
		OpenConversationID string `json:"openConversationId"`
		MsgKey             string `json:"msgKey"`
		MsgParam           string `json:"msgParam"`
	}
	if err := readJSON(r, &req); err != nil || req.OpenConversationID == "" {
		dingFail(w, 400, "invalidParameter", "openConversationId is required")
		return
	}
	if req.RobotCode != s.cfg.DingRobot {
		dingFail(w, 400, "invalidParameter", "robotCode does not match")
		return
	}
	m, bad := s.dingTextMsg(req.MsgKey, req.MsgParam)
	if bad != "" {
		dingFail(w, 400, "invalidParameter", bad)
		return
	}
	m.Chat = req.OpenConversationID
	s.st.add(m)
	log.Printf("dingtalk group send %s to %s", m.ID, m.Chat)
	writeJSON(w, 200, map[string]any{"processQueryKey": m.ID})
}

func (s *server) dingBatchSend(w http.ResponseWriter, r *http.Request) {
	if !s.dingAuth(w, r) {
		return
	}
	s.st.stat("dingtalk", "send_requests", 1)
	var req struct {
		RobotCode string   `json:"robotCode"`
		UserIDs   []string `json:"userIds"`
		MsgKey    string   `json:"msgKey"`
		MsgParam  string   `json:"msgParam"`
	}
	if err := readJSON(r, &req); err != nil || len(req.UserIDs) == 0 {
		dingFail(w, 400, "invalidParameter", "userIds is required")
		return
	}
	if len(req.UserIDs) > 20 {
		dingFail(w, 400, "overMax", "at most 20 userIds per call")
		return
	}
	if req.RobotCode != s.cfg.DingRobot {
		dingFail(w, 400, "invalidParameter", "robotCode does not match")
		return
	}
	first := ""
	for _, u := range req.UserIDs {
		m, bad := s.dingTextMsg(req.MsgKey, req.MsgParam)
		if bad != "" {
			dingFail(w, 400, "invalidParameter", bad)
			return
		}
		m.User = u
		s.st.add(m)
		if first == "" {
			first = m.ID
		}
		log.Printf("dingtalk direct send %s to %s", m.ID, u)
	}
	writeJSON(w, 200, map[string]any{"processQueryKey": first, "invalidStaffIdList": []string{}, "flowControlledStaffIdList": []string{}})
}

// dingTextMsg parses msgKey/msgParam into a message; a non-empty second result is an error text.
func (s *server) dingTextMsg(key, param string) (*message, string) {
	if len(param) > 15000 {
		return nil, "msgParam over 15000 bytes"
	}
	var p map[string]any
	if json.Unmarshal([]byte(param), &p) != nil {
		return nil, "msgParam is not a JSON string"
	}
	m := &message{Platform: "dingtalk", ID: rid("dtq_", 8), Raw: json.RawMessage(param)}
	str := func(k string) string { x, _ := p[k].(string); return x }
	switch key {
	case "sampleText":
		m.Kind = "text"
		m.apply(view{Text: str("content")})
	case "sampleMarkdown":
		m.Kind = "markdown"
		m.apply(view{Title: str("title"), Text: str("text"), Link: firstLink(str("text"))})
	default:
		return nil, "unsupported msgKey " + key
	}
	return m, ""
}

func (s *server) dingDeliver(w http.ResponseWriter, r *http.Request) {
	if !s.dingAuth(w, r) {
		return
	}
	s.st.stat("dingtalk", "card_creates", 1)
	var req struct {
		TemplateID   string `json:"cardTemplateId"`
		OutTrackID   string `json:"outTrackId"`
		CallbackType string `json:"callbackType"`
		CardData     struct {
			CardParamMap map[string]any `json:"cardParamMap"`
		} `json:"cardData"`
		OpenSpaceID string `json:"openSpaceId"`
		ImGroup     *struct {
			RobotCode string `json:"robotCode"`
		} `json:"imGroupOpenDeliverModel"`
	}
	if err := readJSON(r, &req); err != nil || req.TemplateID == "" || req.OutTrackID == "" {
		dingFail(w, 400, "invalidParameter", "cardTemplateId and outTrackId are required")
		return
	}
	if s.st.has("dingtalk", req.OutTrackID) {
		dingFail(w, 400, "invalidParameter", "outTrackId already exists")
		return
	}
	params, bad := stringParams(req.CardData.CardParamMap)
	if bad != "" {
		dingFail(w, 400, "invalidParameter", "cardParamMap "+bad)
		return
	}
	m := &message{Platform: "dingtalk", ID: req.OutTrackID, Kind: "card", Params: params}
	switch {
	case strings.HasPrefix(req.OpenSpaceID, "dtv1.card//IM_GROUP."):
		m.Chat = strings.TrimPrefix(req.OpenSpaceID, "dtv1.card//IM_GROUP.")
		if req.ImGroup == nil || req.ImGroup.RobotCode != s.cfg.DingRobot {
			dingFail(w, 400, "invalidParameter", "imGroupOpenDeliverModel.robotCode is missing or wrong")
			return
		}
	case strings.HasPrefix(req.OpenSpaceID, "dtv1.card//IM_ROBOT."):
		m.User = strings.TrimPrefix(req.OpenSpaceID, "dtv1.card//IM_ROBOT.")
	default:
		dingFail(w, 400, "invalidParameter", "openSpaceId must start with dtv1.card//IM_GROUP. or dtv1.card//IM_ROBOT.")
		return
	}
	if req.CallbackType != "STREAM" {
		m.warn("callbackType is " + strconv.Quote(req.CallbackType) + ", buttons only reach Picus over STREAM")
	}
	if len(req.OutTrackID) > 64 {
		m.warn("outTrackId longer than 64 characters")
	}
	m.apply(dingView(params))
	m.Raw, _ = json.Marshal(params)
	s.st.add(m)
	log.Printf("dingtalk card %s to chat=%q user=%q", m.ID, m.Chat, m.User)
	writeJSON(w, 200, map[string]any{"success": true, "result": map[string]any{
		"deliverResults": []any{map[string]any{"spaceId": req.OpenSpaceID, "success": true}}}})
}

func (s *server) dingCardUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.dingAuth(w, r) {
		return
	}
	s.st.stat("dingtalk", "card_updates", 1)
	var req struct {
		OutTrackID string `json:"outTrackId"`
		CardData   struct {
			CardParamMap map[string]any `json:"cardParamMap"`
		} `json:"cardData"`
		Options struct {
			ByKey bool `json:"updateCardDataByKey"`
		} `json:"cardUpdateOptions"`
	}
	if err := readJSON(r, &req); err != nil || req.OutTrackID == "" {
		dingFail(w, 400, "invalidParameter", "outTrackId is required")
		return
	}
	params, bad := stringParams(req.CardData.CardParamMap)
	if bad != "" {
		dingFail(w, 400, "invalidParameter", "cardParamMap "+bad)
		return
	}
	if !s.st.modify("dingtalk", req.OutTrackID, func(m *message) { applyDingParams(m, params, req.Options.ByKey) }) {
		dingFail(w, 404, "card.instance.notFound", "outTrackId not found")
		return
	}
	log.Printf("dingtalk card update %s (merge=%v)", req.OutTrackID, req.Options.ByKey)
	writeJSON(w, 200, map[string]any{"success": true})
}
