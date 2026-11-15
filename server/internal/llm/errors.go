package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

// Error is a failure answered by the provider. It carries the status and the provider's own
// message, never the request, so a key cannot leak through it.
type Error struct {
	Status int
	Detail string // the provider's message, shortened
}

func (e *Error) Error() string {
	if e.Detail == "" {
		return fmt.Sprintf("model provider answered %d", e.Status)
	}
	return fmt.Sprintf("model provider answered %d: %s", e.Status, e.Detail)
}

// errTruncated means the stream ended before the model said it was done.
var errTruncated = errors.New("model stream ended early")

const maxDetail = 300

// apiError turns an SDK error carrying an HTTP status into an *Error; other errors pass through, key masked.
// key is the key of the client that made the request (see providerMessage).
func apiError(status int, raw, key string, err error) error {
	if status == 0 {
		return hideKey(err, key)
	}
	return &Error{Status: status, Detail: providerMessage(raw, key)}
}

// hideKey masks the key in the text of an error that is not an *Error: an error event in the
// middle of a stream carries the provider's body as it came, and some providers echo the key.
// The error underneath stays reachable for errors.Is and errors.As.
func hideKey(err error, key string) error {
	if key == "" {
		return err
	}
	return keyHidden{err, key}
}

type keyHidden struct {
	err error
	key string
}

func (e keyHidden) Error() string { return strings.ReplaceAll(e.err.Error(), e.key, "***") }
func (e keyHidden) Unwrap() error { return e.err }

// providerMessage digs the human message out of the usual {"error":{"message":...}} bodies. Some
// providers echo the key they were sent; it is replaced with *** so that it reaches neither the
// screen nor the stored test result. This is the only place an *Error gets its Detail from a body.
func providerMessage(raw, key string, sensitive ...string) string {
	if key != "" {
		raw = strings.ReplaceAll(raw, key, "***")
	}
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
	if key != "" {
		msg = strings.ReplaceAll(msg, key, "***")
	}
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
	case errors.Is(err, errTruncated):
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

// tooLong reports whether a refusal says the request is longer than the model's context, in the
// words OpenAI-compatible services and Anthropic use for it.
func tooLong(detail string) bool {
	d := strings.ToLower(detail)
	for _, words := range []string{"context_length_exceeded", "maximum context length", "context length", "context window", "prompt is too long", "too many tokens", "input is too long", "input length", "上下文长度", "上下文窗口"} {
		if strings.Contains(d, words) {
			return true
		}
	}
	return false
}

func explainStatus(e *Error) (Reason, string) {
	var code, text string
	switch {
	case e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden:
		code, text = "key_rejected", fmt.Sprintf("密钥被拒绝（%d），请检查 API 密钥是否正确、是否有权限", e.Status)
	case e.Status == http.StatusNotFound:
		code, text = "not_found", "找不到模型或接口地址（404），请检查模型名和接口地址（OpenAI 兼容服务的地址通常要带 /v1）"
	case e.Status == http.StatusTooManyRequests:
		code, text = "rate_limited", "对方限流或额度用尽（429），请稍后重试或检查账户额度"
	case (e.Status == http.StatusBadRequest || e.Status == http.StatusRequestEntityTooLarge || e.Status == http.StatusUnprocessableEntity) && tooLong(e.Detail):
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
