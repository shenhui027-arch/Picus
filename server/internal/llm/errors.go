package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Error is a failure answered by the provider. It carries the status and the provider's own
// message, never the request, so a key cannot leak through it.
type Error struct {
	Status int
	Detail string // the provider's message, shortened
	// Code is the provider's own name of the error (OpenAI error.code or error.type, Anthropic
	// error.type), "" when it gave none.
	Code string
	// RetryAfter is how long the provider asked to be left alone (Retry-After); 0 when it did not say.
	RetryAfter time.Duration
}

func (e *Error) Error() string {
	if e.Detail == "" {
		return fmt.Sprintf("model provider answered %d", e.Status)
	}
	return fmt.Sprintf("model provider answered %d: %s", e.Status, e.Detail)
}

// errTruncated means the stream ended before the model said it was done.
var errTruncated = errors.New("model stream ended early")

const (
	maxDetail = 300
	maxCode   = 100
)

// apiError turns an SDK error carrying an HTTP status into an *Error; other errors pass through, key masked.
// key is the key of the client that made the request (see providerMessage).
func apiError(status int, raw, key string, header http.Header, err error) error {
	if status == 0 {
		return hideKey(err, key)
	}
	return providerError(status, raw, key, header)
}

// providerError is the *Error of a refusal: its status, message, code and Retry-After.
func providerError(status int, raw, key string, header http.Header) *Error {
	return &Error{Status: status, Detail: providerMessage(raw, key), Code: providerCode(raw, key), RetryAfter: retryAfter(header, time.Now())}
}

// providerCode digs the provider's error name out of {"error":{"code":...,"type":...}}, or out of
// the bare error object (the OpenAI SDK hands over the inner one): the code when there is one
// (OpenAI's insufficient_quota is both), else the type (Anthropic's billing_error).
func providerCode(raw, key string) string {
	type named struct {
		Code json.RawMessage `json:"code"`
		Type string          `json:"type"`
	}
	var body struct {
		named
		Error *named `json:"error"`
	}
	if json.Unmarshal([]byte(raw), &body) != nil {
		return ""
	}
	e := body.named
	if body.Error != nil {
		e = *body.Error
	}
	code := ""
	var text string
	var number json.Number
	switch {
	case json.Unmarshal(e.Code, &text) == nil && text != "":
		code = text
	case json.Unmarshal(e.Code, &number) == nil && number != "":
		code = number.String() // some services number their errors
	default:
		code = e.Type
	}
	code = masked(code, key)
	if utf8.RuneCountInString(code) > maxCode {
		code = string([]rune(code)[:maxCode])
	}
	return code
}

// retryAfter reads Retry-After, in seconds or as an HTTP date; 0 when absent, unreadable or past.
func retryAfter(header http.Header, now time.Time) time.Duration {
	value := strings.TrimSpace(header.Get("Retry-After"))
	if value == "" {
		return 0
	}
	if seconds, err := strconv.ParseFloat(value, 64); err == nil {
		if seconds <= 0 {
			return 0
		}
		return time.Duration(seconds * float64(time.Second))
	}
	if at, err := http.ParseTime(value); err == nil && at.After(now) {
		return at.Sub(now)
	}
	return 0
}

// FailureKind is what a caller can do about a failed call.
type FailureKind string

const (
	// FailureOverflow: the request is longer than the model's context; make it shorter.
	FailureOverflow FailureKind = "context_overflow"
	// FailureRateLimited: the service is throttling; wait (Failure.RetryAfter when it said) and retry.
	FailureRateLimited FailureKind = "rate_limited"
	// FailureRetryable: a passing fault (overload, a server error, a dropped connection, an
	// interrupted or timed-out answer); the same request may succeed.
	FailureRetryable FailureKind = "retryable"
	// FailureFatal: the same request will fail again (a rejected key, exhausted credit, a refused
	// request, an unknown stop reason).
	FailureFatal FailureKind = "fatal"
	// FailureCanceled: the caller's context was cancelled or ran out.
	FailureCanceled FailureKind = "canceled"
)

// Failure is what a failed call means for its caller.
type Failure struct {
	Kind FailureKind
	// RetryAfter is how long the service asked to wait; 0 when it did not say.
	RetryAfter time.Duration
}

// failureRule is one line of failureRules: a refusal of one of statuses (or within from..to) whose
// code or message holds one of words (any when words is nil) is of kind.
type failureRule struct {
	statuses []int
	from, to int
	words    []string
	kind     FailureKind
}

var (
	// overflowWords are how services say a request is longer than the context. Only these count,
	// and only with 400, 413 or 422: another refusal taken for an overflow would have the caller
	// cut the conversation for nothing.
	overflowWords = []string{"context_length_exceeded", "maximum context length", "context window", "prompt is too long",
		"input is too long", "too many tokens", "上下文长度", "上下文窗口"}
	// quotaWords mark a 429 that is exhausted credit rather than throttling: waiting does not help.
	quotaWords = []string{"insufficient_quota", "billing_error", "余额", "balance", "quota", "credit"}
	// failureRules classify a refusal; the first that matches decides, and none means fatal.
	failureRules = []failureRule{
		{statuses: []int{http.StatusUnauthorized, http.StatusForbidden}, kind: FailureFatal},
		{statuses: []int{http.StatusPaymentRequired}, kind: FailureFatal},
		{statuses: []int{http.StatusTooManyRequests}, words: quotaWords, kind: FailureFatal},
		{statuses: []int{http.StatusTooManyRequests}, kind: FailureRateLimited},
		{statuses: []int{http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity}, words: overflowWords, kind: FailureOverflow},
		// 529 is Anthropic's "overloaded".
		{statuses: []int{http.StatusRequestTimeout, http.StatusConflict, 529}, kind: FailureRetryable},
		{from: 500, to: 599, kind: FailureRetryable},
		{from: 400, to: 499, kind: FailureFatal},
	}
	// streamRetryWords are the error types a service sends as an event in the middle of a stream
	// for what would otherwise be a 529 or a 500 (Anthropic's overloaded_error and api_error).
	streamRetryWords = []string{"overloaded_error", "api_error"}
)

func (r failureRule) matches(e *Error) bool {
	status := r.from <= e.Status && e.Status <= r.to
	for _, s := range r.statuses {
		status = status || s == e.Status
	}
	if !status {
		return false
	}
	return r.words == nil || containsAny(e.Code+" "+e.Detail, r.words)
}

func containsAny(text string, words []string) bool {
	text = strings.ToLower(text)
	for _, w := range words {
		if strings.Contains(text, w) {
			return true
		}
	}
	return false
}

// kind is what the refusal means, by failureRules.
func (e *Error) kind() FailureKind {
	for _, r := range failureRules {
		if r.matches(e) {
			return r.kind
		}
	}
	return FailureFatal
}

// overflowed reports whether the refusal says the request is longer than the model's context.
func (e *Error) overflowed() bool { return e.kind() == FailureOverflow }

// Classify says what a failure of Client.Chat means for the caller: retry, wait, shorten, give up,
// or stop because the caller itself gave up.
func Classify(err error) Failure {
	var (
		apiErr *Error
		stop   *stopError
		netErr net.Error
		urlErr *url.Error
	)
	switch {
	case err == nil:
		return Failure{}
	case errors.Is(err, errCallTimeout):
		// The client's own timeout: the caller still waits, and the next try may be quicker.
		return Failure{Kind: FailureRetryable}
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		return Failure{Kind: FailureCanceled}
	case errors.As(err, &apiErr):
		kind := apiErr.kind()
		if kind == FailureRateLimited || kind == FailureRetryable {
			return Failure{Kind: kind, RetryAfter: apiErr.RetryAfter}
		}
		return Failure{Kind: kind}
	case errors.Is(err, errTruncated) || broken(err):
		return Failure{Kind: FailureRetryable}
	case errors.As(err, &stop):
		if stop.retryable {
			return Failure{Kind: FailureRetryable}
		}
		return Failure{Kind: FailureFatal}
	case errors.Is(err, errTooLarge):
		return Failure{Kind: FailureFatal}
	case containsAny(err.Error(), streamRetryWords):
		return Failure{Kind: FailureRetryable}
	case errors.As(err, &netErr) || errors.As(err, &urlErr):
		return Failure{Kind: FailureRetryable}
	}
	return Failure{Kind: FailureFatal}
}

// broken reports a connection that closed in the middle of an answer: the service crashed, or a
// proxy in between cut it. The same request may well go through, unlike most errors without a status.
func broken(err error) bool {
	return errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) || strings.Contains(err.Error(), "unexpected EOF")
}

// minMaskedKey is the shortest key masked wherever it appears in text: a shorter one is no real
// key (a demo or test service), and masking every occurrence of a few letters garbles messages
// ("une***pected EOF").
const minMaskedKey = 8

// masked replaces key in text with ***, unless the key is too short to be one.
func masked(text, key string) string {
	if len(key) < minMaskedKey {
		return text
	}
	return strings.ReplaceAll(text, key, "***")
}

// hideKey masks the key in the text of an error that is not an *Error: an error event in the
// middle of a stream carries the provider's body as it came, and some providers echo the key.
// The error underneath stays reachable for errors.Is and errors.As.
func hideKey(err error, key string) error {
	if len(key) < minMaskedKey {
		return err
	}
	return keyHidden{err, key}
}

type keyHidden struct {
	err error
	key string
}

func (e keyHidden) Error() string { return masked(e.err.Error(), e.key) }
func (e keyHidden) Unwrap() error { return e.err }

// providerMessage digs the human message out of the usual {"error":{"message":...}} bodies. Some
// providers echo the key they were sent; it is replaced with *** so that it reaches neither the
// screen nor the stored test result. This is the only place an *Error gets its Detail from a body.
func providerMessage(raw, key string, sensitive ...string) string {
	raw = masked(raw, key)
	var body struct {
		Error json.RawMessage `json:"error"`
		Msg   string          `json:"message"`
	}
	msg := strings.TrimSpace(raw)
	structured := false
	if json.Unmarshal([]byte(raw), &body) == nil {
		var obj struct {
			Message string `json:"message"`
		}
		var text string
		switch {
		case json.Unmarshal(body.Error, &obj) == nil && obj.Message != "":
			msg = obj.Message
			structured = true
		case json.Unmarshal(body.Error, &text) == nil && text != "":
			msg = text
			structured = true
		case body.Msg != "":
			msg = body.Msg
			structured = true
		}
	}
	if len(sensitive) > 0 && !structured {
		return "provider returned an error without a message"
	}
	msg = masked(msg, key)
	for _, text := range sensitive {
		if text != "" {
			msg = strings.ReplaceAll(msg, text, "***")
		}
	}
	if utf8.RuneCountInString(msg) > maxDetail {
		msg = string([]rune(msg)[:maxDetail]) + "…"
	}
	// Providers can quote only part of an input, so exact replacement alone is insufficient.
	if len(sensitive) > 0 {
		runes := []rune(msg)
		for i := 0; i+8 <= len(runes); i++ {
			part := string(runes[i : i+8])
			for _, text := range sensitive {
				if strings.Contains(text, part) {
					return "provider error omitted because it includes input text"
				}
			}
		}
	}
	return msg
}

// Reason is a failure (or the outcome of a connection test) as a code with its values. The console
// words it in the user's language; the Chinese sentence beside it is for everything else.
type Reason struct {
	Code   string         `json:"code"`
	Params map[string]any `json:"params,omitempty"`
}

// Describe explains a model failure to a person, in Chinese, with the likely cause. It is meant for
// the screen; the full error stays in the logs.
func Describe(err error) string {
	_, text := Explain(err)
	return text
}

// Explain decides what a model failure is: the code the console translates, and the Chinese sentence.
func Explain(err error) (Reason, string) {
	var apiErr *Error
	var netErr net.Error
	var stop *stopError
	switch {
	case err == nil:
		return Reason{}, ""
	case errors.Is(err, ErrNoModel):
		return Reason{Code: "no_model"}, "还没有可用的模型，请先在 设置 > 模型 里添加并设为默认"
	case errors.Is(err, context.DeadlineExceeded):
		return Reason{Code: "timeout"}, "模型响应超时，请稍后重试，或换一个更快的模型"
	case errors.Is(err, context.Canceled):
		return Reason{Code: "canceled"}, "已取消"
	case errors.As(err, &apiErr):
		return explainStatus(apiErr)
	case errors.Is(err, errTruncated) || broken(err) || (errors.As(err, &stop) && stop.retryable):
		return Reason{Code: "truncated"}, "模型的响应中途断开，请重试"
	case errors.Is(err, errNotModelList):
		return Reason{Code: "not_model_list"}, "这个地址返回的不是模型列表，请检查接口地址（OpenAI 兼容服务的地址通常要带 /v1）"
	case errors.Is(err, errTooLarge):
		return Reason{Code: "too_large"}, "模型的回答超过了大小上限，已中止"
	case errors.As(err, &netErr) && netErr.Timeout():
		return Reason{Code: "connect_timeout"}, "连接模型服务超时，请检查地址和网络"
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) || errors.As(err, &netErr) {
		return Reason{Code: "unreachable"}, "连不上模型服务，请检查地址、网络和代理设置"
	}
	return Reason{Code: "failed"}, "调用模型失败，请稍后重试"
}

func explainStatus(e *Error) (Reason, string) {
	var code, text string
	switch {
	case e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden:
		code, text = "key_rejected", fmt.Sprintf("密钥被拒绝（%d），请检查 API 密钥是否正确、是否有权限", e.Status)
	case e.Status == http.StatusNotFound:
		code, text = "not_found", "找不到模型或接口地址（404），请检查模型名和接口地址（OpenAI 兼容服务的地址通常要带 /v1）"
	case e.Status == http.StatusPaymentRequired || e.Status == http.StatusTooManyRequests && e.kind() == FailureFatal:
		// 402, or a 429 whose code or message says the credit ran out (quotaWords): waiting does not help.
		code, text = "quota_exceeded", fmt.Sprintf("账户额度用尽或余额不足（%d），请检查账户的额度与余额", e.Status)
	case e.Status == http.StatusTooManyRequests:
		code, text = "rate_limited", "对方限流（429），请稍后重试"
	case e.overflowed():
		code, text = "context_too_long", fmt.Sprintf("请求超过了模型的上下文长度（%d）。如果模型设置里填的上下文窗口比模型实际支持的大，请调小", e.Status)
	case e.Status == http.StatusBadRequest || e.Status == http.StatusUnprocessableEntity:
		code, text = "request_rejected", fmt.Sprintf("对方拒绝了请求（%d），请检查模型名与参数是否被这个服务支持", e.Status)
	case e.Status >= 500:
		code, text = "server_error", fmt.Sprintf("模型服务出错（%d），请稍后重试", e.Status)
	case e.Status >= 300 && e.Status < 400:
		code, text = "redirected", fmt.Sprintf("接口地址发生了重定向（%d），出于安全不会跟随，请填写最终地址", e.Status)
	default:
		code, text = "unexpected_status", fmt.Sprintf("模型服务返回了 %d", e.Status)
	}
	// The provider's own words follow the explanation in either language.
	params := map[string]any{"status": e.Status}
	if e.Detail != "" {
		text += "：" + e.Detail
		params["detail"] = e.Detail
	}
	return Reason{code, params}, text
}
