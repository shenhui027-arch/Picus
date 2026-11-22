package skilltool

import (
	"slices"
	"strings"
)

var pgDiagnosticViews = sqlWordSet(`
	PG_TABLESPACE PG_INDEX PG_ATTRIBUTE PG_TYPE PG_EXTENSION PG_AVAILABLE_EXTENSIONS PG_CONFIG
	PG_FILE_SETTINGS PG_TIMEZONE_NAMES PG_STAT_STATEMENTS_INFO PG_BACKEND_MEMORY_CONTEXTS
	PG_REPLICATION_ORIGIN_STATUS PG_PUBLICATION PG_SUBSCRIPTION PG_TABLES PG_INDEXES PG_VIEWS
	PG_SEQUENCES PG_TRIGGER PG_CONSTRAINT PG_PROC PG_INHERITS PG_PARTITIONED_TABLE PG_AM PG_OPCLASS
`)
var pgDeniedViews = sqlWordSet(`
	PG_AUTHID PG_SHADOW PG_USER_MAPPING PG_USER_MAPPINGS PG_STATISTIC PG_LARGEOBJECT
	PG_LARGEOBJECT_METADATA PG_HBA_FILE_RULES PG_IDENT_FILE_MAPPINGS
`)
var pgDiagnosticFunctions = sqlWordSet(`
	TO_TIMESTAMP TO_NUMBER DATE_PART TXID_CURRENT_SNAPSHOT PG_XACT_COMMIT_TIMESTAMP
	PG_LAST_XACT_REPLAY_TIMESTAMP PG_WAL_LSN_DIFF PG_CURRENT_WAL_LSN PG_CURRENT_XLOG_LOCATION
	PG_LAST_XLOG_RECEIVE_LOCATION PG_LAST_XLOG_REPLAY_LOCATION PG_XLOG_LOCATION_DIFF
	PG_POSTMASTER_START_TIME PG_CONF_LOAD_TIME CURRENT_SETTING VERSION PG_INDEXES_SIZE
	PG_TABLE_SIZE QUOTE_IDENT ROW_NUMBER RANK
`)
var pgGrouping = sqlWordSet("SELECT WHERE ON HAVING WHEN THEN ELSE AND OR NOT IN EXISTS ANY ALL DISTINCT")
var pgExplainOptions = sqlWordSet("VERBOSE COSTS SETTINGS GENERIC_PLAN BUFFERS SERIALIZE WAL TIMING SUMMARY MEMORY FORMAT")
var pgExplainValues = sqlWordSet("TRUE FALSE ON OFF TEXT XML JSON YAML NONE BINARY 0")

func checkPostgresRequest(statement string) *Violation {
	tokens, reason := scanSQL(statement)
	if reason != "" {
		return sqlRefusal("sql.syntax", "SQL 含不支持的引号、注释、转义或词法标记")
	}
	badKind := sqlRefusal("sql.kind", "只允许 SELECT、WITH SELECT、SHOW 或不执行查询的 EXPLAIN")
	if len(tokens) < 2 {
		return badKind
	}
	if tokens[0] == "SHOW" {
		i := 1
		for i < len(tokens) && sqlIdentifier(tokens[i]) {
			i++
			if i == len(tokens) {
				return nil
			}
			if tokens[i] != "." || i + 1 == len(tokens) {
				break
			}
			i++
		}
		return badKind
	}
	if tokens[0] == "EXPLAIN" {
		var ok bool
		tokens, ok = pgExplainQuery(tokens[1:])
		if !ok {
			return badKind
		}
	}
	for i, token := range tokens {
		if sqlDeniedWords[token] || token == "FOR" && i+1 < len(tokens) &&
			(tokens[i+1] == "SHARE" || tokens[i+1] == "KEY" || tokens[i+1] == "NO") {
			return badKind
		}
	}
	return pgQuery(tokens, nil)
}

func pgExplainQuery(tokens []string) ([]string, bool) {
	if len(tokens) == 0 {
		return nil, false
	}
	if tokens[0] != "(" {
		for len(tokens) > 0 && (tokens[0] == "VERBOSE" || tokens[0] == "COSTS") {
			tokens = tokens[1:]
			if len(tokens) > 0 && pgExplainValues[tokens[0]] {
				tokens = tokens[1:]
			}
		}
		return tokens, len(tokens) > 0
	}
	end := slices.Index(tokens, ")")
	if end < 2 {
		return nil, false
	}
	options := tokens[1:end]
	for len(options) > 0 {
		if !pgExplainOptions[options[0]] {
			return nil, false
		}
		options = options[1:]
		if len(options) > 0 && pgExplainValues[options[0]] {
			options = options[1:]
		}
		if len(options) == 0 {
			break
		}
		if options[0] != "," || len(options) == 1 {
			return nil, false
		}
		options = options[1:]
	}
	return tokens[end+1:], true
}

func pgQuery(tokens []string, outer map[string]bool) *Violation {
	at := func(i int) string {
		if i < 0 || i >= len(tokens) {
			return ""
		}
		return tokens[i]
	}
	badKind := sqlRefusal("sql.kind", "需要 SELECT 或 WITH SELECT")
	badSyntax := sqlRefusal("sql.syntax", "SQL 定界符或 WITH 语法不完整")
	ctes := outer
	if at(0) == "WITH" {
		ctes = make(map[string]bool)
		for name := range outer {
			ctes[name] = true
		}
		i := 1
		recursive := at(i) == "RECURSIVE"
		if recursive {
			i++
		}
		for {
			name := at(i)
			if !sqlIdentifier(name) {
				return badSyntax
			}
			i++
			if at(i) == "(" {
				for i++; sqlIdentifier(at(i)); i++ {
					i++
					if at(i) != "," {
						break
					}
				}
				if at(i) != ")" {
					return badSyntax
				}
				i++
			}
			if at(i) != "AS" || at(i+1) != "(" {
				return badSyntax
			}
			i++
			end := pgDelimiterEnd(tokens, i)
			if end < 0 {
				return badSyntax
			}
			if recursive {
				ctes[name] = true
			}
			if violation := pgQuery(tokens[i+1:end], ctes); violation != nil {
				return violation
			}
			ctes[name] = true
			i = end + 1
			if at(i) != "," {
				tokens = tokens[i:]
				break
			}
			i++
		}
	}
	if len(tokens) < 2 || at(0) != "SELECT" {
		return badKind
	}
	return pgSelectTokens(tokens, ctes, "")
}

func pgDelimiterEnd(tokens []string, start int) int {
	var expected []string
	for i := start; i < len(tokens); i++ {
		switch tokens[i] {
		case "(":
			expected = append(expected, ")")
		case "[":
			expected = append(expected, "]")
		case ")", "]":
			if len(expected) == 0 || expected[len(expected)-1] != tokens[i] {
				return -1
			}
			expected = expected[:len(expected)-1]
			if len(expected) == 0 {
				return i
			}
		}
	}
	return -1
}

func pgSelectTokens(tokens []string, ctes map[string]bool, function string) *Violation {
	at := func(i int) string {
		if i < 0 || i >= len(tokens) {
			return ""
		}
		return tokens[i]
	}
	query := at(0) == "SELECT"
	inFrom := false
	for i := 0; i < len(tokens); i++ {
		token := tokens[i]
		switch token {
		case "FROM":
			if at(i-1) == "DISTINCT" && (at(i-2) == "IS" || at(i-2) == "NOT" && at(i-3) == "IS") ||
				!query && (function == "EXTRACT" || function == "SUBSTRING" || function == "TRIM") {
				continue
			}
			fallthrough
		case "JOIN", ",":
			if token == "," && !inFrom {
				continue
			}
			if !query || !pgSource(tokens[i+1:], ctes) {
				return sqlRefusal("sql.source", "只能读取允许的系统视图或当前查询可见的 CTE")
			}
			inFrom = true
		case "WHERE", "GROUP", "HAVING", "ORDER", "LIMIT", "OFFSET", "FETCH":
			inFrom = false
		case ":":
			if at(i-1) == ":" && (!sqlScalarTypes[at(i+1)] || at(i+2) == ".") {
				return sqlRefusal("sql.function", "转换类型必须是允许的标量类型")
			}
		}
		if function == "CAST" && token == "AS" && (!sqlScalarTypes[at(i+1)] || at(i+2) == ".") {
			return sqlRefusal("sql.function", "转换类型必须是允许的标量类型")
		}
		if sqlIdentifier(token) && at(i+1) == "(" {
			allowed := sqlFunctions[token] || pgDiagnosticFunctions[token]
			switch {
			case at(i-1) == ".":
				allowed = allowed && at(i-2) == "PG_CATALOG" && at(i-3) != "."
			default:
				allowed = allowed || pgGrouping[token] || token == "USING" && inFrom ||
					(token == "OVER" || token == "FILTER") && at(i-1) == ")" ||
					token == "BY" && (at(i-1) == "GROUP" || at(i-1) == "ORDER" || at(i-1) == "PARTITION") ||
					sqlScalarTypes[token] && (function == "CAST" && at(i-1) == "AS" || at(i-1) == ":" && at(i-2) == ":")
			}
			if !allowed {
				return sqlRefusal("sql.function", "不允许调用该函数")
			}
		}
		switch token {
		case "(", "[":
			end := pgDelimiterEnd(tokens, i)
			if end < 0 {
				return sqlRefusal("sql.syntax", "SQL 定界符不完整")
			}
			inner := tokens[i+1:end]
			var violation *Violation
			if len(inner) > 0 && (inner[0] == "SELECT" || inner[0] == "WITH") && token == "(" {
				violation = pgQuery(inner, ctes)
			} else {
				violation = pgSelectTokens(inner, ctes, at(i-1))
			}
			if violation != nil {
				return violation
			}
			i = end
		case ")", "]":
			return sqlRefusal("sql.syntax", "SQL 定界符不完整")
		}
	}
	return nil
}

var pgSourceEnd = sqlWordSet("WHERE GROUP HAVING ORDER LIMIT OFFSET FETCH FOR JOIN INNER LEFT RIGHT FULL CROSS ON USING")

func pgSource(tokens []string, ctes map[string]bool) bool {
	if len(tokens) == 0 {
		return false
	}
	if tokens[0] == "(" {
		end := pgDelimiterEnd(tokens, 0)
		if end < 2 || tokens[1] != "SELECT" && tokens[1] != "WITH" {
			return false
		}
		tokens = tokens[end+1:]
	} else {
		name, schema := tokens[0], ""
		tokens = tokens[1:]
		if len(tokens) >= 2 && tokens[0] == "." {
			name, schema = tokens[1], name
			tokens = tokens[2:]
		}
		if !sqlIdentifier(name) || pgDeniedViews[name] {
			return false
		}
		if !(schema == "" && ctes[name] || schema == "INFORMATION_SCHEMA" ||
			(schema == "" || schema == "PG_CATALOG") && pgSystemView(name)) {
			return false
		}
	}
	if len(tokens) == 0 || tokens[0] == "," || pgSourceEnd[tokens[0]] {
		return true
	}
	if tokens[0] == "AS" {
		tokens = tokens[1:]
	}
	if len(tokens) == 0 || !sqlIdentifier(tokens[0]) || pgSourceEnd[tokens[0]] {
		return false
	}
	return len(tokens) == 1 || tokens[1] == "," || pgSourceEnd[tokens[1]]
}

func pgSystemView(name string) bool {
	return pgSystemViews[name] || pgDiagnosticViews[name] ||
		strings.HasPrefix(name, "PG_STAT_") || strings.HasPrefix(name, "PG_STATIO_")
}
