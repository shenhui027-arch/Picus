package skilltool

import (
	"bytes"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var mongoCommands = []string{"hello", "buildInfo", "serverStatus", "replSetGetStatus", "aggregate", "currentOp", "connectionStatus", "getParameter", "getCmdLineOpts", "dbStats", "getLog", "top"}
var mongoSections = []string{"connections", "cache", "workload", "locks", "flowControl", "repl"}
var mongoLogs = []string{"global", "startupWarnings"}
var mongoParameters = []string{"featureCompatibilityVersion", "logLevel", "enableFlowControl", "flowControlTargetLagSeconds", "ShardingTaskExecutorPoolReplicaSetMatching"}

func checkMongoDBRequest(r *MongoDBRequest) *Violation {
	bad := refuseRequest("mongodb.command", "mongodb", "MongoDB 命令或参数不在只读白名单")
	if r == nil || !slices.Contains(mongoCommands, r.Command) ||
		r.Command != "serverStatus" && r.Section != "" ||
		r.Command != "getParameter" && r.Parameter != "" ||
		r.Command != "getLog" && r.Log != "" ||
		r.Command != "currentOp" && r.Seconds != "" ||
		r.Command != "aggregate" && r.MinRuntimeSeconds != "" {
		return bad
	}
	switch r.Command {
	case "serverStatus":
		if !slices.Contains(mongoSections, r.Section) {
			return bad
		}
	case "getParameter":
		if !slices.Contains(mongoParameters, r.Parameter) {
			return bad
		}
	case "getLog":
		if !slices.Contains(mongoLogs, r.Log) {
			return bad
		}
	case "aggregate", "currentOp":
		seconds := r.MinRuntimeSeconds
		if r.Command == "currentOp" {
			seconds = r.Seconds
		}
		if seconds != "" {
			n, err := strconv.Atoi(seconds)
			if err != nil || n < 1 || n > 60 {
				return bad
			}
		}
	}
	return nil
}

var etcdRoutes = map[string]string{
	"/health":                 "GET",
	"/livez":                  "GET",
	"/readyz":                 "GET",
	"/version":                "GET",
	"/metrics":                "GET",
	"/v3/maintenance/status":  "POST",
	"/v3/maintenance/alarm":   "POST",
	"/v3/cluster/member/list": "POST",
}

// EtcdGatewayBody 返回固定的请求体。用紧凑化后逐字节比较，拒绝重复字段与其他 JSON 形态。
func EtcdGatewayBody(r *EtcdRequest) string {
	if r.Method != "POST" {
		return ""
	}
	if r.Path == "/v3/maintenance/alarm" {
		return `{"action":"GET"}`
	}
	return "{}"
}

func checkEtcdRequest(r *EtcdRequest) *Violation {
	bad := refuseRequest("etcd.request", "etcd", "etcd 方法、路径、请求体或指标投影不在只读白名单")
	if r == nil || r.Method == "" || etcdRoutes[r.Path] != r.Method || len(r.Body) > 1024 {
		return bad
	}
	if r.View != "" && (r.Path != "/metrics" || !slices.Contains([]string{"latency", "elections", "storage"}, r.View)) {
		return bad
	}
	want := EtcdGatewayBody(r)
	if want == "" {
		if r.Body != "" {
			return bad
		}
		return nil
	}
	if r.Path != "/v3/maintenance/alarm" && strings.TrimSpace(r.Body) == "" {
		return nil
	}
	// 保留 JSON 的字符串与键边界，只忽略结构间空白。
	var canonical bytes.Buffer
	if json.Compact(&canonical, []byte(r.Body)) != nil || canonical.String() != want {
		return bad
	}
	return nil
}

const (
	rocketName   = "^[A-Za-z0-9_%.@|-]{1,255}$"
	rocketNumber = "^[0-9]{1,19}$"
	rocketStat   = "^(TOPIC_PUT_NUMS|TOPIC_PUT_SIZE|BROKER_PUT_NUMS|BROKER_GET_NUMS|GROUP_GET_NUMS|GROUP_GET_SIZE|GROUP_GET_LATENCY)$"
)

type rocketRule struct {
	required string
	optional string
	fixed    map[string]string
	namesrv  bool
}

// 每条码的字段名单是封闭的。4.x 不认识的码由驱动在发包前做版本门控。
var rocketRules = map[string]rocketRule{
	"105": {required: "topic", fixed: map[string]string{"acceptStandardJsonOnly": "true"}, namesrv: true},
	"106": {namesrv: true},
	"224": {required: "cluster", namesrv: true},
	"304": {namesrv: true},
	"319": {namesrv: true},
	"901": {required: "clusterName brokerName", namesrv: true},
	"28":  {},
	"26":  {},
	"202": {required: "topic"},
	"351": {required: "topic"},
	"300": {required: "topic"},
	"208": {required: "consumerGroup", optional: "topic"},
	"317": {fixed: map[string]string{"isOrder": "false"}},
	"203": {required: "consumerGroup"},
	"38":  {required: "consumerGroup"},
	"204": {required: "producerGroup"},
	"328": {},
	"14":  {required: "consumerGroup topic queueId", fixed: map[string]string{"setZeroIfNotFound": "false"}},
	"30":  {required: "topic queueId"},
	"31":  {required: "topic queueId"},
	"32":  {required: "topic queueId"},
	"303": {required: "topic group"},
	"29":  {required: "topic queueId timestamp"},
	"352": {required: "group"},
	"343": {required: "group"},
	"345": {required: "group topic"},
	"315": {required: "statsName statsKey"},
	"907": {},
	"307": {required: "consumerGroup clientId", fixed: map[string]string{"jstackEnable": "false"}},
	"305": {},
	"21":  {},
	"43":  {},
	"206": {namesrv: true},
	"201": {},
}

var rocketHeavy = []string{"21", "43", "206", "201", "307"}

// RocketMQRole returns the node role required by an approved request code.
func RocketMQRole(code string) string {
	if rocketRules[code].namesrv {
		return "namesrv"
	}
	return "broker"
}

func rocketFieldPattern(name string) string {
	switch name {
	case "queueId", "timestamp":
		return rocketNumber
	case "statsName":
		return rocketStat
	default:
		return rocketName
	}
}

func rocketFieldSample(name, pattern string) (string, bool) {
	if pattern != rocketFieldPattern(name) {
		return "", false
	}
	switch name {
	case "queueId", "timestamp":
		return "1", true
	default:
		return "picus", true
	}
}

var rocketFieldRE = map[string]*regexp.Regexp{
	rocketName:   regexp.MustCompile(rocketName),
	rocketNumber: regexp.MustCompile(rocketNumber),
	rocketStat:   regexp.MustCompile(rocketStat),
}

func checkRocketMQRequest(r *RocketMQRequest) *Violation {
	bad := refuseRequest("rocketmq.request", "rocketmq", "RocketMQ 请求码、开关或扩展字段不在只读白名单")
	if r == nil || len(r.ExtFields) > 6 {
		return bad
	}
	rule, ok := rocketRules[r.Code]
	if !ok || r.IncludeExpensive != "" && r.IncludeExpensive != "false" && r.IncludeExpensive != "true" ||
		slices.Contains(rocketHeavy, r.Code) && r.IncludeExpensive != "true" {
		return bad
	}
	required, optional := strings.Fields(rule.required), strings.Fields(rule.optional)
	for _, name := range required {
		if r.ExtFields[name] == "" {
			return bad
		}
	}
	for name, value := range r.ExtFields {
		if fixed, ok := rule.fixed[name]; ok && value == fixed {
			continue
		}
		if !(slices.Contains(required, name) || slices.Contains(optional, name)) ||
			!rocketFieldRE[rocketFieldPattern(name)].MatchString(value) {
			return bad
		}
		switch name {
		case "queueId":
			if _, err := strconv.ParseInt(value, 10, 32); err != nil {
				return bad
			}
		case "timestamp":
			if _, err := strconv.ParseInt(value, 10, 64); err != nil {
				return bad
			}
		}
	}
	return nil
}

// RocketMQFields 复制已校验的字段并补齐 Edge 固定的协议选项。
func RocketMQFields(r *RocketMQRequest) map[string]string {
	fields := make(map[string]string, len(r.ExtFields)+1)
	maps.Copy(fields, r.ExtFields)
	maps.Copy(fields, rocketRules[r.Code].fixed)
	return fields
}
