package skilltool

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const maxSQLVariants = 1024

func checkSQLTemplate(component, statement string, params map[string]Param) string {
	if params == nil {
		return CheckSQL(component, statement)
	}
	if _, whole := wholePlaceholder(statement); whole {
		return "SQL statement must be a literal"
	}
	var names []string
	choices := make(map[string][]string)
	variants := 1
	for _, match := range placeholderPattern.FindAllStringSubmatch(statement, -1) {
		name := match[1]
		if _, seen := choices[name]; seen {
			continue
		}
		p := params[name]
		switch p.Type {
		case TypeInt:
			choices[name] = []string{strconv.Itoa(p.Min)}
		case TypeEnum:
			if len(p.Values) == 0 {
				return "SQL enum parameter must declare values"
			}
			choices[name] = p.Values
		default:
			return "SQL placeholders must be int or enum parameters"
		}
		names = append(names, name)
		// Bound the work of loading a skill even when many enums are used together.
		if len(choices[name]) > maxSQLVariants/variants {
			return "too many SQL template variants"
		}
		variants *= len(choices[name])
	}
	if len(names) == 0 {
		return CheckSQL(component, statement)
	}
	values := make(map[string]string, len(names))
	var check func(int) string
	check = func(i int) string {
		if i == len(names) {
			expanded := placeholderPattern.ReplaceAllStringFunc(statement, func(token string) string {
				return values[token[2:len(token)-2]]
			})
			return CheckSQL(component, expanded)
		}
		for _, choice := range choices[names[i]] {
			values[names[i]] = choice
			if reason := check(i + 1); reason != "" {
				return reason
			}
		}
		return ""
	}
	return check(0)
}

var (
	sqlDollarQuote = regexp.MustCompile(`\$(?:[A-Za-z_][A-Za-z0-9_]*)?\$`)
	sqlNumber      = regexp.MustCompile(`^(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?`)
	sqlDeniedWords = sqlWordSet("INSERT UPDATE DELETE REPLACE MERGE UPSERT DROP ALTER CREATE TRUNCATE RENAME GRANT REVOKE SET RESET CALL DO EXECUTE PREPARE DEALLOCATE COPY LOAD HANDLER LOCK UNLOCK KILL INTO OUTFILE DUMPFILE BEGIN START COMMIT ROLLBACK SAVEPOINT VACUUM ANALYZE REINDEX CLUSTER REFRESH LISTEN NOTIFY DECLARE FETCH MOVE STRAIGHT_JOIN TABLE UNION INTERSECT EXCEPT MINUS LATERAL VALUES NATURAL PROCEDURE WINDOW")
	sqlFunctions   = sqlWordSet("COUNT SUM MIN MAX AVG COALESCE NULLIF GREATEST LEAST ROUND FLOOR CEIL ABS LENGTH LOWER UPPER SUBSTR SUBSTRING LEFT RIGHT TRIM CONCAT CONCAT_WS CAST NOW CURRENT_TIMESTAMP AGE EXTRACT DATE_TRUNC DATE_PART TO_CHAR TIMESTAMPDIFF TIMEDIFF UNIX_TIMESTAMP FROM_UNIXTIME IF IFNULL PG_BLOCKING_PIDS PG_SIZE_PRETTY PG_DATABASE_SIZE PG_RELATION_SIZE PG_TOTAL_RELATION_SIZE PG_WAL_LSN_DIFF PG_CURRENT_WAL_LSN PG_LAST_WAL_RECEIVE_LSN PG_LAST_WAL_REPLAY_LSN PG_IS_IN_RECOVERY PG_POSTMASTER_START_TIME PG_BACKEND_PID ARRAY_LENGTH ARRAY_TO_STRING CARDINALITY UNNEST ANY ALL EXISTS IN FORMAT_BYTES FORMAT_TIME FORMAT_PICO_TIME STRING_AGG GROUP_CONCAT")
	sqlGrouping    = sqlWordSet("SELECT DISTINCT AND OR NOT WHERE ON HAVING WHEN THEN ELSE CASE")
	sqlSourceEnd   = sqlWordSet("WHERE GROUP HAVING ORDER LIMIT OFFSET")
	sqlSourceJoin  = sqlWordSet("JOIN INNER LEFT RIGHT CROSS OUTER ON USING")
	sqlConstants   = sqlWordSet("SELECT DISTINCT ALL NULL TRUE FALSE CURRENT_TIMESTAMP AS AND OR NOT IS CASE WHEN THEN ELSE END IN BETWEEN LIKE EXISTS ANY")
	sqlScalarTypes = sqlWordSet("BIGINT BINARY BOOLEAN CHAR DATE DECIMAL DOUBLE FLOAT INT INTEGER INTERVAL NUMERIC PRECISION REAL SIGNED SMALLINT TEXT TIME TIMESTAMP UNSIGNED VARCHAR")
	sqlDateParts   = sqlWordSet("YEAR QUARTER MONTH WEEK DAY HOUR MINUTE SECOND MILLISECOND MICROSECOND EPOCH DOW ISODOW DOY")
	pgSystemViews  = sqlWordSet(`
		PG_STAT_ACTIVITY PG_STAT_REPLICATION PG_STAT_WAL_RECEIVER PG_STAT_DATABASE PG_STAT_DATABASE_CONFLICTS
		PG_STAT_BGWRITER PG_STAT_CHECKPOINTER PG_STAT_ARCHIVER PG_STAT_WAL PG_STAT_IO PG_STAT_SLRU PG_STAT_SSL
		PG_STAT_SUBSCRIPTION PG_STAT_PROGRESS_VACUUM PG_STAT_PROGRESS_ANALYZE PG_STAT_PROGRESS_CREATE_INDEX
		PG_STAT_PROGRESS_BASEBACKUP PG_STAT_USER_TABLES PG_STAT_USER_INDEXES PG_STATIO_USER_TABLES
		PG_STATIO_USER_INDEXES PG_STAT_ALL_TABLES PG_STAT_ALL_INDEXES PG_STAT_STATEMENTS PG_LOCKS PG_DATABASE
		PG_SETTINGS PG_REPLICATION_SLOTS PG_PREPARED_XACTS PG_CLASS PG_NAMESPACE PG_ROLES
	`)
	mysqlShow = []string{
		"PROCESSLIST", "FULL PROCESSLIST", "REPLICA STATUS", "SLAVE STATUS",
		"MASTER STATUS", "BINARY LOG STATUS", "ENGINE INNODB STATUS",
		"STATUS", "GLOBAL STATUS", "STATUS LIKE '", "GLOBAL STATUS LIKE '",
		"VARIABLES LIKE '", "GLOBAL VARIABLES LIKE '", "REPLICAS", "SLAVE HOSTS",
	}
)

func sqlWordSet(words string) map[string]bool {
	set := make(map[string]bool)
	for word := range strings.FieldsSeq(words) {
		set[word] = true
	}
	return set
}

func sqlLetter(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '_'
}

func sqlDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func sqlIdentifier(token string) bool {
	return token != "" && sqlLetter(token[0])
}

func checkSQL(component, statement string) string {
	info, ok := LookupComponent(component)
	if !ok || info.SQL == nil {
		return "SQL component is not supported"
	}
	dialect := info.SQL
	tokens, reason := scanSQL(statement)
	if reason != "" {
		return reason
	}
	if len(tokens) < 2 {
		return "expected a SELECT or SHOW statement"
	}
	if component == ComponentMySQL && tokens[0] == "SHOW" && disallowedGaleraShow(statement) {
		return "Galera status and variables require an explicit projection"
	}
	allowVariables := component != ComponentMySQL || safeMySQLVariableProjection(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(statement), ";")))
	for _, token := range tokens {
		if component == ComponentMySQL && (ExcludedGaleraVariable(token) || mysqlVariableView[token] && !allowVariables) {
			return "SQL variable is not allowed"
		}
		if sqlDeniedWords[token] {
			return "SQL keyword is not allowed"
		}
	}
	switch tokens[0] {
	case "SELECT":
		return checkSQLSelect(dialect, tokens)
	case "SHOW":
		if dialect.Family == ProtocolMySQL && slices.Contains(dialect.Show, strings.Join(tokens[1:], " ")) ||
			dialect.Family == ProtocolPostgres && len(tokens) == 2 && sqlIdentifier(tokens[1]) && tokens[1] != "ALL" {
			return ""
		}
		return "SHOW statement is not allowed"
	default:
		return "expected a SELECT or SHOW statement"
	}
}

func scanSQL(statement string) ([]string, string) {
	if len(statement) > 4000 {
		return nil, "SQL statement is too long"
	}
	for i := 0; i < len(statement); i++ {
		c := statement[i]
		if (c < ' ' || c > '~') && c != '\n' && c != '\t' {
			return nil, "SQL statement must contain printable ASCII"
		}
	}
	statement = strings.TrimSpace(statement)
	statement = strings.TrimSuffix(statement, ";")
	if strings.ContainsAny(statement, "#;\\`\"") || strings.Contains(statement, "--") ||
		strings.Contains(statement, "/*") || sqlDollarQuote.MatchString(statement) {
		return nil, "SQL statement contains forbidden syntax"
	}

	var tokens []string
	for i := 0; i < len(statement); {
		c := statement[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n':
			i++
		case sqlLetter(c):
			start := i
			i++
			for i < len(statement) && (sqlLetter(statement[i]) || sqlDigit(statement[i]) || statement[i] == '$') {
				i++
			}
			tokens = append(tokens, strings.ToUpper(statement[start:i]))
		case sqlDigit(c) || c == '.' && i+1 < len(statement) && sqlDigit(statement[i+1]):
			i += len(sqlNumber.FindString(statement[i:]))
			if i < len(statement) && (sqlLetter(statement[i]) || statement[i] == '$') {
				return nil, "SQL number must be separated from identifiers"
			}
			tokens = append(tokens, "0")
		case c == '\'':
			i++
			for {
				end := strings.IndexByte(statement[i:], '\'')
				if end < 0 {
					return nil, "unterminated SQL string literal"
				}
				i += end + 1
				if i == len(statement) || statement[i] != '\'' {
					break
				}
				i++
			}
			tokens = append(tokens, "'")
		case strings.HasPrefix(statement[i:], ":="):
			return nil, "SQL assignment is not allowed"
		case strings.ContainsRune(",.()+-*/%<>=!~&|^?:[]@", rune(c)):
			tokens = append(tokens, statement[i:i+1])
			i++
		default:
			return nil, "SQL statement contains unsupported syntax"
		}
	}
	return tokens, ""
}

func checkSQLSelect(dialect *SQLDialect, tokens []string) string {
	type scope struct {
		function string
		close    string
		query    bool
		sources  bool
	}
	scopes := []scope{{}}
	hasSource, hasOtherWord := false, false
	at := func(i int) string {
		if i < 0 || i >= len(tokens) {
			return ""
		}
		return tokens[i]
	}
	for i, token := range tokens {
		current := &scopes[len(scopes)-1]
		if token == "FOR" && (at(i+1) == "SHARE" || at(i+1) == "KEY" && at(i+2) == "SHARE") {
			return "SQL row locking is not allowed"
		}

		switch token {
		case "(", "[":
			function := ""
			close := ")"
			if token == "[" {
				close = "]"
			} else if sqlFunctions[at(i-1)] {
				function = at(i - 1)
			}
			scopes = append(scopes, scope{function: function, close: close})
		case ")", "]":
			if current.close != token {
				return "unbalanced SQL delimiters"
			}
			scopes = scopes[:len(scopes)-1]
		case "SELECT":
			current.query = true
			current.sources = false
		case "FROM", "JOIN", ",":
			if token == "FROM" &&
				(!current.query && (current.function == "EXTRACT" || current.function == "SUBSTRING" || current.function == "TRIM") ||
					at(i-1) == "DISTINCT" && (at(i-2) == "IS" || at(i-2) == "NOT" && at(i-3) == "IS")) {
				continue
			}
			if token != "," || current.sources {
				if !current.query || !sqlSystemSource(dialect, tokens[i+1:], current.close) {
					return "SQL source must be an allowed system view"
				}
				current.sources = true
				hasSource = hasSource || token == "FROM"
			}
		default:
			if sqlSourceEnd[token] {
				current.sources = false
			}
		}

		if !sqlIdentifier(token) {
			if token == "@" || token == "?" {
				hasOtherWord = true
			}
			continue
		}
		if at(i+1) == "(" {
			if at(i-1) == "." {
				if dialect.Family != ProtocolPostgres || at(i-2) != "PG_CATALOG" || at(i-3) == "." || !sqlFunctions[token] {
					return "SQL function is not allowed"
				}
			} else if !sqlFunctions[token] && !sqlGrouping[token] &&
				!(token == "USING" && current.sources) &&
				!(sqlScalarTypes[token] && current.function == "CAST" && at(i-1) == "AS") &&
				!(token == "BY" && (at(i-1) == "GROUP" || at(i-1) == "ORDER")) {
				return "SQL function is not allowed"
			}
			continue
		}
		if sqlConstants[token] || token == "PG_CATALOG" && at(i+1) == "." && at(i+3) == "(" ||
			token == "ARRAY" && dialect.Family == ProtocolPostgres && at(i+1) == "[" ||
			at(i-1) == "AS" && current.function != "CAST" ||
			sqlScalarTypes[token] && (current.function == "CAST" || at(i-1) == ":" && at(i-2) == ":") ||
			sqlDateParts[token] && (current.function == "EXTRACT" || current.function == "TIMESTAMPDIFF") ||
			current.function == "SUBSTRING" && token == "FOR" ||
			current.function == "TRIM" && (token == "BOTH" || token == "LEADING" || token == "TRAILING") {
			continue
		}
		hasOtherWord = true
	}
	if len(scopes) != 1 {
		return "unbalanced SQL delimiters"
	}
	if !hasSource && hasOtherWord {
		return "SELECT without FROM must use only constants and allowed functions"
	}
	return ""
}

func sqlSystemSource(dialect *SQLDialect, tokens []string, close string) bool {
	if len(tokens) == 0 || !sqlIdentifier(tokens[0]) {
		return false
	}
	name, schema := tokens[0], ""
	tokens = tokens[1:]
	if len(tokens) != 0 && tokens[0] == "." {
		if len(tokens) < 2 || !sqlIdentifier(tokens[1]) {
			return false
		}
		schema, name = name, tokens[1]
		tokens = tokens[2:]
	}
	if dialect.Family == ProtocolMySQL {
		if !slices.Contains(dialect.SystemSchemas, schema) {
			return false
		}
	} else if (schema != "" && schema != "PG_CATALOG") || !pgSystemViews[name] {
		return false
	}

	followsSource := func(token string) bool {
		return token == "," || token == close || sqlSourceJoin[token] || sqlSourceEnd[token]
	}
	if len(tokens) == 0 || followsSource(tokens[0]) {
		return true
	}
	if tokens[0] == "AS" {
		tokens = tokens[1:]
	}
	if len(tokens) == 0 || !sqlIdentifier(tokens[0]) || tokens[0] == "AS" || followsSource(tokens[0]) {
		return false
	}
	return len(tokens) == 1 || followsSource(tokens[1])
}
