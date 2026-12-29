package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"picus/internal/incidents"
)

// call is one request a fake receiver got.
type call struct {
	Path   string
	Query  url.Values
	Header http.Header
	Body   []byte
}

// receiver is a fake chat service. respond decides the answer to the n-th call (counting from 1).
type receiver struct {
	*httptest.Server
	mu      sync.Mutex
	calls   []call
	respond func(n int) (status int, body string)
}

func newReceiver(t *testing.T, respond func(n int) (int, string)) *receiver {
	t.Helper()
	r := &receiver{respond: respond}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.calls = append(r.calls, call{Path: req.URL.Path, Query: req.URL.Query(), Header: req.Header.Clone(), Body: body})
		n := len(r.calls)
		respond := r.respond
		r.mu.Unlock()
		status, answer := respond(n)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) setRespond(respond func(n int) (int, string)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.respond = respond
}

func (r *receiver) received() []call {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]call(nil), r.calls...)
}

func always(status int, body string) func(int) (int, string) {
	return func(int) (int, string) { return status, body }
}

const (
	okDingTalk = `{"errcode":0,"errmsg":"ok"}`
	okFeishu   = `{"code":0,"msg":"success","data":{}}`
)

var sampleMessage = Message{Event: "created", Title: "【P1 告警】磁盘将满", Text: "**级别**：P1", Color: "red", Link: "https://picus.example.com/incidents/7",
	Incident: &incidentPayload{ID: 7, Title: "磁盘将满", Severity: "P1", Status: "firing", Service: "db", GroupKey: "alertname=Disk", AlertCount: 2, StartedAt: time.Date(2026, 11, 12, 1, 0, 0, 0, time.UTC)}}

func sendTo(t *testing.T, r *receiver, kind string, c credentials) error {
	t.Helper()
	return send(context.Background(), r.Client(), kind, c, sampleMessage, &sendClaim{key: "test-key"})
}

func TestWebhookAcknowledgementNeedsOnlyStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Length", "1024")
		if r.URL.Path == "/reject" {
			w.WriteHeader(http.StatusBadRequest)
		} else {
			w.WriteHeader(http.StatusAccepted)
		}
		_, _ = io.WriteString(w, "{")
	}))
	defer server.Close()
	for _, tc := range []struct {
		kind, path      string
		status          int
		failed, unknown bool
	}{
		{kindWebhook, "/", http.StatusAccepted, false, false},
		{kindDingTalk, "/", http.StatusAccepted, true, true},
		{kindWebhook, "/reject", http.StatusBadRequest, true, false},
		{kindDingTalk, "/reject", http.StatusBadRequest, true, false},
	} {
		claim := sendClaim{key: "test-key"}
		err := send(t.Context(), server.Client(), tc.kind, credentials{URL: server.URL + tc.path}, sampleMessage, &claim)
		if (err != nil) != tc.failed || claim.httpStatus != tc.status || IsUnconfirmed(err) != tc.unknown {
			t.Fatalf("%s %s: status %d, error %v, unknown %v", tc.kind, tc.path, claim.httpStatus, err, IsUnconfirmed(err))
		}
	}
}

func decodeBody(t *testing.T, c call) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(c.Body, &body); err != nil {
		t.Fatalf("body is not JSON: %v: %s", err, c.Body)
	}
	return body
}

func hmacBase64(key, message string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(message))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func TestDingTalkRequestIsSignedWithTheSecret(t *testing.T) {
	r := newReceiver(t, always(200, okDingTalk))
	if err := sendTo(t, r, kindDingTalk, credentials{URL: r.URL + "/robot/send?access_token=tok", Secret: "SEC-dingtalk"}); err != nil {
		t.Fatal(err)
	}
	got := r.received()[0]
	if got.Path != "/robot/send" || got.Query.Get("access_token") != "tok" {
		t.Fatalf("address changed: %s %v", got.Path, got.Query)
	}
	timestamp := got.Query.Get("timestamp")
	millis, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || time.Since(time.UnixMilli(millis)) > 10*time.Second {
		t.Fatalf("timestamp %q is not a current millisecond time", timestamp)
	}
	if want := hmacBase64("SEC-dingtalk", timestamp+"\nSEC-dingtalk"); got.Query.Get("sign") != want {
		t.Fatalf("sign = %q, want %q", got.Query.Get("sign"), want)
	}
	body := decodeBody(t, got)
	markdown := body["markdown"].(map[string]any)
	if body["msgtype"] != "markdown" || markdown["title"] != sampleMessage.Title || markdown["text"] != "### "+sampleMessage.Title+"\n\n"+sampleMessage.Text {
		t.Fatalf("body = %s", got.Body)
	}
}

func TestDingTalkWithoutSecretIsNotSigned(t *testing.T) {
	r := newReceiver(t, always(200, okDingTalk))
	if err := sendTo(t, r, kindDingTalk, credentials{URL: r.URL + "/robot/send?access_token=tok"}); err != nil {
		t.Fatal(err)
	}
	if query := r.received()[0].Query; query.Has("sign") || query.Has("timestamp") {
		t.Fatalf("unsigned request carries %v", query)
	}
}

func TestFeishuRequestIsSignedInTheBody(t *testing.T) {
	r := newReceiver(t, always(200, okFeishu))
	if err := sendTo(t, r, kindFeishu, credentials{URL: r.URL + "/open-apis/bot/v2/hook/abc", Secret: "SEC-feishu"}); err != nil {
		t.Fatal(err)
	}
	body := decodeBody(t, r.received()[0])
	timestamp, _ := body["timestamp"].(string)
	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || time.Since(time.Unix(seconds, 0)) > 10*time.Second {
		t.Fatalf("timestamp %v is not a current second time", body["timestamp"])
	}
	// Feishu keys the HMAC with "timestamp\nsecret" and signs an empty message.
	if want := hmacBase64(timestamp+"\nSEC-feishu", ""); body["sign"] != want {
		t.Fatalf("sign = %v, want %q", body["sign"], want)
	}
	card := body["card"].(map[string]any)
	header := card["header"].(map[string]any)
	element := card["elements"].([]any)[0].(map[string]any)
	if body["msg_type"] != "interactive" || header["template"] != "red" ||
		header["title"].(map[string]any)["content"] != sampleMessage.Title ||
		element["tag"] != "div" || element["text"].(map[string]any)["tag"] != "lark_md" {
		t.Fatalf("body = %s", r.received()[0].Body)
	}
}

func TestFeishuWithoutSecretIsNotSigned(t *testing.T) {
	r := newReceiver(t, always(200, okFeishu))
	if err := sendTo(t, r, kindFeishu, credentials{URL: r.URL + "/hook"}); err != nil {
		t.Fatal(err)
	}
	if body := decodeBody(t, r.received()[0]); body["sign"] != nil || body["timestamp"] != nil {
		t.Fatalf("unsigned request carries %s", r.received()[0].Body)
	}
}

func TestWeComRequest(t *testing.T) {
	r := newReceiver(t, always(200, okDingTalk))
	if err := sendTo(t, r, kindWeCom, credentials{URL: r.URL + "/cgi-bin/webhook/send?key=k"}); err != nil {
		t.Fatal(err)
	}
	got := r.received()[0]
	body := decodeBody(t, got)
	if got.Query.Get("key") != "k" || body["msgtype"] != "markdown" || body["markdown"].(map[string]any)["content"] != "### "+sampleMessage.Title+"\n\n"+sampleMessage.Text {
		t.Fatalf("request = %v %s", got.Query, got.Body)
	}
}

func TestWebhookRequest(t *testing.T) {
	r := newReceiver(t, always(204, ""))
	if err := sendTo(t, r, kindWebhook, credentials{URL: r.URL + "/hook", Secret: "SEC-webhook"}); err != nil {
		t.Fatal(err)
	}
	got := r.received()[0]
	if got.Header.Get("Authorization") != "Bearer SEC-webhook" || got.Header.Get("Content-Type") != "application/json" || got.Header.Get("Idempotency-Key") != "test-key" {
		t.Fatalf("headers = %v", got.Header)
	}
	body := decodeBody(t, got)
	incident := body["incident"].(map[string]any)
	if body["event"] != "created" || body["url"] != sampleMessage.Link ||
		incident["id"] != float64(7) || incident["severity"] != "P1" || !strings.HasPrefix(incident["group_key"].(string), "sha256:") ||
		incident["alert_count"] != float64(2) || incident["resolved_at"] != nil {
		t.Fatalf("body = %s", got.Body)
	}

	if err := sendTo(t, r, kindWebhook, credentials{URL: r.URL}); err != nil {
		t.Fatal(err)
	}
	if r.received()[1].Header.Get("Authorization") != "" {
		t.Fatal("request without a secret carries an Authorization header")
	}
}

func TestReceiverAnswersAreJudgedPerKind(t *testing.T) {
	cases := []struct {
		name   string
		kind   string
		status int
		body   string
		fail   string // text the error must contain; empty means success
	}{
		{"dingtalk ok", kindDingTalk, 200, okDingTalk, ""},
		{"dingtalk http 500", kindDingTalk, 500, okDingTalk, "HTTP 500"},
		{"dingtalk errcode", kindDingTalk, 200, `{"errcode":310000,"errmsg":"sign not match"}`, "sign not match"},
		{"dingtalk not json", kindDingTalk, 200, `<html>`, "JSON"},
		{"dingtalk no errcode", kindDingTalk, 200, `{}`, "errcode"},
		{"wecom ok", kindWeCom, 200, okDingTalk, ""},
		{"wecom errcode", kindWeCom, 200, `{"errcode":93000,"errmsg":"invalid webhook url"}`, "93000"},
		{"feishu ok", kindFeishu, 200, okFeishu, ""},
		{"feishu http 500", kindFeishu, 500, okFeishu, "HTTP 500"},
		{"feishu code", kindFeishu, 200, `{"code":19021,"msg":"sign match fail"}`, "19021"},
		{"feishu errcode field is not its code", kindFeishu, 200, `{"errcode":0}`, "code"},
		{"webhook 2xx", kindWebhook, 202, "accepted", ""},
		{"webhook http 500", kindWebhook, 500, "", "HTTP 500"},
		{"webhook http 404", kindWebhook, 404, "", "HTTP 404"},
	}
	for _, tc := range cases {
		r := newReceiver(t, always(tc.status, tc.body))
		err := sendTo(t, r, tc.kind, credentials{URL: r.URL})
		switch {
		case tc.fail == "" && err != nil:
			t.Errorf("%s: unexpected error %v", tc.name, err)
		case tc.fail != "" && (err == nil || !strings.Contains(err.Error(), tc.fail)):
			t.Errorf("%s: error %v, want it to mention %q", tc.name, err, tc.fail)
		}
	}
}

func TestSendErrorsNeverContainTheAddress(t *testing.T) {
	gone := newReceiver(t, always(200, okDingTalk))
	address := gone.URL + "/robot/send?access_token=SUPER-SECRET-TOKEN"
	gone.Close() // nothing listens here any more

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for name, ctx := range map[string]context.Context{"refused": context.Background(), "cancelled": cancelled} {
		err := send(ctx, http.DefaultClient, kindDingTalk, credentials{URL: address, Secret: "SUPER-SECRET-SEC"}, sampleMessage, &sendClaim{})
		if err == nil {
			t.Fatalf("%s: send to a dead address succeeded", name)
		}
		if IsUnconfirmed(err) {
			t.Errorf("%s: the request never left the client: %v", name, err)
		}
		for _, leak := range []string{"SUPER-SECRET", "robot/send", "access_token"} {
			if strings.Contains(err.Error(), leak) {
				t.Errorf("%s: error %q contains %q", name, err, leak)
			}
		}
	}
}

func TestTargetHintKeepsTokensOut(t *testing.T) {
	cases := map[string]string{
		"https://oapi.dingtalk.com/robot/send?access_token=abc":    "https://oapi.dingtalk.com/robot/…",
		"https://open.feishu.cn/open-apis/bot/v2/hook/abc-def":     "https://open.feishu.cn/open-apis/…",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc": "https://qyapi.weixin.qq.com/cgi-bin/…",
		"https://hooks.example.com/T0KEN":                          "https://hooks.example.com/…",
		"http://10.0.0.5:9000/?token=abc":                          "http://10.0.0.5:9000/…",
		"https://hooks.example.com":                                "https://hooks.example.com",
		"https://hooks.example.com/":                               "https://hooks.example.com",
	}
	for address, want := range cases {
		if got := targetHint(address); got != want {
			t.Errorf("targetHint(%q) = %q, want %q", address, got, want)
		}
	}
}

func TestBuildMessage(t *testing.T) {
	shanghai, _ := time.LoadLocation("Asia/Shanghai")
	started := time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)
	resolved := started.Add(2*time.Hour + 5*time.Minute)
	incident := incidents.Incident{ID: 7, Title: "磁盘将满", Severity: "P2", Status: incidents.StatusFiring, Service: "db",
		Description: "剩余 5%", AlertCount: 3, StartedAt: started}

	cycle := &incidents.AlertCycle{ID: 11, Status: "firing", TriggerCount: 1, OpenedAt: started, LastTriggeredAt: started}
	incident.RelatedFault = &incidents.RelatedFault{GroupID: 2, Title: "数据库故障", ReportID: 9, ReportIncidentID: 5}

	created := buildMessage(incidents.Change{Kind: incidents.ChangeCycleOpened, Incident: incident, Cycle: cycle}, shanghai, "https://picus.example.com")
	if created.Event != "created" || created.Title != "【P2 告警】磁盘将满" || created.Color != "orange" ||
		created.Link != "https://picus.example.com/incidents/7" || created.Incident.Activity != cycle {
		t.Fatalf("created = %+v", created)
	}
	want := strings.Join([]string{
		"**级别**：P2", "**状态**：告警中", "**服务**：db", "**开始时间**：2026-11-12 08:00:00", "已触发 1 次", "**描述**：剩余 5%",
		"所属故障：数据库故障，[查看分析](https://picus.example.com/incidents/5?report=9#investigation)", "[查看事件](https://picus.example.com/incidents/7)",
	}, "\n\n")
	if created.Text != want || created.Incident.RunbookURL != "" {
		t.Fatalf("created without runbook = %+v", created)
	}
	incident.RunbookURL = "https://docs.example.com/disk?step=free space(1)"
	linked := buildMessage(incidents.Change{Kind: incidents.ChangeCycleOpened, Incident: incident, Cycle: cycle}, shanghai, "https://picus.example.com")
	wantLinked := strings.Replace(want, "\n\n所属故障", "\n\n[Runbook](https://docs.example.com/disk?step=free%20space%281%29)\n\n所属故障", 1)
	if linked.Text != wantLinked || linked.Incident.RunbookURL != incident.RunbookURL {
		t.Fatalf("created with runbook = %+v", linked)
	}
	incident.RunbookURL = "javascript:alert(1)"
	unsafe := buildMessage(incidents.Change{Kind: incidents.ChangeCycleOpened, Incident: incident, Cycle: cycle}, shanghai, "https://picus.example.com")
	if unsafe.Text != want || unsafe.Incident.RunbookURL != "" {
		t.Fatalf("created with invalid runbook = %+v", unsafe)
	}

	incident.Status, incident.ResolvedAt = incidents.StatusResolved, &resolved
	settledCycle := *cycle
	settledCycle.Status, settledCycle.TriggerCount, settledCycle.ResolvedAt = "resolved", 4, &resolved
	done := buildMessage(incidents.Change{Kind: incidents.ChangeCycleSettled, Incident: incident, Cycle: &settledCycle}, shanghai, "")
	if done.Event != "resolved" || done.Title != "已修复：磁盘将满" || done.Color != "green" || done.Link != "" ||
		!strings.Contains(done.Text, "首次触发时间：2026-11-12 08:00:00") || !strings.Contains(done.Text, "共触发 4 次") ||
		strings.Contains(done.Text, "查看事件") || done.Incident.RunbookURL != "" {
		t.Fatalf("settled = %+v", done)
	}

	settledCycle.ManualResolveWhileFiring = true
	done = buildMessage(incidents.Change{Kind: incidents.ChangeCycleSettled, Incident: incident, Cycle: &settledCycle}, shanghai, "")
	if !strings.Contains(done.Text, "人工标记恢复，告警仍在触发") {
		t.Fatalf("manual resolve warning missing from webhook notification: %+v", done)
	}
	for lang, warning := range map[string]string{
		"zh-CN": "人工标记恢复，告警仍在触发",
		"zh-TW": "人工標記恢復，告警仍在觸發",
		"en":    "Manually marked resolved while alerts were still firing.",
	} {
		_, emailText, emailHTML := renderEmail(done, lang, shanghai)
		if !strings.Contains(emailText, warning) || !strings.Contains(emailHTML, warning) {
			t.Fatalf("%s: manual resolve warning missing from notification or email: %+v", lang, done)
		}
	}
}
