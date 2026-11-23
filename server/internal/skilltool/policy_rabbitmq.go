package skilltool

import (
	"slices"
	"strconv"
	"strings"
)

// RabbitMQDefaultVhost is the request segment for the default vhost (/).
const RabbitMQDefaultVhost = "@default"

const (
	rabbitQueueColumns      = `name,vhost,type,state,messages,messages_ready,messages_unacknowledged,consumers,memory,node,policy,idle_since,leader,members,online`
	rabbitConnectionColumns = `name,user,state,channels,vhost,peer_host,connected_at,recv_oct,send_oct,send_pend,node`
	rabbitChannelColumns    = `name,connection_details,state,consumer_count,messages_unacknowledged,messages_unconfirmed,prefetch_count,vhost,user,number`
	rabbitExchangeColumns   = `name,vhost,type,durable,auto_delete,internal,message_stats`
	rabbitQueueSort         = `name|messages|messages_ready|messages_unacknowledged|consumers|memory`
	rabbitVhost             = `^(?:` + RabbitMQDefaultVhost + `|[A-Za-z0-9_.:-]{1,64})$`
	rabbitQueue             = `^[A-Za-z0-9_.:-]{1,255}$`
	rabbitNode              = `^[A-Za-z0-9_.-]{1,64}@[A-Za-z0-9_.-]{1,128}$`
	rabbitQueueFilter       = `^[A-Za-z0-9_.:-]{1,128}$`
	rabbitProtocol          = `^(?:amqp|amqp-ssl|mqtt|mqtt-ssl|stomp|stomp-ssl|http|https|web-mqtt|web-stomp|clustering|http-prometheus|https-prometheus|stream|stream-ssl)$`
	rabbitQueuePage         = "(?:[1-9][0-9]{0,3}|10000)"
	rabbitVhostColumns      = "name,cluster_state,messages,messages_ready,messages_unacknowledged"
)

func rabbitMQHTTP() *HTTPSpec {
	vhost := map[string]string{"vhost": rabbitVhost}
	queue := map[string]string{"vhost": rabbitVhost, "queue": rabbitQueue}
	return &HTTPSpec{
		Auth: HTTPAuthCredentials, ProbePath: "/api/overview", VersionPath: "/api/overview", VersionField: "rabbitmq_version",
		checkPath:  rabbitMQPath,
		checkQuery: rabbitMQQuery,
		Routes: []HTTPRoute{
			{Path: "/api/overview"},
			{Path: "/api/nodes"},
			{Path: "/api/nodes/{node}", Segments: map[string]string{"node": rabbitNode}, Query: map[string]string{"memory": httpBool}},
			{Path: "/api/cluster-name"},
			{Path: "/api/whoami"},
			{Path: "/api/health/checks/alarms"},
			{Path: "/api/health/checks/local-alarms"},
			{Path: "/api/health/checks/virtual-hosts"},
			{Path: "/api/health/checks/node-is-mirror-sync-critical"},
			{Path: "/api/health/checks/node-is-quorum-critical"},
			{Path: "/api/health/checks/port-listener/{port}", Segments: map[string]string{"port": "[1-9][0-9]{0,4}"}},
			{Path: "/api/health/checks/protocol-listener/{protocol}", Segments: map[string]string{"protocol": rabbitProtocol}},
			{Path: "/api/health/checks/certificate-expiration/{n}/{unit}", Segments: map[string]string{
				"n": "(?:[1-9][0-9]?|[12][0-9]{2}|3[0-5][0-9]|36[0-5])", "unit": "days|weeks|months|years",
			}},
			rabbitMQPage("/api/queues", nil, rabbitQueueColumns, true),
			rabbitMQPage("/api/queues/{vhost}", vhost, rabbitQueueColumns, true),
			rabbitMQPage("/api/connections", nil, rabbitConnectionColumns, false),
			rabbitMQPage("/api/channels", nil, rabbitChannelColumns, false),
			rabbitMQPage("/api/exchanges", nil, rabbitExchangeColumns, false),
			rabbitMQPage("/api/exchanges/{vhost}", vhost, rabbitExchangeColumns, false),
			{Path: "/api/queues/{vhost}/{queue}", Segments: queue},
			{Path: "/api/queues/{vhost}/{queue}/bindings", Segments: queue},
			{Path: "/api/consumers"},
			{Path: "/api/consumers/{vhost}", Segments: vhost},
			{Path: "/api/vhosts", Query: map[string]string{"columns": rabbitMQColumnList(rabbitVhostColumns)}},
			{Path: "/api/policies"},
			{Path: "/api/policies/{vhost}", Segments: vhost},
			{Path: "/api/shovels"},
			{Path: "/api/shovels/{vhost}", Segments: vhost},
			{Path: "/api/federation-links"},
			{Path: "/api/federation-links/{vhost}", Segments: vhost},
			{Path: "/api/feature-flags"},
		},
	}
}

func rabbitMQColumnList(columns string) string {
	field := "(?:" + strings.ReplaceAll(columns, ",", "|") + ")"
	// 使用逐列枚举限制字段，checkQuery 再限制总列数。
	return field + "(?:," + field + ")*"
}

func rabbitMQPage(path string, segments map[string]string, columns string, queues bool) HTTPRoute {
	query := map[string]string{
		"page": rabbitQueuePage, "page_size": httpLimit200, "columns": rabbitMQColumnList(columns),
		"sort": strings.ReplaceAll(columns, ",", "|"), "sort_reverse": httpBool,
		"name": rabbitQueueFilter, "use_regex": "false",
	}
	required := []string{"page", "page_size", "columns"}
	if queues {
		query["sort"] = rabbitQueueSort
		required = append(required, "sort")
	}
	return HTTPRoute{Path: path, Segments: segments, Query: query, Required: required}
}

// rabbitMQPathValue bounds whole path substitutions before the route checks each segment.
func rabbitMQPathValue(value string) bool {
	return value != "." && !strings.Contains(value, "..") &&
		(matchHTTPPattern(rabbitQueue, value) || matchHTTPPattern(rabbitNode, value) || value == RabbitMQDefaultVhost)
}

func rabbitMQPath(path string) bool {
	for segment := range strings.SplitSeq(path, "/") {
		if slices.Contains([]string{"get", "contents", "actions", "unbind", "publish", "rebalance"}, segment) {
			return false
		}
	}
	// 只有已登记端口的只读检查允许进入驱动。
	const prefix = "/api/health/checks/port-listener/"
	if value, ok := strings.CutPrefix(path, prefix); ok {
		port, err := strconv.Atoi(value)
		return err == nil && port > 0 && port <= 65535
	}
	return true
}

func rabbitMQQuery(_ string, query map[string]string) *Violation {
	if strings.Count(query["columns"], ",") >= 20 {
		return refuseRequest("http.path", "http.query.columns", "columns 最多 20 项")
	}
	if query["name"] != "" && query["use_regex"] != "false" {
		return refuseRequest("http.path", "http.query.use_regex", "名称过滤必须填写 use_regex=false")
	}
	return nil
}
