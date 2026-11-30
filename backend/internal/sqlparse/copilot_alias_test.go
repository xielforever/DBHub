package sqlparse

import (
	"testing"

	"github.com/user/dbhub/internal/aiapi"
)

// 真实模型常把聚合结果命名为 total_amount 并在 ORDER BY 中引用；
// 这类输出别名不是表字段，不能判为缺失字段。
func TestCopilotValidatorAcceptsOutputAliases(t *testing.T) {
	pg := []aiapi.ObjectSchema{{
		Database: "orders", Schema: "public", Table: "orders",
		Columns: []aiapi.Column{
			{Name: "id", Type: "bigint"},
			{Name: "customer_id", Type: "bigint"},
			{Name: "amount", Type: "numeric"},
		},
	}}
	checks := (CopilotValidator{}).Validate("postgres", "orders",
		`SELECT o.customer_id, SUM(o.amount) AS total_amount FROM public.orders AS o GROUP BY o.customer_id ORDER BY total_amount DESC`,
		pg)
	for _, code := range []string{"single_read_only_statement", "objects_and_columns", "functions"} {
		if statusOf(checks, code) != aiapi.CheckPassed {
			t.Fatalf("postgres output alias rejected at %s", code)
		}
	}

	my := []aiapi.ObjectSchema{{
		Database: "shop", Table: "orders",
		Columns: []aiapi.Column{{Name: "id", Type: "bigint"}, {Name: "amount", Type: "decimal"}},
	}}
	checks = (CopilotValidator{}).Validate("mysql", "shop",
		`SELECT o.id, SUM(o.amount) AS total_amount FROM orders AS o GROUP BY o.id ORDER BY total_amount DESC`, my)
	for _, code := range []string{"single_read_only_statement", "objects_and_columns", "functions"} {
		if statusOf(checks, code) != aiapi.CheckPassed {
			t.Fatalf("mysql output alias rejected at %s", code)
		}
	}

	// 输出别名不能掩盖真正不存在的表字段。
	checks = (CopilotValidator{}).Validate("postgres", "orders",
		`SELECT o.missing FROM public.orders AS o`, pg)
	if statusOf(checks, "objects_and_columns") != aiapi.CheckFailed {
		t.Fatal("unknown column accepted because of unrelated alias")
	}
}
