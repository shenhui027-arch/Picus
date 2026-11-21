package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"picus/internal/amconfig"
)

const verifyTestToken = "test-alert-webhook-token"

func alertmanagerVerifyConfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "application.yaml")
	if err := os.WriteFile(path, []byte("security:\n  alert_webhook_token: "+verifyTestToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAlertmanagerVerify(t *testing.T) {
	path := alertmanagerVerifyConfig(t)
	for _, tc := range []struct {
		name, mode, state, reason, wantOutput string
		wantCode                              int
	}{
		{"in sync", "bundled", "in_sync", "", "内置 Alertmanager 运行中的路由与通知策略一致", 0},
		{"external", "external", "unconfirmed", "external", "接的是外接 Alertmanager，Picus 无法替它确认，请在外接 Alertmanager 上核对路由已更新", 3},
		{"none", "none", "unconfirmed", "not_configured", "未接入 Alertmanager", 4},
		{"drifted", "bundled", "drifted", "", "通知路由未生效：内置 Alertmanager 运行中的路由与通知策略不一致", 5},
		{"unmanaged", "bundled", "drifted", "unmanaged", "（alertmanager.yml 有未导入的自定义内容）", 5},
		{"secrets differ", "bundled", "drifted", "secrets_differ", "（密钥或其它内容与生成的不同）", 5},
		{"unreachable", "bundled", "unconfirmed", "unreachable", "（读不到 Alertmanager 运行配置）", 6},
		{"unreadable", "bundled", "unconfirmed", "unreadable", "（运行配置无法解析）", 6},
		{"generate failed", "bundled", "unconfirmed", "generate_failed", "（无法生成配置）", 6},
		{"missing hash", "bundled", "unconfirmed", "hash_unreadable", "（读不到 Alertmanager 的配置哈希，无法确认密钥）", 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/alertmanager-config/runtime" || r.Header.Get("Authorization") != "Bearer "+verifyTestToken {
					t.Error("incorrect runtime verification request")
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"runtime": amconfig.RuntimeCheck{
					Mode: tc.mode, State: amconfig.RuntimeState(tc.state), Reason: tc.reason,
				}, "startup": nil})
			}))
			defer server.Close()
			var out, errOut bytes.Buffer
			code := alertmanagerCommand([]string{"verify", "--config", path, "--url", server.URL + "/"}, &out, &errOut)
			if code != tc.wantCode || !strings.HasSuffix(out.String(), tc.wantOutput+"\n") || strings.Count(out.String(), "\n") != 1 || errOut.Len() != 0 {
				t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, out.String(), errOut.String())
			}
		})
	}
}

func TestAlertmanagerVerifyCallFailure(t *testing.T) {
	path := alertmanagerVerifyConfig(t)
	for _, status := range []int{http.StatusUnauthorized, http.StatusOK} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				_, _ = fmt.Fprintln(w, verifyTestToken)
			}))
			defer server.Close()
			var out, errOut bytes.Buffer
			code := alertmanagerCommand([]string{"verify", "--config", path, "--url", server.URL}, &out, &errOut)
			wantError := fmt.Sprintf("无法读取 Picus 的 Alertmanager 运行状态（HTTP %d）\n", status)
			if code != 1 || out.Len() != 0 || errOut.String() != wantError {
				t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, out.String(), errOut.String())
			}
		})
	}
}

func TestAlertmanagerVerifyUsageAndMissingToken(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := alertmanagerCommand([]string{"verify", "--wait", "-1"}, &out, &errOut); code != 2 || !strings.HasPrefix(errOut.String(), "用法：") {
		t.Fatalf("exit = %d, stderr = %q", code, errOut.String())
	}
	errOut.Reset()
	missing := filepath.Join(t.TempDir(), "missing.yaml")
	if code := alertmanagerCommand([]string{"verify", "--config", missing}, &out, &errOut); code != 1 || out.Len() != 0 ||
		!strings.Contains(errOut.String(), "未配置 security.alert_webhook_token") {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, out.String(), errOut.String())
	}
}

func TestAlertmanagerVerifyWaitsForSync(t *testing.T) {
	path := alertmanagerVerifyConfig(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		state := amconfig.RuntimeDrifted
		if calls.Add(1) > 1 {
			state = amconfig.RuntimeInSync
		}
		_ = json.NewEncoder(w).Encode(map[string]amconfig.RuntimeCheck{"runtime": {Mode: "bundled", State: state}})
	}))
	defer server.Close()
	var out, errOut bytes.Buffer
	code := alertmanagerCommand([]string{"verify", "--config", path, "--url", server.URL, "--wait", "8"}, &out, &errOut)
	if code != 0 || calls.Load() != 2 || out.String() != "内置 Alertmanager 运行中的路由与通知策略一致\n" || errOut.Len() != 0 {
		t.Fatalf("exit = %d, calls = %d, stdout = %q, stderr = %q", code, calls.Load(), out.String(), errOut.String())
	}
}

func TestAlertmanagerVerifyKeepsDriftedConclusion(t *testing.T) {
	path := alertmanagerVerifyConfig(t)
	for _, tc := range []struct {
		wait      string
		wantCalls int32
	}{
		{"1", 1}, // The wait expires before the next poll.
		{"5", 2}, // One retry returns HTTP 500 before the wait expires.
	} {
		t.Run(tc.wait, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if calls.Add(1) > 1 {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]amconfig.RuntimeCheck{
					"runtime": {Mode: "bundled", State: amconfig.RuntimeDrifted},
				})
			}))
			defer server.Close()
			var out, errOut bytes.Buffer
			code := alertmanagerCommand([]string{"verify", "--config", path, "--url", server.URL, "--wait", tc.wait}, &out, &errOut)
			const want = "通知路由未生效：内置 Alertmanager 运行中的路由与通知策略不一致\n"
			if code != 5 || calls.Load() != tc.wantCalls || out.String() != want || errOut.Len() != 0 {
				t.Fatalf("exit = %d, calls = %d, stdout = %q, stderr = %q", code, calls.Load(), out.String(), errOut.String())
			}
		})
	}
}
