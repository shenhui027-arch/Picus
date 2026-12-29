package imbot

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"picus/internal/httpapi"
)

const connBodyLimit = 1 << 20

// cappedTransport fails a response body that runs past limit, for a caller that reads to the
// end without a limit of its own. tripped records that it happened.
type cappedTransport struct {
	next    http.RoundTripper
	limit   int64
	tripped *atomic.Bool
}

func (t *cappedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	next := t.next
	if next == nil {
		next = http.DefaultTransport
	}
	resp, err := next.RoundTrip(req)
	if err != nil {
		return resp, err
	}
	resp.Body = &cappedBody{ReadCloser: resp.Body, remaining: t.limit, tripped: t.tripped}
	return resp, nil
}

type cappedBody struct {
	io.ReadCloser
	remaining int64
	tripped   *atomic.Bool
}

func (b *cappedBody) Read(p []byte) (int, error) {
	if int64(len(p)) > b.remaining+1 {
		p = p[:b.remaining+1]
	}
	n, err := b.ReadCloser.Read(p)
	if int64(n) > b.remaining {
		n = int(b.remaining)
		b.remaining = 0
		b.tripped.Store(true)
		return n, failure(reasonProtocol, "")
	}
	b.remaining -= int64(n)
	return n, err
}

var connURLs = regexp.MustCompile(`(?i)(?:https?|wss?)://[^\s<>"']+`)

func connRefuse(w http.ResponseWriter) {
	httpapi.WriteErrorCode(w, http.StatusUnauthorized, "imbot.callback_refused", "回调被拒绝")
}

// sendStageError distinguishes a failure before the message request from a
// later failure after a previous part was accepted. Preserve the platform code.
type sendStageError struct {
	error
	partial bool
}

func (e sendStageError) Unwrap() error { return e.error }

// tokenCache holds one access token until shortly before it expires.
type tokenCache struct {
	mu      sync.Mutex
	token   string
	expires time.Time
}

// get returns the cached token, or calls fetch (which returns the token and its lifetime).
func (c *tokenCache) get(ctx context.Context, fetch func(context.Context) (string, time.Duration, error)) (string, error) {
	if !connLock(ctx, &c.mu) {
		return "", sendStageError{error: failure(reasonUnreachable, "")}
	}
	defer c.mu.Unlock()
	if c.token != "" && time.Now().Before(c.expires.Add(-5*time.Minute)) {
		return c.token, nil
	}
	token, lifetime, err := fetch(ctx)
	if err != nil {
		return "", sendStageError{error: err}
	}
	if token == "" || lifetime <= 0 {
		return "", sendStageError{error: failure(reasonProtocol, "")}
	}
	c.token, c.expires = token, time.Now().Add(lifetime)
	return token, nil
}

// drop forgets token if it is still the cached one, so the next get fetches a new one.
func (c *tokenCache) drop(token string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == token {
		c.token, c.expires = "", time.Time{}
	}
}

func aesCBCDecrypt(key, iv, data []byte) ([]byte, error) {
	return connCBCDecrypt(key, iv, data, aes.BlockSize)
}

func connCBCPlain(key, iv, data []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil || len(iv) != aes.BlockSize || len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, errors.New("invalid encrypted payload")
	}
	plain := make([]byte, len(data))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, data)
	return plain, nil
}

func connCBCDecrypt(key, iv, data []byte, paddingBlock int) ([]byte, error) {
	plain, err := connCBCPlain(key, iv, data)
	if err != nil {
		return nil, err
	}
	if paddingBlock <= 0 || len(plain)%paddingBlock != 0 {
		return nil, errors.New("invalid encrypted payload")
	}
	n := int(plain[len(plain)-1])
	if n == 0 || n > paddingBlock || n > len(plain) {
		return nil, errors.New("invalid encrypted payload")
	}
	valid := 1
	for _, b := range plain[len(plain)-n:] {
		valid &= subtle.ConstantTimeByteEq(b, byte(n))
	}
	if valid != 1 {
		return nil, errors.New("invalid encrypted payload")
	}
	return plain[:len(plain)-n], nil
}

func connEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func connEqualHex(signature string, expected []byte) bool {
	decoded, err := hex.DecodeString(signature)
	return err == nil && subtle.ConstantTimeCompare(decoded, expected) == 1
}

func connCut(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	if limit < 1 {
		return ""
	}
	return string(runes[:limit-1]) + "…"
}

func connFailure(cfg config, reason, code, message string, secrets ...string) error {
	detail := strings.TrimSpace(code + " " + message)
	detail = connURLs.ReplaceAllString(strings.ReplaceAll(detail, `\/`, "/"), "")
	secrets = append(secrets, cfg.AppSecret, cfg.VerifyToken, cfg.EncryptKey)
	for _, secret := range append([]string(nil), secrets...) {
		if u, err := url.Parse(secret); err == nil && u.Host != "" {
			for _, values := range u.Query() {
				secrets = append(secrets, values...)
			}
		}
	}
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		encoded, _ := json.Marshal(secret)
		for _, value := range []string{secret, url.QueryEscape(secret), url.PathEscape(secret), string(encoded[1 : len(encoded)-1])} {
			detail = strings.ReplaceAll(detail, value, "[redacted]")
		}
	}
	detail = connURLs.ReplaceAllString(detail, "")
	detail = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, detail)
	return failure(reason, connCut(strings.TrimSpace(detail), 200))
}

func connLock(ctx context.Context, mu *sync.Mutex) bool {
	if ctx.Err() != nil {
		return false
	}
	if mu.TryLock() {
		return true
	}
	// A refresh in another goroutine must not outlive a callback's response deadline.
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
			if mu.TryLock() {
				return true
			}
		}
	}
}

func connURL(base, fallback, path string, query url.Values) (string, error) {
	if base == "" {
		base = fallback
	}
	u, err := url.Parse(strings.TrimRight(base, "/") + path)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return "", failure(reasonIncomplete, "")
	}
	if len(query) != 0 {
		u.RawQuery = query.Encode()
	}
	return u.String(), nil
}

func connClient(client *http.Client) *http.Client {
	c := http.Client{}
	if client != nil {
		c = *client
	}
	// A redirect must never carry application credentials to another address.
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

func connRead(reader io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(reader, connBodyLimit+1))
	if err != nil {
		return nil, failure(reasonUnreachable, "")
	}
	if len(body) > connBodyLimit {
		return nil, failure(reasonProtocol, "")
	}
	return body, nil
}

func connCall(ctx context.Context, client *http.Client, method, address string, headers http.Header, payload any) ([]byte, int, error) {
	var body []byte
	var err error
	if payload != nil {
		body, err = json.Marshal(payload)
		if err != nil {
			return nil, 0, sendStageError{error: failure(reasonProtocol, "")}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var started atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteHeaders: func() { started.Store(true) }})
	req, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(body))
	if err != nil {
		return nil, 0, sendStageError{error: failure(reasonProtocol, "")}
	}
	req.Header = headers.Clone()
	if req.Header == nil {
		req.Header = make(http.Header)
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	resp, err := connClient(client).Do(req)
	if err != nil {
		if !started.Load() {
			return nil, 0, sendStageError{error: failure(reasonUnreachable, "")}
		}
		return nil, 0, failure(reasonUnreachable, "")
	}
	defer resp.Body.Close()
	data, readErr := connRead(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return data, resp.StatusCode, failure(reasonRejected, fmt.Sprintf("HTTP %d", resp.StatusCode))
	}
	if readErr != nil {
		return nil, resp.StatusCode, readErr
	}
	if !json.Valid(data) || len(bytes.TrimSpace(data)) == 0 || bytes.TrimSpace(data)[0] != '{' {
		return nil, resp.StatusCode, failure(reasonProtocol, "")
	}
	return data, resp.StatusCode, nil
}

func connTime(value string) (time.Time, bool) {
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n <= 0 {
		return time.Time{}, false
	}
	switch {
	case n >= 1e17:
		return time.Unix(0, n), true
	case n >= 1e14:
		return time.UnixMicro(n), true
	case n >= 1e11:
		return time.UnixMilli(n), true
	default:
		return time.Unix(n, 0), true
	}
}

func connJSONTime(value json.RawMessage) (time.Time, bool) {
	return connTime(connCode(value))
}

func connInWindow(at time.Time) bool {
	now := time.Now()
	return !at.Before(now.Add(-replayWindow)) && !at.After(now.Add(replayWindow))
}

func connCode(value json.RawMessage) string {
	var s string
	if json.Unmarshal(value, &s) == nil {
		return s
	}
	var n json.Number
	if json.Unmarshal(value, &n) == nil {
		return string(n)
	}
	return ""
}

func connUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", failure(reasonProtocol, "")
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

// connMarkdown makes text inert in DingTalk and WeCom markdown. Neither documents backslash
// escapes, so the two constructs that matter are broken apart instead: angle brackets (WeCom reads
// <@userid> as a mention and <font> as markup) become full-width, and "](" loses its link meaning.
func connMarkdown(s string) string {
	return strings.NewReplacer("<", "＜", ">", "＞", "](", "] (").Replace(s)
}

func connCardContent(c card) string {
	var lines []string
	for _, f := range c.Fields {
		lines = append(lines, "**"+connMarkdown(f.Label)+"**："+connMarkdown(f.Value))
	}
	if c.Text != "" {
		lines = append(lines, connMarkdown(c.Text))
	}
	if link := connMarkdownLink(c.RunbookLabel, c.RunbookLink); link != "" {
		lines = append(lines, link)
	}
	if c.RelatedFault != "" {
		line := connMarkdown(c.RelatedFault)
		if link := connMarkdownLink(c.AnalysisLabel, c.AnalysisLink); link != "" {
			line += "，" + link
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n\n")
}

func connMarkdownLink(label, address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	address = strings.NewReplacer("(", "%28", ")", "%29", "\\", "%5C", "\n", "%0A", "\r", "%0D").Replace(u.String())
	return "[" + connMarkdown(label) + "](" + address + ")"
}
