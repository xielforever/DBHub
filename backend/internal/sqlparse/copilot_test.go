package sqlparse

import (
	"testing"

	"github.com/user/dbhub/internal/aiapi"
)

func copilotObjects() []aiapi.ObjectSchema {
	return []aiapi.ObjectSchema{
		{Database: "orders", Schema: "public", Table: "orders", Columns: []aiapi.Column{
			{Name: "id", Type: "bigint"},
			{Name: "customer_id", Type: "bigint"},
			{Name: "amount", Type: "numeric"},
		}},
		{Database: "orders", Schema: "public", Table: "customers", Columns: []aiapi.Column{
			{Name: "id", Type: "bigint"},
			{Name: "name", Type: "text"},
		}},
	}
}

func statusOf(checks []aiapi.SQLCheck, code string) string {
	for _, c := range checks {
		if c.Code == code {
			return c.Status
		}
	}
	return ""
}

func TestCopilotValidatorAcceptsSafeSelect(t *testing.T) {
	v := CopilotValidator{}
	for _, query := range []string{
		`SELECT o.id, o.amount FROM public.orders AS o WHERE o.amount > 0`,
		`SELECT count(*) FROM public.orders`,
		`WITH recent AS (SELECT id FROM public.orders) SELECT count(*) FROM recent`,
		`SELECT c.name, sum(o.amount) FROM public.orders o JOIN public.customers c ON c.id = o.customer_id GROUP BY c.name`,
	} {
		checks := v.Validate("postgres", "orders", query, copilotObjects())
		if statusOf(checks, "single_read_only_statement") != aiapi.CheckPassed {
			t.Fatalf("read-only statement rejected: %s", query)
		}
		if statusOf(checks, "objects_and_columns") != aiapi.CheckPassed {
			t.Fatalf("objects/columns rejected: %s", query)
		}
		if statusOf(checks, "functions") != aiapi.CheckPassed {
			t.Fatalf("functions rejected: %s", query)
		}
	}
}

func TestCopilotValidatorRejectsUnsafeStatements(t *testing.T) {
	v := CopilotValidator{}
	for _, query := range []string{
		`INSERT INTO public.orders (id) VALUES (1)`,
		`UPDATE public.orders SET amount = 0`,
		`DELETE FROM public.orders`,
		`DROP TABLE public.orders`,
		`SELECT * FROM public.orders FOR UPDATE`,
		`SELECT * INTO backup FROM public.orders`,
		`EXPLAIN ANALYZE SELECT 1`,
		`SELECT 1; SELECT 2`,
		`BEGIN`,
	} {
		checks := v.Validate("postgres", "orders", query, copilotObjects())
		if statusOf(checks, "single_read_only_statement") != aiapi.CheckFailed {
			t.Fatalf("unsafe statement accepted: %s", query)
		}
	}
}

func TestCopilotValidatorRejectsUnselectedObjectsAndColumns(t *testing.T) {
	v := CopilotValidator{}
	cases := map[string]string{
		"unselected-table": `SELECT id FROM public.secret_table`,
		"unknown-column":   `SELECT o.missing FROM public.orders AS o`,
		"other-database":   `SELECT id FROM otherdb.public.orders`,
		"unknown-alias":    `SELECT x.id FROM public.orders AS o`,
		"write-cte":        `WITH changed AS (DELETE FROM public.orders RETURNING id) SELECT * FROM changed`,
	}
	for name, query := range cases {
		checks := v.Validate("postgres", "orders", query, copilotObjects())
		if statusOf(checks, "single_read_only_statement") == aiapi.CheckFailed {
			continue // 写入 CTE 已由只读检查拦截
		}
		if statusOf(checks, "objects_and_columns") != aiapi.CheckFailed {
			t.Fatalf("%s: unauthorized object/column accepted: %s", name, query)
		}
	}
}

func TestCopilotValidatorRejectsUnregisteredFunctions(t *testing.T) {
	v := CopilotValidator{}
	checks := v.Validate("postgres", "orders", `SELECT public.dangerous_fn(o.id) FROM public.orders AS o`, copilotObjects())
	if statusOf(checks, "functions") != aiapi.CheckFailed {
		t.Fatal("user-defined function accepted")
	}
}

func TestCopilotValidatorMySQL(t *testing.T) {
	v := CopilotValidator{}
	objects := []aiapi.ObjectSchema{
		{Database: "shop", Table: "orders", Columns: []aiapi.Column{
			{Name: "id", Type: "bigint"}, {Name: "amount", Type: "decimal"},
		}},
	}
	checks := v.Validate("mysql", "shop", "SELECT o.id, sum(o.amount) FROM orders AS o GROUP BY o.id", objects)
	for _, code := range []string{"single_read_only_statement", "objects_and_columns", "functions"} {
		if statusOf(checks, code) != aiapi.CheckPassed {
			t.Fatalf("mysql safe query rejected at %s", code)
		}
	}
	checks = v.Validate("mysql", "shop", "SELECT id FROM orders", objects)
	if statusOf(checks, "single_read_only_statement") == aiapi.CheckFailed {
		t.Fatal("mysql simple select rejected")
	}
	checks = v.Validate("mysql", "shop", "SELECT id FROM secret", objects)
	if statusOf(checks, "objects_and_columns") != aiapi.CheckFailed {
		t.Fatal("mysql unselected table accepted")
	}
}
