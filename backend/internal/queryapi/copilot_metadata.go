package queryapi

import (
	"net/http"

	"github.com/user/dbhub/internal/aiapi"
	target "github.com/user/dbhub/internal/connectorruntime"
	"github.com/user/dbhub/internal/httpx"
)

// SchemaObjects 实现 aiapi.MetadataSource：以当前请求主体重新核对目标归属、
// 来源状态与元数据能力，然后按对象读取字段与索引结构。
//
// 该适配器只读结构，不执行用户 SQL、不读取业务行，也不向调用方返回连接句柄、
// 凭据或目标主机信息。任何对象不可读时整体失败，避免把部分上下文当成完整上下文。
func (h *Handler) SchemaObjects(r *http.Request, connectionID int64, database string, refs []aiapi.ObjectRef) (aiapi.TargetSchema, error) {
	if connectionID <= 0 || database == "" {
		return aiapi.TargetSchema{}, httpx.BadRequest("必须提供有效的连接和数据库")
	}
	if len(refs) > aiapi.MaxObjects {
		return aiapi.TargetSchema{}, httpx.BadRequest("上下文对象数量超出上限")
	}
	handle, conn, closeTarget, err := h.openRelational(r, connectionID, database)
	if err != nil {
		return aiapi.TargetSchema{}, err
	}
	defer closeTarget()

	dialect := conn.SQLDialect()
	if dialect != "mysql" && dialect != "postgres" {
		return aiapi.TargetSchema{}, httpx.BadRequest("数据库 Copilot 一期仅支持原生 MySQL 与 PostgreSQL")
	}
	// 元数据能力由连接器声明；仅凭可建立连接不能推断可读结构。
	if !handle.Capabilities.Metadata {
		return aiapi.TargetSchema{}, httpx.BadRequest("该数据源不支持结构阅读，无法作为 AI 上下文")
	}

	objects := make([]aiapi.ObjectSchema, 0, len(refs))
	for _, ref := range refs {
		// 客户端自报的对象必须落在本次请求的数据库内，不能借上下文越界读取。
		if ref.Database != "" && ref.Database != database {
			return aiapi.TargetSchema{}, httpx.Forbidden("所选对象不在当前数据库范围内")
		}
		if ref.Table == "" {
			return aiapi.TargetSchema{}, httpx.BadRequest("对象名称不能为空")
		}
		if dialect == "postgres" && ref.Schema == "" {
			return aiapi.TargetSchema{}, httpx.BadRequest("PostgreSQL 对象必须显式给出 schema")
		}
		cols, err := target.Columns(r.Context(), handle, database, ref.Schema, ref.Table)
		if err != nil || len(cols) == 0 {
			// 不区分“不存在”和“无权读取”，避免用错误差异枚举受限对象。
			return aiapi.TargetSchema{}, httpx.Forbidden("所选对象当前不可访问，请重新选择")
		}
		columns := make([]aiapi.Column, 0, len(cols))
		for _, col := range cols {
			columns = append(columns, aiapi.Column{Name: col.Name, Type: col.DataType, Nullable: col.IsNullable})
		}
		// 尽力补充表索引定义，供 optimize 模式诊断；视图或连接器不支持时不阻断列读取。
		var indexes []aiapi.IndexSchema
		if meta, descErr := target.DescribeTable(r.Context(), handle, database, ref.Schema, ref.Table, "table"); descErr == nil && len(meta.Indexes) > 0 {
			indexes = make([]aiapi.IndexSchema, 0, len(meta.Indexes))
			for _, idx := range meta.Indexes {
				indexes = append(indexes, aiapi.IndexSchema{
					Name:    idx.Name,
					Columns: idx.Columns,
					Unique:  idx.IsUnique,
					Primary: idx.IsPrimary,
				})
			}
		}
		objects = append(objects, aiapi.ObjectSchema{
			Database: database, Schema: ref.Schema, Table: ref.Table, Columns: columns, Indexes: indexes,
		})
	}
	return aiapi.TargetSchema{Dialect: dialect, Objects: objects}, nil
}
