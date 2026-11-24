package skilltool

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// Operation is a catalog operation resolved for one run: the platform sends it inside Tool.Op, the
// Edge picks one variant by the version and traits it detects.
type Operation struct {
	Name     string     `json:"name"`
	Requires []Precheck `json:"requires,omitempty"`
	Variants []Variant  `json:"variants"` // in catalog order: site variants first, then newest built-in first
}

type Variant struct {
	Versions string            `json:"versions,omitempty"` // range expression, "" for any
	When     map[string]string `json:"when,omitempty"`
	Requires []Precheck        `json:"requires,omitempty"`
	Request  Request           `json:"request"` // may hold {{param}} placeholders, see RenderRequest
}

// Precheck checks that the data source can answer before running a catalog operation.
type Precheck struct {
	Name    string  `json:"name" yaml:"name"`
	Request Request `json:"request" yaml:",inline"`
	Expect  string  `json:"expect" yaml:"expect"`
	Message string  `json:"message" yaml:"message"`
}

// Diagnostic marks a tool whose request the model writes; its params are fixed per protocol (DiagnosticParams).
type Diagnostic struct {
	Protocol string `json:"protocol"`
}

func DiagnosticParams(protocol string, component ...string) []Param {
	statement := Param{Name: "statement", Type: TypeText, Required: true, Description: "一条 SELECT、SHOW 或 EXPLAIN，只能查系统库"}
	switch protocol {
	case ProtocolSQLServer, ProtocolOracle:
		statement.Required = false
		statement.Description = "单条目录 SELECT，可缩小 TOP/FETCH 上限。与 template 二选一。"
		params := []Param{statement,
			{Name: "template", Type: TypeString, Pattern: "^[a-z][a-z0-9_]{1,39}$", Description: "目录操作名，不含组件前缀，比如 connection_count 或 instance_info"},
			{Name: "rows", Type: TypeInt, Min: 1, Max: 200, Description: "选择 template 时可指定更小的行数上限"},
		}
		if protocol == ProtocolSQLServer {
			params = append(params, Param{Name: "include_sensitive_text", Type: TypeBool,
				Description: "显式运行语句摘要模板；工具会遮蔽 SQL 文本"})
		}
		return params
	case ProtocolMongoDB:
		return []Param{
			{Name: "command", Type: TypeEnum, Required: true, Values: slices.Clone(mongoCommands)},
			{Name: "section", Type: TypeEnum, Values: slices.Clone(mongoSections)},
			{Name: "parameter", Type: TypeEnum, Values: slices.Clone(mongoParameters)},
			{Name: "log", Type: TypeEnum, Values: slices.Clone(mongoLogs), Description: "getLog 使用的内存日志来源"},
			{Name: "seconds", Type: TypeInt, Min: 1, Max: 60, Description: "兼容 currentOp 请求的 Picus 筛选阈值（秒）"},
			{Name: "min_runtime_seconds", Type: TypeInt, Min: 1, Max: 60, Description: "aggregate 固定 $currentOp 管道的 Picus 筛选阈值（秒）"},
		}
	case ProtocolEtcd:
		return []Param{
			{Name: "method", Type: TypeEnum, Required: true, Values: []string{"GET", "POST"}},
			{Name: "path", Type: TypeText, Required: true, Description: "/health、/livez、/readyz、/version、/metrics、/v3/maintenance/status、/v3/maintenance/alarm 或 /v3/cluster/member/list"},
			{Name: "body", Type: TypeText, Description: "普通 POST 填 {}；告警 POST 填 {\"action\":\"GET\"}"},
			{Name: "view", Type: TypeEnum, Values: []string{"latency", "elections", "storage"}},
		}
	case ProtocolRocketMQ:
		return []Param{
			{Name: "code", Type: TypeInt, Required: true, Min: 1, Max: 1007, Description: "目录核对过的只读请求码"},
			{Name: "ext_fields", Type: TypeText, Description: "目录允许的字符串字段，格式 k=v&k2=v2；协议固定字段由 Edge 填写"},
			{Name: "include_expensive", Type: TypeBool, Description: "显式启用全量查询或消费者内部状态查询"},
		}
	case ProtocolClickHouse:
		statement.Description = "单条 SELECT，只查一张白名单 system 表，指定列和 LIMIT（1–1000）。日志须有 event_date 下界和最多 180 分钟的 event_time 窗口。"
		return []Param{statement}
	case ProtocolMySQL:
		return []Param{statement, {Name: "format", Type: TypeEnum, Values: []string{"table", "vertical", "batch"}, Default: "table"}}
	case ProtocolPostgres:
		return []Param{statement, {Name: "format", Type: TypeEnum, Values: []string{"aligned", "expanded", "unaligned"}, Default: "aligned"},
			{Name: "database", Type: TypeString, Pattern: databaseNamePattern}}
	case ProtocolRedis:
		return []Param{{Name: "command", Type: TypeText, Required: true, Description: "一条诊断命令和参数，空格分隔，参数含空格时用双引号"}}
	case ProtocolKafka:
		params := []Param{{Name: "request", Type: TypeEnum, Values: slices.Sorted(maps.Keys(KafkaRequestTypes)), Required: true}}
		for _, name := range []string{"group", "topic", "broker", "internal", "view", "members", "verbose"} {
			params = append(params, Param{Name: name, Type: TypeString, Pattern: kafkaParams[name]})
		}
		return params
	case ProtocolZooKeeper:
		return []Param{{Name: "word", Type: TypeEnum, Required: true, Values: slices.Clone(FourLetterWords)}}
	case ProtocolKeepalived:
		return []Param{
			{Name: "request", Type: TypeEnum, Required: true, Values: []string{"process", "vip", "config", "log"}},
			{Name: "lines", Type: TypeInt, Min: 1, Max: 200, Description: "log 必填，最多 200 行"},
			{Name: "filter", Type: TypeEnum, Values: []string{"all", "state", "errors"}, Description: "log 必填"},
		}
	case ProtocolHTTP:
		description := "从下面的只读路径里选一个，填路径里的参数"
		if len(component) != 0 {
			info, _ := LookupComponent(component[0])
			if info.HTTP != nil {
				var routes []string
				for _, route := range info.HTTP.Routes {
					path := route.Path
					for _, name := range slices.Sorted(maps.Keys(route.Segments)) {
						path += " " + name + "=" + route.Segments[name]
					}
					for _, name := range slices.Sorted(maps.Keys(route.Query)) {
						path += " ?" + name + "=" + route.Query[name]
						if slices.Contains(route.Required, name) {
							path += "（必填）"
						}
					}
					routes = append(routes, path)
				}
				description += "。可用路径：" + strings.Join(routes, "；")
			}
		}
		if len(component) != 0 {
			switch component[0] {
			case "docker":
				description += "。stats 固定 stream=false&one-shot=true；logs 填 tail 及 stdout=true 或 stderr=true；events 填 since=-N&until=now，N 为 1–86400。"
			case "loki":
				description += "。索引查询的 start/end 是距离现在的秒数，start 须大于 end。"
			}
		}
		return []Param{{Name: "path", Type: TypeText, Required: true, Description: description},
			{Name: "query", Type: TypeText, Description: "可选查询参数，仅使用所选路由允许的参数，格式 k=v&k2=v2"}}
	default:
		return nil
	}
}

// DiagnosticRequest builds the request of a diagnostic call from its checked argument values.
func DiagnosticRequest(protocol string, values map[string]string) (Request, error) {
	switch protocol {
	case ProtocolSQLServer, ProtocolOracle:
		statement, name, rows := values["statement"], values["template"], values["rows"]
		if (statement == "") == (name == "") || name == "" && rows != "" {
			return Request{}, refuseRequest("s3.sql", "sql", "填写 statement 或 template 其中一项，rows 只与 template 配合")
		}
		if name != "" {
			var refusal *Violation
			statement, refusal = s3SQLNamedStatement(protocol, name, rows)
			if refusal != nil {
				return Request{}, refusal
			}
		}
		return Request{SQL: &SQLRequest{Statement: statement, IncludeSensitiveText: values["include_sensitive_text"]}}, nil
	case ProtocolMySQL, ProtocolPostgres, ProtocolClickHouse:
		return Request{SQL: &SQLRequest{Statement: values["statement"], Format: values["format"], Database: values["database"]}}, nil
	case ProtocolMongoDB:
		return Request{MongoDB: &MongoDBRequest{Command: values["command"], Section: values["section"],
			Parameter: values["parameter"], Log: values["log"], Seconds: values["seconds"], MinRuntimeSeconds: values["min_runtime_seconds"]}}, nil
	case ProtocolEtcd:
		return Request{Etcd: &EtcdRequest{Method: values["method"], Path: values["path"],
			Body: values["body"], View: values["view"]}}, nil
	case ProtocolRocketMQ:
		fields := make(map[string]string)
		if input := values["ext_fields"]; input != "" {
			for pair := range strings.SplitSeq(input, "&") {
				key, value, ok := strings.Cut(pair, "=")
				if _, duplicate := fields[key]; !ok || duplicate || key == "" || value == "" {
					return Request{}, refuseRequest("rocketmq.request", "rocketmq.ext_fields", "请填写互不重复的 k=v 字段")
				}
				fields[key] = value
			}
		}
		return Request{RocketMQ: &RocketMQRequest{Code: values["code"], ExtFields: fields, IncludeExpensive: values["include_expensive"]}}, nil
	case ProtocolRedis:
		args, err := redisDiagnosticArgs(values["command"])
		return Request{Redis: args}, err
	case ProtocolKafka:
		r := &KafkaRequest{Type: values["request"], Params: make(map[string]string)}
		allowed, ok := KafkaRequestTypes[r.Type]
		if !ok {
			return Request{}, refuseRequest("kafka.type", "kafka", "未知的 Kafka 管理查询类型")
		}
		for name, value := range values {
			if name == "request" {
				continue
			}
			if _, ok := allowed[name]; !ok {
				return Request{}, refuseRequest("kafka.param", "kafka", "该 Kafka 查询不接受参数 "+name)
			}
			r.Params[name] = value
		}
		return Request{Kafka: r}, nil
	case ProtocolZooKeeper:
		return Request{FourLetter: values["word"]}, nil
	case ProtocolKeepalived:
		return Request{Keepalived: &KeepalivedRequest{Type: values["request"], Lines: values["lines"], Filter: values["filter"]}}, nil
	case ProtocolHTTP:
		r := &HTTPRequest{Path: values["path"], Query: make(map[string]string)}
		if query := values["query"]; query != "" {
			for pair := range strings.SplitSeq(query, "&") {
				key, value, ok := strings.Cut(pair, "=")
				if !ok || key == "" || value == "" {
					return Request{}, refuseRequest("http.path", "http", "查询参数要写成 k=v&k2=v2")
				}
				if _, duplicate := r.Query[key]; duplicate {
					return Request{}, refuseRequest("http.path", "http", "查询参数名不能重复")
				}
				r.Query[key] = value
			}
		}
		return Request{HTTP: r}, nil
	default:
		return Request{}, refuseRequest("request.protocol", "", "未知的诊断协议")
	}
}

func redisDiagnosticArgs(command string) ([]string, error) {
	var args []string
	var arg strings.Builder
	inQuote, started := false, false
	for i := 0; i < len(command); i++ {
		c := command[i]
		switch {
		case c == '"':
			inQuote = !inQuote
			started = true
		case inQuote && c == '\\' && i+1 < len(command) && (command[i+1] == '"' || command[i+1] == '\\'):
			i++
			arg.WriteByte(command[i])
		case c == ' ' && !inQuote:
			if started {
				args = append(args, arg.String())
				arg.Reset()
				started = false
			}
		default:
			arg.WriteByte(c)
			started = true
		}
	}
	if inQuote {
		return nil, refuseRequest("redis.command", "redis", "参数的双引号未闭合")
	}
	if started {
		args = append(args, arg.String())
	}
	if len(args) == 0 {
		return nil, refuseRequest("redis.command", "redis", "需要一条 Redis 诊断命令")
	}
	return args, nil
}

var embeddedRequestValue = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
var embeddedHTTPPathValue = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

// RenderRequest fills a variant's placeholders from checked values (like Render: int and enum may be
// embedded in SQL and paths; identifiers can fill a whole HTTP path segment. Address is not allowed).
func RenderRequest(component string, r Request, values map[string]string) (Request, error) {
	return mapRequest(r, func(field, template string) (string, error) {
		// Replace only the tokens in the template. Inserted values are never expanded again.
		var result strings.Builder
		rest := template
		for {
			start := strings.Index(rest, "{{")
			if start < 0 {
				result.WriteString(rest)
				return result.String(), nil
			}
			result.WriteString(rest[:start])
			match := placeholderPattern.FindStringSubmatch(rest[start:])
			if match == nil || !strings.HasPrefix(rest[start:], match[0]) || match[1] == AddressPlaceholder {
				return "", fmt.Errorf("%s：占位符无效", field)
			}
			replacement, present := values[match[1]]
			offset := len(template) - len(rest) + start
			end := start + len(match[0])
			wholeSegment := field == "http.path" && strings.HasPrefix(template, "/") && offset > 0 && template[offset-1] == '/' &&
				(end == len(rest) || rest[end] == '/')
			validEmbedded := embeddedRequestValue.MatchString(replacement)
			if wholeSegment {
				switch component {
				case "eureka":
					validEmbedded = embeddedHTTPPathValue.MatchString(replacement)
				case "elasticsearch":
					validEmbedded = matchHTTPPattern(elasticsearchIndex, replacement)
					if strings.HasPrefix(template, "/_cat/thread_pool/") {
						validEmbedded = matchHTTPPattern(elasticsearchPools, replacement)
					}
				case "orchestrator":
					validEmbedded = matchHTTPPattern(orchestratorCluster, replacement)
				}
			}
			if component == "rabbitmq" && field == "http.path" {
				if !wholeSegment || !present || !rabbitMQPathValue(replacement) {
					return "", fmt.Errorf("%s：RabbitMQ 占位符需要安全的完整路径段", field)
				}
			} else if template != match[0] && (!present || !validEmbedded) {
				return "", fmt.Errorf("%s：内嵌占位符需要安全的整数或枚举取值", field)
			}
			result.WriteString(replacement)
			rest = rest[start+len(match[0]):]
		}
	})
}

func mapRequest(r Request, transform func(field, value string) (string, error)) (Request, error) {
	var err error
	field := func(name, value string) string {
		if err != nil {
			return ""
		}
		var result string
		result, err = transform(name, value)
		return result
	}
	values := func(prefix string, src map[string]string) map[string]string {
		if src == nil {
			return nil
		}
		dst := make(map[string]string, len(src))
		for _, name := range slices.Sorted(maps.Keys(src)) {
			value := field(prefix+name, src[name])
			if value != "" || src[name] == "" {
				dst[name] = value
			}
		}
		return dst
	}
	if r.SQL != nil {
		r.SQL = &SQLRequest{Statement: field("sql.statement", r.SQL.Statement),
			Format: field("sql.format", r.SQL.Format), Database: field("sql.database", r.SQL.Database), Columns: r.SQL.Columns,
			IncludeSensitiveText: field("sql.include_sensitive_text", r.SQL.IncludeSensitiveText)}
	}
	if r.Redis != nil {
		args := make([]string, 0, len(r.Redis))
		for i, arg := range r.Redis {
			value := field(fmt.Sprintf("redis[%d]", i), arg)
			if value != "" || arg == "" {
				args = append(args, value)
			}
		}
		r.Redis = args
	}
	if r.Kafka != nil {
		r.Kafka = &KafkaRequest{Type: field("kafka.type", r.Kafka.Type), Params: values("kafka.params.", r.Kafka.Params)}
	}
	if r.FourLetter != "" {
		r.FourLetter = field("four_letter", r.FourLetter)
	}
	if r.HTTP != nil {
		r.HTTP = &HTTPRequest{Path: field("http.path", r.HTTP.Path), Query: values("http.query.", r.HTTP.Query)}
	}
	if r.MongoDB != nil {
		r.MongoDB = &MongoDBRequest{Command: field("mongodb.command", r.MongoDB.Command),
			Section: field("mongodb.section", r.MongoDB.Section), Parameter: field("mongodb.parameter", r.MongoDB.Parameter),
			Log: field("mongodb.log", r.MongoDB.Log), Seconds: field("mongodb.seconds", r.MongoDB.Seconds),
			MinRuntimeSeconds: field("mongodb.min_runtime_seconds", r.MongoDB.MinRuntimeSeconds)}
	}
	if r.Etcd != nil {
		r.Etcd = &EtcdRequest{Method: field("etcd.method", r.Etcd.Method), Path: field("etcd.path", r.Etcd.Path),
			Body: field("etcd.body", r.Etcd.Body), View: field("etcd.view", r.Etcd.View)}
	}
	if r.RocketMQ != nil {
		r.RocketMQ = &RocketMQRequest{Code: field("rocketmq.code", r.RocketMQ.Code),
			ExtFields:        values("rocketmq.ext_fields.", r.RocketMQ.ExtFields),
			IncludeExpensive: field("rocketmq.include_expensive", r.RocketMQ.IncludeExpensive)}
	}
	if r.Keepalived != nil {
		r.Keepalived = &KeepalivedRequest{Type: field("keepalived.type", r.Keepalived.Type),
			Lines: field("keepalived.lines", r.Keepalived.Lines), Filter: field("keepalived.filter", r.Keepalived.Filter)}
	}
	return r, err
}
