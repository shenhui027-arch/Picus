package config

import (
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	retention   = regexp.MustCompile(`^([0-9]+(ms|s|m|h|d|w|y))+$`)
)

// finish checks the values and works out the derived settings.
func (c *Config) finish(bundledDeclared bool) error {
	var errs []string
	bad := func(format string, args ...any) { errs = append(errs, fmt.Sprintf(format, args...)) }
	c.Logging.check(bad)
	c.Catalog.check(bad)
	c.Alerting.check(bad)
	c.Notifications.Email.check(bad)
	c.Skills.check(bad)
	c.checkServer(bad)
	c.checkDatasources(bad)

	for key, value := range map[string]time.Duration{"topology.interval": c.Topology.Interval,
		"topology.snmp_interval": c.Topology.SNMPInterval} {
		if value < 0 {
			bad("%s 不能为负：%s", key, value)
		}
	}
	for key, value := range map[string]time.Duration{
		"topology.edge_idle_after":    c.Topology.EdgeIdleAfter,
		"topology.edge_retention":     c.Topology.EdgeRetention,
		"topology.trace_only_silence": c.Topology.TraceOnlySilence,
	} {
		if value <= 0 {
			bad("%s 应大于 0：%s", key, value)
		}
	}
	if c.Topology.FreshnessFactor < 1 {
		bad("topology.freshness_factor 至少为 1：%d", c.Topology.FreshnessFactor)
	}
	if c.Topology.TCPRTTMaxRows < 1 {
		bad("topology.tcp_rtt_max_rows 至少为 1：%d", c.Topology.TCPRTTMaxRows)
	}
	f := c.Topology.Freshness
	for source, window := range map[string]time.Duration{"edge": f.Edge, "traces": f.Traces, "kube": f.Kube, "snmp": f.SNMP, "devices": f.Devices} {
		if window < 0 {
			bad("topology.freshness.%s 不能为负：%s", source, window)
		}
	}
	if c.Notifications.ResolveStabilityWindow <= 0 {
		bad("notifications.resolve_stability_window 应大于 0：%s", c.Notifications.ResolveStabilityWindow)
	}
	if c.Notifications.Mode != NotifyFull && c.Notifications.Mode != NotifyConclusionsOnly {
		bad("notifications.mode 应为 full 或 conclusions_only：%q", c.Notifications.Mode)
	}
	if c.Terminal.IdleTimeout <= 0 {
		bad("terminal.idle_timeout 应大于 0：%s", c.Terminal.IdleTimeout)
	}
	for key, value := range map[string]int{"terminal.recording_max_mb": c.Terminal.RecordingMaxMB,
		"terminal.recording_retention_days":    c.Terminal.RecordingRetentionDays,
		"changes.retention_days":               c.Changes.RetentionDays,
		"changes.draft_retention_days":         c.Changes.DraftRetentionDays,
		"investigation.process_retention_days": c.Investigation.ProcessRetentionDays} {
		if value < 1 {
			bad("%s 应为正整数：%d", key, value)
		}
	}
	for key, value := range map[string]time.Duration{"fusion.window": c.Fusion.Window,
		"fusion.flapping_lookback": c.Fusion.FlappingLookback, "fusion.flapping_duration": c.Fusion.FlappingDuration} {
		if value <= 0 {
			bad("%s 应大于 0：%s", key, value)
		}
	}
	if c.Fusion.MaxAge < 0 {
		bad("fusion.max_age 不能为负：%s", c.Fusion.MaxAge)
	}
	if c.Investigation.ConvergenceWait < 0 || c.Investigation.ConvergenceWaitP1 < 0 {
		bad("investigation.convergence_wait 与 convergence_wait_p1 不能为负")
	}
	if d := c.Investigation.PersistAfter; d != 0 && (d < time.Minute || d > 24*time.Hour) {
		bad("investigation.persist_after 应为 0（关闭）或 1m–24h：%s", c.Investigation.PersistAfter)
	}
	if c.Investigation.ModelRetryBackoff < 0 {
		bad("investigation.model_retry_backoff 不能为负：%s", c.Investigation.ModelRetryBackoff)
	}
	if c.Investigation.ChangeLookback <= 0 {
		bad("investigation.change_lookback 必须大于 0：%s", c.Investigation.ChangeLookback)
	}
	switch c.Investigation.ImpactSeverity {
	case "", "P1", "P2", "P3", "P4":
	default:
		bad("investigation.impact_severity 只能是 P1–P4 或留空：%q", c.Investigation.ImpactSeverity)
	}
	for _, n := range []struct {
		key           string
		value, lo, hi int
	}{
		{"investigation.model_retries", c.Investigation.ModelRetries, 0, 10},
		{"investigation.max_report_rejections", c.Investigation.MaxReportRejections, 1, 20},
		{"investigation.token_budget", c.Investigation.TokenBudget, 0, 100000000},
		{"investigation.impact_objects", c.Investigation.ImpactObjects, 0, 100},
		{"pages.retention_days", c.Pages.RetentionDays, 1, 3650},
		{"pages.max_versions", c.Pages.MaxVersions, 1, 1000},
		{"topology.agent_max_nodes", c.Topology.AgentMaxNodes, 1, 200},
		{"topology.agent_max_edges", c.Topology.AgentMaxEdges, 1, 200},
		{"agent.tool_concurrency", c.Agent.ToolConcurrency, 1, 16},
		{"fusion.hops", c.Fusion.Hops, 1, 4},
		{"fusion.threshold", c.Fusion.Threshold, 1, 1000},
		{"fusion.merge_threshold", c.Fusion.MergeThreshold, 1, 1000},
		{"fusion.flapping_count", c.Fusion.FlappingCount, 2, 1000},
		{"agent.verdicts.metric_deviation_percent", c.Agent.Verdicts.MetricDeviationPercent, 1, 1000},
		{"agent.verdicts.log_warn_lines", c.Agent.Verdicts.LogWarnLines, 0, 1000000},
		{"agent.verdicts.trace_errors", c.Agent.Verdicts.TraceErrors, 0, 1000000},
		{"knowledge.embedding.batch", c.Knowledge.Embedding.Batch, 1, 128},
		{"knowledge.embedding.concurrency", c.Knowledge.Embedding.Concurrency, 1, 4},
		{"knowledge.trace_intervals", c.Knowledge.TraceIntervals, 1, 40},
		{"knowledge.repo_cache.per_source_mb", c.Knowledge.RepoCache.PerSourceMB, 64, 65536},
		{"restarts.retention_days", c.Restarts.RetentionDays, 1, 3650},
		{"restarts.loop_count", c.Restarts.LoopCount, 2, 100},
		{"host_security.retention_days", c.HostSecurity.RetentionDays, 1, 3650},
		{"changes.audit_retention_days", c.Changes.AuditRetentionDays, 365, 3650},
		{"changes.backup_retention_days", c.Changes.BackupRetentionDays, 1, 365},
		{"retention.incidents_days", c.Retention.IncidentsDays, 0, 36500},
		{"retention.notify_deliveries_days", c.Retention.NotifyDeliveriesDays, 0, 36500},
		{"retention.audit_days", c.Retention.AuditDays, 0, 36500},
		{"retention.topology_changes_days", c.Retention.TopologyChangesDays, 0, 36500},
		{"retention.local_alerts_days", c.Retention.LocalAlertsDays, 0, 36500},
		{"retention.managed_deliveries_days", c.Retention.ManagedDeliveriesDays, 0, 36500},
	} {
		if n.value < n.lo || n.value > n.hi {
			bad("%s 应在 %d–%d 之间：%d", n.key, n.lo, n.hi, n.value)
		}
	}
	if c.Knowledge.Embedding.TokensPerMinute < 0 {
		bad("knowledge.embedding.tokens_per_minute 不能小于 0：%d", c.Knowledge.Embedding.TokensPerMinute)
	}
	if s := c.Knowledge.VectorOnlyMinSimilarity; !(s >= 0 && s <= 1) {
		bad("knowledge.vector_only_min_similarity 应在 0 到 1 之间：%g", s)
	}
	if c.Knowledge.RepoCache.TotalMB < c.Knowledge.RepoCache.PerSourceMB {
		bad("knowledge.repo_cache.total_mb 不能小于 per_source_mb：%d", c.Knowledge.RepoCache.TotalMB)
	}
	if int64(c.Knowledge.RepoCache.TotalMB) > math.MaxInt64>>20 {
		bad("knowledge.repo_cache.total_mb 换算成字节后超出范围：%d", c.Knowledge.RepoCache.TotalMB)
	}
	if c.Restarts.LoopWindow <= 0 {
		bad("restarts.loop_window 应大于 0：%s", c.Restarts.LoopWindow)
	}
	for key, value := range map[string]string{"restarts.single.severity": c.Restarts.Single.Severity, "restarts.loop.severity": c.Restarts.Loop.Severity} {
		switch value {
		case "P1", "P2", "P3", "P4":
		default:
			bad("%s 应为 P1、P2、P3 或 P4：%q", key, value)
		}
	}

	for key, value := range map[string]string{"critical": c.HostSecurity.Incident.Critical, "high": c.HostSecurity.Incident.High,
		"medium": c.HostSecurity.Incident.Medium, "low": c.HostSecurity.Incident.Low} {
		switch value {
		case "", "P1", "P2", "P3", "P4":
		default:
			bad("host_security.incident.%s 应为 P1、P2、P3、P4 或留空：%q", key, value)
		}
	}

	d := &c.Deploy
	if !projectName.MatchString(d.Project) {
		bad("deploy.project 只能用小写字母、数字、- 和 _，并以字母或数字开头：%q", d.Project)
	}
	if d.Registry = strings.TrimRight(d.Registry, "/"); d.Registry != "" {
		d.Registry += "/"
	}
	if d.DataDir != "" {
		d.DataDir = strings.TrimRight(d.DataDir, "/")
		if !strings.HasPrefix(d.DataDir, "/") {
			bad("deploy.data_dir 应为 / 以外的绝对路径，或留空用 Docker 卷：%q", d.DataDir)
		}
	}
	for key, value := range map[string]string{"deploy.ports.http": d.Ports.HTTP, "deploy.ports.grafana": d.Ports.Grafana,
		"deploy.ports.otlp_grpc": d.Ports.OTLPGRPC, "deploy.ports.otlp_http": d.Ports.OTLPHTTP} {
		if !validBind(value) {
			bad("%s 应为 1–65535 的端口号，或 IP:端口（不支持 IPv6 地址）：%q", key, value)
		}
	}
	if !retention.MatchString(d.Observability.MetricsRetention) {
		bad("deploy.observability.metrics_retention 应为 Prometheus 时长（如 30d、12h）：%q", d.Observability.MetricsRetention)
	}
	if len(errs) > 0 {
		// The checks range over maps: sorted, the same file always gives the same text.
		slices.Sort(errs)
		return errors.New(strings.Join(errs, "；"))
	}

	if d.Observability.Bundled {
		c.RulesDir, c.PrometheusReloadURL = "/rules", "http://prometheus:9090/-/reload"
		c.AlertmanagerConfigDir = "/alertmanager-config"
		c.AlertmanagerReloadURL = "http://alertmanager:9093/-/reload"
	}
	// Older Compose configurations may omit bundled. ComposeEnv requires the Grafana
	// admin password for a bundled stack, so these sources are still expected at startup.
	discover := !bundledDeclared && d.Observability.GrafanaAdminPassword == ""
	source := func(name, role string, address *string, fallback, probe string) Component {
		component := Component{Name: name, Role: role, ProbePath: probe}
		if d.Observability.Bundled && *address == "" {
			*address = fallback
			component.AutoDiscover = discover
		}
		component.URL = *address
		return component
	}
	grafana := source("Grafana", "看板与深入分析", &c.Datasources.Grafana.URL, "http://grafana:3000", "/api/health")
	grafana.PublicURL = c.Datasources.Grafana.PublicURL
	es := Component{
		Name: "Elasticsearch", Role: "日志", URL: c.Datasources.Elasticsearch.URL, ProbePath: "/",
		LogSource: &LogSourceConfig{
			Engine:      "elasticsearch",
			Environment: c.Datasources.Elasticsearch.Environment,
			Indices:     slices.Clone(c.Datasources.Elasticsearch.Indices),
			Fields:      c.Datasources.Elasticsearch.Fields,
		},
	}
	os := Component{
		Name: "OpenSearch", Role: "日志", URL: c.Datasources.OpenSearch.URL, ProbePath: "/",
		LogSource: &LogSourceConfig{
			Engine:      "opensearch",
			Environment: c.Datasources.OpenSearch.Environment,
			Indices:     slices.Clone(c.Datasources.OpenSearch.Indices),
			Fields:      c.Datasources.OpenSearch.Fields,
		},
	}
	c.Components = []Component{
		source("Prometheus", "指标与告警规则", &c.Datasources.Prometheus.URL, "http://prometheus:9090", "/api/v1/query?query=vector(1)"),
		source("Loki", "日志", &c.Datasources.Loki.URL, "http://loki:3100", "/loki/api/v1/labels"),
		source("Tempo", "调用链", &c.Datasources.Tempo.URL, "http://tempo:3200", "/api/v2/search/tags"),
		source("Alertmanager", "告警路由", &c.Datasources.Alertmanager.URL, "http://alertmanager:9093", "/api/v2/status"),
		grafana,
		es,
		os,
	}
	return nil
}

func (s Skills) check(bad func(string, ...any)) {
	if !path.IsAbs(s.BuiltinDir) {
		bad("skills.builtin_dir 应为非空的绝对路径：%q", s.BuiltinDir)
	}
	separator := string(filepath.Separator)
	builtinDir := filepath.Clean(s.BuiltinDir)
	builtinPrefix := strings.TrimSuffix(builtinDir, separator) + separator
	for i, dir := range s.UserDirs {
		if !path.IsAbs(dir) {
			bad("skills.user_dirs[%d] 应为非空的绝对路径：%q", i, dir)
			continue
		}
		userDir := filepath.Clean(dir)
		userPrefix := strings.TrimSuffix(userDir, separator) + separator
		if strings.HasPrefix(userPrefix, builtinPrefix) || strings.HasPrefix(builtinPrefix, userPrefix) {
			bad("skills.user_dirs[%d] 不能和 skills.builtin_dir 重合或互相包含：%q", i, dir)
		}
	}
	if s.RescanInterval < time.Second {
		bad("skills.rescan_interval 不能小于 1s：%s", s.RescanInterval)
	}
	if n := s.Tools.MaxCallsPerRun; n < 1 || n > 200 {
		bad("skills.tools.max_calls_per_run 必须在 1 到 200 之间：%d", n)
	}
}

func (c *Config) checkServer(bad func(string, ...any)) {
	if c.Server.PublicURL != "" {
		u, err := url.Parse(c.Server.PublicURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
			u.User != nil || u.ForceQuery || u.RawQuery != "" || strings.Contains(c.Server.PublicURL, "#") {
			bad("server.public_url 应为不含用户信息、查询串或片段的 http:// 或 https:// 地址")
		} else {
			c.Server.PublicURL = strings.TrimRight(u.String(), "/")
		}
	}
	if _, err := time.LoadLocation(c.Server.Timezone); err != nil || c.Server.Timezone == "" {
		bad("server.timezone %q 不是已知的时区（如 Asia/Shanghai）", c.Server.Timezone)
	}
	switch c.Server.DefaultLanguage {
	case "zh-CN", "zh-TW", "en":
	default:
		bad("server.default_language 应为 zh-CN、zh-TW 或 en：%q", c.Server.DefaultLanguage)
	}
	switch c.Server.ReportLanguage {
	case "":
		c.Server.ReportLanguage = c.Server.DefaultLanguage
	case "zh-CN", "zh-TW", "en":
	default:
		bad("server.report_language 应为 zh-CN、zh-TW 或 en：%q", c.Server.ReportLanguage)
	}
	for i, raw := range c.Server.TrustedProxies {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			bad("server.trusted_proxies[%d] 不能为空", i)
			continue
		}
		if _, err := netip.ParsePrefix(raw); err != nil {
			if _, err := netip.ParseAddr(raw); err != nil {
				bad("server.trusted_proxies[%d] 应为有效的 IP 或 CIDR：%q", i, raw)
			}
		}
	}

	for key, value := range map[string]string{"database.host": c.Database.Host, "database.name": c.Database.Name, "database.user": c.Database.User} {
		if value == "" {
			bad("%s 不能为空", key)
		}
	}
	if c.Database.Port < 1 || c.Database.Port > 65535 {
		bad("database.port 应在 1–65535 之间：%d", c.Database.Port)
	}
	switch c.Database.SSLMode {
	case "disable", "allow", "prefer", "require", "verify-ca", "verify-full":
	default:
		bad("database.sslmode 应为 disable、allow、prefer、require、verify-ca 或 verify-full：%q", c.Database.SSLMode)
	}
	if c.Database.MaxConns < 0 {
		bad("database.max_conns 不能小于 0：%d", c.Database.MaxConns)
	}
}

func (c *Config) checkDatasources(bad func(string, ...any)) {
	for key, value := range map[string]*string{"datasources.prometheus.url": &c.Datasources.Prometheus.URL,
		"datasources.loki.url": &c.Datasources.Loki.URL, "datasources.tempo.url": &c.Datasources.Tempo.URL,
		"datasources.alertmanager.url": &c.Datasources.Alertmanager.URL, "datasources.grafana.url": &c.Datasources.Grafana.URL,
		"datasources.grafana.public_url": &c.Datasources.Grafana.PublicURL,
		"datasources.elasticsearch.url":  &c.Datasources.Elasticsearch.URL,
		"datasources.opensearch.url":     &c.Datasources.OpenSearch.URL} {
		*value = strings.TrimRight(*value, "/")
		if !httpURL(*value) {
			bad("%s 应为 http:// 或 https:// 开头的地址：%q", key, *value)
		}
	}
	c.checkLogStore("datasources.elasticsearch", &c.Datasources.Elasticsearch, bad)
	c.checkLogStore("datasources.opensearch", &c.Datasources.OpenSearch, bad)
	if len(c.Datasources.Loki.ServiceLabels) == 0 {
		bad("datasources.loki.service_labels 至少需要一个标签名")
	}
	seenLokiLabels := make(map[string]bool)
	for _, label := range c.Datasources.Loki.ServiceLabels {
		if !lokiLabelName.MatchString(label) || strings.HasPrefix(label, "__") || seenLokiLabels[label] {
			bad("datasources.loki.service_labels 包含无效或重复的标签名：%q", label)
		}
		seenLokiLabels[label] = true
	}
	if c.APM.ApdexThreshold < time.Millisecond || c.APM.ApdexThreshold > time.Hour {
		bad("apm.apdex_threshold 应在 1ms–1h 之间：%s", c.APM.ApdexThreshold)
	}
	if !httpURL(c.APM.OTLPEndpoint) {
		bad("apm.otlp_endpoint 应为 http:// 或 https:// 开头的地址")
	}
	p := &c.APM.Profiles
	p.URL = strings.TrimRight(strings.TrimSpace(p.URL), "/")
	if p.URL != "" || p.Provider != "" {
		if p.Provider != "pyroscope" && p.Provider != "parca" {
			bad("apm.profiles.provider 应为 pyroscope 或 parca")
		}
		u, err := url.Parse(p.URL)
		if p.URL == "" || !httpURL(p.URL) || err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			bad("apm.profiles.url 应为不含凭据、查询参数和片段的 HTTP(S) 地址")
		}
		if !regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`).MatchString(p.ServiceLabel) || p.ServiceLabel == "__name__" {
			bad("apm.profiles.service_label 应为服务名对应的 Prometheus 标签")
		}
		if p.ProfileType == "" {
			p.ProfileType = "process_cpu:cpu:nanoseconds:cpu:nanoseconds"
		}
		if !regexp.MustCompile(`^[a-zA-Z0-9_.-]+(?::[a-zA-Z0-9_.-]+){4,5}$`).MatchString(p.ProfileType) || len(p.ProfileType) > 256 {
			bad("apm.profiles.profile_type 格式不对")
		}
	}
}

func httpURL(s string) bool {
	if s == "" {
		return true
	}
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// validBind accepts a port or IP:port; an IPv6 literal would be ambiguous in a compose port mapping.
func validBind(s string) bool {
	port := s
	if i := strings.LastIndex(s, ":"); i >= 0 {
		host := s[:i]
		if ip := net.ParseIP(host); ip == nil || ip.To4() == nil {
			return false
		}
		port = s[i+1:]
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535 && port == strconv.Itoa(n)
}
