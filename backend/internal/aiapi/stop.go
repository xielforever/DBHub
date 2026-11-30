package aiapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/user/dbhub/internal/copilot"
	"github.com/user/dbhub/internal/httpx"
)

// registerStream 登记可取消的生成流。
func (h *Handler) registerStream(messageID string, cancel context.CancelFunc) {
	h.streamsMu.Lock()
	defer h.streamsMu.Unlock()
	if h.activeStreams == nil {
		h.activeStreams = map[string]context.CancelFunc{}
	}
	h.activeStreams[messageID] = cancel
}

func (h *Handler) unregisterStream(messageID string) {
	h.streamsMu.Lock()
	defer h.streamsMu.Unlock()
	delete(h.activeStreams, messageID)
}

// StopChat POST /api/v1/ai/chat/{message_id}/stop
//
// 尽力取消正在生成的模型请求；已生成内容保留并标记 cancelled。
func (h *Handler) StopChat(w http.ResponseWriter, r *http.Request) {
	if !h.authorize(w, r) {
		return
	}
	if h.conversations == nil {
		httpx.JSON(w, http.StatusServiceUnavailable, httpx.Envelope{Code: 50301, Message: "AI 会话存储尚未配置"})
		return
	}
	id := strings.TrimSpace(r.PathValue("message_id"))
	if id == "" {
		httpx.Fail(w, httpx.BadRequest("消息编号不能为空"))
		return
	}
	if _, err := h.conversations.Message(r.Context(), id); err != nil {
		if err == copilot.ErrMessageNotFound {
			httpx.Fail(w, httpx.NotFound("消息不存在"))
			return
		}
		httpx.Fail(w, httpx.Internal("读取消息失败", err))
		return
	}
	h.streamsMu.Lock()
	cancel := h.activeStreams[id]
	h.streamsMu.Unlock()
	if cancel == nil {
		httpx.OK(w, map[string]any{"stopped": false, "reason": "没有正在进行的生成"})
		return
	}
	cancel()
	httpx.OK(w, map[string]any{"stopped": true})
}
