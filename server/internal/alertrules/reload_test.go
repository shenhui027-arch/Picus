package alertrules

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"reflect"
	"syscall"
	"testing"
)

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
			var got *apiError
			if !errors.As(err, &got) {
				t.Fatalf("reloadUnreachable(%v) = %v, want *apiError", tt.err, err)
			}
			if got.status != http.StatusBadGateway || got.code != tt.code {
				t.Errorf("status and code = %d, %q, want %d, %q", got.status, got.code, http.StatusBadGateway, tt.code)
			}
			if value := got.params[tt.param]; value != tt.want {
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
			var got *apiError
			if !errors.As(err, &got) {
				t.Fatalf("restoreFailed returned %v, want *apiError", err)
			}
			if got.status != http.StatusInternalServerError || got.code != "alertrules.restore_failed" {
				t.Errorf("status and code = %d, %q, want %d, %q", got.status, got.code, http.StatusInternalServerError, "alertrules.restore_failed")
			}
			if want := "规则没有保存（" + tc.cause.Error() + "）。" + restoration; got.Error() != want {
				t.Errorf("message = %q, want %q", got.Error(), want)
			}
			if !reflect.DeepEqual(got.params, tc.want) {
				t.Errorf("params = %#v, want %#v", got.params, tc.want)
			}
		})
	}
}
