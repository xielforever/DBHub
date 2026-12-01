package config

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
)

// AIProvider 描述一个可用于数据库 Copilot 的 OpenAI 兼容模型供应方。
// APIKey 只存在于进程内存，不进入响应、日志或状态接口。
type AIProvider struct {
	ID      string
	Label   string
	BaseURL string
	Model   string
	APIKey  string

	// 以下为平台级能力配置；环境变量未提供时使用默认值。
	TimeoutSeconds int
	MaxTokens      int
	SupportsJSON   bool
	SupportsStream bool
	SupportsTools  bool
}

const maxAIProviders = 8

var aiProviderID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

type aiProviderJSON struct {
	ID             string `json:"id"`
	Label          string `json:"label"`
	BaseURL        string `json:"base_url"`
	Model          string `json:"model"`
	APIKey         string `json:"api_key"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	MaxTokens      int    `json:"max_tokens"`
	SupportsJSON   *bool  `json:"supports_json"`
	SupportsStream *bool  `json:"supports_stream"`
	SupportsTools  *bool  `json:"supports_tools"`
}

const (
	defaultAITimeoutSeconds = 60
	defaultAIMaxTokens      = 2000
)

// LoadAIProviders 读取 DBHUB_AI_PROVIDERS（JSON 数组）。未配置时回退到旧的
// 单供应方三项变量，保持既有部署兼容；两项都为空表示未启用 AI 辅助。
// 配置存在但不合法时返回错误，不静默降级为“未配置”，避免把错误配置伪装成可用。
func LoadAIProviders() ([]AIProvider, error) {
	raw := strings.TrimSpace(os.Getenv("DBHUB_AI_PROVIDERS"))
	if raw == "" {
		return legacyAIProviders(), nil
	}
	var items []aiProviderJSON
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return nil, fmt.Errorf("DBHUB_AI_PROVIDERS 必须是 JSON 数组: %w", err)
	}
	if len(items) > maxAIProviders {
		return nil, fmt.Errorf("DBHUB_AI_PROVIDERS 最多允许 %d 个供应方", maxAIProviders)
	}
	seen := map[string]bool{}
	out := make([]AIProvider, 0, len(items))
	for _, item := range items {
		provider := AIProvider{
			ID:             strings.TrimSpace(item.ID),
			Label:          strings.TrimSpace(item.Label),
			BaseURL:        strings.TrimSpace(item.BaseURL),
			Model:          strings.TrimSpace(item.Model),
			APIKey:         strings.TrimSpace(item.APIKey),
			TimeoutSeconds: item.TimeoutSeconds,
			MaxTokens:      item.MaxTokens,
			SupportsJSON:   true,
			SupportsStream: true,
			SupportsTools:  false,
		}
		if item.SupportsJSON != nil {
			provider.SupportsJSON = *item.SupportsJSON
		}
		if item.SupportsStream != nil {
			provider.SupportsStream = *item.SupportsStream
		}
		if item.SupportsTools != nil {
			provider.SupportsTools = *item.SupportsTools
		}
		applyAIDefaults(&provider)
		if err := validateAIProvider(provider); err != nil {
			return nil, fmt.Errorf("DBHUB_AI_PROVIDERS 中的 %q 无效: %w", provider.ID, err)
		}
		if seen[provider.ID] {
			return nil, fmt.Errorf("DBHUB_AI_PROVIDERS 供应方编号重复: %s", provider.ID)
		}
		seen[provider.ID] = true
		if provider.Label == "" {
			provider.Label = provider.ID
		}
		out = append(out, provider)
	}
	return out, nil
}

func legacyAIProviders() []AIProvider {
	key := strings.TrimSpace(os.Getenv("DBHUB_AI_API_KEY"))
	if key == "" {
		return nil
	}
	provider := AIProvider{
		ID:             "default",
		Label:          "默认模型",
		BaseURL:        getenv("DBHUB_AI_BASE_URL", "https://api.openai.com/v1"),
		Model:          getenv("DBHUB_AI_MODEL", "gpt-4.1-mini"),
		APIKey:         key,
		SupportsJSON:   true,
		SupportsStream: true,
	}
	applyAIDefaults(&provider)
	if validateAIProvider(provider) != nil {
		return nil
	}
	return []AIProvider{provider}
}

func applyAIDefaults(p *AIProvider) {
	if p.TimeoutSeconds == 0 {
		p.TimeoutSeconds = defaultAITimeoutSeconds
	}
	if p.MaxTokens == 0 {
		p.MaxTokens = defaultAIMaxTokens
	}
}

func validateAIProvider(p AIProvider) error {
	if p.TimeoutSeconds < 10 || p.TimeoutSeconds > 120 {
		return fmt.Errorf("timeout_seconds 必须在 10–120 之间")
	}
	if p.MaxTokens < 256 || p.MaxTokens > 8192 {
		return fmt.Errorf("max_tokens 必须在 256–8192 之间")
	}
	if !aiProviderID.MatchString(p.ID) {
		return fmt.Errorf("编号只能是 1–32 位小写字母、数字或连字符")
	}
	if len(p.Label) > 64 {
		return fmt.Errorf("显示名称不能超过 64 字节")
	}
	if p.Model == "" || len(p.Model) > 128 {
		return fmt.Errorf("模型名称必须是 1–128 字节")
	}
	if p.APIKey == "" {
		return fmt.Errorf("缺少 api_key")
	}
	u, err := url.Parse(p.BaseURL)
	if err != nil {
		return fmt.Errorf("base_url 无法解析")
	}
	if u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("base_url 必须是 HTTPS 地址")
	}
	// 凭据不能出现在 URL 中，也不接受查询串或片段，避免把密钥写进日志或缓存键。
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("base_url 不能包含账号、查询串或片段")
	}
	return nil
}
