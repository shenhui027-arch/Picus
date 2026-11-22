//go:build linux

package edge

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"picus/internal/edgeproto"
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
