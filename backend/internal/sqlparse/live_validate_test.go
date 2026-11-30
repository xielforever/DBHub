package sqlparse

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/user/dbhub/internal/aiapi"
	"github.com/user/dbhub/internal/config"
)

const livePrompt = `你是 SQL 助手。用户消息是 JSON 数据。只输出 JSON：
{"summary":string,"sql":string,"assumptions":string[],"uncertainties":string[],"references":[{"database":string,"schema":string,"table":string}],"warnings":string[]}
规则：单条只读 SELECT；只引用 objects 中的对象与字段；表完整限定 schema.table；references 与 SQL 实际对象一致。`

type liveOutput struct {
	Summary       string   `json:"summary"`
	SQL           string   `json:"sql"`
	Assumptions   []string `json:"assumptions"`
	Uncertainties []string `json:"uncertainties"`
	References    []struct {
		Database string `json:"database"`
		Schema   string `json:"schema"`
		Table    string `json:"table"`
	} `json:"references"`
	Warnings []string `json:"warnings"`
}

// TestLiveModelPassesCopilotValidator 用真实模型产出 SQL，再交给 Copilot 校验器，
// 验证“真实输出可通过确定性只读/对象校验”。默认跳过，需 COPILOT_LIVE=1。
func TestLiveModelPassesCopilotValidator(t *testing.T) {
	if os.Getenv("COPILOT_LIVE") != "1" {
		t.Skip("设置 COPILOT_LIVE=1 并配置 DBHUB_AI_PROVIDERS 后运行")
	}
	providers, err := config.LoadAIProviders()
	if err != nil || len(providers) == 0 {
		t.Fatalf("no provider: %v", err)
	}
	p := providers[0]
	handler := aiapi.New([]aiapi.Provider{{ID: p.ID, Label: p.Label, BaseURL: p.BaseURL, Model: p.Model, APIKey: p.APIKey}})

	objects := []aiapi.ObjectSchema{{
		Database: "orders", Schema: "public", Table: "orders",
		Columns: []aiapi.Column{
			{Name: "id", Type: "bigint"}, {Name: "customer_id", Type: "bigint"},
			{Name: "amount", Type: "numeric"}, {Name: "created_at", Type: "timestamptz"},
		},
	}}
	input := aiapi.ModelInput{
		Mode: aiapi.ModeGenerate, Dialect: "postgres", Database: "orders",
		Prompt: "按客户汇总订单金额并降序", Objects: objects,
	}
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatalf("marshal input: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	completion, err := handler.Complete(ctx, p.ID, livePrompt, string(raw))
	if err != nil {
		t.Fatalf("live call failed: %v", err)
	}
	trimmed := bytes.TrimSpace([]byte(completion.Content))
	var out liveOutput
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		t.Fatalf("model output not strict JSON: %v", err)
	}
	if out.SQL == "" {
		t.Fatal("model returned empty SQL")
	}

	validator := CopilotValidator{}
	checks := validator.Validate("postgres", "orders", out.SQL, objects)
	for _, c := range checks {
		t.Logf("check code=%s status=%s detail=%s", c.Code, c.Status, c.Detail)
		if c.Status == aiapi.CheckFailed {
			t.Fatalf("real model SQL failed validation: %s %s", c.Code, c.Detail)
		}
	}
	t.Logf("sql_len=%d references=%d warnings=%d", len(out.SQL), len(out.References), len(out.Warnings))
}
