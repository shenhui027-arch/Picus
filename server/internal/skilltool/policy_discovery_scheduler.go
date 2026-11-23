package skilltool

import "strings"

const (
	NacosContext            = "/nacos"
	NacosLegacyState        = NacosContext + "/v1/console/server/state"
	NacosAdminState         = NacosContext + "/v3/admin/core/state"
	EurekaStatus            = "/eureka/status"
	DolphinSchedulerContext = "/dolphinscheduler"
	DolphinHealth           = DolphinSchedulerContext + "/actuator/health"
	DolphinWorkflowCount    = DolphinSchedulerContext + "/projects/analysis/workflow-state-count"

	nacosName      = "^[A-Za-z0-9_.:@-]{1,128}$"
	nacosNamespace = "^[A-Za-z0-9_-]{0,64}$"
	eurekaApp      = "^[A-Z0-9][A-Z0-9_.-]{0,63}$"
	eurekaInstance = "^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$"
	eurekaVIP      = "^[a-z0-9][a-z0-9_.-]{0,63}$"

	// 白名单中最长的指标名为 33 个字符，嵌套重复须符合 Go 正则的上限。
	dolphinNames = "^[a-z][a-z0-9_]{0,32}(,[a-z][a-z0-9_]{0,32}){0,19}$"
	dolphinDate  = "^[0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2}:[0-9]{2}$"
)

func nacosHTTP() *HTTPSpec {
	const (
		old      = NacosContext + "/v1"
		v2       = NacosContext + "/v2"
		v3       = NacosContext + "/v3/admin"
		pageNo   = "^[1-9][0-9]{0,3}$"
		pageSize = "^([1-9][0-9]?|1[0-9]{2}|200)$"
		boolean  = "^(true|false)$"
	)
	return &HTTPSpec{Auth: HTTPAuthAccessToken, ProbePath: NacosLegacyState, ProbeFallbacks: []string{NacosAdminState},
		Routes: []HTTPRoute{
			{Path: NacosLegacyState},
			{Path: NacosAdminState},
			{Path: old + "/console/health/readiness"},
			{Path: old + "/console/health/liveness"},
			{Path: v3 + "/core/state/readiness"},
			{Path: v3 + "/core/state/liveness"},
			{Path: old + "/core/cluster/nodes"},
			{Path: v2 + "/core/cluster/node/self"},
			{Path: v2 + "/core/cluster/node/self/health"},
			{Path: v3 + "/core/cluster/node/list"},
			{Path: v3 + "/core/cluster/node/self"},
			{Path: old + "/ns/operator/metrics", Query: map[string]string{"onlyStatus": "^false$"}, Required: []string{"onlyStatus"}},
			{Path: v3 + "/ns/ops/metrics", Query: map[string]string{"onlyStatus": "^false$"}, Required: []string{"onlyStatus"}},
			{Path: old + "/ns/catalog/services", Query: map[string]string{"pageNo": pageNo, "pageSize": pageSize, "serviceNameParam": nacosName, "groupNameParam": nacosName, "namespaceId": nacosNamespace, "hasIpCount": boolean},
				Required: []string{"pageNo", "pageSize"}},
			{Path: v3 + "/ns/service/list", Query: map[string]string{"pageNo": pageNo, "pageSize": pageSize, "serviceNameParam": nacosName, "groupNameParam": nacosName, "namespaceId": nacosNamespace},
				Required: []string{"pageNo", "pageSize"}},
			{Path: old + "/ns/service/list", Query: map[string]string{"pageNo": pageNo, "pageSize": pageSize, "groupName": nacosName, "namespaceId": nacosNamespace},
				Required: []string{"pageNo", "pageSize"}},
			{Path: old + "/ns/instance/list", Query: map[string]string{"serviceName": nacosName, "groupName": nacosName, "namespaceId": nacosNamespace, "clusters": nacosName, "healthyOnly": boolean},
				Required: []string{"serviceName"}},
			{Path: v3 + "/ns/instance/list", Query: map[string]string{"serviceName": nacosName, "groupName": nacosName, "namespaceId": nacosNamespace, "clusterName": nacosName},
				Required: []string{"serviceName"}},
			{Path: old + "/ns/catalog/instances", Query: map[string]string{"pageNo": pageNo, "pageSize": pageSize, "serviceName": nacosName, "clusterName": nacosName},
				Required: []string{"serviceName", "clusterName", "pageNo", "pageSize"}},
			{Path: old + "/ns/service", Query: map[string]string{"serviceName": nacosName, "groupName": nacosName, "namespaceId": nacosNamespace}, Required: []string{"serviceName"}},
			{Path: v3 + "/ns/service", Query: map[string]string{"serviceName": nacosName}, Required: []string{"serviceName"}},
			{Path: old + "/ns/operator/switches"},
			{Path: v3 + "/ns/ops/switches"},
			{Path: v2 + "/core/loader/cluster"},
			{Path: v3 + "/core/loader/cluster"},
			{Path: v2 + "/ns/client/list"},
			{Path: v3 + "/ns/client/list"},
			{Path: old + "/ns/service/subscribers", Query: map[string]string{"serviceName": nacosName}, Required: []string{"serviceName"}},
			{Path: v3 + "/ns/service/subscribers", Query: map[string]string{"serviceName": nacosName}, Required: []string{"serviceName"}},
			{Path: old + "/console/namespaces"},
			{Path: v3 + "/core/namespace/list"},
			{Path: NacosContext + "/actuator/health"},
		}}
}

func eurekaHTTP() *HTTPSpec {
	return &HTTPSpec{Auth: HTTPAuthBasic, ProbePath: EurekaStatus, Routes: []HTTPRoute{
		{Path: "/actuator/health"},
		{Path: "/actuator/metrics/{name}", Segments: map[string]string{"name": "^(jvm[.]memory[.]used|jvm[.]threads[.]live|process[.]cpu[.]usage|system[.]cpu[.]usage|http[.]server[.]requests)$"}},
		{Path: "/eureka/apps"},
		{Path: "/eureka/v2/apps"},
		{Path: "/eureka/apps/delta"},
		{Path: "/eureka/apps/{app}", Segments: map[string]string{"app": eurekaApp}},
		{Path: "/eureka/apps/{app}/{id}", Segments: map[string]string{"app": eurekaApp, "id": eurekaInstance}},
		{Path: "/eureka/instances/{id}", Segments: map[string]string{"id": eurekaInstance}},
		{Path: "/eureka/{kind}/{vip}", Segments: map[string]string{"kind": "^(vips|svips)$", "vip": eurekaVIP}},
		{Path: EurekaStatus},
		{Path: "/"},
	}}
}

const dolphinMetricNames = "jvm.memory.used|jvm.threads.live|process.cpu.usage|system.cpu.usage|hikaricp.connections.active|hikaricp.connections.pending|hikaricp.connections.max|ds.task.running|ds.task.prepared|ds.alert.pending|ds.worker.full.submit.queue.count|ds.worker.overload.count|ds.master.overload.count|ds.workflow.instance.running"

func dolphinSchedulerHTTP() *HTTPSpec {
	const base = DolphinSchedulerContext
	dates := map[string]string{"startDate": dolphinDate, "endDate": dolphinDate}
	return &HTTPSpec{Auth: HTTPAuthToken, ProbePath: DolphinHealth, Routes: []HTTPRoute{
		{Path: DolphinHealth},
		{Path: base + "/actuator/metrics/{name}", Segments: map[string]string{"name": "^(" + strings.ReplaceAll(dolphinMetricNames, ".", "[.]") + ")$"}},
		{Path: base + "/actuator/prometheus", Query: map[string]string{"includedNames": dolphinNames}, Required: []string{"includedNames"}},
		{Path: base + "/monitor/{kind}", Segments: map[string]string{"kind": "^(masters|workers|databases|MASTER|WORKER|ALERT_SERVER)$"}},
		{Path: base + "/worker-groups/all"},
		{Path: base + "/worker-groups", Query: map[string]string{"pageNo": "^[1-9][0-9]{0,2}$", "pageSize": "^([1-9][0-9]?|100)$"}, Required: []string{"pageNo", "pageSize"}},
		{Path: base + "/projects/analysis/queue-count"},
		{Path: base + "/projects/analysis/command-state-count"},
		{Path: base + "/projects/analysis/task-state-count", Query: dates},
		{Path: base + "/projects/analysis/process-state-count", Query: dates},
		{Path: DolphinWorkflowCount, Query: dates},
	}, checkQuery: checkDolphinMetricSubset}
}

func checkDolphinMetricSubset(route string, query map[string]string) *Violation {
	if route != DolphinSchedulerContext+"/actuator/prometheus" {
		return nil
	}
	names := "|" + strings.ReplaceAll(dolphinMetricNames, ".", "_") + "|"
	for name := range strings.SplitSeq(query["includedNames"], ",") {
		if !strings.Contains(names, "|"+name+"|") {
			return refuseRequest("http.path", "http.query.includedNames", "指标名不在允许的范围内")
		}
	}
	return nil
}

// HTTPContextPath 校验连接登记的 Web 前缀。请求仍以组件的固定路径通过白名单。
func HTTPContextPath(component, configured string) (string, bool) {
	var standard string
	switch component {
	case "nacos":
		standard = NacosContext
	case "eureka":
		standard = ""
	case "dolphinscheduler":
		standard = DolphinSchedulerContext
	default:
		return "", configured == ""
	}
	if configured == "" {
		return standard, true
	}
	if configured == "/" {
		return "", true
	}
	return configured, safeHTTPPath(configured) && matchHTTPPattern("^(/[A-Za-z0-9][A-Za-z0-9_.-]*)+$", configured) && len(configured) <= 128
}
