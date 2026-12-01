package aiapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/user/dbhub/internal/copilot"
	"github.com/user/dbhub/internal/httpx"
)

// FeedbackStore 记录助手消息的采纳与质量反馈。
type FeedbackStore interface {
	Feedback(ctx context.Context, messageID, action, reason string) error
}

// SetFeedback 装配反馈存储；未装配时接口返回 503。
func (h *Handler) SetFeedback(store FeedbackStore) { h.feedback = store }

var feedbackActions = map[string]bool{
	"applied_diff": true, "copied": true, "thumbs_up": true, "thumbs_down": true,
}

// Feedback POST /api/v1/ai/messages/{message_id}/feedback
func (h *Handler) Feedback(w http.ResponseWriter, r *http.Request) {
	if !h.authorize(w, r) {
		return
	}
	if h.feedback == nil || h.conversations == nil {
		httpx.JSON(w, http.StatusServiceUnavailable, httpx.Envelope{Code: 50301, Message: "AI 反馈存储尚未配置"})
		return
	}
	id := strings.TrimSpace(r.PathValue("message_id"))
	if id == "" {
		httpx.Fail(w, httpx.BadRequest("消息编号不能为空"))
		return
	}
	var in struct {
		Action string `json:"action"`
		Reason string `json:"reason"`
	}
	if err := httpx.DecodeJSON(w, r, &in); err != nil {
		httpx.Fail(w, err)
		return
	}
	if !feedbackActions[in.Action] {
		httpx.Fail(w, httpx.BadRequest("action 只能是 applied_diff、copied、thumbs_up 或 thumbs_down"))
		return
	}
	if len([]rune(in.Reason)) > 200 {
		httpx.Fail(w, httpx.BadRequest("反馈原因不能超过 200 字"))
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
	if err := h.feedback.Feedback(r.Context(), id, in.Action, strings.TrimSpace(in.Reason)); err != nil {
		httpx.Fail(w, httpx.Internal("记录反馈失败", err))
		return
	}
	httpx.OK(w, map[string]any{"recorded": true})
}
