package aiapi

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/user/dbhub/internal/copilot"
	"github.com/user/dbhub/internal/httpx"
)

// Conversations 会话管理接口。会话按空间 + 主体隔离，删除为软删除。
type conversationInput struct {
	Version  int64   `json:"version"`
	Title    *string `json:"title"`
	Archived *bool   `json:"archived"`
}

// ListConversations GET /api/v1/ai/conversations
func (h *Handler) ListConversations(w http.ResponseWriter, r *http.Request) {
	if !h.authorize(w, r) {
		return
	}
	if h.conversations == nil {
		httpx.JSON(w, http.StatusServiceUnavailable, httpx.Envelope{Code: 50301, Message: "AI 会话存储尚未配置"})
		return
	}
	q := r.URL.Query()
	var archived *bool
	switch q.Get("archived") {
	case "":
	case "true", "1":
		value := true
		archived = &value
	case "false", "0":
		value := false
		archived = &value
	default:
		httpx.Fail(w, httpx.BadRequest("archived 只能是 true 或 false"))
		return
	}
	page := atoiDefault(q.Get("page"), 1)
	pageSize := atoiDefault(q.Get("page_size"), 30)
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 30
	}
	items, total, err := h.conversations.List(r.Context(), archived, q.Get("q"), pageSize, (page-1)*pageSize)
	if err != nil {
		httpx.Fail(w, httpx.Internal("读取会话列表失败", err))
		return
	}
	httpx.OK(w, map[string]any{"items": items, "total": total, "page": page, "page_size": pageSize})
}

// CreateConversation POST /api/v1/ai/conversations
func (h *Handler) CreateConversation(w http.ResponseWriter, r *http.Request) {
	if !h.authorize(w, r) {
		return
	}
	if h.conversations == nil {
		httpx.JSON(w, http.StatusServiceUnavailable, httpx.Envelope{Code: 50301, Message: "AI 会话存储尚未配置"})
		return
	}
	var in struct {
		Title string `json:"title"`
	}
	if _, err := httpx.DecodeOptionalJSON(w, r, &in); err != nil {
		httpx.Fail(w, err)
		return
	}
	conversation, err := h.conversations.Create(r.Context(), in.Title)
	if err != nil {
		httpx.Fail(w, httpx.Internal("新建会话失败", err))
		return
	}
	httpx.OK(w, conversation)
}

// UpdateConversation PATCH /api/v1/ai/conversations/{id}
func (h *Handler) UpdateConversation(w http.ResponseWriter, r *http.Request) {
	if !h.authorize(w, r) {
		return
	}
	if h.conversations == nil {
		httpx.JSON(w, http.StatusServiceUnavailable, httpx.Envelope{Code: 50301, Message: "AI 会话存储尚未配置"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		httpx.Fail(w, httpx.BadRequest("会话编号不能为空"))
		return
	}
	var in conversationInput
	if err := httpx.DecodeJSON(w, r, &in); err != nil {
		httpx.Fail(w, err)
		return
	}
	if in.Version <= 0 || (in.Title == nil && in.Archived == nil) {
		httpx.Fail(w, httpx.BadRequest("需要 version 以及 title 或 archived"))
		return
	}
	conversation, err := h.conversations.Update(r.Context(), id, in.Version, in.Title, in.Archived)
	if err == copilot.ErrConversationVersion {
		httpx.Fail(w, httpx.Conflict("会话已被其他窗口修改，请刷新后重试"))
		return
	}
	if err == copilot.ErrConversationNotFound {
		httpx.Fail(w, httpx.NotFound("会话不存在"))
		return
	}
	if err != nil {
		httpx.Fail(w, httpx.Internal("更新会话失败", err))
		return
	}
	httpx.OK(w, conversation)
}

// DeleteConversation DELETE /api/v1/ai/conversations/{id}
func (h *Handler) DeleteConversation(w http.ResponseWriter, r *http.Request) {
	if !h.authorize(w, r) {
		return
	}
	if h.conversations == nil {
		httpx.JSON(w, http.StatusServiceUnavailable, httpx.Envelope{Code: 50301, Message: "AI 会话存储尚未配置"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		httpx.Fail(w, httpx.BadRequest("会话编号不能为空"))
		return
	}
	if err := h.conversations.SoftDelete(r.Context(), id); err == copilot.ErrConversationNotFound {
		httpx.Fail(w, httpx.NotFound("会话不存在"))
		return
	} else if err != nil {
		httpx.Fail(w, httpx.Internal("删除会话失败", err))
		return
	}
	httpx.OK(w, map[string]any{"deleted": true})
}

// ConversationMessages GET /api/v1/ai/conversations/{id}/messages
func (h *Handler) ConversationMessages(w http.ResponseWriter, r *http.Request) {
	if !h.authorize(w, r) {
		return
	}
	if h.conversations == nil {
		httpx.JSON(w, http.StatusServiceUnavailable, httpx.Envelope{Code: 50301, Message: "AI 会话存储尚未配置"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		httpx.Fail(w, httpx.BadRequest("会话编号不能为空"))
		return
	}
	if _, err := h.conversations.Get(r.Context(), id); err == copilot.ErrConversationNotFound {
		httpx.Fail(w, httpx.NotFound("会话不存在"))
		return
	} else if err != nil {
		httpx.Fail(w, httpx.Internal("读取会话失败", err))
		return
	}
	q := r.URL.Query()
	before := atoiDefault(q.Get("before_seq"), 0)
	limit := atoiDefault(q.Get("limit"), 50)
	items, err := h.conversations.Messages(r.Context(), id, before, limit)
	if err != nil {
		httpx.Fail(w, httpx.Internal("读取消息失败", err))
		return
	}
	httpx.OK(w, map[string]any{"items": items})
}

func atoiDefault(value string, fallback int) int {
	if value == "" {
		return fallback
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return n
}
