package skilltool

import (
	"slices"
	"strings"
)

const (
	NginxStatusRoute    = "/nginx_status"
	HAProxyCSVRoute     = "/stats/csv"
	HAProxyProcessRoute = "/stats/process"
)

func registerS2BComponents(registry map[string]ComponentInfo) map[string]ComponentInfo {
	registry["clickhouse"] = ComponentInfo{Name: "clickhouse", Protocol: ProtocolClickHouse, TLS: true,
		Traits: map[string][]string{"session_readonly": {"0", "1", "2"}, "replicated": {"yes", "no"}},
		HTTP: &HTTPSpec{Auth: HTTPAuthCredentials, Routes: []HTTPRoute{
			{Path: "/ping"},
			{Path: "/replicas_status", Query: map[string]string{"verbose": "^1$"}},
		}},
	}
	registry["nginx"] = ComponentInfo{Name: "nginx", Protocol: ProtocolHTTP, TLS: true, HTTP: &HTTPSpec{
		Auth: HTTPAuthCredentials, ProbePath: NginxStatusRoute, VersionHeader: "Server",
		VersionPattern: `^nginx/([0-9]+\.[0-9]+\.[0-9]+)(?:$|[ \t])`,
		Routes:         []HTTPRoute{{Path: NginxStatusRoute}},
	}}
	registry["haproxy"] = ComponentInfo{Name: "haproxy", Protocol: ProtocolHTTP, TLS: true, HTTP: &HTTPSpec{
		Auth: HTTPAuthCredentials, ProbePath: HAProxyProcessRoute,
		VersionPattern: `HAProxy version ([0-9]+\.[0-9]+\.[0-9]+)`,
		Routes: []HTTPRoute{
			{Path: HAProxyCSVRoute, Query: map[string]string{"scope": httpIdentifier}},
			{Path: HAProxyProcessRoute},
		},
	}}
	registry["elasticsearch"] = ComponentInfo{Name: "elasticsearch", Protocol: ProtocolHTTP, TLS: true,
		Traits: map[string][]string{"flavor": {"elasticsearch", "opensearch"}}, HTTP: elasticsearchHTTP()}
	registry["rabbitmq"] = ComponentInfo{Name: "rabbitmq", Protocol: ProtocolHTTP, TLS: true, HTTP: rabbitMQHTTP()}
	registry["nacos"] = ComponentInfo{Name: "nacos", Protocol: ProtocolHTTP, TLS: true, HTTP: nacosHTTP()}
	registry["eureka"] = ComponentInfo{Name: "eureka", Protocol: ProtocolHTTP, TLS: true,
		Traits: map[string][]string{"eureka_major": {"1", "2"}}, HTTP: eurekaHTTP()}
	registry["dolphinscheduler"] = ComponentInfo{Name: "dolphinscheduler", Protocol: ProtocolHTTP, TLS: true,
		Traits: map[string][]string{"major_minor": {"3.1", "3.2", "3.3"}}, HTTP: dolphinSchedulerHTTP()}
	registry["mysqlrouter"] = ComponentInfo{Name: "mysqlrouter", Protocol: ProtocolHTTP, TLS: true,
		Traits: map[string][]string{"rest_connection_pool": {"yes", "no"}}, HTTP: mysqlRouterHTTP()}
	registry["orchestrator"] = ComponentInfo{Name: "orchestrator", Protocol: ProtocolHTTP, TLS: true,
		Traits: map[string][]string{"raft": {"yes", "no"}}, HTTP: orchestratorHTTP()}
	return registry
}

// StatusEndpoint 返回登记状态页的路径与原始查询标记。诊断参数不参与解析。
func StatusEndpoint(component, statusPath, statsURI string) (path, query string, valid bool) {
	switch component {
	case "nginx":
		if statsURI != "" {
			return "", "", false
		}
		path = statusPath
		if path == "" {
			path = NginxStatusRoute
		}
		valid = matchHTTPPattern(`^/[A-Za-z0-9][A-Za-z0-9_./-]{0,63}$`, path)
	case "haproxy":
		if statusPath != "" {
			return "", "", false
		}
		uri := statsURI
		if uri == "" {
			uri = "/stats"
		}
		path, query, _ = strings.Cut(uri, "?")
		valid = matchHTTPPattern(`^/[A-Za-z0-9_./-]{0,63}(\?stats)?$`, uri)
	default:
		return "", "", statusPath == "" && statsURI == ""
	}
	return path, query, valid && safeHTTPPath(path) && !slices.Contains(strings.Split(path, "/"), ".")
}
