package aiapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/user/dbhub/internal/auth"
	"github.com/user/dbhub/internal/httpx"
)

// promptVersion 标识静态系统提示的版本，参与上下文指纹与审计摘要。
// 修改系统提示时必须递增，旧预览上下文随即失效。
const promptVersion = "copilot-preview-v1"

// storedContext 是保存在 Redis 的短期预览上下文，不含凭据。
type storedContext struct {
	SubjectID    int64     `json:"subject_id"`
	WorkspaceID  int64     `json:"workspace_id"`
	ConnectionID int64     `json:"connection_id"`
	Database     string    `json:"database"`
	Mode         string    `json:"mode"`
	Provider     string    `json:"provider"`
	Dialect      string    `json:"dialect"`
	PromptVer    string    `json:"prompt_version"`
	ContextHash  string    `json:"context_hash"`
	ModelInput   []byte    `json:"model_input"`
	ExpiresAt    time.Time `json:"expires_at"`
}

// Preview POST /api/v1/ai/sql/previews
//
// 该接口只读取授权元数据并返回完整外发内容，不调用模型、不执行 SQL。
func (h *Handler) Preview(w http.ResponseWriter, r *http.Request) {
	if !h.authorize(w, r) {
		return
	}
	if h.meta == nil || h.store == nil {
		httpx.JSON(w, http.StatusServiceUnavailable, httpx.Envelope{Code: 50301, Message: "AI 辅助尚未配置上下文存储或元数据读取"})
		return
	}
	c, _ := auth.ClaimsFromContext(r.Context())
	if c == nil || c.Subject <= 0 || c.WorkspaceID <= 0 {
		httpx.Fail(w, httpx.Forbidden("当前工作空间不可用"))
		return
	}

	// 先限制请求体，再严格解析；双重上限只会取更小的那个。
	r.Body = http.MaxBytesReader(w, r.Body, PreviewBodyLimit)
	var in PreviewRequest
	if err := httpx.DecodeJSON(w, r, &in); err != nil {
		httpx.Fail(w, err)
		return
	}
	warnings, err := in.normalize()
	if err != nil {
		httpx.Fail(w, err)
		return
	}
	if _, ok := h.Provider(in.Provider); !ok {
		httpx.Fail(w, httpx.BadRequest("未找到该模型供应方，请重新读取模型状态"))
		return
	}

	schema, err := h.meta.SchemaObjects(r, in.ConnectionID, in.Database, in.Objects)
	if err != nil {
		httpx.Fail(w, err)
		return
	}
	if schema.Dialect != "mysql" && schema.Dialect != "postgres" {
		httpx.Fail(w, httpx.BadRequest("数据库 Copilot 一期仅支持原生 MySQL 与 PostgreSQL"))
		return
	}
	if len(in.Objects) > 0 && len(schema.Objects) != len(in.Objects) {
		httpx.Fail(w, httpx.Forbidden("部分上下文对象当前不可访问，请重新选择"))
		return
	}
	if countColumns(schema.Objects) > MaxColumns {
		httpx.Fail(w, httpx.BadRequest("上下文字段超过上限，请减少对象"))
		return
	}

	input := ModelInput{
		Mode:     in.Mode,
		Dialect:  schema.Dialect,
		Database: strings.TrimSpace(in.Database),
		Objects:  schema.Objects,
	}
	switch in.Mode {
	case ModeGenerate:
		input.Prompt = strings.TrimSpace(in.Prompt)
	default:
		input.SQL = in.SQL
		input.SQLSource = in.SQLSource
		if in.Mode == ModeFix {
			input.ErrorMessage = strings.TrimSpace(in.ErrorMessage)
		}
	}
	raw, hash, err := canonical(input)
	if err != nil {
		httpx.Fail(w, err)
		return
	}

	expires := time.Now().Add(PreviewTTL)
	contextID, ok := h.saveContext(r.Context(), storedContext{
		SubjectID: c.Subject, WorkspaceID: c.WorkspaceID,
		ConnectionID: in.ConnectionID, Database: input.Database,
		Mode: in.Mode, Provider: in.Provider, Dialect: schema.Dialect,
		PromptVer: promptVersion, ContextHash: hash, ModelInput: raw, ExpiresAt: expires,
	})
	if !ok {
		httpx.JSON(w, http.StatusServiceUnavailable, httpx.Envelope{Code: 50300, Message: "AI 上下文存储暂不可用"})
		return
	}

	httpx.OK(w, PreviewResponse{
		ContextID: contextID, ContextHash: hash, ExpiresAt: expires,
		Mode: in.Mode, Dialect: schema.Dialect, Provider: in.Provider,
		Target:     PreviewTarget{ConnectionID: in.ConnectionID, Database: input.Database},
		ModelInput: input, Warnings: warnings,
	})
}

// saveContext 生成随机编号并保存上下文，编号冲突时重试有限次数。
func (h *Handler) saveContext(ctx context.Context, record storedContext) (string, bool) {
	payload, err := json.Marshal(record)
	if err != nil {
		return "", false
	}
	for attempt := 0; attempt < 3; attempt++ {
		id, err := newContextID()
		if err != nil {
			return "", false
		}
		err = h.store.Save(ctx, id, payload, PreviewTTL)
		if err == nil {
			return id, true
		}
		if !errors.Is(err, ErrContextExists) {
			return "", false
		}
	}
	return "", false
}
