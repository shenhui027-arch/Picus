package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const feishuBotOpenID = "ou_fakeim_bot"

type feishuWS struct {
	mu      sync.Mutex
	conn    *websocket.Conn
	service int32
	devices map[string]bool
	wait    waiters
}

func (f *feishuWS) current() (*websocket.Conn, int32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.conn, f.service
}

func (s *server) feishuRoutes(m *http.ServeMux) {
	m.HandleFunc("POST /feishu/open-apis/auth/v3/tenant_access_token/internal", s.feishuToken)
	m.HandleFunc("GET /feishu/open-apis/bot/v3/info", s.feishuBotInfo)
	m.HandleFunc("GET /feishu/open-apis/contact/v3/users/{open_id}", s.feishuUser)
	m.HandleFunc("POST /feishu/open-apis/im/v1/messages", s.feishuSend)
	m.HandleFunc("PATCH /feishu/open-apis/im/v1/messages/{id}", s.feishuPatch)
	m.HandleFunc("POST /feishu/callback/ws/endpoint", s.feishuEndpoint)
	m.HandleFunc("GET /feishu/ws", s.feishuSocket)
}

func feishuReply(w http.ResponseWriter, status, code int, msg string) {
	writeJSON(w, status, map[string]any{"code": code, "msg": msg})
}

func (s *server) feishuToken(w http.ResponseWriter, r *http.Request) {
	s.st.stat("feishu", "token_requests", 1)
	var req struct {
		AppID     string `json:"app_id"`
		AppSecret string `json:"app_secret"`
	}
	if err := readJSON(r, &req); err != nil {
		feishuReply(w, 400, 10003, "invalid param")
		return
	}
	if req.AppID != s.cfg.FeishuAppID || req.AppSecret != s.cfg.FeishuSecret {
		s.st.stat("feishu", "token_failures", 1)
		// Business error with HTTP 200 so a connector's error-code mapping is what gets exercised.
		feishuReply(w, 200, 10014, "app secret invalid")
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "msg": "ok", "tenant_access_token": s.tok.issue("feishu"), "expire": 7200})
}

func (s *server) feishuAuth(w http.ResponseWriter, r *http.Request) bool {
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if tok == "" || tok == r.Header.Get("Authorization") || !s.tok.valid("feishu", tok) {
		s.st.stat("feishu", "auth_failures", 1)
		feishuReply(w, 200, 99991663, "Invalid access token for authorization")
		return false
	}
	return true
}

func (s *server) feishuBotInfo(w http.ResponseWriter, r *http.Request) {
	if !s.feishuAuth(w, r) {
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "msg": "ok", "bot": map[string]any{
		"activate_status": 2, "app_name": "Picus", "open_id": feishuBotOpenID,
	}})
}

// feishuUser resolves a user's display name from the names seen in /sim/feishu/message requests.
func (s *server) feishuUser(w http.ResponseWriter, r *http.Request) {
	if !s.feishuAuth(w, r) {
		return
	}
	s.st.stat("feishu", "user_requests", 1)
	if t := r.URL.Query().Get("user_id_type"); t != "" && t != "open_id" {
		feishuReply(w, 400, 9499, "Bad Request: only user_id_type=open_id is simulated")
		return
	}
	id := r.PathValue("open_id")
	name, ok := s.st.nameOf("feishu", id)
	if !ok {
		feishuReply(w, 200, 41050, "no user authority: user not found or out of the app's contact scope")
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "msg": "success", "data": map[string]any{
		"user": map[string]any{"open_id": id, "name": name}}})
}

var feishuTones = map[string]bool{"blue": true, "wathet": true, "turquoise": true, "green": true, "yellow": true, "orange": true,
	"red": true, "carmine": true, "violet": true, "purple": true, "indigo": true, "grey": true, "default": true}

// feishuUpdateMulti reports whether the card is a shared (updatable) card.
func feishuUpdateMulti(raw []byte) bool {
	var c struct {
		Schema string `json:"schema"`
		Config struct {
			UpdateMulti *bool `json:"update_multi"`
		} `json:"config"`
	}
	if json.Unmarshal(raw, &c) != nil {
		return false
	}
	if c.Config.UpdateMulti == nil {
		return c.Schema == "2.0"
	}
	return *c.Config.UpdateMulti
}

func (s *server) feishuSend(w http.ResponseWriter, r *http.Request) {
	if !s.feishuAuth(w, r) {
		return
	}
	s.st.stat("feishu", "send_requests", 1)
	var req struct {
		ReceiveID string `json:"receive_id"`
		MsgType   string `json:"msg_type"`
		Content   string `json:"content"`
	}
	if err := readJSON(r, &req); err != nil {
		feishuReply(w, 400, 9499, "Bad Request: body is not JSON")
		return
	}
	idType := r.URL.Query().Get("receive_id_type")
	switch idType {
	case "chat_id", "open_id", "user_id", "union_id", "email":
	default:
		feishuReply(w, 400, 9499, "Bad Request: invalid receive_id_type")
		return
	}
	if req.ReceiveID == "" {
		feishuReply(w, 400, 9499, "Bad Request: receive_id is empty")
		return
	}
	m := &message{Platform: "feishu", ID: rid("om_", 10)}
	if idType == "chat_id" {
		m.Chat = req.ReceiveID
	} else {
		m.User = req.ReceiveID
	}
	switch req.MsgType {
	case "text":
		if len(req.Content) > 150<<10 {
			feishuReply(w, 400, 230025, "content too long")
			return
		}
		var t struct {
			Text string `json:"text"`
		}
		if json.Unmarshal([]byte(req.Content), &t) != nil || t.Text == "" {
			feishuReply(w, 400, 230001, "content must be a JSON string with a non-empty text")
			return
		}
		m.Kind = "text"
		m.apply(view{Text: t.Text})
		if strings.Contains(strings.ToLower(t.Text), "<at") {
			m.warn("text message contains an <at> tag")
		}
		m.Raw = json.RawMessage(req.Content)
	case "interactive":
		if len(req.Content) > 30<<10 {
			feishuReply(w, 400, 230025, "card content too long (30KB limit)")
			return
		}
		v, err := parseFeishuCard([]byte(req.Content))
		if err != nil {
			feishuReply(w, 400, 230099, "card content invalid: "+err.Error())
			return
		}
		m.Kind = "card"
		m.apply(v)
		if !feishuUpdateMulti([]byte(req.Content)) {
			m.warn("card is not shared (config.update_multi is not true): later PATCH updates will be refused")
		}
		if v.Tone != "" && !feishuTones[v.Tone] {
			m.warn("unknown header.template colour " + v.Tone)
		}
		m.Raw = json.RawMessage(req.Content)
	default:
		feishuReply(w, 400, 9499, "Bad Request: unsupported msg_type "+req.MsgType)
		return
	}
	s.st.add(m)
	log.Printf("feishu send %s %s to chat=%q user=%q", m.Kind, m.ID, m.Chat, m.User)
	writeJSON(w, 200, map[string]any{"code": 0, "msg": "success", "data": map[string]any{
		"message_id": m.ID, "msg_type": req.MsgType, "chat_id": m.Chat, "create_time": strconv.FormatInt(time.Now().UnixMilli(), 10),
	}})
}

func (s *server) feishuPatch(w http.ResponseWriter, r *http.Request) {
	if !s.feishuAuth(w, r) {
		return
	}
	s.st.stat("feishu", "update_requests", 1)
	id := r.PathValue("id")
	var req struct {
		Content string `json:"content"`
	}
	if err := readJSON(r, &req); err != nil || req.Content == "" {
		feishuReply(w, 400, 9499, "Bad Request: content is required")
		return
	}
	cur, ok := s.st.get("feishu", id)
	if !ok {
		feishuReply(w, 400, 230002, "message not found")
		return
	}
	if cur.Kind != "card" {
		feishuReply(w, 400, 230001, "only interactive messages can be updated with PATCH")
		return
	}
	if len(req.Content) > 30<<10 {
		feishuReply(w, 400, 230025, "card content too long (30KB limit)")
		return
	}
	v, err := parseFeishuCard([]byte(req.Content))
	if err != nil {
		feishuReply(w, 400, 230099, "card content invalid: "+err.Error())
		return
	}
	if !feishuUpdateMulti([]byte(req.Content)) {
		feishuReply(w, 400, 230099, "update_multi must be true before and after the update")
		return
	}
	s.st.modify("feishu", id, func(m *message) {
		m.apply(v)
		m.Raw = json.RawMessage(req.Content)
		m.Updates++
	})
	log.Printf("feishu patch %s", id)
	writeJSON(w, 200, map[string]any{"code": 0, "msg": "success", "data": map[string]any{}})
}

// parseFeishuCard reads a 1.0 (elements) or 2.0 (body.elements) card into a view.
func parseFeishuCard(raw []byte) (view, error) {
	var c map[string]any
	if err := json.Unmarshal(raw, &c); err != nil {
		return view{}, fmt.Errorf("not JSON")
	}
	var v view
	if h, ok := c["header"].(map[string]any); ok {
		v.Title = feishuText(h["title"])
		v.Tone, _ = h["template"].(string)
	}
	var els []any
	if e, ok := c["elements"].([]any); ok {
		els = append(els, e...)
	}
	if b, ok := c["body"].(map[string]any); ok {
		if e, ok := b["elements"].([]any); ok {
			els = append(els, e...)
		}
	}
	var texts []string
	addMD := func(md string) {
		if strings.Contains(strings.ToLower(md), "<at") {
			v.Warn = append(v.Warn, "card markdown contains an unescaped <at> tag")
		}
		if l := firstLink(md); l != "" && v.Link == "" {
			v.Link = l
		}
		f, rest := splitFields(md)
		v.Fields = append(v.Fields, f...)
		if rest != "" {
			texts = append(texts, rest)
		}
	}
	addButton := func(el map[string]any) {
		var val json.RawMessage
		if x, ok := el["value"]; ok {
			val, _ = json.Marshal(x)
		}
		link, _ := el["url"].(string)
		if mu, ok := el["multi_url"].(map[string]any); ok && link == "" {
			link, _ = mu["url"].(string)
		}
		if bs, ok := el["behaviors"].([]any); ok {
			for _, b := range bs {
				bm, _ := b.(map[string]any)
				switch bm["type"] {
				case "callback":
					val, _ = json.Marshal(bm["value"])
				case "open_url":
					if link == "" {
						link, _ = bm["default_url"].(string)
					}
				}
			}
		}
		if len(val) == 0 && link != "" {
			if v.Link == "" {
				v.Link = link
			}
			return
		}
		style, _ := el["type"].(string)
		b := button{Index: len(v.Buttons), Text: feishuText(el["text"]), Style: style, Value: val}
		var vm map[string]any
		if json.Unmarshal(val, &vm) == nil {
			if t, ok := vm["t"].(string); ok {
				b.Token = t
			}
		}
		if b.Token == "" {
			b.Token = strings.Trim(string(val), `"`)
		}
		v.Buttons = append(v.Buttons, b)
	}
	var walk func(list []any)
	walk = func(list []any) {
		for _, x := range list {
			el, ok := x.(map[string]any)
			if !ok {
				continue
			}
			switch el["tag"] {
			case "div":
				addMD(feishuText(el["text"]))
				if fs, ok := el["fields"].([]any); ok {
					for _, f := range fs {
						if fm, ok := f.(map[string]any); ok {
							addMD(feishuText(fm["text"]))
						}
					}
				}
			case "markdown":
				md, _ := el["content"].(string)
				addMD(md)
			case "note":
				var parts []string
				if ne, ok := el["elements"].([]any); ok {
					for _, n := range ne {
						if nm, ok := n.(map[string]any); ok {
							parts = append(parts, html.UnescapeString(feishuText(nm)))
						}
					}
				}
				v.Footer = strings.Join(parts, " ")
			case "action":
				if as, ok := el["actions"].([]any); ok {
					for _, a := range as {
						if am, ok := a.(map[string]any); ok {
							addButton(am)
						}
					}
				}
			case "button":
				addButton(el)
			case "column_set":
				if cols, ok := el["columns"].([]any); ok {
					walk(cols)
				}
			default:
				if sub, ok := el["elements"].([]any); ok {
					walk(sub)
				}
			}
		}
	}
	walk(els)
	v.Text = strings.Join(texts, "\n")
	v.Title = html.UnescapeString(v.Title)
	return v, nil
}

func feishuText(x any) string {
	switch t := x.(type) {
	case string:
		return t
	case map[string]any:
		s, _ := t["content"].(string)
		return s
	}
	return ""
}

// feishuEndpoint hands out the websocket address, as POST /callback/ws/endpoint does on the real platform.
func (s *server) feishuEndpoint(w http.ResponseWriter, r *http.Request) {
	s.st.stat("feishu", "endpoint_requests", 1)
	var req struct {
		AppID     string `json:"AppID"`
		AppSecret string `json:"AppSecret"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, 200, map[string]any{"code": 1000040345, "msg": "invalid request"})
		return
	}
	if req.AppID != s.cfg.FeishuAppID || req.AppSecret != s.cfg.FeishuSecret {
		s.st.stat("feishu", "endpoint_failures", 1)
		// Any code other than 0, 1 and 1000040343 is a client error the connector must not retry.
		writeJSON(w, 200, map[string]any{"code": 1000040345, "msg": "app id or secret invalid"})
		return
	}
	dev := rid("dev", 6)
	s.fw.mu.Lock()
	s.fw.devices[dev] = true
	s.fw.mu.Unlock()
	writeJSON(w, 200, map[string]any{"code": 0, "msg": "", "data": map[string]any{
		"URL":          s.wsBase() + "/feishu/ws?device_id=" + dev + "&service_id=12345",
		"ClientConfig": map[string]any{"ReconnectCount": -1, "ReconnectInterval": 5, "ReconnectNonce": 1, "PingInterval": s.cfg.FeishuPing},
	}})
}

func (s *server) feishuSocket(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	dev := q.Get("device_id")
	s.fw.mu.Lock()
	ok := s.fw.devices[dev]
	s.fw.mu.Unlock()
	if !ok {
		w.Header().Set("Handshake-Status", "403")
		w.Header().Set("Handshake-Msg", "unknown device")
		http.Error(w, "unknown device", http.StatusForbidden)
		return
	}
	service, _ := strconv.ParseInt(q.Get("service_id"), 10, 32)
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	c.SetReadLimit(8 << 20)
	s.fw.mu.Lock()
	old := s.fw.conn
	s.fw.conn, s.fw.service = c, int32(service)
	s.fw.mu.Unlock()
	if old != nil {
		_ = old.Close(websocket.StatusGoingAway, "replaced")
	}
	s.st.stat("feishu", "ws_connects", 1)
	log.Printf("feishu ws connected (device %s)", dev)
	defer func() {
		s.fw.mu.Lock()
		if s.fw.conn == c {
			s.fw.conn = nil
		}
		s.fw.mu.Unlock()
		_ = c.CloseNow()
		log.Printf("feishu ws closed (device %s)", dev)
	}()
	cfg, _ := json.Marshal(map[string]any{"ReconnectCount": -1, "ReconnectInterval": 5, "ReconnectNonce": 1, "PingInterval": s.cfg.FeishuPing})
	for {
		typ, data, err := c.Read(r.Context())
		if err != nil {
			return
		}
		if typ != websocket.MessageBinary {
			continue
		}
		f, err := decodeFrame(data)
		if err != nil {
			log.Printf("feishu ws: bad frame: %v", err)
			continue
		}
		switch f.Method {
		case 0:
			if f.header("type") == "ping" {
				s.st.stat("feishu", "ws_pings", 1)
				pong := &pbFrame{SeqID: f.SeqID, LogID: f.LogID, Service: f.Service, Method: 0,
					Headers: []pbHeader{{"type", "pong"}}, Payload: cfg}
				_ = writeWS(c, websocket.MessageBinary, pong.encode())
			}
		case 1:
			s.fw.wait.done(f.header("message_id"), f.Payload)
		}
	}
}

// feishuFrames builds the data frames carrying one event, optionally split into fragments.
func feishuFrames(service int32, msgID string, payload []byte, split int) [][]byte {
	if split < 1 {
		split = 1
	}
	chunk := (len(payload) + split - 1) / split
	var out [][]byte
	for i := 0; i < split; i++ {
		lo, hi := i*chunk, (i+1)*chunk
		if lo > len(payload) {
			lo = len(payload)
		}
		if hi > len(payload) {
			hi = len(payload)
		}
		f := &pbFrame{SeqID: uint64(i), LogID: 0, Service: service, Method: 1, Headers: []pbHeader{
			{"timestamp", strconv.FormatInt(time.Now().UnixMilli(), 10)}, {"type", "event"}, {"message_id", msgID},
			{"sum", strconv.Itoa(split)}, {"seq", strconv.Itoa(i)}, {"trace_id", rid("trace", 6)},
		}, Payload: payload[lo:hi]}
		out = append(out, f.encode())
	}
	return out
}

func (s *server) feishuWSSend(frames [][]byte, id string) (delivery, error) {
	c, _ := s.fw.current()
	if c == nil {
		return delivery{}, errNoConn
	}
	ch := s.fw.wait.add(id)
	defer s.fw.wait.drop(id)
	for _, f := range frames {
		if err := writeWS(c, websocket.MessageBinary, f); err != nil {
			return delivery{}, err
		}
	}
	select {
	case p := <-ch:
		var resp struct {
			Code int    `json:"code"`
			Data string `json:"data"`
		}
		if json.Unmarshal(p, &resp) != nil {
			return delivery{Acked: true}, nil
		}
		d := delivery{Acked: resp.Code == 200 || resp.Code == 0, Code: resp.Code}
		if resp.Data != "" {
			d.Body, _ = base64.StdEncoding.DecodeString(resp.Data)
		}
		return d, nil
	case <-time.After(5 * time.Second):
		return delivery{}, nil
	}
}

func feishuEnvelope(evType, evID string, at time.Time, verify, appID string, event any) []byte {
	b, _ := json.Marshal(map[string]any{"schema": "2.0",
		"header": map[string]any{"event_id": evID, "event_type": evType, "create_time": strconv.FormatInt(at.UnixMilli(), 10),
			"token": verify, "app_id": appID, "tenant_key": "fake-tenant"},
		"event": event})
	return b
}

// feishuBuildHTTP encrypts and signs an event the way the HTTP callback mode does; bad is "", "bad" or "missing".
func (s *server) feishuBuildHTTP(plain []byte, bad string) *httpReq {
	body, _ := json.Marshal(map[string]string{"encrypt": feishuEncrypt(s.cfg.FeishuKey, plain)})
	ts, nonce := strconv.FormatInt(time.Now().Unix(), 10), rid("n", 8)
	hdr := map[string]string{"Content-Type": "application/json"}
	switch bad {
	case "bad":
		hdr["X-Lark-Request-Timestamp"], hdr["X-Lark-Request-Nonce"] = ts, nonce
		hdr["X-Lark-Signature"] = feishuSig(ts, nonce, s.cfg.FeishuKey+"-forged", body)
	case "missing":
	default:
		hdr["X-Lark-Request-Timestamp"], hdr["X-Lark-Request-Nonce"] = ts, nonce
		hdr["X-Lark-Signature"] = feishuSig(ts, nonce, s.cfg.FeishuKey, body)
	}
	return &httpReq{Path: "/api/v1/imbot/callback/feishu", Header: hdr, Body: body}
}

// feishuEmit pushes one event over the chosen channel and remembers it for replay.
func (s *server) feishuEmit(via, evID string, payload []byte, split int, bad string) (delivery, error) {
	if via == "http" {
		req := s.feishuBuildHTTP(payload, bad)
		if bad == "" {
			s.st.putEvent(&sentEvent{ID: evID, Platform: "feishu", Via: "http", Req: req})
		}
		return s.doHTTP(req)
	}
	_, service := s.fw.current()
	frameID := rid("mid_", 8)
	frames := feishuFrames(service, frameID, payload, split)
	s.st.putEvent(&sentEvent{ID: evID, Platform: "feishu", Via: "ws", Frames: frames, FrameID: frameID})
	return s.feishuWSSend(frames, frameID)
}

func (s *server) feishuMessageEvent(r msgReq, evID string) []byte {
	chatID, chatType := r.Chat, "group"
	if chatID == "" {
		chatID, chatType = "oc_p2p_"+r.User, "p2p"
	}
	text, mentions := r.Text, []any{}
	if chatType == "group" && r.Mention {
		text = "@_user_1 " + r.Text
		mentions = append(mentions, map[string]any{"key": "@_user_1", "mentioned_type": "bot", "name": "Picus",
			"id": map[string]any{"open_id": feishuBotOpenID, "union_id": "", "user_id": ""}, "tenant_key": "fake-tenant"})
	}
	content, _ := json.Marshal(map[string]string{"text": text})
	return feishuEnvelope("im.message.receive_v1", evID, r.At, s.cfg.FeishuVerify, s.cfg.FeishuAppID, map[string]any{
		"sender": map[string]any{"sender_id": map[string]any{"open_id": r.User, "union_id": "on_" + r.User, "user_id": ""},
			"sender_type": "user", "tenant_key": "fake-tenant"},
		"message": map[string]any{"message_id": rid("om_in_", 8), "create_time": strconv.FormatInt(r.At.UnixMilli(), 10),
			"chat_id": chatID, "chat_type": chatType, "message_type": "text", "content": string(content), "mentions": mentions},
	})
}

func (s *server) feishuInject(r msgReq) (sendResult, error) {
	if r.Chat != "" && r.ChatName != "" && s.st.firstChat("feishu", r.Chat) {
		ev := feishuEnvelope("im.chat.member.bot.added_v1", rid("ev_", 8), r.At, s.cfg.FeishuVerify, s.cfg.FeishuAppID, map[string]any{
			"chat_id": r.Chat, "name": r.ChatName, "external": false, "operator_tenant_key": "fake-tenant",
			"operator_id": map[string]any{"open_id": r.User, "union_id": "on_" + r.User, "user_id": ""}})
		if _, err := s.feishuEmit(r.Via, rid("ev_", 6), ev, 0, ""); err != nil {
			return sendResult{}, err
		}
	}
	evID := rid("ev_", 8)
	d, err := s.feishuEmit(r.Via, evID, s.feishuMessageEvent(r, evID), r.Split, "")
	return d.result(evID, r.Via), err
}

// feishuClick sends a card.action.trigger carrying the button's recorded value, and applies the response to the card.
func (s *server) feishuClick(m message, b button, user, via string) (clickOut, error) {
	evID := rid("ev_", 8)
	chat := m.Chat
	payload := feishuEnvelope("card.action.trigger", evID, time.Now(), s.cfg.FeishuVerify, s.cfg.FeishuAppID, map[string]any{
		"operator": map[string]any{"open_id": user, "union_id": "on_" + user, "tenant_key": "fake-tenant"},
		"token":    rid("c-", 8),
		"action":   map[string]any{"value": b.Value, "tag": "button"},
		"host":     "im_message",
		"context":  map[string]any{"open_message_id": m.ID, "open_chat_id": chat},
	})
	d, err := s.feishuEmit(via, evID, payload, 0, "")
	if err != nil {
		return clickOut{}, err
	}
	out := clickOut{Status: d.Status, Acked: d.Acked, Response: rawOrNil(d.Body)}
	if len(d.Body) > 0 {
		out.Toast, out.CardUpdated = s.applyFeishuCallback(m.ID, d.Body)
	}
	return out, nil
}

// applyFeishuCallback records the toast and replaces the card content from a callback response body.
func (s *server) applyFeishuCallback(id string, body []byte) (string, bool) {
	var resp struct {
		Toast *struct {
			Type    string `json:"type"`
			Content string `json:"content"`
		} `json:"toast"`
		Card *struct {
			Type string          `json:"type"`
			Data json.RawMessage `json:"data"`
		} `json:"card"`
	}
	if json.Unmarshal(body, &resp) != nil {
		return "", false
	}
	toast := ""
	if resp.Toast != nil {
		toast = resp.Toast.Content
	}
	updated := false
	var v view
	var raw []byte
	if resp.Card != nil && len(resp.Card.Data) > 0 {
		raw = resp.Card.Data
		if raw[0] == '"' {
			var str string
			if json.Unmarshal(raw, &str) == nil {
				raw = []byte(str)
			}
		}
		if pv, err := parseFeishuCard(raw); err == nil {
			v, updated = pv, true
		}
	}
	s.st.modify("feishu", id, func(m *message) {
		if toast != "" {
			m.Toasts = append(m.Toasts, toast)
		}
		if updated {
			m.apply(v)
			m.Raw = json.RawMessage(raw)
			m.Updates++
		}
	})
	return toast, updated
}

func (s *server) feishuVerify() (map[string]any, error) {
	ch := rid("chal", 6)
	plain, _ := json.Marshal(map[string]string{"challenge": ch, "token": s.cfg.FeishuVerify, "type": "url_verification"})
	d, err := s.doHTTP(s.feishuBuildHTTP(plain, ""))
	if err != nil {
		return nil, err
	}
	var got struct {
		Challenge string `json:"challenge"`
	}
	_ = json.Unmarshal(d.Body, &got)
	return map[string]any{"status": d.Status, "body": string(d.Body), "match": got.Challenge == ch}, nil
}
