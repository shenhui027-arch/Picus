//go:build linux

package edge

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"picus/internal/edgeproto"
	"picus/internal/skillclient"
	"picus/internal/skilltool"
)

func TestNativeToolRequiresRegisteredConnection(t *testing.T) {
	runner := skillRunner(SkillToolConfig{Enabled: true})
	tool := skilltool.Tool{Name: "cluster_info", Description: "Read cluster information.", Component: "tidb",
		Command: &skilltool.Command{Programs: []string{"mysql"}, Args: []string{"-e", "SELECT 1"}}}
	_, err := runSkill(t, runner, edgeproto.SkillToolRunParams{Tool: tool})
	refusedWith(t, "TiDB without a connection", err, "", "connection_required")
}

func TestNativeRedisToolThroughEdge(t *testing.T) {
	address, password := os.Getenv("PICUS_IT_REDIS_ADDR"), os.Getenv("PICUS_IT_REDIS_PASSWORD")
	if address == "" || password == "" {
		t.Skip("PICUS_IT_REDIS_ADDR and PICUS_IT_REDIS_PASSWORD are not set")
	}
	dir := trustedDir(t)
	secret, file := filepath.Join(dir, "redis-pass"), filepath.Join(dir, "connections.yaml")
	if err := os.WriteFile(secret, []byte(password+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	entry := fmt.Sprintf("connections:\n  - name: cache\n    component: redis\n    address: %q\n    password_file: %q\n", address, secret)
	if err := os.WriteFile(file, []byte(entry), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := skillRunner(SkillToolConfig{Enabled: true, ConnectionsFile: file})
	tool := skilltool.Tool{Name: "ping", Description: "Check Redis reachability.", Component: skilltool.ComponentRedis,
		Command: &skilltool.Command{Programs: []string{"redis-cli"}, Args: []string{"PING"}}}
	result, err := runSkill(t, runner, edgeproto.SkillToolRunParams{Tool: tool})
	if err != nil || result.ExitCode != 0 || result.Program != "redis-cli (native)" || strings.TrimSpace(result.Output) != "PONG" {
		t.Fatalf("native Redis call failed: exit %d, program %q, error %v", result.ExitCode, result.Program, err)
	}
	if strings.Contains(result.Output, password) {
		t.Fatal("native Redis output disclosed the password")
	}
	wrong := "wrong-" + password
	if err := os.WriteFile(secret, []byte(wrong+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err = runSkill(t, runner, edgeproto.SkillToolRunParams{Tool: tool})
	if err != nil || result.ExitCode != 1 || !strings.HasPrefix(result.Output, "auth: ") {
		t.Fatalf("wrong Redis password: exit %d, error %v", result.ExitCode, err)
	}
	if strings.Contains(result.Output, wrong) {
		t.Fatal("native Redis diagnostic disclosed the wrong password")
	}
}

func TestNativeToolTimeout(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close() // The TCP listener never answers HTTP.

	address := listener.Addr().String()
	runner := skillRunner(SkillToolConfig{Enabled: true})
	runner.versions.put(newSkillVersionKey("tidb-pd", "pd", address), skillVersion{Detected: skillclient.Detected{Raw: "8.5.0"}, at: time.Now()})
	tool := skilltool.Tool{Name: "http_get", Component: "tidb-pd", Diagnostic: &skilltool.Diagnostic{Protocol: skilltool.ProtocolHTTP}}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	result := edgeproto.SkillToolResult{Address: address, Connection: "pd"}
	conn := &connection{Name: "pd", Component: "tidb-pd", Address: address}
	out := &cappedBuffer{limit: skilltool.DefaultOutputKB << 10}

	err = runner.runNative(ctx, tool, map[string]string{"path": "/pd/api/v1/health"}, conn, nil, time.Second, out, &result)
	output, _ := out.result()
	if err != nil || ctx.Err() != context.DeadlineExceeded || !result.TimedOut || result.ExitCode != -1 ||
		result.Version != "8.5.0" || !strings.Contains(output, "context deadline exceeded") {
		t.Fatalf("native timeout: %+v, output=%q, err=%v", result, output, err)
	}
}

func TestThirdConcurrentCallOnSameConnectionWaits(t *testing.T) {
	dir := trustedDir(t)
	entered, release := make(chan struct{}, 2), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		entered <- struct{}{}
		<-release
		_, _ = io.WriteString(w, "{\"healthy\":true}")
	}))
	defer server.Close()
	var workers sync.WaitGroup
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
		workers.Wait()
	}()

	address := server.Listener.Addr().String()
	file := filepath.Join(dir, "connections.yaml")
	entry := fmt.Sprintf("connections:\n  - name: pd\n    component: tidb-pd\n    address: %q\n", address)
	if err := os.WriteFile(file, []byte(entry), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := skillRunner(SkillToolConfig{Enabled: true, ConnectionsFile: file})
	runner.versions.put(newSkillVersionKey("tidb-pd", "pd", address), skillVersion{Detected: skillclient.Detected{Raw: "8.5.0"}, at: time.Now()})
	tool := skilltool.Tool{Name: "http_get", Description: "Check PD health.", Component: "tidb-pd", TimeoutSeconds: 5,
		Diagnostic: &skilltool.Diagnostic{Protocol: skilltool.ProtocolHTTP}, Params: skilltool.DiagnosticParams(skilltool.ProtocolHTTP, "tidb-pd")}
	params := edgeproto.SkillToolRunParams{Tool: tool, Connection: "pd", Args: map[string]any{"path": "/pd/api/v1/health"}}
	done := make(chan error, 3)
	for range 2 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			_, err := runSkill(t, runner, params)
			done <- err
		}()
	}
	for range 2 {
		select {
		case <-entered:
		case err := <-done:
			t.Fatalf("call left before occupying a slot: %v", err)
		case <-time.After(3 * time.Second):
			t.Fatal("native calls did not reach the registered connection")
		}
	}
	workers.Add(1)
	go func() {
		defer workers.Done()
		_, err := runSkill(t, runner, params)
		done <- err
	}()
	select {
	case <-entered:
		t.Fatal("a third call reached the connection while both slots were occupied")
	case err := <-done:
		t.Fatalf("the third call left the queue: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	for range 3 {
		if err := <-done; err != nil {
			t.Errorf("call failed: %v", err)
		}
	}
}

func TestNativeToolUnavailableOnPrecheckMismatch(t *testing.T) {
	dir := trustedDir(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/pd/api/v1/version":
			_, _ = io.WriteString(w, `{"version":"8.5.0"}`)
		case "/pd/api/v1/health":
			_, _ = io.WriteString(w, `{"healthy":false}`)
		default:
			t.Errorf("precheck failure still made request to %s", req.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer server.Close()

	file := filepath.Join(dir, "connections.yaml")
	entry := fmt.Sprintf("connections:\n  - name: pd\n    component: tidb-pd\n    address: %q\n", server.Listener.Addr().String())
	if err := os.WriteFile(file, []byte(entry), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := skillRunner(SkillToolConfig{Enabled: true, ConnectionsFile: file})
	tool := skilltool.Tool{Name: "store_status", Description: "Read store status.", Component: "tidb-pd",
		Op: &skilltool.Operation{
			Name: "store_status",
			Requires: []skilltool.Precheck{{
				Name: "pd_health", Request: skilltool.Request{HTTP: &skilltool.HTTPRequest{Path: "/pd/api/v1/health"}},
				Expect: `{"healthy":true}`, Message: "节点健康数据不可用",
			}},
			Variants: []skilltool.Variant{{Request: skilltool.Request{HTTP: &skilltool.HTTPRequest{Path: "/pd/api/v1/stores"}}}},
		},
	}
	result, err := runSkill(t, runner, edgeproto.SkillToolRunParams{Tool: tool, Connection: "pd"})
	if err != nil || result.ExitCode != 0 || result.Unavailable != "节点健康数据不可用" ||
		strings.TrimSpace(result.Output) != "unavailable: 节点健康数据不可用" || result.Attempts != 0 {
		t.Fatalf("precheck result %+v, error %v", result, err)
	}
}
