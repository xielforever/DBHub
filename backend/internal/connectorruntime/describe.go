package connectorruntime

import (
	"context"

	"github.com/user/dbhub/internal/connector"
)

// DescribeTable 通过连接器的只读元数据接口返回单表结构（列与索引定义）。
// 不执行业务查询，也不返回业务结果行。
func DescribeTable(ctx context.Context, r *RelDB, database, schema, table, kind string) (TableMeta, error) {
	m, err := reader(r)
	if err != nil {
		return TableMeta{}, err
	}
	if kind == "" {
		kind = "table"
	}
	return m.DescribeTable(ctx, connector.ObjectRef{
		Namespace: connector.Namespace{Database: database, Schema: schema},
		Name:      table,
		Kind:      kind,
	})
}
