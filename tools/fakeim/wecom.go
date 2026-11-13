package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Error codes used here. 40001/40013/40014/40056/40058 follow the public global error table as far as it is known;
// 84064 for a missing/used response_code is a guess (unconfirmed).
const (
	wcBadSecret  = 40001
	wcBadCorp    = 40013
	wcBadToken   = 40014
	wcBadAgent   = 40056
	wcBadParam   = 40058
	wcBadMsgType = 40008
	wcBadCode    = 84064
	wcNoUser     = 60111
)

var taskIDRe = regexp.MustCompile(`^[0-9A-Za-z_\-@]{1,128}$`)

func (s *server) wecomRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /wecom/cgi-bin/gettoken", s.wecomToken)
	m.HandleFunc("GET /wecom/cgi-bin/user/get", s.wecomUser)
	m.HandleFunc("POST /wecom/cgi-bin/message/send", s.wecomSend)
	m.HandleFunc("POST /wecom/cgi-bin/message/update_template_card", s.wecomUpdate)
}

// wecomOut always answers HTTP 200, like the real API; errors live in errcode.
func wecomOut(w http.ResponseWriter, code int, msg string, extra map[string]any) {
	out := map[string]any{"errcode": code, "errmsg": msg}
	for k, v := range extra {
		out[k] = v
	}
	writeJSON(w, 200, out)
}

func (s *server) wecomToken(w http.ResponseWriter, r *http.Request) {
	s.st.stat("wecom", "token_requests", 1)
	q := r.URL.Query()
	switch {
	case q.Get("corpid") != s.cfg.WecomCorp:
		s.st.stat("wecom", "token_failures", 1)
		wecomOut(w, wcBadCorp, "invalid corpid", nil)
	case q.Get("corpsecret") != s.cfg.WecomSecret:
		s.st.stat("wecom", "token_failures", 1)
		wecomOut(w, wcBadSecret, "invalid credential", nil)
	default:
		wecomOut(w, 0, "ok", map[string]any{"access_token": s.tok.issue("wecom"), "expires_in": 7200})
	}
}

func (s *server) wecomAuth(w http.ResponseWriter, r *http.Request) bool {
	if !s.tok.valid("wecom", r.URL.Query().Get("access_token")) {
		s.st.stat("wecom", "auth_failures", 1)
		wecomOut(w, wcBadToken, "invalid access_token", nil)
		return false
	}
	return true
}

// wecomUser resolves a member's name from the names seen in /sim/wecom/message requests.
func (s *server) wecomUser(w http.ResponseWriter, r *http.Request) {
	if !s.wecomAuth(w, r) {
		return
	}
	s.st.stat("wecom", "user_requests", 1)
	id := r.URL.Query().Get("userid")
	name, ok := s.st.nameOf("wecom", id)
	if !ok {
		wecomOut(w, wcNoUser, "userid not found", nil)
		return
	}
	wecomOut(w, 0, "ok", map[string]any{"userid": id, "name": name})
}

// checkWecomCard validates the template_card subset the connector is specified to send.
func checkWecomCard(tc map[string]any) string {
	ct, _ := tc["card_type"].(string)
	if ct == "" {
		return "card_type is required"
	}
	tid, _ := tc["task_id"].(string)
	if !taskIDRe.MatchString(tid) {
		return "task_id must be 1-128 characters of letters, digits, _-@"
	}
	mt, _ := tc["main_title"].(map[string]any)
	if t, _ := mt["title"].(string); t == "" {
		return "main_title.title is required"
	}
	if l, ok := tc["horizontal_content_list"].([]any); ok {
		if len(l) > 6 {
			return "horizontal_content_list has more than 6 items"
		}
		for _, x := range l {
			if xm, _ := x.(map[string]any); xm["keyname"] == nil || xm["keyname"] == "" {
				return "horizontal_content_list item without keyname"
			}
		}
	}
	switch ct {
	case "button_interaction":
		bl, _ := tc["button_list"].([]any)
		if len(bl) == 0 || len(bl) > 6 {
			return "button_list must have 1 to 6 buttons"
		}
		for _, x := range bl {
			b, _ := x.(map[string]any)
			if t, _ := b["text"].(string); t == "" {
				return "button without text"
			}
			if typ, _ := b["type"].(float64); typ == 0 {
				if k, _ := b["key"].(string); k == "" {
					return "callback button without key"
				}
			}
			if st, ok := b["style"].(float64); ok && (st < 1 || st > 4) {
				return "button style must be 1 to 4"
			}
		}
	case "text_notice":
		if tc["card_action"] == nil {
			return "card_action is required for text_notice"
		}
	}
	return ""
}

func parseWecomCard(tc map[string]any) view {
	var v view
	if mt, ok := tc["main_title"].(map[string]any); ok {
		v.Title, _ = mt["title"].(string)
		if d, _ := mt["desc"].(string); d != "" {
			v.Text = d
		}
		if utf8.RuneCountInString(v.Title) > 36 {
			v.Warn = append(v.Warn, "main_title.title is longer than about 36 characters")
		}
		if utf8.RuneCountInString(d2s(mt["desc"])) > 44 {
			v.Warn = append(v.Warn, "main_title.desc is longer than about 44 characters")
		}
	}
	if st, _ := tc["sub_title_text"].(string); st != "" {
		if utf8.RuneCountInString(st) > 160 {
			v.Warn = append(v.Warn, "sub_title_text is longer than about 160 characters")
		}
		if v.Text != "" {
			v.Text += "\n"
		}
		v.Text += st
	}
	if l, ok := tc["horizontal_content_list"].([]any); ok {
		for _, x := range l {
			if xm, ok := x.(map[string]any); ok {
				v.Fields = append(v.Fields, field{Name: d2s(xm["keyname"]), Value: d2s(xm["value"])})
			}
		}
	}
	if ca, ok := tc["card_action"].(map[string]any); ok {
		v.Link, _ = ca["url"].(string)
		if t, _ := ca["type"].(float64); t == 0 {
			v.Warn = append(v.Warn, "card_action.type is 0 (the platform documents 1 or 2)")
		}
	}
	if bl, ok := tc["button_list"].([]any); ok {
		for _, x := range bl {
			b, _ := x.(map[string]any)
			v.Buttons = append(v.Buttons, button{Index: len(v.Buttons), Text: d2s(b["text"]), Token: d2s(b["key"]),
				Style: strconv.FormatFloat(f2f(b["style"]), 'f', -1, 64)})
		}
	}
	return v
}

func d2s(x any) string  { s, _ := x.(string); return s }
func f2f(x any) float64 { f, _ := x.(float64); return f }

func (s *server) wecomSend(w http.ResponseWriter, r *http.Request) {
	if !s.wecomAuth(w, r) {
		return
	}
	s.st.stat("wecom", "send_requests", 1)
	var req struct {
		ToUser       string                   `json:"touser"`
		ToParty      string                   `json:"toparty"`
		ToTag        string                   `json:"totag"`
		MsgType      string                   `json:"msgtype"`
		AgentID      int                      `json:"agentid"`
		Text         struct{ Content string } `json:"text"`
		Markdown     struct{ Content string } `json:"markdown"`
		TemplateCard map[string]any           `json:"template_card"`
	}
	if err := readJSON(r, &req); err != nil {
		wecomOut(w, wcBadParam, "invalid json", nil)
		return
	}
	if strconv.Itoa(req.AgentID) != s.cfg.WecomAgent {
		wecomOut(w, wcBadAgent, "invalid agentid", nil)
		return
	}
	if req.ToUser == "" && req.ToParty == "" && req.ToTag == "" {
		wecomOut(w, wcBadParam, "touser/toparty/totag is required", nil)
		return
	}
	m := &message{Platform: "wecom", ID: rid("msgid_", 8), User: req.ToUser}
	if req.ToParty != "" || req.ToTag != "" {
		m.warn("sent to toparty/totag, Picus is specified to use touser only")
	}
	if strings.Contains(req.ToUser, "@all") {
		m.warn("touser contains @all")
	}
	extra := map[string]any{"invaliduser": "", "invalidparty": "", "invalidtag": ""}
	switch req.MsgType {
	case "text", "markdown":
		c := req.Text.Content
		if req.MsgType == "markdown" {
			c = req.Markdown.Content
		}
		if c == "" {
			wecomOut(w, wcBadParam, "content is required", nil)
			return
		}
		if len(c) > 2048 {
			m.warn("content is over 2048 bytes and would be truncated by the platform")
		}
		m.Kind = req.MsgType
		m.apply(view{Text: c, Link: firstLink(c)})
	case "template_card":
		if msg := checkWecomCard(req.TemplateCard); msg != "" {
			wecomOut(w, wcBadParam, msg, nil)
			return
		}
		tid := d2s(req.TemplateCard["task_id"])
		if s.st.has("wecom", tid) {
			wecomOut(w, wcBadParam, "task_id duplicated", nil)
			return
		}
		ct := d2s(req.TemplateCard["card_type"])
		m.Kind, m.Ref = "card", tid
		m.Params = map[string]string{"card_type": ct}
		m.apply(parseWecomCard(req.TemplateCard))
		m.Raw, _ = json.Marshal(req.TemplateCard)
		if ct == "button_interaction" {
			code := rid("rc_", 8)
			s.st.addCode(code, m.ID)
			extra["response_code"] = code
		}
	default:
		wecomOut(w, wcBadMsgType, "unsupported msgtype "+req.MsgType, nil)
		return
	}
	extra["msgid"] = m.ID
	s.st.add(m)
	log.Printf("wecom send %s %s to %s", m.Kind, m.ID, m.User)
	wecomOut(w, 0, "ok", extra)
}

func (s *server) wecomUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.wecomAuth(w, r) {
		return
	}
	s.st.stat("wecom", "update_requests", 1)
	var req struct {
		UserIDs      []string `json:"userids"`
		AgentID      int      `json:"agentid"`
		ResponseCode string   `json:"response_code"`
		Button       *struct {
			ReplaceName string `json:"replace_name"`
		} `json:"button"`
		TemplateCard map[string]any `json:"template_card"`
	}
	if err := readJSON(r, &req); err != nil {
		wecomOut(w, wcBadParam, "invalid json", nil)
		return
	}
	if strconv.Itoa(req.AgentID) != s.cfg.WecomAgent {
		wecomOut(w, wcBadAgent, "invalid agentid", nil)
		return
	}
	if req.ResponseCode == "" {
		wecomOut(w, wcBadParam, "response_code is required", nil)
		return
	}
	if (req.Button == nil) == (req.TemplateCard == nil) {
		wecomOut(w, wcBadParam, "exactly one of button and template_card is required", nil)
		return
	}
	if req.TemplateCard != nil {
		if msg := checkWecomCard(req.TemplateCard); msg != "" {
			wecomOut(w, wcBadParam, msg, nil)
			return
		}
	}
	id, st := s.st.useCode(req.ResponseCode)
	if st != 0 {
		s.st.stat("wecom", "update_rejected", 1)
		msg := "response_code is invalid"
		if st == 2 {
			msg = "response_code has already been used"
		}
		wecomOut(w, wcBadCode, msg, nil)
		return
	}
	s.st.modify("wecom", id, func(m *message) {
		m.Updates++
		if req.TemplateCard != nil {
			m.apply(parseWecomCard(req.TemplateCard))
			m.Raw, _ = json.Marshal(req.TemplateCard)
			return
		}
		if m.Params["card_type"] != "button_interaction" {
			m.warn("button.replace_name used on a non-interactive card")
		}
		for i := range m.Buttons {
			m.Buttons[i].Disabled = true
		}
		m.Footer = req.Button.ReplaceName
	})
	log.Printf("wecom update %s", id)
	wecomOut(w, 0, "ok", map[string]any{"invaliduser": ""})
}

func cdata(s string) string {
	return "<![CDATA[" + strings.ReplaceAll(s, "]]>", "]]]]><![CDATA[>") + "]]>"
}

// wecomPost encrypts a plaintext callback XML, signs it and builds the HTTP request (bad forges the signature).
func (s *server) wecomBuild(plain string, ts time.Time, bad bool) (*httpReq, string, error) {
	enc, err := wecomEncrypt(s.cfg.WecomAESKey, s.cfg.WecomCorp, []byte(plain))
	if err != nil {
		return nil, "", err
	}
	tstr, nonce := strconv.FormatInt(ts.Unix(), 10), rid("n", 6)
	sig := wecomSig(s.cfg.WecomToken, tstr, nonce, enc)
	if bad {
		sig = wecomSig(s.cfg.WecomToken+"-forged", tstr, nonce, enc)
	}
	body := "<xml><ToUserName>" + cdata(s.cfg.WecomCorp) + "</ToUserName><AgentID>" + cdata(s.cfg.WecomAgent) +
		"</AgentID><Encrypt>" + cdata(enc) + "</Encrypt></xml>"
	q := url.Values{"msg_signature": {sig}, "timestamp": {tstr}, "nonce": {nonce}}
	return &httpReq{Path: "/api/v1/imbot/callback/wecom", Query: q.Encode(), Body: []byte(body),
		Header: map[string]string{"Content-Type": "text/xml"}}, sig, nil
}

func (s *server) wecomTextXML(user, text string, at time.Time) string {
	return "<xml><ToUserName>" + cdata(s.cfg.WecomCorp) + "</ToUserName><FromUserName>" + cdata(user) +
		"</FromUserName><CreateTime>" + strconv.FormatInt(at.Unix(), 10) + "</CreateTime><MsgType>" + cdata("text") +
		"</MsgType><Content>" + cdata(text) + "</Content><MsgId>" + strconv.FormatInt(time.Now().UnixNano(), 10) +
		"</MsgId><AgentID>" + s.cfg.WecomAgent + "</AgentID></xml>"
}

func (s *server) wecomInject(r msgReq) (sendResult, error) {
	if r.Chat != "" {
		return sendResult{}, fmt.Errorf("wecom has no group chat: leave chat empty")
	}
	req, sig, err := s.wecomBuild(s.wecomTextXML(r.User, r.Text, r.At), r.At, false)
	if err != nil {
		return sendResult{}, err
	}
	s.st.putEvent(&sentEvent{ID: sig, Platform: "wecom", Via: "http", Req: req})
	d, err := s.doHTTP(req)
	return d.result(sig, "http"), err
}

func (s *server) wecomClick(m message, b button, user string) (clickOut, error) {
	code := rid("rc_", 8)
	s.st.addCode(code, m.ID)
	xml := "<xml><ToUserName>" + cdata(s.cfg.WecomCorp) + "</ToUserName><FromUserName>" + cdata(user) +
		"</FromUserName><CreateTime>" + strconv.FormatInt(time.Now().Unix(), 10) + "</CreateTime><MsgType>" + cdata("event") +
		"</MsgType><Event>" + cdata("template_card_event") + "</Event><EventKey>" + cdata(b.Token) +
		"</EventKey><TaskId>" + cdata(m.Ref) + "</TaskId><CardType>" + cdata("button_interaction") +
		"</CardType><ResponseCode>" + cdata(code) + "</ResponseCode><AgentID>" + s.cfg.WecomAgent + "</AgentID></xml>"
	req, sig, err := s.wecomBuild(xml, time.Now(), false)
	if err != nil {
		return clickOut{}, err
	}
	s.st.putEvent(&sentEvent{ID: sig, Platform: "wecom", Via: "http", Req: req})
	d, err := s.doHTTP(req)
	if err != nil {
		return clickOut{}, err
	}
	return clickOut{Status: d.Status, Acked: d.Acked, Note: "the toast, if any, arrives as a text message in the outbox (see changes)"}, nil
}

// wecomVerify triggers the GET URL verification.
func (s *server) wecomVerify() (map[string]any, error) {
	echo := rid("echo", 6)
	enc, err := wecomEncrypt(s.cfg.WecomAESKey, s.cfg.WecomCorp, []byte(echo))
	if err != nil {
		return nil, err
	}
	ts, nonce := strconv.FormatInt(time.Now().Unix(), 10), rid("n", 6)
	q := url.Values{"msg_signature": {wecomSig(s.cfg.WecomToken, ts, nonce, enc)}, "timestamp": {ts}, "nonce": {nonce}, "echostr": {enc}}
	resp, err := s.client.Get(s.cfg.PicusURL + "/api/v1/imbot/callback/wecom?" + q.Encode())
	if err != nil {
		return nil, fmt.Errorf("get from Picus failed: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return map[string]any{"status": resp.StatusCode, "body": string(b), "match": string(b) == echo}, nil
}
