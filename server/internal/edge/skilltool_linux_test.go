//go:build linux

package edge

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sync/semaphore"
	"gopkg.in/yaml.v3"

	"picus/internal/edgeproto"
	"picus/internal/skillclient"
	"picus/internal/skilltool"
)

func skillRunner(cfg SkillToolConfig) *skillToolRunner {
	return &skillToolRunner{cfg: cfg, log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		slots: semaphore.NewWeighted(edgeproto.SkillToolMaxConcurrent)}
}

func scriptTool(script string, timeout, outputKB int) (skilltool.Tool, string) {
	tool := skilltool.Tool{
		Name: "probe", Description: "看看", TimeoutSeconds: timeout, MaxOutputKB: outputKB,
		Params: []skilltool.Param{{Name: "topic", Type: skilltool.TypeString, Pattern: `^[A-Za-z0-9._-]{1,64}$`, Required: true}},
		Script: &skilltool.Script{File: "scripts/probe.sh", Interpreter: "sh", Args: []string{"{{topic}}"}},
	}
	return tool, script
}

func runSkill(t *testing.T, r *skillToolRunner, p edgeproto.SkillToolRunParams) (edgeproto.SkillToolResult, error) {
	t.Helper()
	if p.Hash == "" {
		p.Hash = p.Tool.Hash([]byte(p.Script))
	}
	raw, _ := json.Marshal(p)
	got, err := r.Run(context.Background(), raw)
	if err != nil {
		return edgeproto.SkillToolResult{}, err
	}
	return got.(edgeproto.SkillToolResult), nil
}

func refusedWith(t *testing.T, name string, err error, code, message string) {
	t.Helper()
	var reason reasonError
	switch {
	case err == nil:
		t.Errorf("%s: ran", name)
	case code != "" && (!errors.As(err, &reason) || reason.code != code || !strings.HasPrefix(reason.msg, message)):
		t.Errorf("%s: %v, want %s / %s", name, err, code, message)
	case code == "" && !strings.HasPrefix(err.Error(), message):
		t.Errorf("%s: %v, want %s", name, err, message)
	}
}

// What the platform sends is judged again here: a server that was taken over gets no further than
// the owner's switches and this build's own read-only policy.
func TestSkillToolRefusals(t *testing.T) {
	tool, script := scriptTool("echo hi\n", 0, 0)
	args := map[string]any{"topic": "orders"}

	refusedWith(t, "skill tools not allowed", func() error {
		_, err := runSkill(t, skillRunner(SkillToolConfig{}), edgeproto.SkillToolRunParams{Tool: tool, Script: script, Args: args})
		return err
	}(), edgeproto.ReasonNotGranted, "skill_tools_disabled")

	tools := skillRunner(SkillToolConfig{Enabled: true})
	_, err := runSkill(t, tools, edgeproto.SkillToolRunParams{Tool: tool, Script: script, Args: args})
	refusedWith(t, "scripts not allowed", err, edgeproto.ReasonNotGranted, "skill_scripts_disabled")

	scripts := skillRunner(SkillToolConfig{Enabled: true, Scripts: true})
	_, err = runSkill(t, scripts, edgeproto.SkillToolRunParams{Tool: tool, Script: "rm -rf /\n", Args: args, Hash: tool.Hash([]byte(script))})
	refusedWith(t, "a script other than the one enabled", err, "", "hash_mismatch")

	for name, value := range map[string]any{"an option": "--delete", "a second word": "a b", "shell syntax": "a;id", "not a string": 3} {
		_, err = runSkill(t, scripts, edgeproto.SkillToolRunParams{Tool: tool, Script: script, Args: map[string]any{"topic": value}})
		refusedWith(t, name, err, "", "invalid_args:topic")
	}

	deleting := skilltool.Tool{Name: "topics", Description: "看看", Component: skilltool.ComponentKafka,
		Command: &skilltool.Command{Programs: []string{"kafka-topics.sh"}, Args: []string{"--bootstrap-server", "{{address}}", "--delete", "--topic", "orders"}}}
	_, err = runSkill(t, tools, edgeproto.SkillToolRunParams{Tool: deleting})
	refusedWith(t, "a writing command", err, "", "not_readonly")

	elsewhere := skilltool.Tool{Name: "topics", Description: "看看", Component: skilltool.ComponentKafka,
		Command: &skilltool.Command{Programs: []string{"kafka-topics.sh"}, Args: []string{"--bootstrap-server", "203.0.113.9:9092", "--list"}}}
	_, err = runSkill(t, tools, edgeproto.SkillToolRunParams{Tool: elsewhere})
	refusedWith(t, "an address the platform chose", err, "", "not_readonly")

	_, err = runSkill(t, scripts, edgeproto.SkillToolRunParams{Tool: tool, Script: script, Args: args, Container: "redis-1"})
	refusedWith(t, "a script inside a container", err, edgeproto.ReasonNotApplicable, "scripts_run_on_host_only")
}

func rootOnly(t *testing.T) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
}

func TestBuiltinSkillScriptDefaultGrant(t *testing.T) {
	dir := "../../skills/service-latency"
	data, err := os.ReadFile(filepath.Join(dir, skilltool.File))
	if err != nil {
		t.Fatal(err)
	}
	var manifest skilltool.Manifest
	if err := yaml.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	index := slices.IndexFunc(manifest.Tools, func(t skilltool.Tool) bool { return t.Name == "transport_check" })
	if index < 0 || manifest.Tools[index].Script == nil {
		t.Fatal("missing transport_check script")
	}
	tool := manifest.Tools[index]
	script, err := os.ReadFile(filepath.Join(dir, tool.Script.File))
	if err != nil {
		t.Fatal(err)
	}
	r := skillRunner(SkillToolConfig{Enabled: true})
	request := edgeproto.SkillToolRunParams{Skill: "service-latency", Tool: tool, Script: string(script),
		Args: map[string]any{"port": 3306, "direction": "client"}}
	for _, tc := range []struct {
		name   string
		change func(*edgeproto.SkillToolRunParams)
	}{
		{"changed bytes", func(p *edgeproto.SkillToolRunParams) { p.Script += "\n" }},
		{"changed declaration", func(p *edgeproto.SkillToolRunParams) { p.Tool.TimeoutSeconds = skilltool.MaxTimeout }},
		{"changed skill", func(p *edgeproto.SkillToolRunParams) { p.Skill = "user-skill" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := request
			tc.change(&p)
			// Even replacing the request hash with the new bytes and declaration earns no grant.
			_, err := runSkill(t, r, p)
			refusedWith(t, tc.name, err, edgeproto.ReasonNotGranted, "skill_scripts_disabled")
		})
	}
	t.Run("disabled skill tools", func(t *testing.T) {
		_, err := runSkill(t, skillRunner(SkillToolConfig{}), request)
		refusedWith(t, "disabled skill tools", err, edgeproto.ReasonNotGranted, "skill_tools_disabled")
	})
	t.Run("matching built-in executes", func(t *testing.T) {
		rootOnly(t)
		got, err := runSkill(t, r, request)
		if err != nil || got.ExitCode != 0 || got.TimedOut || got.Truncated || !json.Valid([]byte(got.Output)) {
			t.Fatalf("builtin script did not run: %+v %v", got, err)
		}
		scope := r.scope()
		if scope.Scripts || !slices.Contains(scope.BuiltinScriptHashes[request.Skill], tool.Hash(script)) {
			t.Fatalf("wrong reported whitelist: %+v", scope)
		}
	})
}

// A script runs as nobody with no capabilities, its argument as one word, within its timeout and
// output cap.
func TestSkillScriptRunsBoundedAsNobody(t *testing.T) {
	rootOnly(t)
	r := skillRunner(SkillToolConfig{Enabled: true, Scripts: true})

	tool, script := scriptTool("id -u\ngrep -E '^(CapEff|NoNewPrivs)' /proc/self/status\nprintf '[%s]\\n' \"$1\"\n", 0, 0)
	got, err := runSkill(t, r, edgeproto.SkillToolRunParams{Tool: tool, Script: script, Args: map[string]any{"topic": "orders.v2"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.ExitCode != 0 || !strings.HasPrefix(got.Output, "65534\n") || !strings.Contains(got.Output, "CapEff:\t0000000000000000") ||
		!strings.Contains(got.Output, "NoNewPrivs:\t1") || !strings.Contains(got.Output, "[orders.v2]") {
		t.Fatalf("what the script saw: %+v", got)
	}

	slow, script := scriptTool("echo started\nsleep 30\n", 1, 0)
	got, err = runSkill(t, r, edgeproto.SkillToolRunParams{Tool: slow, Script: script, Args: map[string]any{"topic": "x"}})
	if err != nil || !got.TimedOut || got.DurationMS > 5000 || !strings.Contains(got.Output, "started") {
		t.Fatalf("a script over its timeout: %+v %v", got, err)
	}

	loud, script := scriptTool("i=0\nwhile [ $i -lt 2000 ]; do echo 0123456789; i=$((i+1)); done\nprintf '\\001\\033[31m'\n", 0, 1)
	got, err = runSkill(t, r, edgeproto.SkillToolRunParams{Tool: loud, Script: script, Args: map[string]any{"topic": "x"}})
	if err != nil || !got.Truncated || len(got.Output) > 1<<10 {
		t.Fatalf("a script over its output cap: truncated %v, %d bytes, %v", got.Truncated, len(got.Output), err)
	}
}

// trustedDir is a directory the connections checks accept: owned by root, no one else may write
// the path to it. /tmp is sticky and world-writable, so it never qualifies.
func trustedDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/root", "picus-skill-")
	if err != nil {
		t.Skip("cannot make a directory under /root:", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// The connections file and the files it names are read only when no one but root (or the Edge)
// can change or read them; credentials reach a script only on a connection that allows it, and
// never come back in the output.
func TestSkillConnections(t *testing.T) {
	rootOnly(t)
	dir := trustedDir(t)
	secret := filepath.Join(dir, "redis-pass")
	if err := os.WriteFile(secret, []byte("s3cret-pass\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "connections.yaml")
	write := func(body string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(file, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(file, mode); err != nil {
			t.Fatal(err)
		}
	}
	entry := "connections:\n  - name: cache\n    component: redis\n    address: 127.0.0.1:6379\n    password_file: " + secret + "\n"
	write(entry, 0o600)
	r := skillRunner(SkillToolConfig{Enabled: true, Scripts: true, ConnectionsFile: file})

	if scope := r.scope(); scope.ConnectionsError != "" || len(scope.Connections) != 1 ||
		!reflect.DeepEqual(scope.Connections[0], edgeproto.SkillConnection{Name: "cache", Component: "redis", Address: "127.0.0.1:6379"}) {
		t.Fatalf("facts: %+v", scope)
	}

	tool, script := scriptTool("echo \"user=[$PICUS_USERNAME] pass=[$PICUS_PASSWORD] auth=[$REDISCLI_AUTH] host=[$PICUS_HOST]\"\n", 0, 0)
	tool.Component = "redis"
	params := edgeproto.SkillToolRunParams{Tool: tool, Script: script, Args: map[string]any{"topic": "x"}}
	got, err := runSkill(t, r, params)
	if err != nil || !strings.Contains(got.Output, "pass=[] auth=[]") || !strings.Contains(got.Output, "host=[127.0.0.1]") || got.Connection != "cache" {
		t.Fatalf("a script on a connection that does not allow scripts its credentials: %+v %v", got, err)
	}

	write(entry+"    scripts: true\n", 0o600)
	got, err = runSkill(t, r, params)
	if err != nil || strings.Contains(got.Output, "s3cret-pass") || !strings.Contains(got.Output, "pass=[***]") {
		t.Fatalf("the password came back in the output: %+v %v", got, err)
	}

	write(entry, 0o644)
	_, err = runSkill(t, r, params)
	refusedWith(t, "a connections file others can read", err, edgeproto.ReasonPermissionDenied, "connections_unreadable")
	if scope := r.scope(); scope.ConnectionsError == "" || len(scope.Connections) != 0 {
		t.Errorf("facts of an unreadable connections file: %+v", scope)
	}

	write(entry, 0o600)
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	_, err = runSkill(t, r, params)
	refusedWith(t, "a directory others can write", err, edgeproto.ReasonPermissionDenied, "connections_unreadable")
}

// The four-letter words go to the connection's address and only the reporting ones are sent.
func TestFourLetterWord(t *testing.T) {
	rootOnly(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	got := make(chan string, 2)
	go func() {
		for _, reply := range []string{"Zookeeper version: 3.9.3-test\n", "imok"} {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			var word [4]byte
			_, _ = io.ReadFull(conn, word[:])
			got <- string(word[:])
			_, _ = io.WriteString(conn, reply)
			_ = conn.Close()
		}
	}()
	dir := trustedDir(t)
	file := filepath.Join(dir, "connections.yaml")
	if err := os.WriteFile(file, []byte("connections:\n  - name: zk\n    component: zookeeper\n    address: "+listener.Addr().String()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := skillRunner(SkillToolConfig{Enabled: true, ConnectionsFile: file})
	tool := skilltool.Tool{Name: "four_letter", Description: "看看", Component: skilltool.ComponentZooKeeper,
		Params:  []skilltool.Param{{Name: "word", Type: skilltool.TypeEnum, Values: []string{"ruok", "mntr"}, Required: true}},
		Builtin: &skilltool.Builtin{Name: skilltool.BuiltinFourLetter, Args: map[string]string{"word": "{{word}}"}}}
	result, err := runSkill(t, r, edgeproto.SkillToolRunParams{Tool: tool, Args: map[string]any{"word": "ruok"}})
	if err != nil || result.Output != "imok" || result.Version != "3.9.3-test" || <-got != "srvr" || <-got != "ruok" {
		t.Fatalf("ruok: %+v %v", result, err)
	}
	scope := (&Agent{SkillTools: r.cfg, skillRunner: r}).skillToolScope()
	if len(scope.Connections) != 1 || scope.Connections[0].Version != result.Version {
		t.Fatalf("scope version: %+v", scope)
	}
	_, err = runSkill(t, r, edgeproto.SkillToolRunParams{Tool: tool, Args: map[string]any{"word": "kill"}})
	refusedWith(t, "a word outside the declaration", err, "", "invalid_args:word")
	killing := tool
	killing.Params = []skilltool.Param{{Name: "word", Type: skilltool.TypeEnum, Values: []string{"kill"}, Required: true}}
	_, err = runSkill(t, r, edgeproto.SkillToolRunParams{Tool: killing, Args: map[string]any{"word": "kill"}})
	refusedWith(t, "a declaration that sends kill", err, "", "not_readonly")
}

// An Edge with the skill tool method declares the feature.
func TestSkillToolFeature(t *testing.T) {
	a := &Agent{}
	a.defaults()
	if !slices.Contains(helloFeatures(a.methods), edgeproto.FeatureSkillTool) {
		t.Error("this Edge does not announce skill tools")
	}
	if edgeproto.FeatureOf[edgeproto.MethodSkillToolRun] != edgeproto.FeatureSkillTool {
		t.Error("skilltool.run belongs to no feature")
	}
}

// An Edge started without any skill tool switch reports the tools as working, the scripts as not
// granted, and its facts say the same.
func TestSkillToolsOnByDefault(t *testing.T) {
	rootOnly(t)
	a := &Agent{SkillTools: SkillToolConfig{Enabled: true, ConnectionsFile: filepath.Join(trustedDir(t), "connections.yaml")}}
	got := map[string]edgeproto.Capability{}
	for _, c := range a.capabilities(theHost().Container()) {
		got[c.Name] = c
	}
	if c := got[edgeproto.CapSkillTool]; !c.Granted || c.State != edgeproto.StateOK {
		t.Errorf("skill tools: %+v", c)
	}
	if c := got[edgeproto.CapSkillScripts]; c.Granted || c.Reason != edgeproto.ReasonNotGranted {
		t.Errorf("skill scripts: %+v", c)
	}
	if scope := (&skillToolRunner{cfg: a.SkillTools}).scope(); !scope.Enabled || scope.Scripts || scope.ConnectionsError != "" {
		t.Errorf("facts: %+v", scope)
	}
}

func TestSkillToolProtocolRefusals(t *testing.T) {
	r := skillRunner(SkillToolConfig{Enabled: true})
	command := skilltool.Tool{Name: "test_sql", Component: "mysql", Description: "查看状态",
		Command: &skilltool.Command{Programs: []string{"mysql"}, Args: []string{"-e", "SELECT 1", "-D", "shop"}}}
	builtin := skilltool.Tool{Name: "test_word", Component: "zookeeper", Description: "查看状态",
		Builtin: &skilltool.Builtin{Name: skilltool.BuiltinFourLetter, Args: map[string]string{"word": "kill"}}}
	diagnostic := skilltool.Tool{Name: "test_diagnostic", Component: "mysql", Description: "查看状态",
		Diagnostic: &skilltool.Diagnostic{Protocol: skilltool.ProtocolMySQL}, Params: skilltool.DiagnosticParams(skilltool.ProtocolMySQL)}
	op := skilltool.Tool{Name: "test_operation", Component: "mysql", Description: "查看状态",
		Op: &skilltool.Operation{Name: "test_operation", Variants: []skilltool.Variant{{
			Request: skilltool.Request{SQL: &skilltool.SQLRequest{Statement: "SELECT * FROM mysql.user"}},
		}}}}
	key := newSkillVersionKey("mysql", "", "127.0.0.1:3306")
	r.versions.put(key, skillVersion{Detected: skillclient.Detected{Raw: "8.4.3"}, at: time.Now()})
	for _, tc := range []struct {
		tool skilltool.Tool
		args map[string]any
		want string
	}{
		{command, nil, "not_readonly: sql.syntax: "},
		{builtin, nil, "not_readonly: "},
		{diagnostic, map[string]any{"statement": "SELECT * FROM shop.orders"}, "not_readonly: sql.source: "},
		{op, nil, "not_readonly: sql.source: "},
	} {
		t.Run(tc.tool.Kind(), func(t *testing.T) {
			_, err := runSkill(t, r, edgeproto.SkillToolRunParams{Tool: tc.tool, Args: tc.args})
			refusedWith(t, tc.tool.Name, err, "", tc.want)
		})
	}
}

func TestITMySQLDiagnosticEdge(t *testing.T) {
	address := os.Getenv("PICUS_IT_MYSQL_ADDR")
	legacy := os.Getenv("PICUS_IT_MYSQL57_ADDR")
	user, password := os.Getenv("PICUS_IT_MYSQL_USER"), os.Getenv("PICUS_IT_MYSQL_PASSWORD")
	caPath := os.Getenv("PICUS_IT_MYSQL_CA")
	if address == "" || legacy == "" || user == "" || password == "" || caPath == "" {
		t.Skip("requires the MySQL integration fixtures")
	}
	rootOnly(t)
	dir := trustedDir(t)
	passwordFile, caFile := filepath.Join(dir, "password"), filepath.Join(dir, "ca.pem")
	ca, err := os.ReadFile(caPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(passwordFile, []byte(password), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(caFile, ca, 0o600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "connections.yaml")
	if err := writeConnections(file, []connection{
		{Name: "mysql84", Component: "mysql", Address: address, Username: user, PasswordFile: passwordFile, TLS: "verify", CAFile: caFile},
		{Name: "mysql57", Component: "mysql", Address: legacy, Username: user, PasswordFile: passwordFile, TLS: "disable"},
	}); err != nil {
		t.Fatal(err)
	}
	r := skillRunner(SkillToolConfig{Enabled: true, ConnectionsFile: file})
	tool := skilltool.Tool{Name: "mysql_sql", Component: "mysql", Description: "诊断查询",
		Diagnostic: &skilltool.Diagnostic{Protocol: skilltool.ProtocolMySQL}, Params: skilltool.DiagnosticParams(skilltool.ProtocolMySQL)}
	for _, tc := range []struct {
		connection, statement, versions string
		exit                            int
	}{
		{"mysql84", "SHOW SLAVE STATUS", ">=8.4 <8.5", 1},
		{"mysql84", "SHOW REPLICA STATUS", ">=8.4 <8.5", 0},
		{"mysql57", "SHOW SLAVE STATUS", ">=5.7 <5.8", 0},
	} {
		result, err := runSkill(t, r, edgeproto.SkillToolRunParams{Tool: tool, Connection: tc.connection,
			Args: map[string]any{"statement": tc.statement}})
		version, ok := skilltool.DetectedVersion(result.Component, result.Version, result.Traits)
		if err != nil || !ok || !version.Matches(tc.versions) || result.ExitCode != tc.exit {
			t.Fatalf("%s %s: %+v, %v", tc.connection, tc.statement, result, err)
		}
		if tc.exit != 0 && (!strings.HasPrefix(result.Output, "server: ") || !strings.Contains(result.Output, "1064")) {
			t.Fatalf("missing raw MySQL syntax error: %q", result.Output)
		}
	}
}
