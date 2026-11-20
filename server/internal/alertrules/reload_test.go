package alertrules

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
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
