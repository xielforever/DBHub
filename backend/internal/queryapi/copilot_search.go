package queryapi

import (
	"net/http"
	"strings"

	"github.com/user/dbhub/internal/aiapi"
	target "github.com/user/dbhub/internal/connectorruntime"
	"github.com/user/dbhub/internal/httpx"
)

// SearchTables 实现 aiapi.TableSearcher：在当前请求主体有权访问的连接与数据库内
// 按名称/注释过滤表；只读元数据，不执行用户 SQL。
func (h *Handler) SearchTables(r *http.Request, connectionID int64, database, keyword string, limit int) ([]aiapi.ObjectRef, error) {
	if connectionID <= 0 || strings.TrimSpace(database) == "" {
		return nil, httpx.BadRequest("必须提供有效的连接和数据库")
	}
	if limit <= 0 || limit > 20 {
		limit = 10
	}
	handle, conn, closeTarget, err := h.openRelational(r, connectionID, database)
	if err != nil {
		return nil, err
	}
	defer closeTarget()
	if !handle.Capabilities.Metadata {
		return nil, httpx.BadRequest("该数据源不支持结构阅读")
	}
	schema := ""
	if conn.SQLDialect() == "postgres" {
		schema = "public"
	}
	tables, err := target.Tables(r.Context(), handle, database, schema)
	if err != nil {
		return nil, httpx.Forbidden("表清单当前不可访问")
	}
	needle := strings.ToLower(strings.TrimSpace(keyword))
	out := make([]aiapi.ObjectRef, 0, limit)
	for _, table := range tables {
		if len(out) >= limit {
			break
		}
		if needle != "" &&
			!strings.Contains(strings.ToLower(table.Name), needle) &&
			!strings.Contains(strings.ToLower(table.Comment), needle) {
			continue
		}
		out = append(out, aiapi.ObjectRef{Database: database, Schema: schema, Table: table.Name})
	}
	return out, nil
}
