package config

import (
	"strings"
	"testing"
)

func clearAIEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{"DBHUB_AI_PROVIDERS", "DBHUB_AI_BASE_URL", "DBHUB_AI_MODEL", "DBHUB_AI_API_KEY"} {
		t.Setenv(key, "")
	}
}

func TestLoadAIProvidersFromJSON(t *testing.T) {
	clearAIEnv(t)
	t.Setenv("DBHUB_AI_PROVIDERS", `[
		{"id":"deepseek","label":"DeepSeek","base_url":"https://api.deepseek.com/v1","model":"deepseek-chat","api_key":"k1"},
		{"id":"kimi","base_url":"https://api.moonshot.cn/v1","model":"moonshot-v1-32k","api_key":"k2"}
	]`)
	providers, err := LoadAIProviders()
	if err != nil {
		t.Fatalf("valid providers rejected: %v", err)
	}
	if len(providers) != 2 || providers[0].ID != "deepseek" || providers[0].Label != "DeepSeek" {
		t.Fatalf("unexpected providers: %+v", providers)
	}
	// 缺省 label 回落到 id，且不应包含凭据。
	if providers[1].Label != "kimi" || strings.Contains(providers[1].Label, "k2") {
		t.Fatalf("label default or secret leak: %+v", providers[1])
	}
}

func TestLoadAIProvidersLegacyFallback(t *testing.T) {
	clearAIEnv(t)
	if providers, err := LoadAIProviders(); err != nil || len(providers) != 0 {
		t.Fatalf("empty configuration must disable AI: %v %+v", err, providers)
	}
	t.Setenv("DBHUB_AI_API_KEY", "legacy-key")
	t.Setenv("DBHUB_AI_BASE_URL", "https://api.example.com/v1")
	t.Setenv("DBHUB_AI_MODEL", "legacy-model")
	providers, err := LoadAIProviders()
	if err != nil || len(providers) != 1 {
		t.Fatalf("legacy fallback failed: %v %+v", err, providers)
	}
	if providers[0].ID != "default" || providers[0].Model != "legacy-model" {
		t.Fatalf("legacy provider projection wrong: %+v", providers[0])
	}
}

func TestLoadAIProvidersRejectsInvalidConfiguration(t *testing.T) {
	cases := map[string]string{
		"not-json":  `deepseek`,
		"http":      `[{"id":"a","base_url":"http://api.example.com/v1","model":"m","api_key":"k"}]`,
		"no-key":    `[{"id":"a","base_url":"https://api.example.com/v1","model":"m"}]`,
		"no-model":  `[{"id":"a","base_url":"https://api.example.com/v1","api_key":"k"}]`,
		"userinfo":  `[{"id":"a","base_url":"https://u:p@api.example.com/v1","model":"m","api_key":"k"}]`,
		"query":     `[{"id":"a","base_url":"https://api.example.com/v1?x=1","model":"m","api_key":"k"}]`,
		"bad-id":    `[{"id":"A B","base_url":"https://api.example.com/v1","model":"m","api_key":"k"}]`,
		"duplicate": `[{"id":"a","base_url":"https://api.example.com/v1","model":"m","api_key":"k"},{"id":"a","base_url":"https://api.example.com/v1","model":"m","api_key":"k"}]`,
		"too-many":  `[` + strings.Repeat(`{"id":"a","base_url":"https://api.example.com/v1","model":"m","api_key":"k"},`, 8) + `{"id":"b","base_url":"https://api.example.com/v1","model":"m","api_key":"k"}]`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			clearAIEnv(t)
			t.Setenv("DBHUB_AI_PROVIDERS", raw)
			if providers, err := LoadAIProviders(); err == nil {
				t.Fatalf("invalid configuration accepted: %+v", providers)
			}
		})
	}
}
