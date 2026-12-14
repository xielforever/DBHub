package sqlparse

import (
	"testing"

	"github.com/user/dbhub/internal/aiapi"
)

func TestCopilotValidatorValidateIndexesAcceptsSafeCreateIndex(t *testing.T) {
	v := CopilotValidator{}
	pgObjects := copilotObjects()
	pgCases := []string{
		`CREATE INDEX idx_orders_customer_id ON public.orders (customer_id)`,
		`CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_orders_cust_amt ON public.orders (customer_id, amount DESC)`,
		`CREATE INDEX idx_orders_amt ON public.orders USING btree (amount) WHERE amount > 0;`,
	}
	for _, ddl := range pgCases {
		check := v.ValidateIndexes("postgres", "orders", []aiapi.IndexSuggestion{
			{Table: "public.orders", Columns: []string{"customer_id"}, DDL: ddl, Reason: "加速过滤"},
		}, pgObjects)
		if check.Status != aiapi.CheckPassed {
			t.Fatalf("valid postgres index DDL rejected (%s): %+v", ddl, check)
		}
	}

	mysqlObjects := []aiapi.ObjectSchema{
		{Database: "shop", Table: "orders", Columns: []aiapi.Column{{Name: "id", Type: "bigint"}, {Name: "amount", Type: "decimal"}}},
	}
	mysqlCheck := v.ValidateIndexes("mysql", "shop", []aiapi.IndexSuggestion{
		{Table: "shop.orders", Columns: []string{"amount"}, DDL: "CREATE INDEX idx_orders_amount ON `shop`.`orders` (amount)", Reason: "加速过滤"},
	}, mysqlObjects)
	if mysqlCheck.Status != aiapi.CheckPassed {
		t.Fatalf("valid mysql index DDL rejected: %+v", mysqlCheck)
	}
}

func TestCopilotValidatorValidateIndexesRejectsUnsafeDDL(t *testing.T) {
	v := CopilotValidator{}
	pgObjects := copilotObjects()
	cases := map[string]string{
		"drop-table":         `DROP TABLE public.orders`,
		"alter-table":        `ALTER TABLE public.orders ADD INDEX idx_a (amount)`,
		"multi-statement":    `CREATE INDEX idx_a ON public.orders (amount); DROP TABLE public.orders`,
		"line-comment":       `CREATE INDEX idx_a ON public.orders (amount) -- comment`,
		"block-comment":      `CREATE INDEX idx_a ON public.orders (amount) /* comment */`,
		"unauthorized-table": `CREATE INDEX idx_secret ON public.secret_table (id)`,
		"other-database":     `CREATE INDEX idx_other ON otherdb.public.orders (amount)`,
		"dml-delete":         `DELETE FROM public.orders`,
	}
	for name, ddl := range cases {
		check := v.ValidateIndexes("postgres", "orders", []aiapi.IndexSuggestion{
			{Table: "public.orders", Columns: []string{"amount"}, DDL: ddl, Reason: "test"},
		}, pgObjects)
		if check.Status != aiapi.CheckFailed {
			t.Fatalf("%s: unsafe index DDL accepted (%s): %+v", name, ddl, check)
		}
	}
}
