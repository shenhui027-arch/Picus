package imbot

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// recorder is a handler that notes what reached it.
type recorder struct {
	messages []inMessage
	actions  []inAction
}

// fresh applies the replay window like the module does; it remembers no event ids.
func (r *recorder) fresh(_ context.Context, _, _ string, at time.Time) bool {
	return time.Since(at).Abs() <= replayWindow
}
func (r *recorder) message(in inMessage)                         { r.messages = append(r.messages, in) }
func (r *recorder) seen(context.Context, string, string, string) {}
func (r *recorder) action(_ context.Context, in inAction) actionResult {
	r.actions = append(r.actions, in)
	return actionResult{}
}

const (
	testCorp   = "wwtest0000000001"
	testToken  = "TestToken"
	testAESKey = "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFA"
)

// wecomRequest builds the callback WeCom would send for the decrypted XML, signed with token.
func wecomRequest(t *testing.T, xml, token string, at time.Time) *http.Request {
	t.Helper()
	key, err := base64.StdEncoding.DecodeString(testAESKey + "=")
	if err != nil {
		t.Fatal(err)
	}
	plain := append([]byte("0123456789abcdef"), 0, 0, 0, 0)
	binary.BigEndian.PutUint32(plain[16:], uint32(len(xml)))
	plain = append(append(plain, xml...), testCorp...)
	pad := 32 - len(plain)%32
	plain = append(plain, bytes.Repeat([]byte{byte(pad)}, pad)...)
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	cipher.NewCBCEncrypter(block, key[:16]).CryptBlocks(plain, plain)
	encrypted := base64.StdEncoding.EncodeToString(plain)

	timestamp, nonce := strconv.FormatInt(at.Unix(), 10), "nonce-1"
	parts := []string{token, timestamp, nonce, encrypted}
	sort.Strings(parts)
	signature := fmt.Sprintf("%x", sha1.Sum([]byte(strings.Join(parts, ""))))
	query := url.Values{"msg_signature": {signature}, "timestamp": {timestamp}, "nonce": {nonce}}
	body := "<xml><ToUserName>" + testCorp + "</ToUserName><AgentID>1000002</AgentID><Encrypt>" + encrypted + "</Encrypt></xml>"
	return httptest.NewRequest(http.MethodPost, "/api/v1/imbot/callback/wecom?"+query.Encode(), strings.NewReader(body))
}

func TestWeComCallbackTakesTheSenderFromTheSignedBody(t *testing.T) {
	conn := newConnector(config{Platform: WeCom, Mode: modeCallback, AppID: testCorp,
		settings:    settings{AgentID: "1000002"},
		credentials: credentials{AppSecret: "s", VerifyToken: testToken, EncryptKey: testAESKey}}, http.DefaultClient)
	text := "<xml><ToUserName>" + testCorp + "</ToUserName><FromUserName>zhangsan</FromUserName><CreateTime>1</CreateTime>" +
		"<MsgType>text</MsgType><Content>hello</Content><MsgId>1</MsgId><AgentID>1000002</AgentID></xml>"

	h := &recorder{}
	w := httptest.NewRecorder()
	conn.callback(w, wecomRequest(t, text, testToken, time.Now()), h)
	if w.Code != http.StatusOK || len(h.messages) != 1 || h.messages[0].UserID != "zhangsan" || h.messages[0].Text != "hello" {
		t.Fatalf("a signed callback: status %d, messages %+v", w.Code, h.messages)
	}

	// Signed with another token: refused, and nothing reaches the handler.
	h = &recorder{}
	w = httptest.NewRecorder()
	conn.callback(w, wecomRequest(t, text, "AnotherToken", time.Now()), h)
	if w.Code != http.StatusUnauthorized || len(h.messages) != 0 {
		t.Fatalf("a forged callback: status %d, messages %+v", w.Code, h.messages)
	}

	// Correctly signed but old: acknowledged, and dropped.
	h = &recorder{}
	w = httptest.NewRecorder()
	conn.callback(w, wecomRequest(t, text, testToken, time.Now().Add(-2*replayWindow)), h)
	if len(h.messages) != 0 {
		t.Fatalf("a stale callback reached the handler: %+v", h.messages)
	}
}

func TestPlainKeepsMentionsFromBeingParsed(t *testing.T) {
	for _, in := range []string{"@all", "请 @所有人 处理", "a@b.com"} {
		out := plain(in)
		if strings.Contains(out, "@all") || strings.Contains(out, "@所有人") || strings.Contains(out, "@b") {
			t.Errorf("plain(%q) = %q still has a mention", in, out)
		}
	}
	if got := plain("a\x00b\x1bc\nd"); got != "abc\nd" {
		t.Errorf("control characters: %q", got)
	}
}

func TestFeishuCallbackRefusesABadSignature(t *testing.T) {
	conn := newConnector(config{Platform: Feishu, Mode: modeCallback, AppID: "cli_test",
		credentials: credentials{AppSecret: "s", VerifyToken: "v", EncryptKey: "encrypt-key"}}, http.DefaultClient)
	h := &recorder{}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/imbot/callback/feishu", strings.NewReader(`{"encrypt":"AAAA"}`))
	r.Header.Set("X-Lark-Request-Timestamp", strconv.FormatInt(time.Now().Unix(), 10))
	r.Header.Set("X-Lark-Request-Nonce", "n")
	r.Header.Set("X-Lark-Signature", strings.Repeat("0", 64))
	w := httptest.NewRecorder()
	conn.callback(w, r, h)
	if w.Code != http.StatusUnauthorized || len(h.messages)+len(h.actions) != 0 {
		t.Fatalf("status %d, messages %+v, actions %+v", w.Code, h.messages, h.actions)
	}
}

// DingTalk's HTTP callback signs only the timestamp, so it is not served at all.
func TestDingTalkHasNoHTTPCallback(t *testing.T) {
	conn := newConnector(config{Platform: DingTalk, Mode: modeStream, AppID: "ding", credentials: credentials{AppSecret: "s"}}, http.DefaultClient)
	h := &recorder{}
	body := `{"msgtype":"text","msgId":"m1","senderStaffId":"boss","conversationType":"1","text":{"content":"hi"}}`
	r := httptest.NewRequest(http.MethodPost, "/api/v1/imbot/callback/dingtalk", strings.NewReader(body))
	r.Header.Set("timestamp", strconv.FormatInt(time.Now().UnixMilli(), 10))
	r.Header.Set("sign", "anything")
	w := httptest.NewRecorder()
	conn.callback(w, r, h)
	if w.Code != http.StatusUnauthorized || len(h.messages) != 0 {
		t.Fatalf("status %d, messages %+v", w.Code, h.messages)
	}
}
