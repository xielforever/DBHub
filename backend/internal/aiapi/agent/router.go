package agent

import (
	"context"
	"strings"
)

// Route 执行三级意图路由：
//
//	L1 显式意图（来自报错条、选区悬浮条、EXPLAIN 按钮或 /指令）
//	L2 确定性规则（错误、执行计划、空问题但有 SQL）
//	L3 轻量模型路由；不可用或失败时降级为 chat，不阻塞主请求。
func Route(ctx context.Context, explicit string, signals Signals, classifier Classifier, history []string) Plan {
	if plan, ok := explicitPlan(explicit, signals); ok {
		return plan
	}
	if plan, ok := rulePlan(signals); ok {
		return plan
	}
	if classifier != nil {
		question := strings.TrimSpace(signals.Question)
		available := availableSources(signals)
		if plan, err := classifier.Classify(ctx, question, available, history); err == nil && plan.Intent != "" {
			plan.Explicit = false
			if len(plan.Sources) == 0 {
				plan.Sources = sourcesForIntent(plan.Intent, signals)
			}
			return plan
		}
	}
	return Plan{Intent: IntentChat, Sources: nil, Reason: "默认通用问答"}
}

// explicitPlan 处理显式意图，0ms 且不调用模型。
func explicitPlan(explicit string, signals Signals) (Plan, bool) {
	switch strings.ToLower(strings.TrimSpace(explicit)) {
	case "fix", "fix_sql":
		return Plan{Intent: IntentFixSQL, Sources: sourcesForIntent(IntentFixSQL, signals), Explicit: true, Reason: "显式纠正错误"}, true
	case "explain", "explain_sql":
		return Plan{Intent: IntentExplainSQL, Sources: sourcesForIntent(IntentExplainSQL, signals), Explicit: true, Reason: "显式解释 SQL"}, true
	case "optimize", "optimize_sql":
		return Plan{Intent: IntentOptimize, Sources: sourcesForIntent(IntentOptimize, signals), Explicit: true, Reason: "显式优化查询"}, true
	case "generate", "create", "create_sql":
		return Plan{Intent: IntentCreateSQL, Sources: sourcesForIntent(IntentCreateSQL, signals), Explicit: true, Reason: "显式生成 SQL"}, true
	}
	return Plan{}, false
}

// rulePlan 处理确定性信号，避免为明显请求调用路由模型。
func rulePlan(signals Signals) (Plan, bool) {
	if strings.TrimSpace(signals.ErrorMessage) != "" {
		return Plan{Intent: IntentFixSQL, Sources: sourcesForIntent(IntentFixSQL, signals), Reason: "存在执行错误"}, true
	}
	if strings.TrimSpace(signals.ExplainPlan) != "" {
		return Plan{Intent: IntentOptimize, Sources: sourcesForIntent(IntentOptimize, signals), Reason: "附带执行计划"}, true
	}
	if signals.ResultKnown && mentionsResult(signals.Question) {
		return Plan{Intent: IntentReadResult, Sources: sourcesForIntent(IntentReadResult, signals), Reason: "询问最近结果"}, true
	}
	// 编辑器已有 SQL 且问题明显指向这段 SQL 时，直接解释/优化，避免路由模型误判为通用问答。
	if strings.TrimSpace(signals.EditorSQL) != "" {
		question := strings.ToLower(strings.TrimSpace(signals.Question))
		if mentionsOptimize(question) {
			return Plan{Intent: IntentOptimize, Sources: sourcesForIntent(IntentOptimize, signals), Reason: "询问查询性能"}, true
		}
		if mentionsSQL(question) {
			return Plan{Intent: IntentExplainSQL, Sources: sourcesForIntent(IntentExplainSQL, signals), Reason: "询问编辑器中的 SQL"}, true
		}
	}
	if strings.TrimSpace(signals.Question) == "" && strings.TrimSpace(signals.EditorSQL) != "" {
		return Plan{Intent: IntentExplainSQL, Sources: sourcesForIntent(IntentExplainSQL, signals), Reason: "未提问但编辑器有 SQL"}, true
	}
	return Plan{}, false
}

func mentionsResult(question string) bool {
	for _, keyword := range []string{"结果", "返回", "数据为什么", "为什么是空", "result", "row"} {
		if strings.Contains(strings.ToLower(question), strings.ToLower(keyword)) {
			return true
		}
	}
	return false
}

func mentionsOptimize(question string) bool {
	for _, keyword := range []string{"优化", "慢", "性能", "瓶颈", "执行计划"} {
		if strings.Contains(question, keyword) {
			return true
		}
	}
	return false
}

func mentionsSQL(question string) bool {
	for _, keyword := range []string{"解释", "这段", "这条", "这个查询", "sql", "扫描", "字段", "列", "索引", "语法"} {
		if strings.Contains(question, keyword) {
			return true
		}
	}
	return false
}

// availableSources 给 L3 路由模型看的源清单摘要（只给可用性，不含正文）。
func availableSources(signals Signals) []string {
	out := []string{}
	if strings.TrimSpace(signals.EditorSQL) != "" {
		out = append(out, SourceEditorFull)
	}
	if strings.TrimSpace(signals.Selection) != "" {
		out = append(out, SourceEditorSelection)
	}
	if strings.TrimSpace(signals.ErrorMessage) != "" {
		out = append(out, SourceError)
	}
	if strings.TrimSpace(signals.ExplainPlan) != "" {
		out = append(out, SourceExplainPlan)
	}
	if signals.ResultKnown {
		out = append(out, SourceResultSummary)
	}
	if signals.HasObjects {
		out = append(out, SourceSchema)
	}
	return out
}

// sourcesForIntent 按意图与可用性确定需要读取的源。
func sourcesForIntent(intent Intent, signals Signals) []string {
	switch intent {
	case IntentFixSQL:
		return mergeUnique(required(SourceEditorFull, signals.EditorSQL), optional(SourceError, signals.ErrorMessage))
	case IntentExplainSQL:
		if strings.TrimSpace(signals.Selection) != "" {
			return []string{SourceEditorSelection}
		}
		return required(SourceEditorFull, signals.EditorSQL)
	case IntentOptimize:
		return mergeUnique(
			required(SourceEditorFull, signals.EditorSQL),
			optional(SourceError, signals.ErrorMessage),
			optional(SourceExplainPlan, signals.ExplainPlan),
		)
	case IntentCreateSQL:
		return []string{SourceSchema}
	case IntentReadResult:
		return []string{SourceResultSummary, SourceResultSample}
	case IntentReadSchema:
		return []string{SourceSchema}
	case IntentClarify:
		return nil
	default:
		return nil
	}
}

func required(source, value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return []string{source}
}

func optional(source, value string) []string {
	return required(source, value)
}
