package sqlparse

import (
	"regexp"
	"strings"

	"github.com/user/dbhub/internal/aiapi"
	mysqlparser "github.com/xwb1989/sqlparser"
)

// CopilotValidator 用真实方言 AST 校验模型生成的 SQL。
//
// 它只回答“这条语句能否交给用户审阅”：单条只读、物理表在授权集合内、字段可
// 解析、函数在只读白名单内。它不证明运行时无副作用；实际执行仍依赖目标账号与
// 数据库只读边界。
type CopilotValidator struct{}

// NewCopilotValidator 构造校验器。
func NewCopilotValidator() *CopilotValidator { return &CopilotValidator{} }

// allowedFunctions 是允许出现的只读内置函数。未列出的函数（尤其用户自定义
// 函数）一律拒绝，避免用 SELECT 包装副作用。
var allowedFunctions = map[string]bool{
	"sum": true, "count": true, "avg": true, "min": true, "max": true,
	"coalesce": true, "nullif": true, "greatest": true, "least": true,
	"abs": true, "round": true, "ceil": true, "ceiling": true, "floor": true,
	"mod": true, "power": true, "sqrt": true,
	"lower": true, "upper": true, "length": true, "char_length": true, "character_length": true,
	"trim": true, "ltrim": true, "rtrim": true, "substring": true, "substr": true,
	"concat": true, "concat_ws": true, "replace": true, "left": true, "right": true,
	"cast": true, "date_trunc": true, "date_part": true, "extract": true,
	"to_char": true, "to_date": true, "to_number": true,
	"now": true, "current_date": true, "current_timestamp": true, "current_time": true,
	"date": true, "time": true, "timestamp": true,
	"row_number": true, "rank": true, "dense_rank": true, "ntile": true,
	"lag": true, "lead": true, "first_value": true, "last_value": true,
	"ifnull": true, "isnull": true, "group_concat": true,
	"json_extract": true, "json_unquote": true,
}

// createIndexPattern 严格匹配单条 CREATE [UNIQUE] INDEX 语句（PostgreSQL / MySQL）。
var createIndexPattern = regexp.MustCompile(
	`(?is)^\s*CREATE\s+(?:UNIQUE\s+)?INDEX\s+(?:CONCURRENTLY\s+)?(?:IF\s+NOT\s+EXISTS\s+)?(?:` +
		`[a-zA-Z_][a-zA-Z0-9_$]*|"[^"]+"|` + "`[^`]+`" + `)\s+ON\s+(` +
		`(?:[a-zA-Z_][a-zA-Z0-9_$]*|"[^"]+"|` + "`[^`]+`" + `)(?:\s*\.\s*(?:[a-zA-Z_][a-zA-Z0-9_$]*|"[^"]+"|` + "`[^`]+`" + `)){0,2}` +
		`)\s*(?:USING\s+[a-zA-Z_][a-zA-Z0-9_]*\s*)?\(([^()]+(?:\([^()]*\)[^()]*)*)\)(?:\s+WHERE\s+.+)?\s*$`,
)

// forbiddenIndexDDLToken 拦截任何混入索引建议的破坏性或写操作关键字。
var forbiddenIndexDDLToken = regexp.MustCompile(`(?i)\b(DROP|ALTER|INSERT|UPDATE|DELETE|TRUNCATE|GRANT|REVOKE|COPY|CALL|EXEC|EXECUTE|BEGIN|COMMIT|ROLLBACK)\b`)

// Validate 返回可展示的校验结论；任一项 failed 时调用方不得交付 SQL。
func (CopilotValidator) Validate(dialect, database, query string, objects []aiapi.ObjectSchema) []aiapi.SQLCheck {
	stmt, err := Parse(query, dialect)
	if err != nil {
		return []aiapi.SQLCheck{
			{Code: "single_read_only_statement", Status: aiapi.CheckFailed, Detail: "无法按当前方言解析该语句"},
			{Code: "objects_and_columns", Status: aiapi.CheckNotApplicable},
			{Code: "functions", Status: aiapi.CheckNotApplicable},
		}
	}
	if !stmt.ReadOnly || stmt.Kind != "select" || len(stmt.Targets) > 0 {
		return []aiapi.SQLCheck{
			{Code: "single_read_only_statement", Status: aiapi.CheckFailed, Detail: "只允许单条只读 SELECT（可含只读 CTE 与 UNION）"},
			{Code: "objects_and_columns", Status: aiapi.CheckNotApplicable},
			{Code: "functions", Status: aiapi.CheckNotApplicable},
		}
	}
	checks := []aiapi.SQLCheck{{Code: "single_read_only_statement", Status: aiapi.CheckPassed}}
	objectCheck, funcCheck := aiapi.SQLCheck{Code: "objects_and_columns", Status: aiapi.CheckPassed}, aiapi.SQLCheck{Code: "functions", Status: aiapi.CheckPassed}
	if dialect == "postgres" {
		objectCheck, funcCheck = validatePostgresCopilot(stmt, database, objects)
	} else {
		objectCheck, funcCheck = validateMySQLCopilot(stmt, database, objects)
	}
	return append(checks, objectCheck, funcCheck)
}

// ValidateIndexes 校验 optimize 模式产出的索引建议 DDL：
// 仅允许单条 CREATE [UNIQUE] INDEX 语句，禁止 DROP/ALTER/DML/多语句/注释注入，
// 且目标表必须落在本次授权对象集合内（若已提供对象）。
func (CopilotValidator) ValidateIndexes(dialect, database string, suggestions []aiapi.IndexSuggestion, objects []aiapi.ObjectSchema) aiapi.SQLCheck {
	if len(suggestions) == 0 {
		return aiapi.SQLCheck{Code: "index_ddl", Status: aiapi.CheckNotApplicable}
	}
	set := newAllowedSet(objects)
	for _, item := range suggestions {
		ddl := strings.TrimSpace(item.DDL)
		ddl = strings.TrimRight(ddl, "; \t\r\n")
		if ddl == "" {
			return aiapi.SQLCheck{Code: "index_ddl", Status: aiapi.CheckFailed, Detail: "索引建议 DDL 不能为空"}
		}
		if strings.Contains(ddl, ";") || strings.Contains(ddl, "--") || strings.Contains(ddl, "/*") {
			return aiapi.SQLCheck{Code: "index_ddl", Status: aiapi.CheckFailed, Detail: "索引建议仅允许单条 CREATE INDEX 语句，禁止多语句或注释"}
		}
		if forbiddenIndexDDLToken.MatchString(ddl) {
			return aiapi.SQLCheck{Code: "index_ddl", Status: aiapi.CheckFailed, Detail: "索引建议包含禁止的 DDL/DML 关键字"}
		}
		matches := createIndexPattern.FindStringSubmatch(ddl)
		if len(matches) < 3 {
			return aiapi.SQLCheck{Code: "index_ddl", Status: aiapi.CheckFailed, Detail: "索引建议必须为合法的单条 CREATE [UNIQUE] INDEX 语句"}
		}
		if strings.TrimSpace(matches[2]) == "" {
			return aiapi.SQLCheck{Code: "index_ddl", Status: aiapi.CheckFailed, Detail: "索引建议缺少索引列定义"}
		}
		ref := parseQualifiedTable(matches[1], dialect)
		if ref.table == "" {
			return aiapi.SQLCheck{Code: "index_ddl", Status: aiapi.CheckFailed, Detail: "索引建议缺少目标表名"}
		}
		if ref.database != "" && database != "" && !strings.EqualFold(ref.database, database) {
			return aiapi.SQLCheck{Code: "index_ddl", Status: aiapi.CheckFailed, Detail: "索引建议指向其他数据库对象"}
		}
		if len(objects) > 0 && !set.hasTable(ref.schema, ref.table) {
			return aiapi.SQLCheck{Code: "index_ddl", Status: aiapi.CheckFailed, Detail: "索引建议指向未授权或未选择的表"}
		}
	}
	return aiapi.SQLCheck{Code: "index_ddl", Status: aiapi.CheckPassed}
}

// parseQualifiedTable 解析索引 DDL 中的表引用（支持双引号/反引号和 1–3 段限定名）。
func parseQualifiedTable(raw, dialect string) tableRef {
	rawParts := strings.Split(raw, ".")
	parts := make([]string, 0, len(rawParts))
	for _, part := range rawParts {
		cleaned := strings.TrimSpace(part)
		cleaned = strings.Trim(cleaned, "\"`")
		if cleaned != "" {
			parts = append(parts, cleaned)
		}
	}
	switch len(parts) {
	case 1:
		return tableRef{table: parts[0]}
	case 2:
		if dialect == "postgres" {
			return tableRef{schema: parts[0], table: parts[1]}
		}
		return tableRef{database: parts[0], table: parts[1]}
	case 3:
		return tableRef{database: parts[0], schema: parts[1], table: parts[2]}
	default:
		return tableRef{}
	}
}

// allowedSet 把授权对象整理为限定名到列集合的映射，键统一小写。
type allowedSet struct {
	columns map[string]map[string]bool
	names   map[string]bool
}

func newAllowedSet(objects []aiapi.ObjectSchema) allowedSet {
	set := allowedSet{columns: map[string]map[string]bool{}, names: map[string]bool{}}
	for _, o := range objects {
		key := qualifyingKey(o.Schema, o.Table)
		cols := set.columns[key]
		if cols == nil {
			cols = map[string]bool{}
			set.columns[key] = cols
		}
		for _, c := range o.Columns {
			cols[strings.ToLower(c.Name)] = true
		}
		set.names[strings.ToLower(o.Table)] = true
	}
	return set
}

func qualifyingKey(schema, table string) string {
	schema, table = strings.ToLower(schema), strings.ToLower(table)
	if schema == "" {
		return table
	}
	return schema + "." + table
}

func (s allowedSet) hasTable(schema, table string) bool {
	if schema == "" {
		return s.names[strings.ToLower(table)]
	}
	_, ok := s.columns[qualifyingKey(schema, table)]
	return ok
}

func (s allowedSet) hasColumn(schema, table, column string) bool {
	cols, ok := s.columns[qualifyingKey(schema, table)]
	if !ok {
		return false
	}
	return cols[strings.ToLower(column)]
}

// nodeString 容错读取 pg_query JSON 中的字符串节点。
func nodeString(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case map[string]any:
		if s, ok := v["sval"].(string); ok {
			return s
		}
		if inner, ok := v["String"]; ok {
			return nodeString(inner)
		}
	}
	return ""
}

// validatePostgresCopilot 检查 PostgreSQL AST。
func validatePostgresCopilot(stmt *Statement, database string, objects []aiapi.ObjectSchema) (aiapi.SQLCheck, aiapi.SQLCheck) {
	set := newAllowedSet(objects)
	ctes := map[string]bool{}
	aliases := map[string]tableRef{}
	physical := map[string]tableRef{}
	badTable, badColumn, badFunc := "", "", ""

	// 第一遍先只收集 CTE 名称：pg_query 的 JSON 里 fromClause 可能早于 withClause 出现，
	// 若与表收集合并会把 CTE 引用误判为物理表。
	Walk(stmt.PG, func(key string, value map[string]any) {
		if key == "CommonTableExpr" {
			ctes[strings.ToLower(text(value["ctename"]))] = true
		}
	})
	// 第二遍收集表、别名与函数；第三遍再解析字段，避免依赖遍历顺序。
	Walk(stmt.PG, func(key string, value map[string]any) {
		switch key {
		case "CommonTableExpr":
			ctes[strings.ToLower(text(value["ctename"]))] = true
		case "RangeVar":
			ref := tableRef{database: text(value["catalogname"]), schema: text(value["schemaname"]), table: text(value["relname"])}
			if ref.table == "" || (ref.schema == "" && ctes[strings.ToLower(ref.table)]) {
				return
			}
			physical[qualifyingKey(ref.schema, ref.table)] = ref
			if alias := text(object(value["alias"])["aliasname"]); alias != "" {
				aliases[strings.ToLower(alias)] = ref
			}
		case "FuncCall":
			name := strings.ToLower(lastString(value["funcname"]))
			if name == "" {
				badFunc = "存在无法识别的函数调用"
				return
			}
			if !allowedFunctions[name] && !strings.HasPrefix(name, "pg_catalog.") {
				badFunc = "包含未登记的只读函数：" + name
			}
		}
	})

	Walk(stmt.PG, func(key string, value map[string]any) {
		if key != "ColumnRef" {
			return
		}
		parts := stringList(value["fields"])
		if len(parts) == 0 {
			return // 星号或不可静态解析的选择
		}
		column := parts[len(parts)-1]
		qualifier := ""
		if len(parts) >= 2 {
			qualifier = parts[len(parts)-2]
		}
		if qualifier != "" {
			if ref, ok := aliases[strings.ToLower(qualifier)]; ok {
				if !set.hasColumn(ref.schema, ref.table, column) {
					badColumn = "引用了表中不存在的字段：" + column
				}
				return
			}
			if ctes[strings.ToLower(qualifier)] {
				return // CTE 输出列无法静态解析
			}
			badColumn = "引用了未知的表别名：" + qualifier
			return
		}
		if len(ctes) > 0 {
			return
		}
		for _, ref := range physical {
			if set.hasColumn(ref.schema, ref.table, column) {
				return
			}
		}
		badColumn = "引用了授权对象中不存在的字段：" + column
	})

	for _, ref := range physical {
		if ref.database != "" && database != "" && !strings.EqualFold(ref.database, database) {
			badTable = "SQL 指定了其他数据库对象"
			continue
		}
		if !set.hasTable(ref.schema, ref.table) {
			badTable = "SQL 使用了未授权或未选择的对象"
		}
	}
	objectCheck := aiapi.SQLCheck{Code: "objects_and_columns", Status: aiapi.CheckPassed}
	if badTable != "" || badColumn != "" {
		detail := badTable
		if detail == "" {
			detail = badColumn
		}
		objectCheck = aiapi.SQLCheck{Code: "objects_and_columns", Status: aiapi.CheckFailed, Detail: detail}
	}
	funcCheck := aiapi.SQLCheck{Code: "functions", Status: aiapi.CheckPassed}
	if badFunc != "" {
		funcCheck = aiapi.SQLCheck{Code: "functions", Status: aiapi.CheckFailed, Detail: badFunc}
	}
	return objectCheck, funcCheck
}

// validateMySQLCopilot 检查 Vitess AST。
func validateMySQLCopilot(stmt *Statement, database string, objects []aiapi.ObjectSchema) (aiapi.SQLCheck, aiapi.SQLCheck) {
	set := newAllowedSet(objects)
	aliases := map[string]tableRef{}
	physical := map[string]tableRef{}
	badTable, badColumn, badFunc := "", "", ""

	for _, t := range stmt.Tables {
		ref := tableRef{database: t.Database, table: t.Name}
		physical[qualifyingKey("", t.Name)] = ref
		if t.Alias != "" {
			aliases[strings.ToLower(t.Alias)] = ref
		}
	}
	_ = mysqlparser.Walk(func(node mysqlparser.SQLNode) (bool, error) {
		switch n := node.(type) {
		case *mysqlparser.AliasedTableExpr:
			if t, ok := n.Expr.(mysqlparser.TableName); ok {
				ref := tableRef{database: t.Qualifier.String(), table: t.Name.String()}
				physical[qualifyingKey("", ref.table)] = ref
				if n.As.String() != "" {
					aliases[strings.ToLower(n.As.String())] = ref
				}
			}
		case *mysqlparser.FuncExpr:
			name := strings.ToLower(n.Name.String())
			if !allowedFunctions[name] {
				badFunc = "包含未登记的只读函数：" + name
			}
		case *mysqlparser.ColName:
			column := n.Name.String()
			if n.Qualifier.IsEmpty() {
				for _, ref := range physical {
					if set.hasColumn("", ref.table, column) {
						return true, nil
					}
				}
				badColumn = "引用了授权对象中不存在的字段：" + column
				return true, nil
			}
			qualifier := strings.ToLower(n.Qualifier.Name.String())
			ref, ok := aliases[qualifier]
			if !ok {
				if set.names[qualifier] {
					ref = tableRef{table: qualifier}
				} else {
					badColumn = "引用了未知的表别名：" + qualifier
					return true, nil
				}
			}
			if !set.hasColumn("", ref.table, column) {
				badColumn = "引用了表中不存在的字段：" + column
			}
		}
		return true, nil
	}, stmt.MySQL)

	for _, ref := range physical {
		if ref.database != "" && database != "" && !strings.EqualFold(ref.database, database) {
			badTable = "SQL 指定了其他数据库对象"
			continue
		}
		if !set.hasTable("", ref.table) {
			badTable = "SQL 使用了未授权或未选择的对象"
		}
	}
	objectCheck := aiapi.SQLCheck{Code: "objects_and_columns", Status: aiapi.CheckPassed}
	if badTable != "" || badColumn != "" {
		detail := badTable
		if detail == "" {
			detail = badColumn
		}
		objectCheck = aiapi.SQLCheck{Code: "objects_and_columns", Status: aiapi.CheckFailed, Detail: detail}
	}
	funcCheck := aiapi.SQLCheck{Code: "functions", Status: aiapi.CheckPassed}
	if badFunc != "" {
		funcCheck = aiapi.SQLCheck{Code: "functions", Status: aiapi.CheckFailed, Detail: badFunc}
	}
	return objectCheck, funcCheck
}

// lastString 读取节点数组中的最后一个字符串（函数名、字段名）。
func lastString(value any) string {
	list, ok := value.([]any)
	if !ok || len(list) == 0 {
		return ""
	}
	return nodeString(list[len(list)-1])
}

// stringList 读取节点数组中的所有字符串；遇到星号等非字符串节点时返回已读部分。
func stringList(value any) []string {
	list, ok := value.([]any)
	if !ok || len(list) == 0 {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		s := nodeString(item)
		if s == "" {
			return out
		}
		out = append(out, s)
	}
	return out
}

type tableRef struct{ database, schema, table string }
