package agent

import (
	"strings"
)

// DefaultBudgetBytes 是单轮上下文预算（与设计文档的 24KB 对齐）。
const DefaultBudgetBytes = 24 * 1024

// ResolveInput 描述一次上下文装配所需的输入。
type ResolveInput struct {
	Plan           Plan
	Snapshot       Snapshot
	LastEditorHash string
	LastTarget     string
	BudgetBytes    int
}

// Resolve 按意图选择上下文源、计算重附原因并执行预算裁剪。
func Resolve(in ResolveInput) Resolved {
	budget := in.BudgetBytes
	if budget <= 0 {
		budget = DefaultBudgetBytes
	}
	plan := in.Plan
	snap := in.Snapshot
	reasons := []string{}

	currentHash := Hash(snap.EditorSQL)
	if in.LastEditorHash != "" && currentHash != in.LastEditorHash {
		reasons = append(reasons, "editor_changed")
	}
	currentTarget := snap.Dialect + "/" + snap.Database
	if in.LastTarget != "" && currentTarget != in.LastTarget {
		reasons = append(reasons, "target_switched")
	}
	if (plan.Intent == IntentCreateSQL || plan.Intent == IntentOptimize) && len(snap.Objects) == 0 {
		reasons = append(reasons, "missing_entities")
	}

	type candidate struct {
		source   string
		content  string
		priority int
	}
	contentOf := map[string]string{
		SourceEditorFull:      snap.EditorSQL,
		SourceEditorSelection: snap.Selection,
		SourceError:           snap.ErrorMessage,
		SourceExplainPlan:     snap.ExplainPlan,
		SourceResultSummary:   snap.ResultSummary,
		SourceResultSample:    snap.ResultSample,
		SourceSchema:          snap.SchemaText,
	}
	priorityOf := map[string]int{
		SourceEditorFull: 6, SourceEditorSelection: 6, SourceSchema: 5,
		SourceError: 4, SourceExplainPlan: 3, SourceResultSummary: 2, SourceResultSample: 1,
	}

	selected := map[string]string{}
	order := []string{}
	for _, source := range plan.Sources {
		content := strings.TrimSpace(contentOf[source])
		if content == "" {
			continue
		}
		if limit := sourceLimit(source); limit > 0 && len(content) > limit {
			content = content[:limit] + "\n…（已截断）"
		}
		selected[source] = content
		order = append(order, source)
	}

	total := 0
	for _, content := range selected {
		total += len(content)
	}
	truncated := false
	for total > budget && len(order) > 0 {
		// 移除优先级最低的源；同优先级移除靠后的。
		drop := 0
		for i := 1; i < len(order); i++ {
			if priorityOf[order[i]] <= priorityOf[order[drop]] {
				drop = i
			}
		}
		total -= len(selected[order[drop]])
		delete(selected, order[drop])
		order = append(order[:drop], order[drop+1:]...)
		truncated = true
	}

	resolved := Resolved{Sources: append([]string(nil), order...), Reasons: reasons, Truncated: truncated}
	resolved.SQL = snap.EditorSQL
	if _, ok := selected[SourceEditorSelection]; ok {
		resolved.SQL = snap.Selection
	}
	resolved.Error = selected[SourceError]
	resolved.Result = selected[SourceResultSummary]
	resolved.ResultSample = selected[SourceResultSample]
	resolved.ExplainPlan = selected[SourceExplainPlan]
	resolved.Schema = selected[SourceSchema]
	for _, content := range selected {
		resolved.Bytes += len(content)
	}
	return resolved
}
