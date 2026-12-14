package aiapi

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/user/dbhub/internal/aiapi/agent"
)

// stepEvent 是 SSE 的编排进度事件。
type stepEvent struct {
	Stage string `json:"stage"`
	Label string `json:"label"`
}

// intentClassifier 复用主模型做 L3 意图路由，超时 5 秒、失败降级。
type intentClassifier struct {
	handler    *Handler
	providerID string
}

func (c *intentClassifier) Classify(ctx context.Context, question string, available []string, history []string) (agent.Plan, error) {
	payload, err := json.Marshal(map[string]any{
		"question":  question,
		"available": available,
		"history":   history,
	})
	if err != nil {
		return agent.Plan{}, err
	}
	const systemPrompt = `你是 SQL 助手的意图路由器。根据用户问题与可用上下文源，输出单个 JSON 对象：
{"intent":"chat|create_sql|explain_sql|fix_sql|optimize_sql|read_result|read_schema|clarify","sources":["editor.full|editor.selection|error|result.summary|result.sample|schema.objects|explain_plan"],"reason":"一句话理由"}

规则：
1. 只输出 JSON，不要 Markdown 或解释。
2. 只能选择 available 中列出的源；不需要上下文时 sources 为空数组。
3. create_sql/optimize_sql 通常需要 schema.objects；结果相关问题选 result 源。
4. 问题模糊、缺少主语时选 clarify。`
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	completion, err := c.handler.Stream(ctx, c.providerID, systemPrompt, string(payload), nil)
	if err != nil {
		return agent.Plan{}, err
	}
	var out struct {
		Intent  string   `json:"intent"`
		Sources []string `json:"sources"`
		Reason  string   `json:"reason"`
	}
	if err := json.Unmarshal([]byte(completion.Content), &out); err != nil {
		return agent.Plan{}, err
	}
	sources := filterSources(out.Sources, available)
	return agent.Plan{
		Intent:  agent.Intent(strings.TrimSpace(out.Intent)),
		Sources: sources,
		Reason:  strings.TrimSpace(out.Reason),
	}, nil
}

func filterSources(sources []string, available []string) []string {
	allowed := make(map[string]bool, len(available))
	for _, item := range available {
		allowed[item] = true
	}
	out := []string{}
	seen := map[string]bool{}
	for _, item := range sources {
		if !allowed[item] || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

// routeIntent 执行三级路由；mode 为空时由路由决定任务类型。
func (h *Handler) routeIntent(ctx context.Context, in chatInput, providerID string) agent.Plan {
	signals := agent.Signals{
		Question:     strings.TrimSpace(in.Prompt),
		EditorSQL:    strings.TrimSpace(in.SQL),
		Selection:    strings.TrimSpace(in.Selection),
		ErrorMessage: strings.TrimSpace(in.ErrorMessage),
		ExplainPlan:  strings.TrimSpace(in.ExplainPlan),
		ResultKnown:  strings.TrimSpace(in.ResultSummary) != "",
		HasObjects:   len(in.Objects) > 0,
	}
	classifier := &intentClassifier{handler: h, providerID: providerID}
	return agent.Route(ctx, in.ExplicitIntent, signals, classifier, nil)
}

// modeForIntent 把意图映射到任务模式；clarify 暂按 chat 处理并在回答中澄清。
func modeForIntent(intent agent.Intent) (string, bool) {
	switch intent {
	case agent.IntentCreateSQL:
		return ModeGenerate, true
	case agent.IntentExplainSQL:
		return ModeExplain, true
	case agent.IntentFixSQL:
		return ModeFix, true
	case agent.IntentOptimize:
		return ModeOptimize, true
	case agent.IntentChat, agent.IntentReadResult, agent.IntentReadSchema, agent.IntentClarify:
		return ModeChat, true
	default:
		return "", false
	}
}

// applyResolved 把路由选中的上下文写回请求字段。
func applyResolved(in *chatInput, resolved agent.Resolved) {
	if strings.TrimSpace(resolved.SQL) != "" {
		in.SQL = resolved.SQL
		if containsSource(resolved.Sources, agent.SourceEditorSelection) {
			in.SQLSource = SQLSourceSelection
		} else {
			in.SQLSource = SQLSourceFull
		}
	}
	if resolved.Error != "" {
		in.ErrorMessage = resolved.Error
	}
	if resolved.Result != "" {
		in.ResultSummary = resolved.Result
	}
	if resolved.ResultSample != "" {
		in.ResultSample = resolved.ResultSample
	}
	if resolved.ExplainPlan != "" {
		in.ExplainPlan = resolved.ExplainPlan
	}
}

func containsSource(sources []string, want string) bool {
	for _, item := range sources {
		if item == want {
			return true
		}
	}
	return false
}

// intentLabel 返回意图的中文标签，供 SSE step 展示。
func intentLabel(intent agent.Intent) string {
	switch intent {
	case agent.IntentCreateSQL:
		return "编写 SQL"
	case agent.IntentExplainSQL:
		return "解释 SQL"
	case agent.IntentFixSQL:
		return "纠正错误"
	case agent.IntentOptimize:
		return "优化查询"
	case agent.IntentReadResult:
		return "解读结果"
	case agent.IntentReadSchema:
		return "查看结构"
	case agent.IntentClarify:
		return "需要澄清"
	default:
		return "通用问答"
	}
}

// sourcesLabel 返回读取回执，供 SSE step 展示。
func sourcesLabel(sources []string) string {
	if len(sources) == 0 {
		return "未读取上下文"
	}
	return "已读取：" + strings.Join(sources, "、")
}

// failedCheckCodes 提取失败校验项的代码与说明，供修复提示使用。
func failedCheckCodes(validation Validation) []string {
	out := []string{}
	for _, check := range validation.Checks {
		if check.Status == CheckFailed {
			label := check.Code
			if check.Detail != "" {
				label += ": " + check.Detail
			}
			out = append(out, label)
		}
	}
	return out
}
