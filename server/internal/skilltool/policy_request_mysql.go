package skilltool

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/pingcap/tidb/pkg/parser"
	"github.com/pingcap/tidb/pkg/parser/ast"
	_ "github.com/pingcap/tidb/pkg/parser/test_driver"
)

var mysqlDiagnosticDeniedFunctions = sqlWordSet(`
	SLEEP BENCHMARK GET_LOCK RELEASE_LOCK RELEASE_ALL_LOCKS IS_FREE_LOCK IS_USED_LOCK
	LOAD_FILE MASTER_POS_WAIT SOURCE_POS_WAIT WAIT_FOR_EXECUTED_GTID_SET
	WAIT_UNTIL_SQL_THREAD_AFTER_GTIDS SYS_EVAL SYS_EXEC NEXTVAL SETVAL
`)

var mysqlDiagnosticFunctions = sqlWordSet(`
	VERSION CURRENT_VERSION DATABASE SCHEMA USER CURRENT_USER CONNECTION_ID
	COUNT SUM MIN MAX AVG COALESCE NULLIF GREATEST LEAST ROUND FLOOR CEIL ABS
	LENGTH CHAR_LENGTH LOWER UPPER SUBSTR SUBSTRING LEFT RIGHT TRIM REPLACE CONCAT CONCAT_WS
	CAST CONVERT NOW CURRENT_TIMESTAMP CURRENT_DATE CURRENT_TIME AGE EXTRACT DATE_FORMAT DATE_SUB
	TIMESTAMPDIFF TIMEDIFF UNIX_TIMESTAMP FROM_UNIXTIME SEC_TO_TIME IF IFNULL
	FORMAT_BYTES FORMAT_TIME FORMAT_PICO_TIME GROUP_CONCAT JSON_EXTRACT JSON_UNQUOTE
`)

var mysqlSysFunctions = sqlWordSet("FORMAT_BYTES FORMAT_TIME FORMAT_PATH")

func sqlRefusal(rule, reason string) *Violation {
	return refuseRequest(rule, "sql", reason)
}

var largeInformationSchemaViews = sqlWordSet("TABLES COLUMNS PARTITIONS FILES")

// TiDB's metadata-lock view also has DDL text and statement history. Only the fixed projections are exposed.
var tidbMDLCatalogQuery = regexp.MustCompile(`^SELECT JOB_ID, DB_NAME, TABLE_NAME, SESSION_ID, (START_TIME|TXNSTART) FROM MYSQL\.TIDB_MDL_VIEW LIMIT [0-9]+$`)

func checkMySQLRequest(dialect *SQLDialect, statement string, catalog, mysql bool) *Violation {
	if len(statement) > 4000 {
		return sqlRefusal("sql.syntax", "SQL 超过 4000 字节")
	}
	for i := range len(statement) {
		c := statement[i]
		if (c < ' ' || c > '~') && c != '\n' && c != '\t' {
			return sqlRefusal("sql.syntax", "SQL 只允许可打印 ASCII、换行和制表符")
		}
	}
	statement = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(statement), ";"))
	if mysql && statement == galeraProviderQuery {
		return nil
	}
	if strings.ContainsAny(statement, "#;\\\"") || strings.Contains(statement, "--") ||
		strings.Contains(statement, "/*") {
		return sqlRefusal("sql.syntax", "SQL 含注释、分号或不允许的引号和转义")
	}
	if len(statement) >= 4 && strings.EqualFold(statement[:4], "SHOW") &&
		(len(statement) == 4 || !sqlLetter(statement[4]) && !sqlDigit(statement[4]) && statement[4] != '$') {
		tokens, reason := scanSQL(statement)
		if reason != "" || len(tokens) == 0 {
			return sqlRefusal("sql.syntax", "SHOW 的引号、标记或语法不受支持")
		}
		if mysql && disallowedGaleraShow(statement) {
			return sqlRefusal("sql.source", "Galera 状态和变量需要显式投影")
		}
		forms := dialect.DiagnosticShow
		if slices.Contains(forms, strings.Join(tokens[1:], " ")) {
			return nil
		}
		return sqlRefusal("sql.kind", "只允许 SHOW "+strings.Join(forms, "、"))
	}
	stmts, _, err := parser.New().ParseSQL(statement)
	if err != nil || len(stmts) != 1 {
		return sqlRefusal("sql.syntax", "无法解析成一条 SQL 语句")
	}
	stmt := stmts[0]
	if explain, ok := stmt.(*ast.ExplainStmt); ok {
		if explain.Analyze || explain.Explore {
			return sqlRefusal("sql.kind", "禁止执行查询的 EXPLAIN")
		}
		stmt = explain.Stmt
	}
	var limit *ast.Limit
	switch n := stmt.(type) {
	case *ast.SelectStmt:
		limit = n.Limit
	case *ast.SetOprStmt:
		limit = n.Limit
	default:
		return sqlRefusal("sql.kind", "只允许 SELECT、白名单内的 SHOW 或 SELECT 的 EXPLAIN")
	}
	visitor := &mysqlRequestVisitor{dialect: dialect, catalog: catalog, smallOnly: true,
		mysql: mysql, allowVariables: mysql && safeMySQLVariableProjection(statement),
		allowMDL: catalog && tidbMDLCatalogQuery.MatchString(strings.ToUpper(strings.Join(strings.Fields(statement), " ")))}
	if _, ok := stmt.Accept(visitor); !ok && visitor.violation == nil {
		return sqlRefusal("sql.syntax", "无法完整检查 SQL 语法树")
	}
	if visitor.violation == nil && catalog && limit == nil && !visitor.smallOnly {
		return sqlRefusal("sql.limit", "目录 SELECT 必须带 LIMIT，除非只读小视图")
	}
	return visitor.violation
}

type mysqlRequestVisitor struct {
	dialect        *SQLDialect
	catalog        bool
	smallOnly      bool
	allowMDL       bool
	mysql          bool
	allowVariables bool
	bounded        []bool
	scopes         []map[string]bool
	violation      *Violation
	nodeCount      int
}

var _ ast.Visitor = (*mysqlRequestVisitor)(nil)

func (v *mysqlRequestVisitor) Enter(node ast.Node) (ast.Node, bool) {
	v.nodeCount++
	if v.violation != nil {
		return node, true
	}
	if v.nodeCount > 4000 {
		v.violation = sqlRefusal("sql.syntax", "SQL 表达式过于复杂")
		return node, true
	}
	switch n := node.(type) {
	case *ast.SelectStmt:
		if n.Kind != ast.SelectStmtKindSelect || n.SelectIntoOpt != nil ||
			n.LockInfo != nil && n.LockInfo.LockType != ast.SelectLockNone {
			v.violation = sqlRefusal("sql.kind", "只允许不写入、不加行锁的 SELECT")
		}
		v.scopes = append(v.scopes, make(map[string]bool))
		v.bounded = append(v.bounded, n.Where != nil || n.Limit != nil)
	case *ast.SetOprStmt, *ast.SetOprSelectList:
		v.scopes = append(v.scopes, make(map[string]bool))
	case *ast.CommonTableExpression:
		if n.IsRecursive {
			v.scopes[len(v.scopes)-1][n.Name.L] = true
		}
	case *ast.TableName:
		schema, name := strings.ToUpper(n.Schema.L), strings.ToUpper(n.Name.L)
		if schema == "" {
			for _, scope := range v.scopes {
				if scope[n.Name.L] {
					return node, false
				}
			}
		}
		for _, pattern := range v.dialect.SideEffectTables {
			qualified, _ := path.Match(pattern, schema+"."+name)
			_, table, _ := strings.Cut(pattern, ".")
			unqualified, _ := path.Match(table, name)
			if qualified || schema == "" && unqualified {
				v.violation = sqlRefusal("request.side_effect", "读取该表会清零统计或改变服务端状态")
				return node, true
			}
		}
		// ProxySQL's stats-only connection exposes the allowlisted stats tables without a schema prefix.
		if schema == "" && v.catalog && slices.Contains(v.dialect.SystemTables["STATS"], name) {
			schema = "STATS"
		}
		if schema == "MYSQL" && name == "TIDB_MDL_VIEW" && !v.allowMDL {
			v.violation = sqlRefusal("sql.source", "该元数据锁视图仅允许目录中的固定投影")
			return node, true
		}
		if v.mysql && mysqlVariableView[name] && !v.allowVariables {
			v.violation = sqlRefusal("sql.source", "系统变量视图需要显式投影允许的变量")
			return node, true
		}
		if slices.Contains(v.dialect.DiagnosticSchemas, schema) {
			tables, restricted := v.dialect.SystemTables[schema]
			if !restricted || slices.Contains(tables, name) {
				v.smallOnly = v.smallOnly && slices.Contains(v.dialect.SmallViews, schema+"."+name)
				if !v.catalog && schema == "INFORMATION_SCHEMA" && largeInformationSchemaViews[name] &&
					(len(v.bounded) == 0 || !v.bounded[len(v.bounded)-1]) {
					v.violation = sqlRefusal("sql.limit", "查询大元数据视图需要 WHERE 或 LIMIT")
				}
				return node, v.violation != nil
			}
		}
		v.violation = sqlRefusal("sql.source", "只能读取允许的系统表或当前查询可见的 CTE")
	case *ast.FuncCallExpr:
		name, schema := strings.ToUpper(n.FnName.L), strings.ToUpper(n.Schema.L)
		if mysqlDiagnosticDeniedFunctions[name] ||
			schema == "" && !mysqlDiagnosticFunctions[name] || schema != "" && (schema != "SYS" || !mysqlSysFunctions[name]) {
			v.violation = sqlRefusal("sql.function", "不允许调用该函数")
		}
	case *ast.VariableExpr:
		if n.Value != nil {
			v.violation = sqlRefusal("sql.syntax", "禁止给 SQL 变量赋值")
		} else if v.mysql && n.IsSystem && ExcludedGaleraVariable(n.Name) {
			v.violation = sqlRefusal("sql.source", "不允许读取该 Galera 变量")
		} else if v.dialect.SystemVariables != nil && (!n.IsSystem || !slices.Contains(v.dialect.SystemVariables, strings.ToUpper(n.Name))) {
			v.violation = sqlRefusal("sql.source", "该组件只允许读取已登记的系统变量")
		}
	}
	return node, v.violation != nil
}

func (v *mysqlRequestVisitor) Leave(node ast.Node) (ast.Node, bool) {
	if v.violation != nil {
		return node, false
	}
	switch n := node.(type) {
	case *ast.SelectStmt:
		v.bounded = v.bounded[:len(v.bounded)-1]
		v.scopes = v.scopes[:len(v.scopes)-1]
	case *ast.SetOprStmt, *ast.SetOprSelectList:
		v.scopes = v.scopes[:len(v.scopes)-1]
	case *ast.CommonTableExpression:
		v.scopes[len(v.scopes)-1][n.Name.L] = true
	}
	return node, true
}
