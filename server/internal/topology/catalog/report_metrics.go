package catalog

import (
	"regexp"
	"strings"

	"github.com/prometheus/prometheus/model/labels"
)

// ReportMetricTitle names a family of metrics selected together in a report chart.
func ReportMetricTitle(metrics []*labels.Matcher, language string) string {
	text := func(cn, tw, en string) string {
		switch language {
		case "zh-TW":
			return tw
		case "en":
			return en
		default:
			return cn
		}
	}
	var title, family string
	var connections, slowQueries bool
	for i, metric := range metrics {
		name := metric.Value
		if metric.Type == labels.MatchRegexp {
			pattern, err := regexp.Compile(name)
			if err != nil {
				return ""
			}
			name, _ = pattern.LiteralPrefix()
		} else if metric.Type != labels.MatchEqual {
			return ""
		}
		var label string
		group := ""
		switch {
		case strings.HasPrefix(name, "mysql_global_status_"):
			group = "mysql_status"
			connections = connections || metric.Matches("mysql_global_status_threads_connected") ||
				metric.Matches("mysql_global_status_threads_running")
			slowQueries = slowQueries || metric.Matches("mysql_global_status_slow_queries")
			switch name {
			case "mysql_global_status_threads_connected", "mysql_global_status_threads_running":
				label = text("MySQL 连接", "MySQL 連線", "MySQL connections")
			case "mysql_global_status_slow_queries":
				label = text("MySQL 慢查询", "MySQL 慢查詢", "MySQL slow queries")
			case "mysql_global_status_queries", "mysql_global_status_questions":
				label = text("MySQL 查询量", "MySQL 查詢量", "MySQL queries")
			default:
				label = text("MySQL 运行状态", "MySQL 運作狀態", "MySQL status")
			}
		case strings.HasPrefix(name, "mysql_slave_status_"):
			label = text("MySQL 复制状态", "MySQL 複寫狀態", "MySQL replication")
		case strings.HasPrefix(name, "node_load"):
			label = text("系统负载", "系統負載", "System load")
		case strings.HasPrefix(name, "node_memory_"):
			label = text("内存", "記憶體", "Memory")
		case strings.HasPrefix(name, "node_cpu_"):
			label = text("CPU 使用情况", "CPU 使用情況", "CPU usage")
		case strings.HasPrefix(name, "node_filesystem_"):
			label = text("文件系统", "檔案系統", "File system")
		case strings.HasPrefix(name, "node_network_"):
			label = text("网络流量", "網路流量", "Network traffic")
		case strings.HasPrefix(name, "traces_spanmetrics_latency"):
			label = text("链路延迟", "鏈路延遲", "Trace latency")
		case strings.HasPrefix(name, "traces_spanmetrics_calls"):
			label = text("调用量", "呼叫量", "Call volume")
		case strings.HasPrefix(name, "http_"):
			label = text("HTTP 请求", "HTTP 請求", "HTTP requests")
		case name == "up":
			label = text("采集状态", "採集狀態", "Scrape status")
		}
		if i == 0 {
			title, family = label, group
		} else {
			if title != label {
				title = ""
			}
			if family != group {
				family = ""
			}
		}
	}
	if family == "mysql_status" {
		if connections && slowQueries {
			return text("MySQL 连接与慢查询", "MySQL 連線與慢查詢", "MySQL connections & slow queries")
		}
		if title == "" {
			return text("MySQL 运行状态", "MySQL 運作狀態", "MySQL status")
		}
	}
	return title
}
