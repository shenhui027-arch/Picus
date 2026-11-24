package skillclient

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
)

func s3Timeout(ctx context.Context, t *Target, limit time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, min(limit, remaining(ctx, t.Timeout)))
}

// s3Output 限制直接调用驱动时的输出，Edge 仍执行各操作自己的字节预算。
type s3Output struct {
	io.Writer
	left int
}

func s3BoundedOutput(out io.Writer) *s3Output {
	limit := 256 << 10
	if bounded, ok := out.(interface{ Remaining() int }); ok {
		limit = min(limit, bounded.Remaining())
	}
	return &s3Output{Writer: out, left: limit}
}

func (w *s3Output) MarkTruncated() { markTruncated(w.Writer) }

func (w *s3Output) Write(p []byte) (int, error) {
	if len(p) <= w.left {
		n, err := w.Writer.Write(p)
		w.left -= n
		return n, err
	}
	w.MarkTruncated()
	return 0, ErrOutputFull
}

func s3Truncated(out io.Writer) error {
	markTruncated(out)
	return finishOutput(out, []byte("…（结果已截断）\n"))
}

var s3Assignment = regexp.MustCompile(`(?i)(\b(?:password|passwd|pwd|(?:client[_-]?)?secret(?:[_-]?key)?|(?:access[_-]?)?token|access[_-]?key(?:[_-]?id)?|api[_-]?key|credential|signature)[ \t]*[:=][ \t]*)(?:"[^"\r\n]*(?:"|$)|'[^'\r\n]*(?:'|$)|[^\s;&"']+)`)

func s3Redact(t *Target, text string) string {
	return s3Assignment.ReplaceAllString(t.Redact(text), "$1***")
}

func s3Failure(ctx context.Context, t *Target, err error, fallback Kind) *Error {
	failure := t.failure(ctx, err, fallback)
	failure.Msg = s3Redact(t, failure.Msg)
	return failure
}

func s3JSON(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value, extra any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, Errorf(KindProtocol, "响应包含多余的 JSON 内容")
	}
	return value, nil
}

func s3Pick(source map[string]any, names ...string) map[string]any {
	result := make(map[string]any, len(names))
	for _, name := range names {
		if value, exists := source[name]; exists {
			result[name] = value
		}
	}
	return result
}

func s3Map(value any) map[string]any {
	result, _ := value.(map[string]any)
	return result
}

func s3Mask(t *Target, value any, limit int, truncated *bool) any {
	switch v := value.(type) {
	case map[string]any:
		keys := slices.Sorted(maps.Keys(v))
		if len(keys) > limit {
			*truncated = true
			keys = keys[:limit]
		}
		out := make(map[string]any, len(keys))
		for _, key := range keys {
			if s3SensitiveKey(key) {
				out[s3Redact(t, key)] = "***"
			} else {
				out[s3Redact(t, key)] = s3Mask(t, v[key], limit, truncated)
			}
		}
		return out
	case []any:
		if len(v) > limit {
			*truncated = true
			v = v[:limit]
		}
		result := make([]any, len(v))
		for i, item := range v {
			result[i] = s3Mask(t, item, limit, truncated)
		}
		return result
	case string:
		return s3Short(s3Redact(t, v), 512)
	default:
		return value
	}
}

func s3SensitiveKey(key string) bool {
	lower := strings.ToLower(key)
	if sensitiveConfigName(lower) {
		return true
	}
	switch lower {
	case "argv", "command", "originatingcommand", "query", "filter", "jstack", "expression", "substring",
		"signature", "socksproxyconfig", "dlegerpeers", "accesstoken", "accessid", "tlsprivatekey", "errmsg":
		return true
	}
	return strings.Contains(lower, "password") || strings.Contains(lower, "passwd") ||
		strings.Contains(lower, "credential") || strings.Contains(lower, "secret") || strings.Contains(lower, "token") ||
		strings.Contains(lower, "accesskey") || strings.Contains(lower, "apikey") || strings.Contains(lower, "privatekey")
}

func writeS3JSON(out io.Writer, t *Target, value any, limit int) error {
	bounded := s3BoundedOutput(out)
	truncated := false
	masked := s3Mask(t, value, limit, &truncated)
	data, err := json.MarshalIndent(masked, "", "  ")
	if err != nil {
		return err
	}
	if len(data)+1 > bounded.left {
		data, err = json.Marshal(masked)
		if err != nil {
			return err
		}
		if len(data)+1 > bounded.left {
			return s3Truncated(out)
		}
	}
	if err := finishOutput(bounded, append(data, '\n')); err != nil {
		return err
	}
	if truncated {
		return s3Truncated(out)
	}
	return nil
}
