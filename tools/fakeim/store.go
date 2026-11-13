package main

import (
	"encoding/json"
	"html"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type field struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type button struct {
	Index    int             `json:"index"`
	Text     string          `json:"text"`
	Token    string          `json:"token"`
	Style    string          `json:"style,omitempty"`
	Value    json.RawMessage `json:"value,omitempty"`
	Disabled bool            `json:"disabled,omitempty"`
}

// view is the platform-neutral reading of a card or text the bot sent.
type view struct {
	Title, Tone, Text, Footer, Link string
	Fields                          []field
	Buttons                         []button
	Warn                            []string
}

// message is one thing the bot sent (or a card it later updated); everything here is the current content.
type message struct {
	Seq      int64             `json:"seq"`
	ID       string            `json:"id"`
	Ref      string            `json:"ref"`
	Platform string            `json:"platform"`
	Kind     string            `json:"kind"` // text | markdown | card
	Chat     string            `json:"chat,omitempty"`
	User     string            `json:"user,omitempty"`
	Title    string            `json:"title,omitempty"`
	Text     string            `json:"text,omitempty"`
	Tone     string            `json:"tone,omitempty"`
	Footer   string            `json:"footer,omitempty"`
	Link     string            `json:"link,omitempty"`
	Fields   []field           `json:"fields,omitempty"`
	Buttons  []button          `json:"buttons,omitempty"`
	Updates  int               `json:"updates"`
	Created  time.Time         `json:"created"`
	Updated  time.Time         `json:"updated"`
	Toasts   []string          `json:"toasts,omitempty"`
	Warnings []string          `json:"warnings,omitempty"`
	Raw      json.RawMessage   `json:"raw,omitempty"`
	Params   map[string]string `json:"-"` // dingtalk cardParamMap / wecom card_type
}

func (m *message) apply(v view) {
	m.Title, m.Tone, m.Text, m.Footer, m.Link = v.Title, v.Tone, v.Text, v.Footer, v.Link
	m.Fields, m.Buttons = v.Fields, v.Buttons
	for _, w := range append(v.Warn, mentionWarnings(v)...) {
		m.warn(w)
	}
}

func (m *message) warn(w string) {
	for _, x := range m.Warnings {
		if x == w {
			return
		}
	}
	m.Warnings = append(m.Warnings, w)
}

// mentionWarnings flags user-visible text that a platform could parse as an @all style mention.
func mentionWarnings(v view) []string {
	all := []string{v.Title, v.Text, v.Footer}
	for _, f := range v.Fields {
		all = append(all, f.Name, f.Value)
	}
	for _, b := range v.Buttons {
		all = append(all, b.Text)
	}
	var out []string
	for _, s := range all {
		for _, k := range []string{"@all", "@所有人", "@here", "@everyone"} {
			if strings.Contains(strings.ToLower(s), k) {
				out = append(out, "raw mention marker "+k+" in bot output")
			}
		}
	}
	return out
}

type respCode struct {
	ID   string
	Used bool
}

// sentEvent is an inbound event we pushed to Picus, kept so it can be replayed byte for byte.
type sentEvent struct {
	ID       string
	Platform string
	Via      string
	Req      *httpReq
	Frames   [][]byte
	FrameID  string
}

type store struct {
	mu     sync.Mutex
	seq    int64
	msgs   []*message
	idx    map[string]*message
	codes  map[string]*respCode
	events map[string]*sentEvent
	stats  map[string]map[string]int64
	chats  map[string]bool
	names  map[string]string // platform|user -> latest name sent with a /sim message request
}

func newStore() *store {
	return &store{
		idx:    map[string]*message{},
		codes:  map[string]*respCode{},
		events: map[string]*sentEvent{},
		stats:  map[string]map[string]int64{},
		chats:  map[string]bool{},
		names:  map[string]string{},
	}
}

// rememberName keeps the latest name a simulated user was sent with.
func (st *store) rememberName(platform, user, name string) {
	if name == "" {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	st.names[platform+"|"+user] = name
}

// nameOf returns the remembered name of a user, if any.
func (st *store) nameOf(platform, user string) (string, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	n, ok := st.names[platform+"|"+user]
	return n, ok
}

func (st *store) add(m *message) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.seq++
	now := time.Now()
	m.Seq, m.Created, m.Updated = st.seq, now, now
	if m.Ref == "" {
		m.Ref = m.ID
	}
	st.msgs = append(st.msgs, m)
	st.idx[m.Platform+"|"+m.ID] = m
	st.idx[m.Platform+"|"+m.Ref] = m
}

// modify runs fn on the live message under the lock and bumps its sequence number.
func (st *store) modify(platform, key string, fn func(*message)) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	m := st.idx[platform+"|"+key]
	if m == nil {
		return false
	}
	fn(m)
	st.seq++
	m.Seq = st.seq
	m.Updated = time.Now()
	return true
}

func (st *store) get(platform, key string) (message, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	m := st.idx[platform+"|"+key]
	if m == nil {
		return message{}, false
	}
	return copyMsg(m), true
}

func (st *store) has(platform, key string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.idx[platform+"|"+key] != nil
}

func copyMsg(m *message) message {
	c := *m
	c.Fields = append([]field(nil), m.Fields...)
	c.Buttons = append([]button(nil), m.Buttons...)
	c.Toasts = append([]string(nil), m.Toasts...)
	c.Warnings = append([]string(nil), m.Warnings...)
	return c
}

func (st *store) snapshot(platform string, since int64) []message {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := []message{}
	for _, m := range st.msgs {
		if (platform == "" || m.Platform == platform) && m.Seq > since {
			out = append(out, copyMsg(m))
		}
	}
	return out
}

func (st *store) curSeq() int64 {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.seq
}

func (st *store) clear() {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.msgs = nil
	st.idx = map[string]*message{}
	st.codes = map[string]*respCode{}
	st.seq++
}

func (st *store) stat(platform, key string, d int64) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.stats[platform] == nil {
		st.stats[platform] = map[string]int64{}
	}
	st.stats[platform][key] += d
}

func (st *store) statsOf(platform string) map[string]int64 {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := map[string]int64{}
	for k, v := range st.stats[platform] {
		out[k] = v
	}
	return out
}

// firstChat reports whether this group chat has not been announced to Picus yet.
func (st *store) firstChat(platform, chat string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	k := platform + "|" + chat
	if st.chats[k] {
		return false
	}
	st.chats[k] = true
	return true
}

func (st *store) putEvent(e *sentEvent) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.events[e.Platform+"|"+e.ID] = e
}

func (st *store) event(platform, id string) *sentEvent {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.events[platform+"|"+id]
}

func (st *store) addCode(code, id string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.codes[code] = &respCode{ID: id}
}

// useCode consumes a WeCom response_code: 0 ok, 1 unknown, 2 already used.
func (st *store) useCode(code string) (string, int) {
	st.mu.Lock()
	defer st.mu.Unlock()
	c := st.codes[code]
	if c == nil {
		return "", 1
	}
	if c.Used {
		return c.ID, 2
	}
	c.Used = true
	return c.ID, 0
}

// waiters pairs outbound frames with the response frames that carry the same message id.
type waiters struct {
	mu sync.Mutex
	m  map[string]chan []byte
}

func (w *waiters) add(id string) chan []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.m == nil {
		w.m = map[string]chan []byte{}
	}
	ch := make(chan []byte, 1)
	w.m[id] = ch
	return ch
}

func (w *waiters) done(id string, b []byte) {
	w.mu.Lock()
	ch := w.m[id]
	w.mu.Unlock()
	if ch != nil {
		select {
		case ch <- b:
		default:
		}
	}
}

func (w *waiters) drop(id string) {
	w.mu.Lock()
	delete(w.m, id)
	w.mu.Unlock()
}

// tokens tracks access tokens we issued, per platform.
type tokens struct {
	mu sync.Mutex
	m  map[string]time.Time
}

func (t *tokens) issue(platform string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.m == nil {
		t.m = map[string]time.Time{}
	}
	tok := rid(platform+"_tok_", 12)
	t.m[platform+"|"+tok] = time.Now().Add(2 * time.Hour)
	return tok
}

func (t *tokens) valid(platform, tok string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	exp, ok := t.m[platform+"|"+tok]
	return ok && time.Now().Before(exp)
}

func (t *tokens) expireAll(platform string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	for k := range t.m {
		if strings.HasPrefix(k, platform+"|") {
			delete(t.m, k)
			n++
		}
	}
	return n
}

// splitFields reads markdown-ish text: "label：value" lines become fields, everything else stays text.
// Platform markup (bold markers, numeric entities) is stripped so what is shown is what a person would read.
func splitFields(content string) ([]field, string) {
	var fields []field
	var rest []string
	for _, line := range strings.Split(content, "\n") {
		l := strings.TrimSpace(line)
		if l == "" {
			continue
		}
		l = strings.TrimPrefix(strings.TrimPrefix(l, "- "), "> ")
		plain := html.UnescapeString(strings.ReplaceAll(l, "**", ""))
		i := strings.Index(plain, "：")
		sep := len("：")
		if j := strings.Index(plain, ": "); j >= 0 && (i < 0 || j < i) {
			i, sep = j, 2
		}
		if i > 0 && utf8.RuneCountInString(plain[:i]) <= 24 {
			fields = append(fields, field{Name: strings.TrimSpace(plain[:i]), Value: strings.TrimSpace(plain[i+sep:])})
			continue
		}
		rest = append(rest, plain)
	}
	return fields, strings.Join(rest, "\n")
}

var linkRe = regexp.MustCompile(`\[[^\]]*\]\((https?://[^)\s]+)\)`)

func firstLink(s string) string {
	if m := linkRe.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return ""
}
