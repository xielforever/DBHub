// Package aiapi 处理数据库 Copilot 的模型调用边界。
//
// 该包只负责：读取已启用的模型供应方、把用户的显式请求转发到 OpenAI 兼容
// HTTPS 接口、校验并清洗模型返回。它不打开目标数据库、不执行 SQL，也不保存
// 长期会话；目标库读取由 queryapi 的授权元数据适配器完成。
package aiapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/user/dbhub/internal/auth"
	"github.com/user/dbhub/internal/copilot"
	"github.com/user/dbhub/internal/httpx"
)

// ActionUse 是数据库 Copilot 的独立动作。它依赖 query.read 与
// catalog.metadata，但不会因为持有旧角色而被自动授予。
const ActionUse = "ai.use"

const (
	// MaxResponseBytes 限制模型响应体积，超过视为无效输出。
	MaxResponseBytes = 1 << 20
	// upstreamTimeout 是单次模型调用的总时限。
	upstreamTimeout = 60 * time.Second
	// maxTokens 限制模型输出长度，与设计契约一致。
	maxTokens = 2000
)

var providerIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// Provider 一个已启用的模型供应方。APIKey 不进入任何响应或日志。
type Provider struct {
	ID      string
	Label   string
	BaseURL string
	Model   string
	APIKey  string

	// 平台级能力配置；EnvManaged 表示来自环境变量、仅可读。
	TimeoutSeconds int
	MaxTokens      int
	SupportsJSON   bool
	SupportsStream bool
	SupportsTools  bool
	EnvManaged     bool
}

// Handler 持有当前进程的模型供应方、短期上下文、请求防重与授权元数据依赖。
type Handler struct {
	providers     []Provider
	byID          map[string]Provider
	registry      *Registry
	client        *http.Client
	store         ContextStore
	requests      RequestStore
	meta          MetadataSource
	validator     SQLValidator
	conversations copilot.Repository
	searcher      TableSearcher
	feedback      FeedbackStore

	mu     sync.Mutex
	active map[int64]bool

	streamsMu     sync.Mutex
	activeStreams map[string]context.CancelFunc
}

// Option 可选装配项，保持默认构造的兼容性。
type Option func(*Handler)

// WithContextStore 装配外发预览的短期上下文存储。
func WithContextStore(store ContextStore) Option {
	return func(h *Handler) { h.store = store }
}

// WithMetadata 装配授权元数据适配器；未装配时预览返回 503。
func WithMetadata(meta MetadataSource) Option {
	return func(h *Handler) { h.meta = meta }
}

// New 构造处理器。非法供应方被跳过，不会以残缺配置尝试外发。
func New(providers []Provider, opts ...Option) *Handler {
	h := &Handler{
		byID:          map[string]Provider{},
		active:        map[int64]bool{},
		activeStreams: map[string]context.CancelFunc{},
		client: &http.Client{
			Timeout: upstreamTimeout,
			// 模型接口不应重定向；跟随重定向会把凭据带到非预期主机。
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	for _, opt := range opts {
		opt(h)
	}
	for _, p := range providers {
		p = normalizeProvider(p)
		p.EnvManaged = true
		if err := validateProvider(p); err != nil {
			continue
		}
		h.providers = append(h.providers, p)
		h.byID[p.ID] = p
	}
	h.registry = NewRegistry(h.providers, nil)
	return h
}

// SetRegistry 装配动态供应方注册表；未装配时仅使用构造时的静态列表。
func (h *Handler) SetRegistry(registry *Registry) {
	if registry == nil {
		return
	}
	h.registry = registry
}

// normalizeProvider 为可选能力字段补默认值。
func normalizeProvider(p Provider) Provider {
	if p.TimeoutSeconds == 0 {
		p.TimeoutSeconds = 60
	}
	if p.MaxTokens == 0 {
		p.MaxTokens = 2000
	}
	return p
}

func validateProvider(p Provider) error {
	if p.TimeoutSeconds < 10 || p.TimeoutSeconds > 120 {
		return errors.New("invalid provider timeout")
	}
	if p.MaxTokens < 256 || p.MaxTokens > 8192 {
		return errors.New("invalid provider max tokens")
	}
	if !providerIDPattern.MatchString(p.ID) {
		return errors.New("invalid provider id")
	}
	if p.Model == "" || p.APIKey == "" {
		return errors.New("incomplete provider")
	}
	u, err := url.Parse(p.BaseURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("invalid provider endpoint")
	}
	return nil
}

// SetConversations 装配会话仓储；未装配时会话接口返回 503。
func (h *Handler) SetConversations(repo copilot.Repository) { h.conversations = repo }

// Configured 表示当前进程是否至少有一个可用供应方。
func (h *Handler) Configured() bool {
	if h.registry != nil {
		return len(h.registry.List()) > 0
	}
	return len(h.providers) > 0
}

// Options 返回可展示的供应方描述，不含凭据。
func (h *Handler) Options() []map[string]string {
	providers := h.providers
	if h.registry != nil {
		providers = h.registry.List()
	}
	out := make([]map[string]string, 0, len(providers))
	for _, p := range providers {
		out = append(out, map[string]string{"id": p.ID, "label": p.Label, "model": p.Model})
	}
	return out
}

// Provider 按编号读取供应方；不存在时返回 false。
func (h *Handler) Provider(id string) (Provider, bool) {
	if h.registry != nil {
		return h.registry.Resolve(id)
	}
	p, ok := h.byID[id]
	return p, ok
}

// authorize 统一执行 ai.use 检查。legacy 快照没有该动作，必须由空间管理员
// 通过权限矩阵显式授予，避免旧角色被动获得新增能力。
func (h *Handler) authorize(w http.ResponseWriter, r *http.Request) bool {
	c, _ := auth.ClaimsFromContext(r.Context())
	if c == nil || c.Subject <= 0 {
		httpx.Fail(w, httpx.Unauthorized("请先登录"))
		return false
	}
	if !auth.HasAction(c, ActionUse) {
		httpx.Fail(w, httpx.Forbidden("当前工作空间尚未授予 AI 辅助权限（ai.use）"))
		return false
	}
	return true
}

// Status GET /api/v1/ai/status
func (h *Handler) Status(w http.ResponseWriter, r *http.Request) {
	if !h.authorize(w, r) {
		return
	}
	httpx.OK(w, map[string]any{"configured": h.Configured(), "providers": h.Options(), "system_prompt": chatSystemPrompt, "prompt_version": chatPromptVersion})
}

// chatRequest 是 OpenAI 兼容请求体的最小投影。
type chatRequest struct {
	Model          string            `json:"model"`
	Messages       []chatMessage     `json:"messages"`
	Temperature    float64           `json:"temperature"`
	MaxTokens      int               `json:"max_tokens"`
	Stream         bool              `json:"stream"`
	ResponseFormat map[string]string `json:"response_format,omitempty"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

// Completion 是模型返回的已校验投影。
type Completion struct {
	Content      string
	PromptTokens int
	OutputTokens int
}

// ErrUpstream 表示模型服务连接失败或返回非 200。
var ErrUpstream = errors.New("模型服务不可用")

// ErrOutput 表示模型响应无效、超限或不是约定结构。
var ErrOutput = errors.New("模型响应无效")

// Complete 发送一次结构化输出请求。调用方必须已完成权限、上下文和外发预览
// 核对；本方法不接触目标数据库，也不保存结果。
func (h *Handler) Complete(ctx context.Context, providerID, systemPrompt, userMessage string) (Completion, error) {
	p, ok := h.byID[providerID]
	if !ok {
		return Completion{}, fmt.Errorf("%w: 未知供应方", ErrUpstream)
	}
	body, err := json.Marshal(chatRequest{
		Model:     p.Model,
		Messages:  []chatMessage{{Role: "system", Content: systemPrompt}, {Role: "user", Content: userMessage}},
		MaxTokens: maxTokens,
		Stream:    false,
		// 结构化输出：拒绝时上游返回 4xx 而不是自由文本。
		ResponseFormat: map[string]string{"type": "json_object"},
	})
	if err != nil {
		return Completion{}, fmt.Errorf("%w: 请求构造失败", ErrOutput)
	}
	endpoint := strings.TrimRight(p.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return Completion{}, fmt.Errorf("%w: 请求构造失败", ErrOutput)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.APIKey)

	res, err := h.client.Do(req)
	if err != nil {
		// 不回显上游错误正文或地址，避免泄露内部端点与凭据。
		return Completion{}, fmt.Errorf("%w: %s", ErrUpstream, upstreamReason(err))
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		return Completion{}, fmt.Errorf("%w: 上游返回 HTTP %d", ErrUpstream, res.StatusCode)
	}
	var out chatResponse
	decoder := json.NewDecoder(io.LimitReader(res.Body, MaxResponseBytes))
	if err := decoder.Decode(&out); err != nil {
		return Completion{}, fmt.Errorf("%w: 无法解析响应", ErrOutput)
	}
	if len(out.Choices) == 0 || strings.TrimSpace(out.Choices[0].Message.Content) == "" {
		return Completion{}, fmt.Errorf("%w: 返回内容为空", ErrOutput)
	}
	completion := Completion{Content: out.Choices[0].Message.Content}
	if out.Usage != nil {
		completion.PromptTokens = out.Usage.PromptTokens
		completion.OutputTokens = out.Usage.CompletionTokens
	}
	return completion, nil
}

// upstreamReason 把上游错误归类为可展示的固定文案，不含地址、正文或凭据。
func upstreamReason(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "模型请求超时"
	}
	if errors.Is(err, context.Canceled) {
		return "模型请求已取消"
	}
	var netErr interface{ Timeout() bool }
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "模型请求超时"
	}
	return "模型服务连接失败"
}
