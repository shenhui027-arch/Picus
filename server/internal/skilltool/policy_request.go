package skilltool

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

var mysqlShowColumns = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(,[A-Za-z_][A-Za-z0-9_]*)*$`)

func refuseRequest(rule, field, reason string) *Violation {
	return &Violation{Rule: rule, Field: field, Reason: reason}
}

// CheckRequest is the read-only policy of a request for component, the same on the platform and the
// Edge. A violation names the rule that refused it.
func CheckRequest(component string, r Request) *Violation {
	return checkRequest(component, r, false)
}

// CheckOperationRequest also checks the SQL load limit required of catalog variants.
func CheckOperationRequest(component string, r Request) *Violation {
	return checkRequest(component, r, true)
}

func checkRequest(component string, r Request, catalog bool) *Violation {
	info, ok := LookupComponent(component)
	field := r.field()
	if !ok || !matchesRequestField(info.Protocol, field) {
		return refuseRequest("request.protocol", field, "请求必须且只能填写与组件协议匹配的字段")
	}
	if r.SQL != nil && r.SQL.IncludeSensitiveText != "" && info.Protocol != ProtocolSQLServer {
		return refuseRequest("request.protocol", field, "当前组件不支持语句摘要选项")
	}
	switch info.Protocol {
	case ProtocolSQLServer, ProtocolOracle:
		_, v := S3SQLStatement(info.Protocol, r.SQL)
		return v
	case ProtocolMongoDB:
		return checkMongoDBRequest(r.MongoDB)
	case ProtocolEtcd:
		return checkEtcdRequest(r.Etcd)
	case ProtocolRocketMQ:
		return checkRocketMQRequest(r.RocketMQ)
	case ProtocolMySQL:
		if !slices.Contains(mysqlFormats, r.SQL.Format) || r.SQL.Database != "" {
			return refuseRequest("sql.syntax", "sql", "不支持该输出格式或数据库参数")
		}
		if r.SQL.Columns != "" && (!catalog || len(r.SQL.Columns) > 1024 || !mysqlShowColumns.MatchString(r.SQL.Columns) ||
			!strings.HasPrefix(strings.ToUpper(strings.TrimSpace(r.SQL.Statement)), "SHOW ")) {
			return refuseRequest("sql.syntax", "sql", "columns 只允许在 MySQL 协议目录 SHOW 中填写固定列名")
		}
		return checkMySQLRequest(info.SQL, r.SQL.Statement, catalog, component == ComponentMySQL)
	case ProtocolPostgres:
		if !slices.Contains(postgresFormats, r.SQL.Format) || r.SQL.Columns != "" ||
			r.SQL.Database != "" && !matchHTTPPattern(databaseNamePattern, r.SQL.Database) {
			return refuseRequest("sql.syntax", "sql", "不支持该输出格式或数据库名")
		}
		return checkPostgresRequest(info.SQL, r.SQL.Statement, catalog)
	case ProtocolRedis:
		return checkRedisRequest(r.Redis)
	case ProtocolKafka:
		return checkKafkaRequest(r.Kafka)
	case ProtocolZooKeeper:
		if !slices.Contains(FourLetterWords, r.FourLetter) {
			return refuseRequest("zookeeper.word", field, "该四字命令不在只读白名单内")
		}
	case ProtocolHTTP:
		return checkHTTPRequest(info.HTTP, r.HTTP)
	case ProtocolClickHouse:
		if r.HTTP != nil {
			return checkHTTPRequest(info.HTTP, r.HTTP)
		}
		return checkClickHouseSQL(r.SQL)
	case ProtocolKeepalived:
		return checkKeepalivedRequest(r.Keepalived)
	}
	return nil
}

var (
	mysqlFormats    = []string{"", "table", "vertical", "batch", "batch-noheader"}
	postgresFormats = []string{"", "aligned", "expanded", "unaligned", "tuples"}
)

const databaseNamePattern = `^[A-Za-z0-9_]{1,64}$`

type KafkaParam struct {
	Pattern  string
	Required bool
}

const kafkaGroup = `^[A-Za-z0-9._-]{1,200}$`
const kafkaTopic = `^[A-Za-z0-9._-]{1,249}$`
const kafkaBroker = `^[0-9]{1,10}$`
const kafkaBool = `^(true|false)$`
const kafkaTopicList = `^[A-Za-z0-9._-]+(,[A-Za-z0-9._-]+){0,63}$`
const kafkaBrokerList = `^[0-9]{1,10}(,[0-9]{1,10}){0,63}$`

// Diagnostic parameter patterns cover all requests that use each name.
var kafkaParams = map[string]string{
	"group":    `^(?:[A-Za-z0-9._-]{1,200}|\*)$`,
	"topic":    kafkaTopicList,
	"broker":   kafkaBrokerList,
	"internal": kafkaBool,
	"members":  kafkaBool,
	"verbose":  kafkaBool,
	"view":     `^(status|replication)$`,
}

// KafkaRequestTypes maps each read-only management request to its allowed parameters.
var KafkaRequestTypes = map[string]map[string]KafkaParam{
	"list_groups":            {"group_type": {"^(classic|consumer|share)$", false}, "state": {"^(Empty|Stable|Dead|Assigning|Reconciling|PreparingRebalance|CompletingRebalance)$", false}},
	"describe_group":         {"group": {kafkaParams["group"], true}, "members": {kafkaBool, false}, "verbose": {kafkaBool, false}},
	"group_lag":              {"group": {kafkaParams["group"], true}},
	"list_topics":            {"internal": {kafkaBool, false}, "topic": {kafkaTopic, false}},
	"describe_topic":         {"topic": {kafkaTopic, false}},
	"topic_configs":          {"topic": {kafkaTopic, true}},
	"under_replicated":       {"topic": {kafkaTopic, false}},
	"unavailable_partitions": {"topic": {kafkaTopic, false}},
	"under_min_isr":          {"topic": {kafkaTopic, false}},
	"at_min_isr":             {"topic": {kafkaTopic, false}},
	"broker_metadata":        nil,
	"broker_registrations":   nil,
	"finalized_features":     nil,
	"broker_configs":         {"broker": {kafkaBroker, true}},
	"log_dirs":               {"broker": {kafkaParams["broker"], false}, "topic": {kafkaParams["topic"], false}},
	"api_versions":           nil,
	"describe_quorum":        {"view": {kafkaParams["view"], false}},
	"end_offsets":            {"topic": {kafkaTopic, true}},
}

func checkKafkaRequest(r *KafkaRequest) *Violation {
	params, ok := KafkaRequestTypes[r.Type]
	if !ok {
		return refuseRequest("kafka.type", "kafka", "未知的 Kafka 管理查询类型")
	}
	for name, value := range r.Params {
		pattern := params[name].Pattern
		if !matchHTTPPattern(pattern, value) {
			return refuseRequest("kafka.param", "kafka", "Kafka 参数多余或取值格式不对")
		}
		// Bound each topic separately to avoid Go's nested repetition limit.
		if pattern == kafkaTopicList {
			for topic := range strings.SplitSeq(value, ",") {
				if len(topic) > 249 {
					return refuseRequest("kafka.param", "kafka", "Kafka 主题名不能超过 249 个字符")
				}
			}
		}
	}
	for name, param := range params {
		if _, present := r.Params[name]; param.Required && !present {
			return refuseRequest("kafka.param", "kafka", "Kafka 请求缺少必填参数 "+name)
		}
	}
	return nil
}

var redisBusinessKeys = sqlWordSet(`
	GET MGET GETRANGE GETEX GETDEL STRLEN HGET HMGET HGETALL HKEYS HVALS HLEN
	LRANGE LINDEX LLEN SMEMBERS SRANDMEMBER SCARD ZRANGE ZRANGEBYSCORE ZREVRANGE ZCARD
	XRANGE XREVRANGE XREAD XINFO XLEN RANDOMKEY DUMP TYPE TTL PTTL EXISTS OBJECT
	SORT GEORADIUS GEOSEARCH JSON.GET FT.SEARCH
`)

var redisSideEffects = sqlWordSet("SLOWLOG:RESET LATENCY:RESET CONFIG:RESETSTAT ACL:LOG:RESET MEMORY:PURGE CLIENT:KILL HOTKEYS:START HOTKEYS:STOP HOTKEYS:RESET COMMANDLOG:RESET")
var redisInfoSections = sqlWordSet("DEFAULT ALL SERVER CLIENTS MEMORY PERSISTENCE STATS REPLICATION CPU COMMANDSTATS LATENCYSTATS ERRORSTATS CLUSTER KEYSPACE KEYSIZES THREADS")
var redisClientTypes = sqlWordSet("NORMAL MASTER REPLICA PUBSUB PRIMARY")
var redisCommandName = regexp.MustCompile(`^[A-Za-z0-9_.|-]+$`)

var redisExpensive = sqlWordSet("KEYS SCAN HSCAN SSCAN ZSCAN DEBUG MONITOR SUBSCRIBE PSUBSCRIBE SSUBSCRIBE SYNC PSYNC")

// Bounds are counts of arguments following the command and its subcommand.
type redisArity struct{ min, max int }

var redisDiagnosticCommands = map[string]map[string]redisArity{
	"INFO": nil, "PING": nil, "ROLE": nil, "DBSIZE": nil, "LASTSAVE": nil, "TIME": nil,
	"SLOWLOG":    {"GET": {0, 1}, "LEN": {}},
	"CLIENT":     {"LIST": {0, 2}, "INFO": {}},
	"LATENCY":    {"LATEST": {}, "DOCTOR": {}, "HISTORY": {1, 1}, "HISTOGRAM": {1, 14}},
	"MEMORY":     {"STATS": {}, "DOCTOR": {}, "MALLOC-STATS": {}},
	"CONFIG":     {"GET": {1, 1}},
	"CLUSTER":    {"INFO": {}, "NODES": {}, "SHARDS": {}, "LINKS": {}, "SLOTS": {}, "MYID": {}},
	"COMMAND":    {"COUNT": {}, "DOCS": {0, 1}, "INFO": {0, 1}},
	"MODULE":     {"LIST": {}},
	"ACL":        {"CAT": {0, 1}, "LOG": {1, 1}},
	"COMMANDLOG": {"GET": {2, 2}},
}

func checkRedisRequest(args []string) *Violation {
	bad := refuseRequest("redis.command", "redis", "Redis 命令或参数不在诊断白名单内")
	if len(args) == 0 || len(args) > 16 {
		return bad
	}
	command := strings.ToUpper(args[0])
	sub := ""
	if len(args) > 1 {
		sub = strings.ToUpper(args[1])
	}
	action := command + ":" + sub
	if action == "ACL:LOG" && len(args) > 2 {
		action += ":" + strings.ToUpper(args[2])
	}
	if redisSideEffects[action] {
		return refuseRequest("request.side_effect", "redis", "此操作会清零统计或改变服务端状态")
	}
	if redisExpensive[command] {
		return refuseRequest("redis.expensive", "redis", "不允许会扫描、持续监听或干扰生产的 Redis 操作")
	}
	if redisBusinessKeys[command] || action == "MEMORY:USAGE" || action == "HOTKEYS:GET" {
		if !redisBusinessKeys[command] {
			command += " " + sub
		}
		return refuseRequest("redis.business_key", "redis", "不允许使用 "+command)
	}
	for _, arg := range args {
		if len(arg) == 0 || len(arg) > 512 || strings.ContainsFunc(arg, unicode.IsControl) {
			return bad
		}
	}
	subs, ok := redisDiagnosticCommands[command]
	if !ok {
		return bad
	}
	if subs == nil {
		if len(args) == 1 || command == "INFO" && len(args) == 2 && redisInfoSections[sub] {
			return nil
		}
		return bad
	}
	arity, ok := subs[sub]
	if !ok || len(args)-2 < arity.min || len(args)-2 > arity.max {
		return bad
	}
	if command == "CLIENT" && sub == "LIST" && len(args) != 2 &&
		(len(args) != 4 || !strings.EqualFold(args[2], "TYPE") || !redisClientTypes[strings.ToUpper(args[3])]) {
		return bad
	}
	if command == "LATENCY" && sub == "HISTOGRAM" && slices.ContainsFunc(args[2:], func(name string) bool {
		return !redisCommandName.MatchString(name)
	}) {
		return bad
	}
	if action == "CONFIG:GET" && !slices.Contains(redisConfigNames, strings.ToLower(args[2])) {
		return bad
	}
	if action == "COMMANDLOG:GET" && !slices.Contains([]string{"slow", "large-request", "large-reply"}, strings.ToLower(args[3])) {
		return bad
	}
	if action == "COMMANDLOG:GET" || command == "ACL" && sub == "LOG" {
		n, err := strconv.Atoi(args[2])
		if err != nil || n < 1 || n > 32 {
			return refuseRequest("redis.expensive", "redis", "日志条数必须在 1 到 32 之间")
		}
	}
	if command == "SLOWLOG" && sub == "GET" && len(args) == 3 {
		n, err := strconv.Atoi(args[2])
		if err != nil || n < 1 || n > 128 {
			return refuseRequest("redis.expensive", "redis", "SLOWLOG GET 的条数必须在 1 到 128 之间")
		}
	}
	return nil
}

const httpQueryKey = `^[A-Za-z0-9_.-]{1,64}$`
const defaultHTTPQueryValue = `^[A-Za-z0-9_.,:-]{1,128}$`

func checkHTTPRequest(spec *HTTPSpec, r *HTTPRequest) *Violation {
	// Each route is reviewed for read-only behavior before registration.
	bad := refuseRequest("http.path", "http", "HTTP 路径不在允许的范围内")
	if r == nil {
		return bad
	}
	path := r.Path
	if !safeHTTPPath(path) || strings.ContainsAny(path, " ;") || slices.Contains(strings.Split(path, "/"), ".") ||
		spec.checkPath != nil && !spec.checkPath(r.Path) {
		return bad
	}
	var route *HTTPRoute
	for i := range spec.Routes {
		if matchesHTTPRoute(spec.Routes[i], r.Path) {
			route = &spec.Routes[i]
			break
		}
	}
	if route == nil {
		return bad
	}
	for _, key := range route.Required {
		if r.Query[key] == "" {
			return refuseRequest("http.path", "http.query."+key, "缺少必填 HTTP 查询参数")
		}
	}
	for key, value := range r.Query {
		pattern := route.Query[key]
		if !matchHTTPPattern(httpQueryKey, key) || !matchHTTPPattern(pattern, value) {
			return refuseRequest("http.path", "http.query."+key, "HTTP 查询参数名或取值不在允许的范围内")
		}
	}
	if spec.checkQuery != nil {
		return spec.checkQuery(route.Path, r.Query)
	}
	return nil
}
