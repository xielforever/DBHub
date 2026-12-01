package adminapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/user/dbhub/internal/aiapi"
	"github.com/user/dbhub/internal/auditctx"
	"github.com/user/dbhub/internal/db"
	"github.com/user/dbhub/internal/httpx"
)

// AIProviderHandler 平台级模型供应方管理接口；路由层已强制平台管理员。
type AIProviderHandler struct {
	repo     *db.AIProviderRepository
	registry *aiapi.Registry
	audit    *db.AuditRepository
	log      *slog.Logger
	client   *http.Client
}

// NewAIProviderHandler 构造处理器。
func NewAIProviderHandler(repo *db.AIProviderRepository, registry *aiapi.Registry, audit *db.AuditRepository, log *slog.Logger) *AIProviderHandler {
	return &AIProviderHandler{
		repo:     repo,
		registry: registry,
		audit:    audit,
		log:      log,
		client: &http.Client{
			Timeout: 15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// aiProviderView 是平台管理端的展示结构，永不包含明文密钥。
type aiProviderView struct {
	ID                string     `json:"id"`
	Label             string     `json:"label"`
	BaseURL           string     `json:"base_url"`
	Model             string     `json:"model"`
	Mask              string     `json:"api_key_mask"`
	HasAPIKey         bool       `json:"has_api_key"`
	Enabled           bool       `json:"enabled"`
	IsDefault         bool       `json:"is_default"`
	IsRouter          bool       `json:"is_router"`
	TimeoutSeconds    int        `json:"timeout_seconds"`
	MaxTokens         int        `json:"max_tokens"`
	SupportsJSON      bool       `json:"supports_json"`
	SupportsStream    bool       `json:"supports_stream"`
	SupportsTools     bool       `json:"supports_tools"`
	LastTestedAt      *time.Time `json:"last_tested_at,omitempty"`
	LastTestOK        *bool      `json:"last_test_ok,omitempty"`
	LastTestLatencyMS *int       `json:"last_test_latency_ms,omitempty"`
	Version           int64      `json:"version"`
	EnvManaged        bool       `json:"env_managed"`
	Source            string     `json:"source"`
}

func (h *AIProviderHandler) view(p db.AIProvider) aiProviderView {
	envManaged := h.registry != nil && h.registry.EnvManaged(p.ID)
	source := "database"
	if envManaged {
		source = "environment"
	}
	return aiProviderView{
		ID: p.ID, Label: p.Label, BaseURL: p.BaseURL, Model: p.Model,
		Mask: p.APIKeyMask, HasAPIKey: p.APIKeyCiphertext != "",
		Enabled: p.Enabled, IsDefault: p.IsDefault, IsRouter: p.IsRouter,
		TimeoutSeconds: p.TimeoutSeconds, MaxTokens: p.MaxTokens,
		SupportsJSON: p.SupportsJSON, SupportsStream: p.SupportsStream, SupportsTools: p.SupportsTools,
		LastTestedAt: p.LastTestedAt, LastTestOK: p.LastTestOK, LastTestLatencyMS: p.LastTestLatencyMS,
		Version: p.Version, EnvManaged: envManaged, Source: source,
	}
}

// List GET /api/v1/platform/ai/providers
func (h *AIProviderHandler) List(w http.ResponseWriter, r *http.Request) {
	records, err := h.repo.List(r.Context(), true)
	if err != nil {
		httpx.Fail(w, httpx.Internal("读取供应方失败", err))
		return
	}
	views := make([]aiProviderView, 0, len(records))
	for _, record := range records {
		views = append(views, h.view(record))
	}
	// 环境变量托管项不在数据库中，从注册表补充只读视图。
	if h.registry != nil {
		for _, provider := range h.registry.List() {
			if !provider.EnvManaged {
				continue
			}
			views = append(views, aiProviderView{
				ID: provider.ID, Label: provider.Label, BaseURL: provider.BaseURL, Model: provider.Model,
				Enabled: true, TimeoutSeconds: provider.TimeoutSeconds, MaxTokens: provider.MaxTokens,
				SupportsJSON: provider.SupportsJSON, SupportsStream: provider.SupportsStream, SupportsTools: provider.SupportsTools,
				Version: 1, EnvManaged: true, Source: "environment",
			})
		}
	}
	httpx.OK(w, map[string]any{"items": views})
}

type aiProviderPayload struct {
	Label          string `json:"label"`
	BaseURL        string `json:"base_url"`
	Model          string `json:"model"`
	APIKey         string `json:"api_key"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	MaxTokens      int    `json:"max_tokens"`
	SupportsJSON   *bool  `json:"supports_json"`
	SupportsStream *bool  `json:"supports_stream"`
	SupportsTools  *bool  `json:"supports_tools"`
	Enabled        *bool  `json:"enabled"`
	IsDefault      *bool  `json:"is_default"`
	IsRouter       *bool  `json:"is_router"`
}

func (in aiProviderPayload) input(id string) db.AIProviderInput {
	return db.AIProviderInput{
		ID: id, Label: in.Label, BaseURL: in.BaseURL, Model: in.Model, APIKey: in.APIKey,
		TimeoutSeconds: in.TimeoutSeconds, MaxTokens: in.MaxTokens,
		SupportsJSON: boolOr(in.SupportsJSON, true), SupportsStream: boolOr(in.SupportsStream, true),
		SupportsTools: boolOr(in.SupportsTools, false),
		Enabled:       in.Enabled, IsDefault: in.IsDefault, IsRouter: in.IsRouter,
	}
}

func boolOr(value *bool, fallback bool) bool {
	if value == nil {
		return fallback
	}
	return *value
}

// Create POST /api/v1/platform/ai/providers
func (h *AIProviderHandler) Create(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
		aiProviderPayload
	}
	if err := httpx.DecodeJSON(w, r, &in); err != nil {
		httpx.Fail(w, err)
		return
	}
	if h.registry != nil && h.registry.EnvManaged(in.ID) {
		httpx.Fail(w, httpx.Forbidden("该供应方由环境变量托管，不能在平台修改"))
		return
	}
	record, err := h.repo.Create(r.Context(), in.input(in.ID), actorID(r))
	if err != nil {
		h.fail(w, err)
		return
	}
	h.invalidate()
	h.recordAudit(r, "AI_PROVIDER_CREATE", record.ID, "")
	httpx.OK(w, h.view(record))
}

// Update PATCH /api/v1/platform/ai/providers/{id}
func (h *AIProviderHandler) Update(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		httpx.Fail(w, httpx.BadRequest("供应方编号不能为空"))
		return
	}
	if h.registry != nil && h.registry.EnvManaged(id) {
		httpx.Fail(w, httpx.Forbidden("该供应方由环境变量托管，不能在平台修改"))
		return
	}
	var in struct {
		Version int64 `json:"version"`
		aiProviderPayload
	}
	if err := httpx.DecodeJSON(w, r, &in); err != nil {
		httpx.Fail(w, err)
		return
	}
	if in.Version <= 0 {
		httpx.Fail(w, httpx.BadRequest("缺少 version"))
		return
	}
	record, err := h.repo.Update(r.Context(), id, in.input(id), in.Version, actorID(r))
	if err != nil {
		h.fail(w, err)
		return
	}
	h.invalidate()
	h.recordAudit(r, "AI_PROVIDER_UPDATE", record.ID, "")
	httpx.OK(w, h.view(record))
}

// Delete DELETE /api/v1/platform/ai/providers/{id}
func (h *AIProviderHandler) Delete(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		httpx.Fail(w, httpx.BadRequest("供应方编号不能为空"))
		return
	}
	if h.registry != nil && h.registry.EnvManaged(id) {
		httpx.Fail(w, httpx.Forbidden("该供应方由环境变量托管，不能在平台删除"))
		return
	}
	if err := h.repo.Delete(r.Context(), id); err != nil {
		h.fail(w, err)
		return
	}
	h.invalidate()
	h.recordAudit(r, "AI_PROVIDER_DELETE", id, "")
	httpx.OK(w, map[string]any{"deleted": true})
}

// Test POST /api/v1/platform/ai/providers/test
func (h *AIProviderHandler) Test(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID       string `json:"id"`
		BaseURL  string `json:"base_url"`
		Model    string `json:"model"`
		APIKey   string `json:"api_key"`
		Provider string `json:"provider"`
	}
	if err := httpx.DecodeJSON(w, r, &in); err != nil {
		httpx.Fail(w, err)
		return
	}
	baseURL, model, key := strings.TrimSpace(in.BaseURL), strings.TrimSpace(in.Model), in.APIKey
	id := strings.TrimSpace(in.ID)
	fromRegistry := false
	if id != "" {
		if h.registry != nil && h.registry.EnvManaged(id) {
			// 环境变量托管项不在数据库，直接从注册表取内存中的密钥。
			provider, ok := h.registry.Resolve(id)
			if !ok {
				httpx.Fail(w, httpx.NotFound("供应方不存在"))
				return
			}
			baseURL, model, key = provider.BaseURL, provider.Model, provider.APIKey
			fromRegistry = true
		} else {
			record, err := h.repo.Get(r.Context(), id)
			if err != nil {
				h.fail(w, err)
				return
			}
			baseURL, model = record.BaseURL, record.Model
			if strings.TrimSpace(key) == "" {
				key, err = h.repo.DecryptKey(record)
				if err != nil {
					httpx.Fail(w, httpx.Internal("读取供应方密钥失败", err))
					return
				}
			}
		}
	}
	if baseURL == "" || model == "" || key == "" {
		httpx.Fail(w, httpx.BadRequest("测试需要 base_url、model 与 api_key"))
		return
	}
	ok, latency, message := h.probe(r.Context(), baseURL, model, key)
	if id != "" {
		if ok && !fromRegistry {
			_ = h.repo.TouchTest(r.Context(), id, ok, latency)
		}
		action := "AI_PROVIDER_TEST"
		if !ok {
			h.recordAudit(r, action, id, message)
		} else {
			h.recordAudit(r, action, id, "")
		}
	}
	httpx.OK(w, map[string]any{"ok": ok, "latency_ms": latency, "message": message})
}

func (h *AIProviderHandler) probe(ctx context.Context, baseURL, model, apiKey string) (bool, int, string) {
	body, _ := json.Marshal(map[string]any{
		"model": model,
		"messages": []map[string]string{
			{"role": "user", "content": "ping"},
		},
		"max_tokens": 16,
	})
	started := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(baseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return false, 0, "请求构造失败"
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	res, err := h.client.Do(req)
	latency := int(time.Since(started).Milliseconds())
	if err != nil {
		return false, latency, "连接失败"
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	if res.StatusCode != http.StatusOK {
		return false, latency, fmt.Sprintf("上游返回 HTTP %d", res.StatusCode)
	}
	return true, latency, "连接正常"
}

func actorID(r *http.Request) int64 {
	if c := claimsOf(r); c != nil {
		return c.Subject
	}
	return 0
}

func (h *AIProviderHandler) invalidate() {
	if h.registry != nil {
		h.registry.Invalidate()
	}
}

func (h *AIProviderHandler) fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, db.ErrAIProviderNotFound):
		httpx.Fail(w, httpx.NotFound("供应方不存在"))
	case errors.Is(err, db.ErrAIProviderVersion):
		httpx.Fail(w, httpx.Conflict("供应方已被修改，请刷新后重试"))
	case errors.Is(err, db.ErrAIProviderLimit):
		httpx.Fail(w, httpx.Conflict("供应方数量已达上限（8 个）"))
	case errors.Is(err, db.ErrAIProviderValidation):
		httpx.Fail(w, httpx.BadRequest(err.Error()))
	default:
		if h.log != nil {
			h.log.Warn("供应方操作失败", "error", err)
		}
		httpx.Fail(w, httpx.Internal("供应方操作失败", err))
	}
}

// recordAudit 记录平台供应方变更；不写密钥或请求正文。
func (h *AIProviderHandler) recordAudit(r *http.Request, action, resource, errorMessage string) {
	if h.audit == nil {
		return
	}
	ctx := db.WithPlatformAudit(r.Context())
	claims := claimsOf(r)
	var userID *int64
	if claims != nil && claims.Subject > 0 {
		userID = &claims.Subject
	}
	status := int16(200)
	if errorMessage != "" {
		status = 400
	}
	audit := &db.AuditLog{
		EventID: newAuditID(), CreatedAt: time.Now().UTC(),
		UserID: userID, TraceID: r.Header.Get("X-Request-ID"),
		Action: action, ResourceType: "AI_PROVIDER", ResourceName: resource,
		IPAddress: clientIP(r), UserAgent: r.UserAgent(),
		Status: status, ErrorMessage: errorMessage, Context: auditctx.Read(ctx),
	}
	_ = h.audit.Create(ctx, audit)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func newAuditID() string {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "00000000-0000-4000-8000-000000000000"
	}
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(raw)
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:]
}
