package llm

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	// callTimeout bounds one whole answer, streaming included. Models think for a while, but a
	// call that runs longer than this is stuck.
	callTimeout = 5 * time.Minute
	// headerTimeout bounds the wait for the first byte of the response.
	headerTimeout = 2 * time.Minute
	// anthropicDefaultOutput caps an Anthropic answer when the model's own cap is not known: the
	// Messages API needs a value, and OpenAI-compatible services are left to their own default.
	anthropicDefaultOutput = 16384
	// maxAnswerBytes and maxArgumentBytes bound what one answer may stream: the text of the model,
	// and the arguments of any one tool call. A service that streams without end is cut off.
	maxAnswerBytes   = 1 << 20
	maxArgumentBytes = 64 << 10
	// maxToolCallsPerResponse and maxResponseBytes bound one answer as a whole: the number of tool
	// calls it asks for, and its text plus the names and arguments of all its calls.
	maxToolCallsPerResponse = 64
	maxResponseBytes        = 4 << 20
)

// errTooLarge means the answer exceeded the text, per-call argument, total byte or tool-call count limit.
var errTooLarge = errors.New("model response too large")

// newHTTPClient never follows redirects: a redirect would carry the API key to another host, so a
// moved endpoint is reported instead of followed.
func newHTTPClient() *http.Client {
	return &http.Client{
		CheckRedirect: refuseRedirect,
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: headerTimeout,
			MaxIdleConns:          10,
			IdleConnTimeout:       90 * time.Second,
		},
	}
}

// splitSchema reads a tool's JSON Schema into the properties, the required names and the other keywords.
func splitSchema(schema json.RawMessage) (properties any, required []string, extra map[string]any) {
	var all map[string]json.RawMessage
	if len(schema) == 0 || json.Unmarshal(schema, &all) != nil {
		return map[string]any{}, nil, nil
	}
	properties = map[string]any{}
	if raw, ok := all["properties"]; ok {
		var p map[string]any
		if json.Unmarshal(raw, &p) == nil {
			properties = p
		}
	}
	if raw, ok := all["required"]; ok {
		_ = json.Unmarshal(raw, &required)
	}
	for k, raw := range all {
		if k == "properties" || k == "required" || k == "type" {
			continue
		}
		var v any
		if json.Unmarshal(raw, &v) == nil {
			if extra == nil {
				extra = map[string]any{}
			}
			extra[k] = v
		}
	}
	return properties, required, extra
}

// objectSchema is the schema of a tool that takes an object, for providers that want it whole.
func objectSchema(schema json.RawMessage) map[string]any {
	properties, required, extra := splitSchema(schema)
	out := map[string]any{"type": "object", "properties": properties}
	if len(required) > 0 {
		out["required"] = required
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// arguments gives the JSON arguments of a call, {} when the model sent none.
func arguments(raw string) json.RawMessage {
	if strings.TrimSpace(raw) == "" {
		return json.RawMessage(`{}`)
	}
	return json.RawMessage(raw)
}

// providerRetries is how often the SDK retries a request answered 429 or 5xx before any output.
// It is a variable so tests do not wait for the backoff.
var providerRetries = 2

// refuseRedirect stops at the first redirect and reports it as an *Error with the redirect status.
func refuseRedirect(req *http.Request, _ []*http.Request) error {
	status := http.StatusTemporaryRedirect
	if req.Response != nil {
		status = req.Response.StatusCode
	}
	return &Error{Status: status}
}
