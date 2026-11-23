package skilltool

import (
	"regexp"
	"strconv"
	"strings"
)

const clickHouseVersionStatement = "SELECT version() AS version, uptime() AS uptime_seconds, currentDatabase() AS db"

type clickHouseTable struct {
	columns string
	text    string
}

var clickHouseTables = map[string]clickHouseTable{
	"processes":             {"query_id user elapsed read_rows read_bytes memory_usage peak_memory_usage is_cancelled", "query"},
	"metrics":               {"metric value", ""},
	"events":                {"event value", ""},
	"asynchronous_metrics":  {"metric value", ""},
	"parts":                 {"database table partition active rows bytes_on_disk modification_time", ""},
	"merges":                {"database table elapsed progress num_parts result_part_name is_mutation total_size_bytes_compressed bytes_read_uncompressed rows_read memory_usage", ""},
	"mutations":             {"database table mutation_id create_time parts_to_do is_done latest_failed_part latest_fail_time", "latest_fail_reason"},
	"replicas":              {"database table is_leader is_readonly is_session_expired queue_size inserts_in_queue merges_in_queue part_mutations_in_queue queue_oldest_time absolute_delay last_queue_update total_replicas active_replicas", "last_queue_update_exception zookeeper_exception"},
	"replication_queue":     {"database table type create_time num_tries num_postponed is_currently_executing last_attempt_time new_part_name source_replica", "last_exception postpone_reason"},
	"replicated_fetches":    {"database table elapsed progress result_part_name source_replica_hostname total_size_bytes_compressed bytes_read_compressed", ""},
	"distribution_queue":    {"database table is_blocked error_count data_files data_compressed_bytes broken_data_files broken_data_compressed_bytes", "last_exception"},
	"disks":                 {"name path free_space total_space keep_free_space type", ""},
	"errors":                {"name code value last_error_time", "last_error_message"},
	"query_log":             {"event_date event_time type user query_duration_ms read_rows read_bytes memory_usage exception_code", "exception query"},
	"part_log":              {"event_date event_time event_type database table part_name error duration_ms", "exception"},
	"detached_parts":        {"database table reason", ""},
	"clusters":              {"cluster shard_num replica_num host_name port is_local errors_count slowdowns_count estimated_recovery_time", ""},
	"settings":              {"name changed", ""},
	"merge_tree_settings":   {"name changed", ""},
	"server_settings":       {"name changed", ""},
	"tables":                {"database name engine total_rows total_bytes", ""},
	"dictionaries":          {"database name status type bytes_allocated element_count loading_duration last_successful_update_time", "last_exception"},
	"distributed_ddl_queue": {"entry cluster host status exception_code query_create_time", ""},
	"warnings":              {"message", ""},
	"zookeeper_connection":  {"name host port index is_expired keeper_api_version session_uptime_elapsed_seconds", ""},
	"zookeeper":             {"name ctime mtime numchildren datalength", ""},
}

const (
	chIdentifier = `[a-z_][a-z0-9_]*`
	chString     = `'[a-z0-9_ ./:%-]*'`
	chNumber     = `-?[0-9]+(?:\.[0-9]+)?`
	chLiteral    = `(?:` + chString + `|` + chNumber + `)`
)

var (
	chSelect           = regexp.MustCompile(`(?is)\ASELECT\s+(.+?)\s+FROM\s+system\.([a-z_]+)(?:\s+WHERE\s+(.+?))?(?:\s+GROUP\s+BY\s+(.+?))?(?:\s+ORDER\s+BY\s+(.+?))?\s+LIMIT\s+([0-9]{1,4})\z`)
	chProjection       = regexp.MustCompile(`(?i)\A(` + chIdentifier + `)(?:\s+AS\s+(` + chIdentifier + `))?(?:\s*,\s*|\s*$)`)
	chAggregate        = regexp.MustCompile(`(?i)\A(count|sum|min|max|avg|uniq)\(\s*(` + chIdentifier + `)?\s*\)(?:\s+AS\s+(` + chIdentifier + `))?(?:\s*,\s*|\s*$)`)
	chText             = regexp.MustCompile(`(?i)\A(left|substring)\(\s*(` + chIdentifier + `)\s*,\s*(?:(1)\s*,\s*)?([0-9]{1,3})\s*\)\s+AS\s+(` + chIdentifier + `)(?:\s*,\s*|\s*$)`)
	chPredicate        = regexp.MustCompile(`(?i)\A(` + chIdentifier + `)(?:\s*(?:=|!=|<>|>=|<=|>|<)\s*` + chLiteral + `|\s+(?:NOT\s+)?LIKE\s+` + chString + `|\s+(?:NOT\s+)?IN\s*\(\s*` + chLiteral + `(?:\s*,\s*` + chLiteral + `)*\s*\))?(?:\s+(AND|OR)\s+|\s*$)`)
	chExceptionPresent = regexp.MustCompile(`(?i)\Alast_exception\s*!=\s*''(?:\s+(?:AND|OR))?\s*\z`)
	chSort             = regexp.MustCompile(`(?i)\A(` + chIdentifier + `)(?:\s+(?:ASC|DESC))?(?:\s+NULLS\s+(?:FIRST|LAST))?\z`)
	chLogWindow        = regexp.MustCompile(`(?i)\Aevent_date\s*>=\s*today\(\)\s*-\s*1\s+AND\s+event_time\s*>\s*now\(\)\s*-\s*INTERVAL\s+([0-9]{1,3})\s+MINUTE(?:\s+AND\s+|$)`)
	chKeeperPath       = regexp.MustCompile(`(?i)\Apath\s*=\s*'(?:/|/clickhouse(?:/tables|/task_queue)?)'\z`)
	chSettingFilter    = regexp.MustCompile(`(?i)\A(?:changed|name\s+IN\s*\(\s*` + chString + `(?:\s*,\s*` + chString + `)*\s*\))\z`)
	chReservedAlias    = sqlWordSet("SELECT FROM WHERE GROUP BY ORDER LIMIT HAVING AS AND OR NOT IS IN LIKE GLOBAL FINAL SAMPLE OFFSET SETTINGS FORMAT INTO OUTFILE UNION WITH ARRAY JOIN TOTALS DISTINCT ALL PREWHERE EXCEPT INTERSECT NULL TRUE FALSE")
)

func checkClickHouseSQL(r *SQLRequest) *Violation {
	bad := func(reason string) *Violation { return refuseRequest("clickhouse.sql", "sql", reason) }
	statement := strings.TrimSpace(r.Statement)
	if r.Format != "" || r.Database != "" || r.Columns != "" || len(statement) > 4000 ||
		strings.ContainsAny(statement, "#;\\`\"") || strings.Contains(statement, "--") ||
		strings.Contains(statement, "/*") || strings.Contains(statement, "*/") {
		return bad("ClickHouse 只允许固定输出格式和一条无注释的 SELECT")
	}
	for _, c := range statement {
		if c > '~' || c < ' ' && c != '\t' && c != '\r' && c != '\n' {
			return bad("ClickHouse 诊断 SQL 只允许可打印 ASCII 和换行")
		}
	}
	if statement == clickHouseVersionStatement {
		return nil
	}
	m := chSelect.FindStringSubmatch(statement)
	if m == nil {
		return bad("需要 SELECT 指定列 FROM system.白名单表并带 LIMIT")
	}
	name := strings.ToLower(m[2])
	table, ok := clickHouseTables[name]
	if !ok {
		return bad("该 system 表不在诊断白名单内")
	}
	limit, _ := strconv.Atoi(m[6])
	if limit < 1 || limit > MaxRows {
		return bad("LIMIT 必须在 1 到 1000 之间")
	}

	columns := sqlWordSet(strings.ToUpper(table.columns))
	text := sqlWordSet(strings.ToUpper(table.text))
	where := m[3]
	settings := name == "settings" || name == "server_settings" || name == "merge_tree_settings"
	switch {
	case settings:
		if !chSettingFilter.MatchString(where) {
			return bad("设置查询须按 changed 或名称 IN 筛选")
		}
	case name == "query_log" || name == "part_log":
		window := chLogWindow.FindStringSubmatch(where)
		if window == nil {
			return bad("日志查询须同时指定 event_date 和 event_time 下界")
		}
		minutes, _ := strconv.Atoi(window[1])
		if minutes < 1 || minutes > 180 || !clickHousePredicates(where[len(window[0]):], columns, true, false) {
			return bad("日志窗口须在 1 到 180 分钟，附加条件只允许用 AND")
		}
	case name == "zookeeper":
		if limit > 50 || !chKeeperPath.MatchString(where) {
			return bad("Keeper 查询只允许根路径和登记的元数据路径，LIMIT 不超过 50")
		}
	default:
		if name == "parts" && where == "" || !clickHousePredicates(where, columns, false, name == "replication_queue") {
			return bad("WHERE 使用白名单列和字面量；parts 查询必须筛选")
		}
	}
	aliases, ok := clickHouseProjection(m[1], columns, text, settings)
	if !ok {
		return bad("查询列、别名或函数不在白名单内；敏感文本列必须限定长度")
	}
	for _, group := range strings.Split(m[4], ",") {
		if m[4] != "" && !columns[strings.ToUpper(strings.TrimSpace(group))] {
			return bad("GROUP BY 只允许白名单列")
		}
	}
	for _, term := range strings.Split(m[5], ",") {
		if m[5] == "" {
			break
		}
		sort := chSort.FindStringSubmatch(strings.TrimSpace(term))
		if sort == nil || !columns[strings.ToUpper(sort[1])] && !aliases[strings.ToUpper(sort[1])] {
			return bad("ORDER BY 只允许白名单列或投影别名")
		}
	}
	return nil
}

func clickHousePredicates(where string, columns map[string]bool, andOnly, allowExceptionPresence bool) bool {
	for where != "" {
		m := chPredicate.FindStringSubmatch(where)
		if m == nil || andOnly && strings.EqualFold(m[2], "OR") {
			return false
		}
		if !columns[strings.ToUpper(m[1])] && !(allowExceptionPresence && chExceptionPresent.MatchString(m[0])) {
			return false
		}
		where = where[len(m[0]):]
	}
	return true
}

func clickHouseProjection(projection string, columns, text map[string]bool, settings bool) (map[string]bool, bool) {
	aliases := make(map[string]bool)
	var settingName, settingValue bool
	for projection != "" {
		var used, alias string
		switch {
		case chProjection.MatchString(projection):
			m := chProjection.FindStringSubmatch(projection)
			column := strings.ToUpper(m[1])
			used, alias = m[0], strings.ToUpper(m[2])
			if settings && (column == "NAME" || column == "VALUE") {
				if alias != "" || m[1] != strings.ToLower(m[1]) {
					return nil, false
				}
				if column == "NAME" && settingName || column == "VALUE" && settingValue {
					return nil, false
				}
				settingName = settingName || column == "NAME"
				settingValue = settingValue || column == "VALUE"
			} else if !columns[column] {
				return nil, false
			}
		case !settings && chAggregate.MatchString(projection):
			m := chAggregate.FindStringSubmatch(projection)
			if !columns[strings.ToUpper(m[2])] && !(m[2] == "" && strings.EqualFold(m[1], "count")) {
				return nil, false
			}
			used, alias = m[0], strings.ToUpper(m[3])
		case chText.MatchString(projection):
			m := chText.FindStringSubmatch(projection)
			length, _ := strconv.Atoi(m[4])
			if !text[strings.ToUpper(m[2])] || m[2] != m[5] ||
				(strings.EqualFold(m[1], "substring") != (m[3] == "1")) || length < 1 || length > 200 {
				return nil, false
			}
			used = m[0]
		default:
			return nil, false
		}
		if alias != "" {
			// 禁止别名覆盖源列，避免 ClickHouse 用别名替换 WHERE 中的列。
			if columns[alias] || text[alias] || aliases[alias] || chReservedAlias[alias] || alias == "VALUE" || alias == "PATH" {
				return nil, false
			}
			aliases[alias] = true
		}
		projection = projection[len(used):]
	}
	return aliases, !settingValue || settingName
}
