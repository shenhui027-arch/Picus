package skilltool

// Request is one protocol-level read-only request: the unit the policy judges and a driver runs.
// Exactly one field is set, the one of the component's protocol.
type Request struct {
	SQL        *SQLRequest        `json:"sql,omitempty" yaml:"sql,omitempty"`
	Redis      []string           `json:"redis,omitempty" yaml:"redis,omitempty"` // command and arguments
	Kafka      *KafkaRequest      `json:"kafka,omitempty" yaml:"kafka,omitempty"`
	FourLetter string             `json:"four_letter,omitempty" yaml:"four_letter,omitempty"` // ZooKeeper word
	HTTP       *HTTPRequest       `json:"http,omitempty" yaml:"http,omitempty"`
	MongoDB    *MongoDBRequest    `json:"mongodb,omitempty" yaml:"mongodb,omitempty"`
	Etcd       *EtcdRequest       `json:"etcd,omitempty" yaml:"etcd,omitempty"`
	RocketMQ   *RocketMQRequest   `json:"rocketmq,omitempty" yaml:"rocketmq,omitempty"`
	Keepalived *KeepalivedRequest `json:"keepalived,omitempty" yaml:"keepalived,omitempty"`
}

type SQLRequest struct {
	Statement string `json:"statement" yaml:"statement"`
	// Format is how rows are shown: table, vertical, batch, batch-noheader (mysql family);
	// aligned, expanded, unaligned, tuples (postgres). "" is table for mysql, aligned for postgres.
	Format               string `json:"format,omitempty" yaml:"format,omitempty"`
	Columns              string `json:"columns,omitempty" yaml:"columns,omitempty"`   // MySQL-family catalog SHOW output allowlist
	Database             string `json:"database,omitempty" yaml:"database,omitempty"` // postgres only; "" uses the connection's
	IncludeSensitiveText string `json:"include_sensitive_text,omitempty" yaml:"include_sensitive_text,omitempty"`
}

type KafkaRequest struct {
	Type   string            `json:"type" yaml:"type"`                         // one of KafkaRequestTypes
	Params map[string]string `json:"params,omitempty" yaml:"params,omitempty"` // as KafkaRequestTypes declares
}

type HTTPRequest struct {
	Path  string            `json:"path" yaml:"path"`
	Query map[string]string `json:"query,omitempty" yaml:"query,omitempty"`
}

type KeepalivedRequest struct {
	Type   string `json:"type" yaml:"type"`
	Lines  string `json:"lines,omitempty" yaml:"lines,omitempty"`
	Filter string `json:"filter,omitempty" yaml:"filter,omitempty"`
}

type MongoDBRequest struct {
	Command           string `json:"command" yaml:"command"`
	Section           string `json:"section,omitempty" yaml:"section,omitempty"`
	Parameter         string `json:"parameter,omitempty" yaml:"parameter,omitempty"`
	Log               string `json:"log,omitempty" yaml:"log,omitempty"`
	Seconds           string `json:"seconds,omitempty" yaml:"seconds,omitempty"`
	MinRuntimeSeconds string `json:"min_runtime_seconds,omitempty" yaml:"min_runtime_seconds,omitempty"`
}

type EtcdRequest struct {
	Method string `json:"method" yaml:"method"`
	Path   string `json:"path" yaml:"path"`
	Body   string `json:"body,omitempty" yaml:"body,omitempty"`
	View   string `json:"view,omitempty" yaml:"view,omitempty"`
}

type RocketMQRequest struct {
	Code             string            `json:"code" yaml:"code"`
	IncludeExpensive string            `json:"include_expensive,omitempty" yaml:"include_expensive,omitempty"`
	ExtFields        map[string]string `json:"ext_fields,omitempty" yaml:"ext_fields,omitempty"`
}

func (r Request) field() string {
	var fields []string
	if r.SQL != nil {
		fields = append(fields, "sql")
	}
	if r.Redis != nil {
		fields = append(fields, "redis")
	}
	if r.Kafka != nil {
		fields = append(fields, "kafka")
	}
	if r.FourLetter != "" {
		fields = append(fields, "four_letter")
	}
	if r.HTTP != nil {
		fields = append(fields, "http")
	}
	if r.Keepalived != nil {
		fields = append(fields, "keepalived")
	}
	if r.MongoDB != nil {
		fields = append(fields, "mongodb")
	}
	if r.Etcd != nil {
		fields = append(fields, "etcd")
	}
	if r.RocketMQ != nil {
		fields = append(fields, "rocketmq")
	}
	if len(fields) != 1 {
		return ""
	}
	return fields[0]
}

func requestField(protocol string) string {
	switch protocol {
	case ProtocolMySQL, ProtocolPostgres, ProtocolClickHouse, ProtocolSQLServer, ProtocolOracle:
		return "sql"
	case ProtocolZooKeeper:
		return "four_letter"
	default:
		return protocol
	}
}

func matchesRequestField(protocol, field string) bool {
	return field == requestField(protocol) || protocol == ProtocolClickHouse && field == "http"
}

// RuleHint says, in Chinese for the model, what may be changed after a refusal by rule and what not.
func RuleHint(rule string) string {
	switch rule {
	case "s3.sql":
		return "复制目录中的 SELECT 模板，可以调整排版和 TOP/FETCH 上限。视图、列、过滤、函数和参数名必须保持模板形状。"
	case "mongodb.command":
		return "选用固定诊断命令，只填写该命令允许的 section、parameter 或 seconds。"
	case "etcd.request":
		return "填写白名单里的方法和路径。告警 POST 请求必须是 GET 动作，其他 POST 只接收空对象。"
	case "rocketmq.request":
		return "使用当前服务与版本支持的请求码，按目录填写对应 extFields。较重的请求需要额外开放。"
	case "clickhouse.sql":
		return "使用单表 SELECT … FROM system.白名单表，指定诊断列和 LIMIT。禁止子查询、表函数、注释和 SETTINGS。"
	case "sql.kind":
		return "可以换成 SELECT、允许的 SHOW 或不实际执行查询的 EXPLAIN。禁止写入、SELECT INTO 和加行锁。"
	case "sql.source":
		return "只能查系统库和系统视图（MySQL 系包括 information_schema、performance_schema、sys 及少数 mysql 系统表，PostgreSQL 包括 pg_catalog、pg_stat_*、information_schema）。ProxySQL 只查登记的统计表。可以换表名、列、条件和写法，禁止读取业务表。"
	case "sql.function":
		return "可以改用允许的只读内置函数或去掉函数调用。禁止调用会等待、加锁、读文件、执行外部命令的函数和未明确允许的存储函数。"
	case "sql.syntax":
		return "只写一条语句。去掉注释、多余的分号、反斜杠和赋值，字符串用单引号。"
	case "sql.limit":
		return "目录 SELECT 请加 LIMIT。大元数据视图的诊断查询请加 WHERE table_schema = …（PostgreSQL 系统目录用对应的筛选列）或 LIMIT。"
	case "request.side_effect":
		return "改用读取后保留原数据和状态的统计表或诊断命令。禁止清零或改变服务端状态。"
	case "redis.expensive":
		return "改用轻量诊断命令，例如 INFO、LATENCY HISTORY 或限定条数的 SLOWLOG GET。"
	case "redis.business_key":
		return "读业务键的命令（GET、HGETALL、MEMORY USAGE 等）一律不允许，可以换成 INFO、MEMORY STATS、SLOWLOG 等诊断命令。"
	case "redis.command":
		return "改用允许的诊断命令和参数。禁止修改配置或数据、监听命令流和读取口令散列。"
	case "kafka.type":
		return "从工具声明的 request 取值中选一个管理查询。禁止读消息内容或修改集群。"
	case "kafka.param":
		return "按所选管理查询填写必填参数，删掉它不用的参数，名称只用允许的字符。"
	case "zookeeper.word":
		return "从工具声明的 word 取值中选一条只读四字命令。"
	case "http.method":
		return "只接受白名单中的只读 GET 路径。"
	case "keepalived.request":
		return "请选择 process、vip、config 或 log。只有 log 可填写 lines（1–200）和 filter（all、state、errors）。"
	case "http.path":
		return "从该组件的只读路径白名单中选一个，按要求填路径参数和查询参数。"
	case "request.protocol":
		return "用当前组件的诊断工具，只提交该组件协议规定的一种请求。"
	default:
		return ""
	}
}
