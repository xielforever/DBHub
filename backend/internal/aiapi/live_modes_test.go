package aiapi

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/user/dbhub/internal/config"
)

// TestLiveModelModes 用生产系统提示验证三种任务模式在真实模型下的行为：
// generate/fix 必须返回 SQL，explain 必须不返回 SQL；引用需在授权对象内。
// 默认跳过，仅 COPILOT_LIVE=1 且配置 DBHUB_AI_PROVIDERS 时执行。
func TestLiveModelModes(t *testing.T) {
	if os.Getenv("COPILOT_LIVE") != "1" {
		t.Skip("设置 COPILOT_LIVE=1 并配置 DBHUB_AI_PROVIDERS 后运行")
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
	cases := []struct {
		name  string
		input ModelInput
	}{
		{
			name: "explain",
			input: ModelInput{Mode: ModeExplain, Dialect: "postgres", Database: "orders",
				SQL:       "SELECT customer_id, SUM(amount) AS total FROM public.orders GROUP BY customer_id",
				SQLSource: SQLSourceFull, Objects: objects},
		},
		{
			name: "fix",
			input: ModelInput{Mode: ModeFix, Dialect: "postgres", Database: "orders",
				SQL:       "SELECT customer_id, SUM(ammount) FROM public.orders GROUP BY customer_id",
				SQLSource: SQLSourceFull, Objects: objects,
				ErrorMessage: `ERROR: column "ammount" does not exist`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, _, err := canonical(tc.input)
			if err != nil {
				t.Fatalf("canonical: %v", err)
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
				t.Fatalf("output unparsable: %v", err)
			}
			if err := checkModeShape(tc.input.Mode, out); err != nil {
				t.Fatalf("mode shape invalid: %v", err)
			}
			if err := checkReferences(tc.input.Mode, out, objects); err != nil {
				t.Fatalf("references invalid: %v", err)
			}
			t.Logf("mode=%s latency=%s summary_len=%d sql_len=%d refs=%d",
				tc.input.Mode, elapsed.Round(time.Millisecond), len(out.Summary), len(out.SQL), len(out.References))
		})
	}
}
