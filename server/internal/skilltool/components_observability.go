package skilltool

const (
	httpBool       = "^(true|false)$"
	httpLimit200   = "^([1-9][0-9]?|1[0-9]{2}|200)$"
	httpSeconds    = "^(0|[1-9][0-9]{0,3}|[1-7][0-9]{4}|8[0-5][0-9]{3}|86[0-3][0-9]{2}|86400)$"
	httpIdentifier = "^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$"
	scrapePoolName = "^[A-Za-z0-9_.:/-]{1,128}$"
	promQLPattern  = "^[^\\p{Cc}]{1,500}$"
	logSelector    = "^\\{[^\\p{Cc}{}]{1,498}\\}$"
)

func registerObservabilityComponents(registry map[string]ComponentInfo) map[string]ComponentInfo {
	httpComponent := func(name, probe, version string, routes []HTTPRoute) {
		registry[name] = ComponentInfo{Name: name, Protocol: ProtocolHTTP, TLS: true, HTTP: &HTTPSpec{
			Auth: HTTPAuthCredentials, Routes: routes, ProbePath: probe, VersionPath: probe, VersionField: version,
		}}
	}
	httpComponent("prometheus", "/api/v1/status/buildinfo", "data.version", []HTTPRoute{
		{Path: "/-/healthy"},
		{Path: "/-/ready"},
		{Path: "/api/v1/targets", Query: map[string]string{"state": "^(active|dropped|any)$", "scrapePool": scrapePoolName}},
		{Path: "/api/v1/rules", Query: map[string]string{"type": "^(alert|record)$"}},
		{Path: "/api/v1/alerts"},
		{Path: "/api/v1/alertmanagers"},
		{Path: "/api/v1/status/runtimeinfo"},
		{Path: "/api/v1/status/buildinfo"},
		{Path: "/api/v1/status/flags"},
		{Path: "/api/v1/status/config"},
		{Path: "/api/v1/status/tsdb"},
		{Path: "/api/v1/status/walreplay"},
		{Path: "/api/v1/scrape_pools"},
		{Path: "/api/v1/scrape_pools/config", Query: map[string]string{"scrapePool": scrapePoolName}, Required: []string{"scrapePool"}},
		{Path: "/api/v1/query", Query: map[string]string{"query": promQLPattern, "timeout": "^5s$", "limit": httpLimit200},
			Required: []string{"query", "timeout", "limit"}},
	})
	httpComponent("alertmanager", "/api/v2/status", "versionInfo.version", []HTTPRoute{
		{Path: "/api/v2/status"},
		{Path: "/api/v2/receivers"},
		{Path: "/api/v2/alerts", Query: map[string]string{"active": httpBool, "silenced": httpBool, "inhibited": httpBool}},
		{Path: "/api/v2/alerts/groups"},
		{Path: "/api/v2/silences", Query: map[string]string{"state": "^(active|pending|expired)$"}},
		{Path: "/-/ready"},
		{Path: "/-/healthy"},
	})
	httpComponent("grafana", "/api/health", "version", []HTTPRoute{
		{Path: "/api/health"},
		{Path: "/api/datasources"},
		{Path: "/api/datasources/uid/{uid}", Segments: map[string]string{"uid": httpIdentifier}},
		{Path: "/api/datasources/uid/{uid}/health", Segments: map[string]string{"uid": httpIdentifier}},
		{Path: "/api/admin/stats"},
		{Path: "/api/admin/settings"},
		{Path: "/api/search", Query: map[string]string{"type": "^(dash-db|dash-folder)$", "limit": httpLimit200}, Required: []string{"limit"}},
		{Path: "/api/prometheus/grafana/api/v1/rules"},
		{Path: "/api/alertmanager/grafana/api/v2/alerts"},
		{Path: "/api/serviceaccounts/search", Query: map[string]string{"perpage": httpLimit200}, Required: []string{"perpage"}},
		{Path: "/api/org"},
	})
	lokiIndexQuery := map[string]string{"query": logSelector, "start": httpSeconds, "end": httpSeconds}
	httpComponent("loki", "/loki/api/v1/status/buildinfo", "version", []HTTPRoute{
		{Path: "/ready"},
		{Path: "/loki/api/v1/status/buildinfo"},
		{Path: "/services"},
		{Path: "/config"},
		{Path: "/ring"},
		{Path: "/{ring}/ring", Segments: map[string]string{"ring": "^(distributor|ingester|ruler|compactor|indexgateway)$"}},
		{Path: "/loki/api/v1/labels"},
		{Path: "/loki/api/v1/index/stats", Query: lokiIndexQuery, Required: []string{"query", "start", "end"}},
		{Path: "/loki/api/v1/index/volume", Query: map[string]string{
			"query": logSelector, "start": httpSeconds, "end": httpSeconds, "limit": httpLimit200,
		}, Required: []string{"query", "start", "end", "limit"}},
		{Path: "/loki/api/v1/rules"},
	})
	registry["loki"].HTTP.checkQuery = checkLokiQuery
	httpComponent("tempo", "/api/status/buildinfo", "version", []HTTPRoute{
		{Path: "/ready"},
		{Path: "/api/status/buildinfo"},
		{Path: "/status/services"},
		{Path: "/status/endpoints"},
		{Path: "/status/config"},
		{Path: "/status/overrides"},
		{Path: "/{ring}/ring", Segments: map[string]string{"ring": "^(distributor|ingester|compactor|metrics-generator)$"}},
		{Path: "/api/echo"},
		{Path: "/api/v2/search/tags"},
	})
	httpComponent("otel-collector", "/metrics", "", []HTTPRoute{
		{Path: "/metrics"},
		{Path: "/"},
		{Path: "/debug/servicez"},
		{Path: "/debug/pipelinez"},
		{Path: "/debug/extensionz"},
		{Path: "/debug/featurez"},
	})
	registry["otel-collector"].HTTP.ProbeFallbacks = []string{"/", "/debug/servicez"}
	registry["otel-collector"].HTTP.VersionPattern = "(?m)^(?:target_info|otelcol_[a-zA-Z0-9_:]+)\\{[^}\\n]*\\bservice_version=\"(v?[0-9]+\\.[0-9]+\\.[0-9]+[^\"\\r\\n]*)\""

	id := map[string]string{"id": httpIdentifier}
	registry["docker"] = ComponentInfo{Name: "docker", Protocol: ProtocolHTTP, Local: true, DefaultAddress: DockerSocket,
		HTTP: &HTTPSpec{Auth: HTTPAuthNone, checkQuery: checkDockerQuery, ProbePath: "/_ping", VersionPath: "/version", VersionField: "Version", Routes: []HTTPRoute{
			{Path: "/_ping"},
			{Path: "/version"},
			{Path: "/info"},
			{Path: "/containers/json", Query: map[string]string{
				"all": httpBool, "filters": "^[^\\p{Cc}]{2,500}$",
				"status": dockerStatus, "health": dockerHealth,
			}},
			{Path: "/containers/{id}/json", Segments: id},
			{Path: "/containers/{id}/stats", Segments: id, Query: map[string]string{"stream": "^false$", "one-shot": "^true$"},
				Required: []string{"stream", "one-shot"}},
			{Path: "/containers/{id}/top", Segments: id},
			{Path: "/containers/{id}/logs", Segments: id, Query: map[string]string{
				"stdout": httpBool, "stderr": httpBool, "tail": httpLimit200, "since": "^(0|[1-9][0-9]{0,9})$",
				"timestamps": httpBool, "stream": "^(all|stdout|stderr)$",
			}, Required: []string{"tail"}},
			{Path: "/containers/{id}/changes", Segments: id},
			{Path: "/events", Query: map[string]string{"since": "^-[1-9][0-9]{0,4}$", "until": "^now$"},
				Required: []string{"since", "until"}},
			{Path: "/system/df"},
			{Path: "/images/json"},
			{Path: "/volumes"},
			{Path: "/networks"},
			{Path: "/networks/{id}", Segments: id},
		}},
	}
	registry["keepalived"] = ComponentInfo{Name: "keepalived", Protocol: ProtocolKeepalived, Local: true}
	return registry
}
