package alertrules

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"picus/internal/catalog"
	"picus/internal/config"
	"picus/internal/telemetry"
)

func TestReloadURLInvalid(t *testing.T) {
	s := &Service{reloadURL: "http://%"}
	err := s.reload(context.Background())
	var got *catalog.PublishError
	if !errors.As(err, &got) {
		t.Fatalf("reload returned %v, want *catalog.PublishError", err)
	}
	if got.Status != http.StatusBadGateway || got.Code != "alertrules.reload_url_invalid" ||
		got.Message != "Prometheus 没能加载新的规则：地址不合法" || got.Params != nil {
		t.Errorf("reload returned %+v, want 502 reload_url_invalid with the original message and no params", *got)
	}
}

func TestRulesUnreadable(t *testing.T) {
	const prefix = "Prometheus 没能加载新的规则："
	const telemetryMessage = "没有配置 Prometheus 的地址，请到「设置 → 数据源」填写"
	s := &Service{rules: telemetry.New(config.Config{}, nil)}
	for _, tc := range []struct {
		name    string
		err     error
		message string
		params  map[string]any
	}{
		{
			name:    "telemetry failure",
			err:     s.confirmLoaded(context.Background(), 0),
			message: prefix + telemetryMessage,
			params:  map[string]any{"cause_code": "telemetry.prometheus_not_configured", "detail": telemetryMessage},
		},
		{
			name:    "plain error",
			err:     rulesUnreadable(errors.New(strings.Repeat("错", 301))),
			message: prefix + "读不到已加载的规则",
			params:  map[string]any{"detail": strings.Repeat("错", 300) + "…"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got *catalog.PublishError
			if !errors.As(tc.err, &got) {
				t.Fatalf("got %v, want *catalog.PublishError", tc.err)
			}
			if got.Status != http.StatusBadGateway || got.Code != "alertrules.rules_unreadable" {
				t.Errorf("status and code = %d, %q, want 502 alertrules.rules_unreadable", got.Status, got.Code)
			}
			if got.Message != tc.message {
				t.Errorf("message = %q, want %q", got.Message, tc.message)
			}
			if !reflect.DeepEqual(got.Params, tc.params) {
				t.Errorf("params = %#v, want %#v", got.Params, tc.params)
			}
		})
	}
}

func TestErrorCodesComplete(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	found := map[string]bool{}
	positions := map[string]int{"refuse": 1, "invalid": 0, "restoreFailed": 1}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			fn, ok := call.Fun.(*ast.Ident)
			if !ok {
				return true
			}
			index, ok := positions[fn.Name]
			if !ok || len(call.Args) <= index {
				return true
			}
			if lit, ok := call.Args[index].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				code, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				found[code] = true
			}
			return true
		})
	}
	codes := ErrorCodes()
	for _, code := range codes {
		if !found[code] {
			t.Errorf("ErrorCodes includes %q, which is not used in the package", code)
		}
	}
	for code := range found {
		if !slices.Contains(codes, code) {
			t.Errorf("ErrorCodes is missing %q", code)
		}
	}
}

func TestReloadUnreachable(t *testing.T) {
	for _, tt := range []struct {
		name  string
		err   error
		code  string
		param string
		want  any
	}{
		{
			name:  "timeout",
			err:   context.DeadlineExceeded,
			code:  "alertrules.reload_timeout",
			param: "seconds",
			want:  int(reloadTimeout.Seconds()),
		},
		{
			name:  "refused",
			err:   &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)},
			code:  "alertrules.reload_unreachable",
			param: "reason",
			want:  "refused",
		},
		{
			name:  "reset",
			err:   syscall.ECONNRESET,
			code:  "alertrules.reload_unreachable",
			param: "reason",
			want:  "reset",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := reloadUnreachable(tt.err)
			var got *catalog.PublishError
			if !errors.As(err, &got) {
				t.Fatalf("reloadUnreachable(%v) = %v, want *catalog.PublishError", tt.err, err)
			}
			if got.Status != http.StatusBadGateway || got.Code != tt.code {
				t.Errorf("status and code = %d, %q, want %d, %q", got.Status, got.Code, http.StatusBadGateway, tt.code)
			}
			if value := got.Params[tt.param]; value != tt.want {
				t.Errorf("params[%q] = %v, want %v", tt.param, value, tt.want)
			}
		})
	}
}

func TestRestoreFailedCause(t *testing.T) {
	const restoration = "没能把规则文件恢复成上一份"
	for _, tc := range []struct {
		name  string
		cause error
		want  map[string]any
	}{
		{
			name:  "api error",
			cause: reloadFailed("x"),
			want: map[string]any{
				"detail":       "Prometheus 没能加载新的规则：x",
				"cause_code":   "alertrules.reload_failed",
				"cause_params": map[string]any{"detail": "x"},
			},
		},
		{
			name:  "plain error",
			cause: errors.New("boom"),
			want:  map[string]any{"detail": "boom"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := restoreFailed(tc.cause, "restore_failed", restoration)
			var got *catalog.PublishError
			if !errors.As(err, &got) {
				t.Fatalf("restoreFailed returned %v, want *catalog.PublishError", err)
			}
			if got.Status != http.StatusInternalServerError || got.Code != "alertrules.restore_failed" {
				t.Errorf("status and code = %d, %q, want %d, %q", got.Status, got.Code, http.StatusInternalServerError, "alertrules.restore_failed")
			}
			if want := "规则没有保存（" + tc.cause.Error() + "）。" + restoration; got.Error() != want {
				t.Errorf("message = %q, want %q", got.Error(), want)
			}
			if !reflect.DeepEqual(got.Params, tc.want) {
				t.Errorf("params = %#v, want %#v", got.Params, tc.want)
			}
		})
	}
}
