package skilltool

import (
	"strconv"
	"strings"
)

const (
	MySQLRouterPrefix  = "/api/20190715"
	MySQLRouterStatus  = MySQLRouterPrefix + "/router/status"
	MySQLRouterPool    = MySQLRouterPrefix + "/connection_pool"
	OrchestratorHealth = "/api/health"

	routerName                 = `^[A-Za-z0-9_.-]{1,64}$`
	orchestratorHost           = `^[A-Za-z0-9_.-]{1,128}$`
	orchestratorCluster        = `^[A-Za-z0-9_.:-]{1,160}$`
	orchestratorSearch         = `^[A-Za-z0-9_.:-]{1,64}$`
	orchestratorUID            = `^[0-9]{10,20}:[0-9a-f]{64}$`
	orchestratorInstanceRoutes = "instance instance-replicas in-maintenance recently-active-instance-recovery replication-analysis/instance audit/instance"
)

func mysqlRouterHTTP() *HTTPSpec {
	const base = MySQLRouterPrefix
	name := map[string]string{"name": routerName}
	return &HTTPSpec{Auth: HTTPAuthBasic, ProbePath: MySQLRouterStatus, VersionPath: MySQLRouterStatus, VersionField: "version",
		Routes: []HTTPRoute{
			{Path: MySQLRouterStatus},
			{Path: base + "/routes"},
			{Path: base + "/routes/{name}/{view}", Segments: map[string]string{
				"name": routerName, "view": "^(status|config|health|destinations|connections|blockedHosts)$",
			}},
			{Path: base + "/routing/status"},
			{Path: base + "/metadata"},
			{Path: base + "/metadata/{name}/status", Segments: name},
			{Path: base + "/metadata/{name}/config", Segments: name},
			{Path: MySQLRouterPool},
			{Path: MySQLRouterPool + "/{name}/status", Segments: name},
			{Path: MySQLRouterPool + "/{name}/config", Segments: name},
			{Path: base + "/routing/guidelines"},
			{Path: base + "/swagger.json"},
		}}
}

func orchestratorHTTP() *HTTPSpec {
	// 只登记核实过的读取路径。有写入、目标探测或回显凭据行为的 GET 一律拒绝。
	routes := []HTTPRoute{
		{Path: "/api/{view}", Segments: map[string]string{
			"view": "^(clusters|clusters-info|masters|problems|replication-analysis|replication-analysis-changelog|audit-failure-detection|blocked-recoveries|check-global-recoveries|automated-recovery-filters|downtimed|maintenance|audit|health|status|leader-check|lb-check|raft-state|raft-leader|raft-peers|raft-health|raft-status)$",
		}},
		{Path: "/api/search", Query: map[string]string{"s": orchestratorSearch}, Required: []string{"s"}},
		{Path: "/api/search/{text}", Segments: map[string]string{"text": orchestratorSearch}},
	}
	cluster := map[string]string{"cluster": orchestratorCluster}
	instance := map[string]string{"host": orchestratorHost, "port": "^[1-9][0-9]{0,4}$"}
	withSegment := func(path, name, pattern string) HTTPRoute {
		return HTTPRoute{Path: path, Segments: map[string]string{name: pattern}}
	}
	for _, path := range strings.Fields("cluster cluster-info master topology problems replication-analysis downtimed active-cluster-recovery recently-active-cluster-recovery blocked-recoveries/cluster") {
		routes = append(routes, HTTPRoute{Path: "/api/" + path + "/{cluster}", Segments: cluster})
	}
	for _, path := range strings.Fields(orchestratorInstanceRoutes) {
		routes = append(routes, HTTPRoute{Path: "/api/" + path + "/{host}/{port}", Segments: instance})
	}
	const page = "^(0|[1-9][0-9]{0,2}|1000)$"
	const id = "^[1-9][0-9]{0,9}$"
	routes = append(routes,
		withSegment("/api/audit/{page}", "page", page),
		HTTPRoute{Path: "/api/audit/instance/{host}/{port}/{page}", Segments: map[string]string{
			"host": orchestratorHost, "port": instance["port"], "page": page,
		}},
		withSegment("/api/audit-failure-detection/{page}", "page", page),
		withSegment("/api/audit-failure-detection/id/{id}", "id", id),
		withSegment("/api/audit-recovery-steps/{uid}", "uid", orchestratorUID),
	)
	for _, route := range []HTTPRoute{
		{Path: "/api/audit-recovery"},
		withSegment("/api/audit-recovery/{page}", "page", page),
		withSegment("/api/audit-recovery/id/{id}", "id", id),
		withSegment("/api/audit-recovery/uid/{uid}", "uid", orchestratorUID),
		{Path: "/api/audit-recovery/cluster/{cluster}", Segments: cluster},
		{Path: "/api/audit-recovery/cluster/{cluster}/{page}", Segments: map[string]string{"cluster": orchestratorCluster, "page": page}},
	} {
		route.Query = map[string]string{"unacknowledged": "^true$"}
		routes = append(routes, route)
	}
	for _, metric := range strings.Fields("discovery-metrics discovery-queue-metrics backend-query-metrics write-buffer-metrics") {
		routes = append(routes, withSegment("/api/"+metric+"-aggregated/{seconds}", "seconds", `^(?:[1-9][0-9]?|[1-5][0-9]{2}|600)$`))
	}
	return &HTTPSpec{Auth: HTTPAuthBasic, ProbePath: OrchestratorHealth, VersionPath: OrchestratorHealth,
		Routes: routes, checkPath: orchestratorPath}
}

func orchestratorPath(path string) bool {
	_, port, instance := OrchestratorInstancePath(path)
	if instance {
		return port > 0 && port <= 65535
	}
	for _, prefix := range []string{"/api/audit-recovery/id/", "/api/audit-failure-detection/id/"} {
		if raw, ok := strings.CutPrefix(path, prefix); ok {
			id, err := strconv.ParseUint(raw, 10, 32)
			return err == nil && id >= 1 && id <= 1<<31
		}
	}
	return true
}

// OrchestratorInstancePath 提取需要用已发现拓扑核实的实例参数。
func OrchestratorInstancePath(path string) (host string, port int, instance bool) {
	for _, prefix := range strings.Fields(orchestratorInstanceRoutes) {
		if tail, ok := strings.CutPrefix(path, "/api/"+prefix+"/"); ok {
			host, tail, _ = strings.Cut(tail, "/")
			portText, _, _ := strings.Cut(tail, "/")
			port, _ = strconv.Atoi(portText)
			return host, port, true
		}
	}
	return "", 0, false
}
