// Package agent 实现数据库 Copilot 的有界编排逻辑：意图路由、上下文重附与预算、
// 只读元数据工具调用。包内不依赖 HTTP 或 aiapi 类型，便于单元测试。
package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// Intent 是路由输出的意图。
type Intent string

const (
	IntentChat       Intent = "chat"
	IntentCreateSQL  Intent = "create_sql"
	IntentExplainSQL Intent = "explain_sql"
	IntentFixSQL     Intent = "fix_sql"
	IntentOptimize   Intent = "optimize_sql"
	IntentReadResult Intent = "read_result"
	IntentReadSchema Intent = "read_schema"
	IntentClarify    Intent = "clarify"
)

// 上下文源标识。
const (
	SourceEditorFull      = "editor.full"
	SourceEditorSelection = "editor.selection"
	SourceError           = "error"
	SourceResultSummary   = "result.summary"
	SourceResultSample    = "result.sample"
	SourceSchema          = "schema.objects"
	SourceExplainPlan     = "explain_plan"
)

// Plan 是一次路由结果。
type Plan struct {
	Intent       Intent   `json:"intent"`
	Sources      []string `json:"sources"`
	Reason       string   `json:"reason"`
	Explicit     bool     `json:"explicit"`
	NeedsClarify bool     `json:"needs_clarify"`
	Missing      []string `json:"missing,omitempty"`
}

// Signals 是路由器可用的确定性信号。
type Signals struct {
	Question     string
	EditorSQL    string
	Selection    string
	ErrorMessage string
	ExplainPlan  string
	ResultKnown  bool
	HasObjects   bool
}

// Snapshot 是客户端提交的工作台快照（只读）。
type Snapshot struct {
	Dialect       string
	Database      string
	EditorSQL     string
	Selection     string
	ErrorMessage  string
	ResultSummary string
	ResultSample  string
	ExplainPlan   string
	SchemaText    string
	Objects       []string
}

// Resolved 是最终送入模型的本轮上下文。
type Resolved struct {
	Sources      []string `json:"sources"`
	SQL          string   `json:"sql,omitempty"`
	Question     string   `json:"question,omitempty"`
	Error        string   `json:"error,omitempty"`
	Result       string   `json:"result,omitempty"`
	ResultSample string   `json:"result_sample,omitempty"`
	ExplainPlan  string   `json:"explain_plan,omitempty"`
	Schema       string   `json:"schema,omitempty"`
	Reasons      []string `json:"reasons,omitempty"`
	Truncated    bool     `json:"truncated"`
	Bytes        int      `json:"bytes"`
}

// Classifier 是 L3 轻量路由的抽象；实现在 aiapi 内复用模型调用。
type Classifier interface {
	Classify(ctx context.Context, question string, available []string, history []string) (Plan, error)
}

// Hash 计算文本指纹，用于判断编辑器内容是否变化。
func Hash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// normalizeText 统一换行并去掉首尾空白。
func normalizeText(value string) string {
	return strings.TrimSpace(strings.ReplaceAll(value, "\r\n", "\n"))
}

// sourceLimit 限制单源字符数，避免单段过大挤占预算。
func sourceLimit(source string) int {
	switch source {
	case SourceEditorFull:
		return 12000
	case SourceEditorSelection:
		return 6000
	case SourceError:
		return 2000
	case SourceResultSummary, SourceResultSample:
		return 2000
	case SourceExplainPlan:
		return 4000
	case SourceSchema:
		return 8000
	default:
		return 4000
	}
}

// mergeUnique 合并来源并去重，保持顺序。
func mergeUnique(groups ...[]string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, group := range groups {
		for _, item := range group {
			if item == "" || seen[item] {
				continue
			}
			seen[item] = true
			out = append(out, item)
		}
	}
	return out
}
