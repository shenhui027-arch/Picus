package skilltool

import (
	"strings"
	"testing"
)

func TestDiscoverySchedulerRoutes(t *testing.T) {
	const ns = NacosContext + "/v1/ns"
	const ds = DolphinSchedulerContext
	cases := []struct {
		component, path string
		query           map[string]string
		allowed         bool
	}{
		{"nacos", ns + "/instance/list", map[string]string{"serviceName": "DEFAULT_GROUP@@orders", "healthyOnly": "true"}, true},
		{"nacos", ns + "/instance/list", map[string]string{"serviceName": "orders", "app": "test"}, false},
		{"nacos", ns + "/catalog/services", map[string]string{"pageNo": "9999", "pageSize": "200"}, true},
		{"nacos", ns + "/catalog/services", map[string]string{"pageNo": "1", "pageSize": "201"}, false},
		{"nacos", ns + "/catalog/services", map[string]string{"pageNo": "1"}, false},
		{"nacos", ns + "/operator/metrics", map[string]string{"onlyStatus": "false"}, true},
		{"nacos", ns + "/operator/metrics", nil, false},
		{"nacos", NacosAdminState, map[string]string{"accessToken": "no"}, false},
		{"nacos", NacosContext + "/v1/cs/configs", nil, false},
		{"nacos", NacosContext + "/v3/admin/config", nil, false},
		{"nacos", NacosContext + "/v2/core/loader/reloadCurrent", nil, false},
		{"nacos", NacosContext + "/v1/console/namespaces", map[string]string{"show": "all"}, false},
		{"eureka", "/eureka/apps/delta", nil, true},
		{"eureka", "/eureka/apps/ORDERS/host:orders:8080", nil, true},
		{"eureka", "/eureka/svips/orders", nil, true},
		{"eureka", "/eureka/apps/foo", nil, false},
		{"eureka", "/eureka/apps/ORDERS/host%2Fadmin", nil, false},
		{"eureka", "/eureka/apps/ORDERS/../x", nil, false},
		{"eureka", "/eureka/apps/ORDERS/host/status", nil, false},
		{"eureka", "/actuator/env", nil, false},
		{"eureka", "/actuator/metrics/jvm.memory.used", map[string]string{"tag": "id:x"}, false},
		{"dolphinscheduler", ds + "/monitor/ALERT_SERVER", nil, true},
		{"dolphinscheduler", ds + "/worker-groups", map[string]string{"pageNo": "1", "pageSize": "101"}, false},
		{"dolphinscheduler", DolphinWorkflowCount, map[string]string{"startDate": "2026-01-02 03:04:05"}, true},
		{"dolphinscheduler", ds + "/projects/analysis/queue-count", map[string]string{"projectCode": "1"}, false},
		{"dolphinscheduler", ds + "/actuator/metrics/jvmXmemoryXused", nil, false},
		{"dolphinscheduler", ds + "/actuator/prometheus", map[string]string{"includedNames": "hikaricp_connections_pending,ds_alert_pending"}, true},
		{"dolphinscheduler", ds + "/actuator/prometheus", map[string]string{"includedNames": strings.Repeat("ds_alert_pending,", 20) + "ds_alert_pending"}, false},
		{"dolphinscheduler", ds + "/actuator/prometheus", map[string]string{"includedNames": "all_metrics"}, false},
		{"dolphinscheduler", ds + "/actuator/prometheus", nil, false},
		{"dolphinscheduler", ds + "/actuator/env", nil, false},
		{"dolphinscheduler", ds + "/actuator/beans", nil, false},
		{"dolphinscheduler", ds + "/projects/12/task-instances", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.component+tc.path, func(t *testing.T) {
			request := Request{HTTP: &HTTPRequest{Path: tc.path, Query: tc.query}}
			if v := CheckRequest(tc.component, request); (v == nil) != tc.allowed {
				t.Fatalf("allowed=%t, want %t: %v", v == nil, tc.allowed, v)
			}
		})
	}
}

func TestRegisteredDiscoveryContext(t *testing.T) {
	for _, tc := range []struct {
		component, configured, want string
		ok                          bool
	}{
		{"nacos", "", "/nacos", true},
		{"eureka", "/ops/registry", "/ops/registry", true},
		{"dolphinscheduler", "/", "", true},
		{"eureka", "//remote", "", false},
		{"eureka", "/ops/../admin", "", false},
		{"nacos", "/ops?accessToken=x", "", false},
		{"dolphinscheduler", "/a%2Fb", "", false},
		{"nginx", "/unrelated", "", false},
	} {
		if got, ok := HTTPContextPath(tc.component, tc.configured); ok != tc.ok || ok && got != tc.want {
			t.Errorf("%s %q: %q, %t", tc.component, tc.configured, got, ok)
		}
	}
}

func TestEurekaInstanceParameterRenders(t *testing.T) {
	request := Request{HTTP: &HTTPRequest{Path: "/eureka/apps/{{app}}/{{id}}"}}
	for _, tc := range []struct {
		id      string
		allowed bool
	}{
		{"host:orders:8080", true},
		{strings.Repeat("a", 128), true},
		{strings.Repeat("a", 129), false},
		{"host/actuator", false},
		{"host%2Factuator", false},
	} {
		rendered, err := RenderRequest("eureka", request, map[string]string{"app": "ORDERS", "id": tc.id})
		allowed := err == nil && CheckOperationRequest("eureka", rendered) == nil
		if allowed != tc.allowed {
			t.Errorf("instance %q allowed=%t, want %t: %v", tc.id, allowed, tc.allowed, err)
		}
	}
}
