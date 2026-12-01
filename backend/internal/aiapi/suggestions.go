package aiapi

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/user/dbhub/internal/httpx"
)

// TableSearcher 在工作台连接权限内检索表，用于 @ 提及与自动补表。
type TableSearcher interface {
	SearchTables(r *http.Request, connectionID int64, database, keyword string, limit int) ([]ObjectRef, error)
}

// WithTableSearcher 装配表检索适配器；未装配时自动补表与 suggestions 不可用。
func WithTableSearcher(searcher TableSearcher) Option {
	return func(h *Handler) { h.searcher = searcher }
}

// Suggestions GET /api/v1/ai/context/suggestions
func (h *Handler) Suggestions(w http.ResponseWriter, r *http.Request) {
	if !h.authorize(w, r) {
		return
	}
	if h.searcher == nil {
		httpx.JSON(w, http.StatusServiceUnavailable, httpx.Envelope{Code: 50301, Message: "上下文检索尚未配置"})
		return
	}
	connectionID, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("connection_id")), 10, 64)
	if err != nil || connectionID <= 0 {
		httpx.Fail(w, httpx.BadRequest("connection_id 无效"))
		return
	}
	database := strings.TrimSpace(r.URL.Query().Get("database"))
	if database == "" {
		httpx.Fail(w, httpx.BadRequest("database 不能为空"))
		return
	}
	limit := 10
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= 20 {
			limit = parsed
		}
	}
	tables, err := h.searcher.SearchTables(r, connectionID, database, strings.TrimSpace(r.URL.Query().Get("q")), limit)
	if err != nil {
		httpx.Fail(w, err)
		return
	}
	if tables == nil {
		tables = []ObjectRef{}
	}
	httpx.OK(w, map[string]any{
		"tables": tables, "metrics": []any{}, "reports": []any{},
	})
}

var sqlTableRef = regexp.MustCompile(`(?i)\b(?:from|join)\s+([a-zA-Z_][a-zA-Z0-9_."]*)`)

// autoKeyword 从 SQL 或问题中提取用于补表的检索词；无明确词时返回空（列出前 N 个表）。
func autoKeyword(question, sql string) string {
	if matches := sqlTableRef.FindAllStringSubmatch(sql, 1); len(matches) == 1 {
		ref := strings.Trim(matches[0][1], `"`)
		if parts := strings.Split(ref, "."); len(parts) > 0 {
			return strings.Trim(parts[len(parts)-1], `"`)
		}
	}
	for _, token := range strings.Fields(question) {
		cleaned := strings.Trim(token, "，。！？?,.!;；:：\"'()（）")
		if regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`).MatchString(cleaned) && len(cleaned) >= 3 {
			return cleaned
		}
	}
	return ""
}
