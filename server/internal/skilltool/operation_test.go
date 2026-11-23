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
	rendered, err := RenderRequest("postgres", r, values)
	if err != nil || rendered.SQL.Database != "postgres" || !strings.Contains(rendered.SQL.Statement, "'max_connections' LIMIT 30") ||
		!strings.Contains(r.SQL.Statement, "{{name}}") {
		t.Fatalf("rendered %+v: %v", rendered.SQL, err)
	}
	for _, bad := range []Request{
		{SQL: &SQLRequest{Statement: "SELECT {{address}}"}},
		{Redis: []string{"INFO", "{{bad"}},
		{HTTP: &HTTPRequest{Path: "/test/{{param}}"}},
	} {
		if _, err := RenderRequest("rabbitmq", bad, map[string]string{"param": "with spaces"}); err == nil {
			t.Errorf("accepted invalid substitution %+v", bad)
		}
	}
	optional := Request{Kafka: &KafkaRequest{Type: "log_dirs", Params: map[string]string{"broker": "{{broker}}", "topic": "test"}}}
	got, err := RenderRequest("kafka", optional, nil)
	if err != nil || !maps.Equal(got.Kafka.Params, map[string]string{"topic": "test"}) || len(optional.Kafka.Params) != 2 {
		t.Fatalf("optional argument: %+v %v", got.Kafka, err)
	}
}

func TestRabbitMQOperationPath(t *testing.T) {
	request := Request{HTTP: &HTTPRequest{Path: "/api/queues/{{vhost}}/{{queue}}"}}
	tool := Tool{Name: "queue_detail", Component: "rabbitmq",
		Params: []Param{
			{Name: "vhost", Type: TypeString, Pattern: rabbitVhost, Default: RabbitMQDefaultVhost},
			{Name: "queue", Type: TypeString, Pattern: rabbitQueue, Required: true},
		},
		Op: &Operation{Name: "queue_detail", Variants: []Variant{{Request: request}}},
	}
	if v := CheckReadOnly(tool); v != nil {
		t.Fatal(v)
	}
	queue := "jobs:" + strings.Repeat("q", 250)
	values, err := CheckArgs(tool, map[string]any{"queue": queue})
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := RenderRequest("rabbitmq", request, values)
	if err != nil || rendered.HTTP.Path != "/api/queues/@default/"+queue {
		t.Fatalf("rendered request = %+v, err = %v", rendered.HTTP, err)
	}
	if v := CheckOperationRequest("rabbitmq", rendered); v != nil {
		t.Fatal(v)
	}
	for _, bad := range []string{
		".", "..", "a..b", "../q", "q/bindings", "%2e%2e", "%2F", "q?x", "q#x", "q\n", strings.Repeat("q", 256),
	} {
		values["queue"] = bad
		if _, err := RenderRequest("rabbitmq", request, values); err == nil {
			t.Errorf("rendered unsafe queue %q", bad)
		}
	}
	for _, bad := range []string{"/", "%2F", "tenant/child"} {
		if _, err := CheckArgs(tool, map[string]any{"queue": "jobs", "vhost": bad}); err == nil {
			t.Errorf("accepted raw vhost %q", bad)
		}
	}
	node := Request{HTTP: &HTTPRequest{Path: "/api/nodes/{{node}}"}}
	rendered, err = RenderRequest("rabbitmq", node, map[string]string{"node": "rabbit@host.example"})
	if err != nil || rendered.HTTP.Path != "/api/nodes/rabbit@host.example" {
		t.Fatalf("rendered node request = %+v, err = %v", rendered.HTTP, err)
	}
	for _, bad := range []string{"{{node}}", "/api/nodes/prefix-{{node}}", "/api/nodes/{{node}}-suffix", "/api/{{node}}/prefix-{{node}}"} {
		node.HTTP.Path = bad
		if _, err := RenderRequest("rabbitmq", node, map[string]string{"node": "rabbit@host.example"}); err == nil {
			t.Errorf("accepted non-segment placeholder in %q", bad)
		}
	}
}

func TestRabbitMQOperationPathChecksIntAndEnum(t *testing.T) {
	port := Request{HTTP: &HTTPRequest{Path: "/api/health/checks/port-listener/{{port}}"}}
	if v := checkOperationVariant("rabbitmq", port, map[string]Param{
		"port": {Type: TypeInt, Required: true, Min: 1, Max: 65536},
	}); v == nil || v.Rule != "http.path" {
		t.Fatalf("invalid port upper bound: %+v", v)
	}
	protocol := Request{HTTP: &HTTPRequest{Path: "/api/health/checks/protocol-listener/{{protocol}}"}}
	if v := checkOperationVariant("rabbitmq", protocol, map[string]Param{
		"protocol": {Type: TypeEnum, Required: true, Values: []string{"amqp-ssl", "unknown"}},
	}); v == nil || v.Rule != "http.path" {
		t.Fatalf("invalid listener protocol: %+v", v)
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
