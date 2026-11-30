package aiapi

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/user/dbhub/internal/config"
)

// TestLiveProviderSmoke 对真实模型供应方做一次受控冒烟：验证 HTTPS 连通、
// JSON 模式兼容、返回结构可解析。默认跳过，仅在显式 COPILOT_LIVE=1 时执行。
//
// 该测试只发送固定合成结构，不读取任何目标数据库；日志只输出模型标识、
// 耗时、结构与校验结论，不输出密钥或完整模型正文。
func TestLiveProviderSmoke(t *testing.T) {
	if os.Getenv("COPILOT_LIVE") != "1" {
		t.Skip("设置 COPILOT_LIVE=1 并配置 DBHUB_AI_PROVIDERS 后运行真实模型冒烟")
	}
	providers, err := config.LoadAIProviders()
	if err != nil || len(providers) == 0 {
		t.Fatalf("no usable provider: %v", err)
	}
	p := providers[0]
	h := New([]Provider{{ID: p.ID, Label: p.Label, BaseURL: p.BaseURL, Model: p.Model, APIKey: p.APIKey}})

	objects := []ObjectSchema{{
		Database: "orders", Schema: "public", Table: "orders",
		Columns: []Column{
			{Name: "id", Type: "bigint"},
			{Name: "customer_id", Type: "bigint"},
			{Name: "amount", Type: "numeric"},
			{Name: "created_at", Type: "timestamptz"},
		},
	}}
	input := ModelInput{
		Mode: ModeGenerate, Dialect: "postgres", Database: "orders",
		Prompt: "按客户汇总订单金额，降序排列", Objects: objects,
	}
	raw, _, err := canonical(input)
	if err != nil {
		t.Fatalf("canonical failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	started := time.Now()
	completion, err := h.Complete(ctx, p.ID, systemPrompt, string(raw))
	if err != nil {
		t.Fatalf("live call failed: %v", err)
	}
	elapsed := time.Since(started)

	out, err := parseModelOutput(completion.Content)
	if err != nil {
		t.Fatalf("live output unparsable: %v", err)
	}
	if err := checkModeShape(ModeGenerate, out); err != nil {
		t.Fatalf("live output shape invalid: %v", err)
	}
	if err := checkReferences(ModeGenerate, out, objects); err != nil {
		t.Fatalf("live output references invalid: %v", err)
	}
	t.Logf("provider=%s model=%s latency=%s prompt_tokens=%d output_tokens=%d summary_len=%d sql_len=%d",
		p.ID, p.Model, elapsed.Round(time.Millisecond), completion.PromptTokens, completion.OutputTokens,
		len(out.Summary), len(out.SQL))
	t.Logf("summary_head=%q", strings.TrimSpace(firstRunes(out.Summary, 60)))
}

func firstRunes(value string, limit int) string {
	runes := []rune(strings.TrimSpace(value))
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit]) + "…"
}
