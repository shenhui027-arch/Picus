package skilltool

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestRenderRequest(t *testing.T) {
	r := Request{SQL: &SQLRequest{
		Statement: "SELECT * FROM pg_settings WHERE name = '{{name}}' LIMIT {{limit}}",
		Database:  "{{database}}",
	}}
	values := map[string]string{"name": "max_connections", "limit": "30", "database": "postgres"}
	rendered, err := RenderRequest(r, values)
	if err != nil || rendered.SQL.Database != "postgres" || !strings.Contains(rendered.SQL.Statement, "'max_connections' LIMIT 30") ||
		!strings.Contains(r.SQL.Statement, "{{name}}") {
		t.Fatalf("rendered %+v: %v", rendered.SQL, err)
	}
	for _, bad := range []Request{
		{SQL: &SQLRequest{Statement: "SELECT {{address}}"}},
		{Redis: []string{"INFO", "{{bad"}},
		{HTTP: &HTTPRequest{Path: "/test/{{param}}"}},
	} {
		if _, err := RenderRequest(bad, map[string]string{"param": "with spaces"}); err == nil {
			t.Errorf("accepted invalid substitution %+v", bad)
		}
	}
	optional := Request{Kafka: &KafkaRequest{Type: "log_dirs", Params: map[string]string{"broker": "{{broker}}", "topic": "test"}}}
	got, err := RenderRequest(optional, nil)
	if err != nil || !maps.Equal(got.Kafka.Params, map[string]string{"topic": "test"}) || len(optional.Kafka.Params) != 2 {
		t.Fatalf("optional argument: %+v %v", got.Kafka, err)
	}
}

func TestDiagnosticRequest(t *testing.T) {
	r, err := DiagnosticRequest(ProtocolRedis, map[string]string{"command": `  CONFIG GET "pattern with spaces \"and quotes\""  `})
	if err != nil || !slices.Equal(r.Redis, []string{"CONFIG", "GET", `pattern with spaces "and quotes"`}) {
		t.Fatalf("Redis args = %q, %v", r.Redis, err)
	}
	if _, err := DiagnosticRequest(ProtocolRedis, map[string]string{"command": `CONFIG GET "not closed`}); err == nil {
		t.Fatal("accepted an unclosed quote")
	}
	if _, err := DiagnosticRequest(ProtocolKafka, map[string]string{"request": "list_topics", "group": "extra"}); err == nil {
		t.Fatal("accepted a parameter for a different Kafka type")
	}
	r, err = DiagnosticRequest(ProtocolHTTP, map[string]string{"path": "/pd/api/v1/stores", "query": "limit=10&state=Up"})
	if err != nil || !maps.Equal(r.HTTP.Query, map[string]string{"limit": "10", "state": "Up"}) {
		t.Fatalf("HTTP query = %+v, %v", r.HTTP, err)
	}
	for _, query := range []string{"a=1&a=2", "a", "a="} {
		if _, err := DiagnosticRequest(ProtocolHTTP, map[string]string{"query": query}); err == nil {
			t.Errorf("accepted query %q", query)
		}
	}
}

func TestCheckReadOnlyExpandsOperations(t *testing.T) {
	tool := Tool{Name: "diag_query", Component: ComponentMySQL, Description: "查询指标",
		Params: []Param{{Name: "schema", Type: TypeEnum, Required: true, Values: []string{"information_schema", "performance_schema"}},
			{Name: "limit", Type: TypeInt, Min: 1, Max: 100, Default: "1"}},
		Op: &Operation{Name: "diag_query", Variants: []Variant{{Versions: ">=8", Request: Request{SQL: &SQLRequest{
			Statement: "SELECT * FROM {{schema}}.tables LIMIT {{limit}}",
		}}}}},
	}
	if problems := Check(Manifest{Version: ManifestVersion, Tools: []Tool{tool}}); len(problems) != 0 {
		t.Fatal(problems)
	}
	if v := CheckReadOnly(tool); v != nil {
		t.Fatal(v)
	}
	tool.Params[0].Values = append(tool.Params[0].Values, "private")
	if v := CheckReadOnly(tool); v == nil || v.Rule != "sql.source" || v.Field != "op.variants[0].sql" {
		t.Fatalf("enum variant: %+v", v)
	}
	tool = Tool{Name: "slow_log", Component: ComponentRedis, Description: "查慢日志",
		Params: []Param{{Name: "count", Type: TypeInt, Min: 1, Max: 129, Default: "1"}},
		Op:     &Operation{Name: "slow_log", Variants: []Variant{{Request: Request{Redis: []string{"SLOWLOG", "GET", "{{count}}"}}}}},
	}
	if v := CheckReadOnly(tool); v == nil || v.Rule != "redis.expensive" {
		t.Fatalf("integer upper bound: %+v", v)
	}
}

func TestTextIsDiagnosticOnly(t *testing.T) {
	tool := Tool{Name: "redis_command", Component: ComponentRedis, Description: "查看状态",
		Params: DiagnosticParams(ProtocolRedis), Diagnostic: &Diagnostic{Protocol: ProtocolRedis}}
	if problems := Check(Manifest{Version: ManifestVersion, Tools: []Tool{tool}}); len(problems) != 0 {
		t.Fatal(problems)
	}
	args := map[string]any{"command": "CONFIG GET \"配置 *\""}
	if _, err := CheckArgs(tool, args); err != nil {
		t.Fatal(err)
	}
	args["command"] = "INFO\n"
	if _, err := CheckArgs(tool, args); err == nil {
		t.Fatal("accepted a control character in text")
	}
	tool.Diagnostic = nil
	tool.Command = &Command{Programs: []string{"redis-cli"}, Args: []string{"{{command}}"}}
	if problems := Check(Manifest{Version: ManifestVersion, Tools: []Tool{tool}}); len(problems) == 0 {
		t.Fatal("accepted text in a command")
	}
}
