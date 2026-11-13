package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// msgReq is the body of /sim/{platform}/message, /stale and /forged.
type msgReq struct {
	User     string    `json:"user"`
	Name     string    `json:"name"`
	Chat     string    `json:"chat"`
	ChatName string    `json:"chat_name"`
	Text     string    `json:"text"`
	Mention  bool      `json:"mention"`
	Via      string    `json:"via"`
	Split    int       `json:"split"` // feishu ws only: send the event as this many fragments
	Missing  bool      `json:"missing"`
	At       time.Time `json:"-"`
}

type sendResult struct {
	EventID string `json:"event_id"`
	Via     string `json:"via"`
	Acked   *bool  `json:"acked,omitempty"`
	Status  int    `json:"status,omitempty"`
	Code    int    `json:"code,omitempty"`
	Body    string `json:"body,omitempty"`
}

func (d delivery) result(id, via string) sendResult {
	a := d.Acked
	body := string(d.Body)
	if len(body) > 500 {
		body = body[:500]
	}
	return sendResult{EventID: id, Via: via, Acked: &a, Status: d.Status, Code: d.Code, Body: body}
}

type clickOut struct {
	Status      int             `json:"status,omitempty"`
	Code        int             `json:"code,omitempty"`
	Acked       bool            `json:"acked"`
	Toast       string          `json:"toast,omitempty"`
	CardUpdated bool            `json:"card_updated"`
	Response    json.RawMessage `json:"response,omitempty"`
	Note        string          `json:"note,omitempty"`
}

func rawOrNil(b []byte) json.RawMessage {
	if len(b) > 0 && json.Valid(b) {
		return json.RawMessage(b)
	}
	return nil
}

func (s *server) simRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /{$}", s.ui)
	m.HandleFunc("GET /sim/outbox", s.simOutbox)
	m.HandleFunc("DELETE /sim/outbox", s.simClear)
	m.HandleFunc("GET /sim/state", s.simState)
	m.HandleFunc("POST /sim/{platform}/message", s.simMessage(false))
	m.HandleFunc("POST /sim/{platform}/stale", s.simMessage(true))
	m.HandleFunc("POST /sim/{platform}/click", s.simClick)
	m.HandleFunc("POST /sim/{platform}/replay", s.simReplay)
	m.HandleFunc("POST /sim/{platform}/forged", s.simForged)
	m.HandleFunc("POST /sim/{platform}/verify", s.simVerify)
	m.HandleFunc("POST /sim/{platform}/expire-tokens", s.simExpire)
}

func simErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func simFail(w http.ResponseWriter, err error) {
	if errors.Is(err, errNoConn) {
		simErr(w, http.StatusConflict, err.Error())
		return
	}
	simErr(w, http.StatusBadGateway, err.Error())
}

// platformOf validates the path platform, writing the error itself.
func platformOf(w http.ResponseWriter, r *http.Request) (string, bool) {
	p := r.PathValue("platform")
	if !validPlatform(p) {
		simErr(w, http.StatusNotFound, "unknown platform "+p)
		return "", false
	}
	return p, true
}

// readMsgReq parses and normalises a message request; WeCom only has HTTP callbacks.
func readMsgReq(w http.ResponseWriter, r *http.Request, p string) (msgReq, bool) {
	var req msgReq
	if err := readJSON(r, &req); err != nil {
		simErr(w, http.StatusBadRequest, "body is not JSON: "+err.Error())
		return req, false
	}
	if strings.TrimSpace(req.User) == "" {
		simErr(w, http.StatusBadRequest, "user is required")
		return req, false
	}
	req.At = time.Now()
	switch {
	case p == "dingtalk" && req.Via == "http":
		simErr(w, http.StatusBadRequest, "dingtalk only has Stream, there is no HTTP callback")
		return req, false
	case p == "wecom", req.Via == "http":
		req.Via = "http"
	case req.Via == "" || req.Via == "ws":
		req.Via = "ws"
	default:
		simErr(w, http.StatusBadRequest, "via must be ws or http")
		return req, false
	}
	return req, true
}

func (s *server) inject(p string, r msgReq) (sendResult, error) {
	switch p {
	case "feishu":
		return s.feishuInject(r)
	case "dingtalk":
		return s.dingInject(r)
	}
	return s.wecomInject(r)
}

func (s *server) simMessage(stale bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := platformOf(w, r)
		if !ok {
			return
		}
		req, ok := readMsgReq(w, r, p)
		if !ok {
			return
		}
		s.st.rememberName(p, req.User, req.Name)
		if stale {
			req.At = req.At.Add(-10 * time.Minute)
		}
		res, err := s.inject(p, req)
		if err != nil {
			simFail(w, err)
			return
		}
		writeJSON(w, 200, res)
	}
}

func (s *server) simClick(w http.ResponseWriter, r *http.Request) {
	p, ok := platformOf(w, r)
	if !ok {
		return
	}
	var req struct {
		User    string `json:"user"`
		Message string `json:"message"`
		Button  any    `json:"button"`
		Via     string `json:"via"`
	}
	if err := readJSON(r, &req); err != nil || req.Message == "" {
		simErr(w, http.StatusBadRequest, "message is required")
		return
	}
	m, found := s.st.get(p, req.Message)
	if !found {
		simErr(w, http.StatusNotFound, "no such message in the outbox")
		return
	}
	if m.Kind != "card" || len(m.Buttons) == 0 {
		simErr(w, http.StatusBadRequest, "message is not a card with buttons")
		return
	}
	var b *button
	switch v := req.Button.(type) {
	case float64:
		if int(v) >= 0 && int(v) < len(m.Buttons) {
			b = &m.Buttons[int(v)]
		}
	case string:
		for i := range m.Buttons {
			if m.Buttons[i].Token == v {
				b = &m.Buttons[i]
			}
		}
		if n, err := strconv.Atoi(v); b == nil && err == nil && n >= 0 && n < len(m.Buttons) {
			b = &m.Buttons[n]
		}
	}
	if b == nil {
		simErr(w, http.StatusBadRequest, "button not found (use an index from 0 or a token)")
		return
	}
	if b.Disabled {
		simErr(w, http.StatusConflict, "button is greyed out")
		return
	}
	user := req.User
	if user == "" {
		user = m.User
	}
	if user == "" {
		simErr(w, http.StatusBadRequest, "user is required for group cards")
		return
	}
	via := req.Via
	if via != "http" {
		via = "ws"
	}
	before := s.st.curSeq()
	var out clickOut
	var err error
	switch p {
	case "feishu":
		out, err = s.feishuClick(m, *b, user, via)
	case "dingtalk":
		out, err = s.dingClick(m, *b, user, via)
	default:
		out, err = s.wecomClick(m, *b, user)
	}
	if err != nil {
		simFail(w, err)
		return
	}
	time.Sleep(300 * time.Millisecond) // Picus may follow up with an API call right after answering
	cur, _ := s.st.get(p, m.ID)
	writeJSON(w, 200, map[string]any{"click": out, "message": cur, "changes": s.st.snapshot("", before)})
}

func (s *server) simReplay(w http.ResponseWriter, r *http.Request) {
	p, ok := platformOf(w, r)
	if !ok {
		return
	}
	var req struct {
		EventID string `json:"event_id"`
	}
	if err := readJSON(r, &req); err != nil || req.EventID == "" {
		simErr(w, http.StatusBadRequest, "event_id is required")
		return
	}
	ev := s.st.event(p, req.EventID)
	if ev == nil {
		simErr(w, http.StatusNotFound, "unknown event_id")
		return
	}
	var res sendResult
	var err error
	switch {
	case ev.Req != nil:
		var d delivery
		d, err = s.doHTTP(ev.Req)
		res = d.result(ev.ID, "http")
	case p == "feishu":
		var d delivery
		d, err = s.feishuWSSend(ev.Frames, ev.FrameID)
		res = d.result(ev.ID, "ws")
	default:
		var ack *dtAck
		ack, err = s.dingWSSend(ev.Frames[0], ev.FrameID)
		res = sendResult{EventID: ev.ID, Via: "ws"}
		if ack != nil {
			t := ack.Code == 200
			res.Acked, res.Code = &t, ack.Code
		}
	}
	if err != nil {
		simFail(w, err)
		return
	}
	writeJSON(w, 200, res)
}

// simForged posts a callback whose signature is wrong and reports the HTTP status Picus answered with.
func (s *server) simForged(w http.ResponseWriter, r *http.Request) {
	p, ok := platformOf(w, r)
	if !ok {
		return
	}
	var req msgReq
	_ = readJSON(r, &req)
	if req.User == "" {
		req.User = "forged-user"
	}
	if req.Text == "" {
		req.Text = "forged message"
	}
	req.At = time.Now()
	var hr *httpReq
	switch p {
	case "feishu":
		bad := "bad"
		if req.Missing {
			bad = "missing"
		}
		hr = s.feishuBuildHTTP(s.feishuMessageEvent(req, rid("ev_", 8)), bad)
	case "dingtalk":
		simErr(w, http.StatusBadRequest, "dingtalk only has Stream, there is no HTTP callback to forge")
		return
	default:
		var err error
		hr, _, err = s.wecomBuild(s.wecomTextXML(req.User, req.Text, req.At), req.At, true)
		if err != nil {
			simFail(w, err)
			return
		}
	}
	d, err := s.doHTTP(hr)
	if err != nil {
		simFail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"status": d.Status, "body": string(d.Body)})
}

func (s *server) simVerify(w http.ResponseWriter, r *http.Request) {
	p, ok := platformOf(w, r)
	if !ok {
		return
	}
	var out map[string]any
	var err error
	switch p {
	case "feishu":
		out, err = s.feishuVerify()
	case "wecom":
		out, err = s.wecomVerify()
	default:
		simErr(w, http.StatusBadRequest, "only feishu and wecom have a URL verification step")
		return
	}
	if err != nil {
		simFail(w, err)
		return
	}
	writeJSON(w, 200, out)
}

// simExpire invalidates every access token issued so far, to check that a connector refreshes and retries.
func (s *server) simExpire(w http.ResponseWriter, r *http.Request) {
	p, ok := platformOf(w, r)
	if !ok {
		return
	}
	writeJSON(w, 200, map[string]any{"expired": s.tok.expireAll(p)})
}

func (s *server) simOutbox(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p := q.Get("platform")
	if p != "" && !validPlatform(p) {
		simErr(w, http.StatusBadRequest, "unknown platform")
		return
	}
	since, _ := strconv.ParseInt(q.Get("since"), 10, 64)
	writeJSON(w, 200, map[string]any{"seq": s.st.curSeq(), "items": s.st.snapshot(p, since)})
}

func (s *server) simClear(w http.ResponseWriter, r *http.Request) {
	s.st.clear()
	writeJSON(w, 200, map[string]any{"seq": s.st.curSeq()})
}

func (s *server) simState(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{}
	for _, p := range []string{"feishu", "dingtalk", "wecom"} {
		st := s.st.statsOf(p)
		e := map[string]any{"token_requests": st["token_requests"], "stats": st,
			"messages": len(s.st.snapshot(p, 0)), "connected": false}
		switch p {
		case "feishu":
			c, _ := s.fw.current()
			e["connected"] = c != nil
		case "dingtalk":
			e["connected"] = s.dw.current() != nil
			s.dw.mu.Lock()
			e["last_ping_error"], e["subscription_warning"] = s.dw.lastPingErr, s.dw.subWarn
			s.dw.mu.Unlock()
		case "wecom":
			e["note"] = "callback only, no long connection"
		}
		out[p] = e
	}
	writeJSON(w, 200, out)
}
