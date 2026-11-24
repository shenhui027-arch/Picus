package incidents

import "cmp"

// builtinAlertTitleLabels maps the shipped Prometheus rule names to their title parameters.
// Descriptions and summaries from any other rule are supplied by the sender.
var builtinAlertTitleLabels = map[string][]string{
	"AlertmanagerNotificationsFailing":    {"integration"},
	"ContainerCpuThrottled":               {"container"},
	"ContainerMemoryNearLimit":            {"container"},
	"ContainerOomKilled":                  {"container"},
	"DeploymentReplicasUnavailable":       {"namespace", "deployment"},
	"DorisBackendDiskUsageHigh":           {"instance", "path"},
	"DorisBackendDown":                    {},
	"DorisCompactionBacklog":              {},
	"DorisLoadFailing":                    {},
	"DorisQueryErrorRateHigh":             {"instance"},
	"HostClockSkew":                       {"instance"},
	"HostConntrackHigh":                   {"instance"},
	"HostDiskSpaceCritical":               {"instance", "mountpoint"},
	"HostDiskSpaceLow":                    {"instance", "mountpoint"},
	"HostDiskWillFillIn24h":               {"instance", "mountpoint"},
	"HostFileDescriptorsHigh":             {"instance"},
	"HostFilesystemReadOnly":              {"instance", "mountpoint"},
	"HostHighCpuUsage":                    {"instance"},
	"HostHighLoad":                        {"instance"},
	"HostHighMemoryUsage":                 {"instance"},
	"HostInodesLow":                       {"instance", "mountpoint"},
	"HostMemoryGrowingSteadily":           {"instance"},
	"HostNetworkErrors":                   {"instance", "device"},
	"HostOomKill":                         {"instance"},
	"HostTcpConnectionsGrowingSteadily":   {"instance"},
	"KafkaConsumerGroupLagGrowing":        {"consumergroup", "topic"},
	"KafkaOfflinePartitions":              {"instance"},
	"KafkaUnderReplicatedPartitions":      {"instance"},
	"KafkaUnderReplicatedPartitionsTopic": {"instance", "topic"},
	"MysqlConnectionsHigh":                {"instance"},
	"MysqlDeadlocks":                      {"instance"},
	"MysqlDown":                           {"instance"},
	"MysqlReplicationIoThreadStopped":     {"instance"},
	"MysqlReplicationLagHigh":             {"instance"},
	"MysqlReplicationSqlThreadStopped":    {"instance"},
	"MysqlRowLockWaitsHigh":               {"instance"},
	"MysqlSlowQueriesHigh":                {"instance"},
	"OracleDown":                          {"instance"},
	"OracleLockWaitsHigh":                 {"instance"},
	"OracleSessionsHigh":                  {"instance", "resource_name"},
	"OracleTablespaceUsageHigh":           {"instance", "tablespace"},
	"PlatformComponentDown":               {"job"},
	"PodLastTerminatedOomKilled":          {"namespace", "pod"},
	"PodNotRunning":                       {"namespace", "pod"},
	"PodRestartingRepeatedly":             {"namespace", "pod"},
	"PostgresConnectionsHigh":             {"instance"},
	"PostgresDeadlocks":                   {"instance"},
	"PostgresDown":                        {"instance"},
	"PostgresIdleInTransaction":           {"instance"},
	"PostgresLongTransaction":             {"instance"},
	"PostgresReplicationLagHigh":          {"instance"},
	"ProcessFileDescriptorsNearLimit":     {"groupname"},
	"PrometheusNotificationsFailing":      {},
	"PrometheusRuleEvaluationFailing":     {},
	"RedisDown":                           {"instance"},
	"RedisEvictingKeys":                   {"instance"},
	"RedisHitRateDropped":                 {"instance"},
	"RedisMemoryNearMaxmemory":            {"instance"},
	"RedisRejectingConnections":           {"instance"},
	"RedisReplicaLinkDown":                {"instance"},
	"ServiceHighErrorRate":                {"service"},
	"ServiceHighLatency":                  {"service"},
	"StarRocksBackendDiskUsageHigh":       {"instance", "path"},
	"StarRocksBackendDown":                {},
	"StarRocksCompactionBacklog":          {},
	"StarRocksFrontendDown":               {},
	"StarRocksLoadFailing":                {},
	"StarRocksQueryErrorRateHigh":         {"instance"},
	"SystemdUnitFailed":                   {"unit"},
	"ZookeeperFileDescriptorsHigh":        {"instance"},
	"ZookeeperFollowerLost":               {},
	"ZookeeperLatencyHigh":                {"instance"},
	"ZookeeperLeaderElection":             {"instance"},
	"ZookeeperOutstandingRequestsHigh":    {"instance"},
}

func (p webhookPayload) incidentTitle(g alertGroup, alert webhookAlert) (string, TitleTranslation) {
	name := alert.Labels["alertname"]
	if translation := builtinAlertTitle(name, alert.Labels); translation.TitleKey != "" {
		return name, translation
	}
	if name == "" && alert.Annotations["summary"] == "" && (g.object.Kind != "" || p.CommonAnnotations["summary"] == "") {
		return "Alert", TitleTranslation{TitleKey: "alertTitles.unnamed"}
	}
	return p.title(g, alert), TitleTranslation{}
}

func builtinAlertTitle(name string, labels map[string]string) TitleTranslation {
	variant := name
	if name == "KafkaUnderReplicatedPartitions" && labels["topic"] != "" {
		variant += "Topic"
	}
	if fields, ok := builtinAlertTitleLabels[variant]; ok {
		params := make(map[string]string, len(fields))
		for _, field := range fields {
			params[field] = cmp.Or(labels[field], "–")
		}
		return TitleTranslation{TitleKey: "alertTitles." + variant, TitleParams: params}
	}
	return TitleTranslation{}
}
