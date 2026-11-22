package skilltool

import (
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

var mysqlSysFunctions = sqlWordSet("FORMAT_BYTES FORMAT_TIME FORMAT_PATH")

func sqlRefusal(rule, reason string) *Violation {
	return refuseRequest(rule, "sql", reason)
}

func checkMySQLRequest(dialect *SQLDialect, statement string) *Violation {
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
	switch stmt.(type) {
	case *ast.SelectStmt, *ast.SetOprStmt:
	default:
		return sqlRefusal("sql.kind", "只允许 SELECT、白名单内的 SHOW 或 SELECT 的 EXPLAIN")
	}
	visitor := &mysqlRequestVisitor{dialect: dialect}
	if _, ok := stmt.Accept(visitor); !ok && visitor.violation == nil {
		return sqlRefusal("sql.syntax", "无法完整检查 SQL 语法树")
	}
	return visitor.violation
}

type mysqlRequestVisitor struct {
	dialect   *SQLDialect
	scopes    []map[string]bool
	violation *Violation
	nodeCount int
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
		} else if slices.Contains(v.dialect.DiagnosticSchemas, schema) {
			tables, restricted := v.dialect.SystemTables[schema]
			if !restricted || slices.Contains(tables, name) {
				return node, false
			}
		}
		v.violation = sqlRefusal("sql.source", "只能读取允许的系统表或当前查询可见的 CTE")
	case *ast.FuncCallExpr:
		name, schema := strings.ToUpper(n.FnName.L), strings.ToUpper(n.Schema.L)
		if mysqlDiagnosticDeniedFunctions[name] || schema != "" && (schema != "SYS" || !mysqlSysFunctions[name]) {
			v.violation = sqlRefusal("sql.function", "不允许调用该函数")
		}
	case *ast.VariableExpr:
		if n.Value != nil {
			v.violation = sqlRefusal("sql.syntax", "禁止给 SQL 变量赋值")
		}
	}
	return node, v.violation != nil
}

func (v *mysqlRequestVisitor) Leave(node ast.Node) (ast.Node, bool) {
	if v.violation != nil {
		return node, false
	}
	switch n := node.(type) {
	case *ast.SelectStmt, *ast.SetOprStmt, *ast.SetOprSelectList:
		v.scopes = v.scopes[:len(v.scopes)-1]
	case *ast.CommonTableExpression:
		v.scopes[len(v.scopes)-1][n.Name.L] = true
	}
	return node, true
}
