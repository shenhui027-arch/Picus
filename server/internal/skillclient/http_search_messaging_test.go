package skillclient

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"picus/internal/skilltool"
)

func TestSearchMessagingVersion(t *testing.T) {
	for _, tc := range []struct{ component, path, body, version, flavor string }{
		{"elasticsearch", "/", `{"version":{"number":"7.17.28"}}`, "7.17.28", "elasticsearch"},
		{"elasticsearch", "/", `{"version":{"number":"8.19.5"}}`, "8.19.5", "elasticsearch"},
		{"elasticsearch", "/", `{"version":{"number":"1.3.20","distribution":"opensearch"}}`, "1.3.20", "opensearch"},
		{"elasticsearch", "/", `{"version":{"number":"2.19.3","distribution":"opensearch"}}`, "2.19.3", "opensearch"},
		{"rabbitmq", "/api/overview", `{"rabbitmq_version":"3.8.34","management_version":"ignore"}`, "3.8.34", ""},
		{"rabbitmq", "/api/overview", `{"rabbitmq_version":"3.12.14"}`, "3.12.14", ""},
		{"rabbitmq", "/api/overview", `{"rabbitmq_version":"4.1.8"}`, "4.1.8", ""},
	} {
		t.Run(tc.component+"/"+tc.version, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != tc.path {
					t.Errorf("unexpected request %s %s", r.Method, r.RequestURI)
				}
				if tc.component == "elasticsearch" && r.URL.Query().Get("filter_path") != skilltool.ElasticsearchInfoFilter+",error.type,error.reason" {
					t.Error("version probe omitted the root projection")
				}
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			target := testTarget(tc.component, server.Listener.Addr().String())
			driver := httpDriver{}
			detected, err := driver.Version(t.Context(), target)
			if err != nil || detected.Raw != tc.version || detected.Traits["flavor"] != tc.flavor {
				t.Fatalf("detected=%+v err=%v", detected, err)
			}
			if _, err := driver.Probe(t.Context(), target); err != nil {
				t.Fatal(err)
			}
			detected = target.ProbedVersion()
			if detected.Raw != tc.version || detected.Traits["flavor"] != tc.flavor {
				t.Fatalf("probe lost version or flavor: %+v", detected)
			}
		})
	}
}

func TestSearchMessagingHTTPStatus(t *testing.T) {
	for _, tc := range []struct {
		name, component, path, body, want string
		query                             map[string]string
		status                            int
		kind                              Kind
	}{
		{"encoded vhost", "rabbitmq", "/api/queues/@default/q.it", `{"name":"q.it"}`, "q.it", nil, 200, ""},
		{"encoded protocol", "rabbitmq", "/api/health/checks/protocol-listener/amqp-ssl", `{"status":"failed","missing":"amqp/ssl"}`, `"http_status":503`, nil, 503, ""},
		{"node memory", "rabbitmq", "/api/nodes/rabbit@host.example", `{"memory":{"total":123}}`, `"memory"`, map[string]string{"memory": "true"}, 200, ""},
		{"alarm result", "rabbitmq", "/api/health/checks/alarms", `{"status":"failed","alarms":[{"resource":"memory"}]}`, `"http_status":503`, nil, 503, ""},
		{"alarm byte limit", "rabbitmq", "/api/health/checks/alarms", `{"status":"failed","reason":"` + strings.Repeat("x", 65<<10) + `"}`, `"http_status":503`, nil, 503, ""},
		{"ordinary 503", "rabbitmq", "/api/overview", `{"status":"failed","reason":"upstream gone"}`, "upstream gone", nil, 503, KindServer},
		{"proxy failure", "rabbitmq", "/api/health/checks/alarms", "service unavailable", "HTTP 503", nil, 503, KindServer},
		{"missing plugin", "rabbitmq", "/api/shovels", `{"error":"not_found","reason":"no plugin"}`, "no plugin", nil, 404, KindServer},
		{"permission failure", "rabbitmq", "/api/overview", `{"error":"not_authorised","reason":"bad user"}`, "bad user", nil, 401, KindAuth},
		{"green cluster", "elasticsearch", "/_cluster/allocation/explain", `{"error":{"type":"illegal_argument_exception","reason":"there are no unassigned shards in this cluster"}}`, `"http_status":400`, map[string]string{
			"filter_path": "index,shard,primary,current_state,unassigned_info,can_allocate,allocate_explanation,node_allocation_decisions,cluster_info",
		}, 400, ""},
		{"snapshot failure", "elasticsearch", "/_snapshot/_all", `{"error":{"type":"repository_exception","reason":"amqp://user:uri-secret@host"}}`, "repository_exception", map[string]string{
			"filter_path": "*.type,*.settings",
		}, 500, KindServer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantPath := tc.path
			switch tc.path {
			case "/api/queues/@default/q.it":
				wantPath = "/api/queues/%2F/q.it"
			case "/api/health/checks/protocol-listener/amqp-ssl":
				wantPath = "/api/health/checks/protocol-listener/amqp%2Fssl"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.EscapedPath() != wantPath {
					t.Errorf("unexpected request %s %s", r.Method, r.RequestURI)
				}
				if strings.HasPrefix(tc.body, "{") {
					w.Header().Set("Content-Type", "application/json")
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			target := testTarget(tc.component, server.Listener.Addr().String())
			var result strings.Builder
			err := (httpDriver{}).Run(t.Context(), target, Call{Request: skilltool.Request{
				HTTP: &skilltool.HTTPRequest{Path: tc.path, Query: tc.query},
			}}, &result)
			text := result.String()
			if tc.kind != "" {
				requireKind(t, err, tc.kind)
				text = err.Error()
			} else if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(text, tc.want) || strings.Contains(text, "uri-secret") {
				t.Fatalf("unexpected diagnostic result: %q", text)
			}
		})
	}
}

type diagnosticTestOutput struct {
	bytes.Buffer
	truncated bool
}

func (o *diagnosticTestOutput) MarkTruncated() { o.truncated = true }

func TestSearchMessagingProjectionAndLimits(t *testing.T) {
	for _, tc := range []struct {
		name, component, path, body string
		query                       map[string]string
		want, absent                []string
		rows                        int
		byteCut, truncated          bool
	}{
		{"tasks", "elasticsearch", "/_tasks", `{"tasks":[{"action":"x","headers":{"X-Opaque-Id":"hidden"},"description":"search body"}]}`, nil,
			[]string{`"headers":"***"`, `"action":"x"`}, []string{"hidden", "search body"}, 2, false, false},
		{"settings", "elasticsearch", "/_cluster/settings", `{"persistent":{"store.password":"hidden","store.credential":"hidden","s3.secret_key":"hidden","s3.key_store":"hidden","store.url":"https://u:uri-secret@example"}}`, nil,
			[]string{`"store.password":"***"`, `"store.credential":"***"`, `"s3.secret_key":"***"`, `"s3.key_store":"***"`, "https://***@example"}, []string{"hidden", "uri-secret"}, 2, false, false},
		{"cat row limit", "elasticsearch", "/_cat/shards", `[{"state":"UNASSIGNED"},{"state":"STARTED"}]`, nil,
			[]string{"UNASSIGNED", "只显示前 1 行"}, []string{"STARTED"}, 1, false, true},
		{"cat byte limit", "elasticsearch", "/_cat/shards", `[{"state":"UNASSIGNED"},{"token":"unfinished-secret`, nil,
			[]string{"UNASSIGNED", "字节上限"}, []string{"unfinished-secret"}, 5, true, true},
		{"text row limit", "elasticsearch", "/_nodes/hot_threads", "first token=hidden\nsecond\n", nil,
			[]string{"first token=***"}, []string{"hidden", "second"}, 1, false, true},
		{"vhost projection", "rabbitmq", "/api/vhosts", `[{"name":"/","metadata":{"text":"private metadata"},"description":"private description","messages":7}]`, nil,
			[]string{`"messages":7`, `"name":"/"`}, []string{"metadata", "description"}, 2, false, false},
		{"federation projection", "rabbitmq", "/api/federation-links", `[{"status":"error","local_channel":{"name":"large channel"},"uri":"amqp://a:uri-secret@host","error":"failed amqp://a:uri-secret@host"}]`, nil,
			[]string{"amqp://***@host", `"status":"error"`}, []string{"uri-secret", "local_channel"}, 2, false, false},
		{"shovel URIs", "rabbitmq", "/api/shovels", `[{"src_uri":"amqp://a:src-secret@source","dest_uri":"amqp://b:dst-secret@dest"}]`, nil,
			[]string{"amqp://***@source", "amqp://***@dest"}, []string{"src-secret", "dst-secret"}, 2, false, false},
		{"page item limit", "rabbitmq", "/api/connections", `{"item_count":2,"total_count":9,"items":[{"name":"first","client_properties":{"password":"hidden"}},{"name":"second"}]}`,
			map[string]string{"page": "1", "columns": "name"}, []string{`"item_count":1`, `"total_count":9`, "first"}, []string{"hidden", "client_properties", "second"}, 1, false, true},
		{"nested limit", "rabbitmq", "/api/queues/@default/q.it", `{"consumer_details":[{"user":"first"},{"user":"second"}]}`, nil,
			[]string{"first"}, []string{"second"}, 1, false, true},
		{"object byte limit", "rabbitmq", "/api/vhosts", `[{"name":"/","description":"unfinished-secret`, nil,
			[]string{"字节上限"}, []string{"unfinished-secret"}, 2, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out diagnosticTestOutput
			target := testTarget(tc.component, "127.0.0.1:1")
			err := writeSearchMessagingHTTP(&out, tc.component, &skilltool.HTTPRequest{Path: tc.path, Query: tc.query},
				httpReply{body: []byte(tc.body), status: http.StatusOK, cut: tc.byteCut}, tc.rows)
			if err := outputError(target, t.Context(), err); err != nil || out.truncated != tc.truncated {
				t.Fatalf("output=%q truncated=%t err=%v", out.String(), out.truncated, err)
			}
			for _, want := range tc.want {
				if !strings.Contains(out.String(), want) {
					t.Errorf("missing %q in %q", want, out.String())
				}
			}
			for _, absent := range tc.absent {
				if strings.Contains(out.String(), absent) {
					t.Errorf("unexpected %q in %q", absent, out.String())
				}
			}
		})
	}
}

func TestSearchMessagingErrorBound(t *testing.T) {
	request := &skilltool.HTTPRequest{Path: "/api/queues"}
	reply := httpReply{status: 400, body: []byte(`{"error":"invalid_pagination_parameters","reason":"amqp://user:uri-secret@broker ` + strings.Repeat("字", 2000) + `"}`)}
	text := searchMessagingErrorText("rabbitmq", request, reply)
	if len(text) > 4<<10 || !strings.Contains(text, "invalid_pagination_parameters") || strings.Contains(text, "uri-secret") {
		t.Fatalf("invalid error preview length=%d", len(text))
	}
}
