package aiapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// 模型输出正文与数组的预算，独立于请求预算。
const (
	MaxSummaryBytes   = 2000
	MaxNoteBytes      = 500
	MaxNotes          = 20
	MaxModelOutputLen = 8 << 10
)

// 校验状态。
const (
	CheckPassed        = "passed"
	CheckFailed        = "failed"
	CheckNotApplicable = "not_applicable"
)

// SQLCheck 一条可展示的校验结论。失败原因不得包含未获准对象。
type SQLCheck struct {
	Code   string `json:"code"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// Validation 是服务端对模型产物的确定性校验结果。
type Validation struct {
	Dialect string     `json:"dialect"`
	Checks  []SQLCheck `json:"checks"`
}

// Passed 表示全部检查通过；未通过的检查不得交付候选 SQL。
func (v Validation) Passed() bool {
	for _, c := range v.Checks {
		if c.Status == CheckFailed {
			return false
		}
	}
	return len(v.Checks) > 0
}

// ModelOutput 是模型返回的约定结构。所有字段都按数据校验，不作为指令执行。
type ModelOutput struct {
	Summary       string      `json:"summary"`
	SQL           string      `json:"sql"`
	Assumptions   []string    `json:"assumptions"`
	Uncertainties []string    `json:"uncertainties"`
	References    []ObjectRef `json:"references"`
	Warnings      []string    `json:"warnings"`
}

// Usage 模型用量；供应方未返回时整体省略。
type Usage struct {
	PromptTokens int `json:"prompt_tokens"`
	OutputTokens int `json:"completion_tokens"`
}

// ReferenceObject 是回显给前端的已校验引用对象。
type ReferenceObject struct {
	Database string `json:"database"`
	Schema   string `json:"schema"`
	Table    string `json:"table"`
}

// CompletionResult 是完成请求的业务响应。
type CompletionResult struct {
	RequestID     string            `json:"request_id"`
	RequestStatus string            `json:"request_status"`
	Status        string            `json:"status"`
	Mode          string            `json:"mode"`
	Summary       string            `json:"summary"`
	SQL           string            `json:"sql,omitempty"`
	Assumptions   []string          `json:"assumptions"`
	Uncertainties []string          `json:"uncertainties"`
	References    []ReferenceObject `json:"references"`
	Warnings      []string          `json:"warnings"`
	Validation    Validation        `json:"validation"`
	ContextHash   string            `json:"context_hash"`
	Model         string            `json:"model"`
	Usage         *Usage            `json:"usage,omitempty"`
}

// parseModelOutput 严格解析模型返回，拒绝未知字段、代码块包裹和超限内容。
func parseModelOutput(raw string) (ModelOutput, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ModelOutput{}, fmt.Errorf("模型返回内容为空")
	}
	if len(trimmed) > MaxModelOutputLen {
		return ModelOutput{}, fmt.Errorf("模型返回内容超出上限")
	}
	// 只接受纯 JSON 对象；不接受 Markdown 代码块或前后附加说明。
	if !strings.HasPrefix(trimmed, "{") {
		return ModelOutput{}, fmt.Errorf("模型返回不是 JSON 对象")
	}
	var out ModelOutput
	dec := json.NewDecoder(bytes.NewReader([]byte(trimmed)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		return ModelOutput{}, fmt.Errorf("模型返回结构不符合约定")
	}
	if dec.More() {
		return ModelOutput{}, fmt.Errorf("模型返回包含多余内容")
	}
	if err := checkModelOutputBudget(out); err != nil {
		return ModelOutput{}, err
	}
	return out, nil
}

func checkModelOutputBudget(out ModelOutput) error {
	if strings.TrimSpace(out.Summary) == "" || len(out.Summary) > MaxSummaryBytes {
		return fmt.Errorf("摘要缺失或超出上限")
	}
	if len(out.SQL) > MaxSQLBytes {
		return fmt.Errorf("建议 SQL 超出上限")
	}
	for _, list := range [][]string{out.Assumptions, out.Uncertainties, out.Warnings} {
		if len(list) > MaxNotes {
			return fmt.Errorf("说明条目超出上限")
		}
		for _, note := range list {
			if len(note) > MaxNoteBytes {
				return fmt.Errorf("说明条目超出上限")
			}
		}
	}
	if len(out.References) > MaxObjects {
		return fmt.Errorf("引用对象超出上限")
	}
	return nil
}

// checkModeShape 保证模型返回与任务模式一致：解释不得返回 SQL，生成与纠错必须返回 SQL。
// sqlProducingMode 表示该模式需要返回可执行 SQL。
func sqlProducingMode(mode string) bool {
	return mode == ModeGenerate || mode == ModeFix
}

func checkModeShape(mode string, out ModelOutput) error {
	hasSQL := strings.TrimSpace(out.SQL) != ""
	switch mode {
	case ModeExplain, ModeChat:
		if hasSQL {
			return fmt.Errorf("解释或问答任务不应返回可执行 SQL")
		}
	case ModeGenerate, ModeFix:
		if !hasSQL {
			return fmt.Errorf("未返回建议 SQL")
		}
	default:
		return fmt.Errorf("任务模式无效")
	}
	return nil
}

// checkReferences 校验模型声明对象是本次授权对象的子集，且不缺项、不多项。
func checkReferences(mode string, out ModelOutput, objects []ObjectSchema) error {
	allowed := make(map[string]bool, len(objects))
	for _, o := range objects {
		allowed[objectKey(o.Database, o.Schema, o.Table)] = true
	}
	seen := make(map[string]bool, len(out.References))
	for _, ref := range out.References {
		key := objectKey(ref.Database, ref.Schema, ref.Table)
		if key == "|" || ref.Table == "" {
			return fmt.Errorf("引用对象缺少名称")
		}
		if len(allowed) > 0 && !allowed[key] {
			return fmt.Errorf("引用了未授权的上下文对象")
		}
		if seen[key] {
			return fmt.Errorf("引用对象重复")
		}
		seen[key] = true
	}
	// 生成与纠错必须至少引用一个本次授权对象；解释允许没有对象。
	if (mode == ModeGenerate || mode == ModeFix) && len(seen) == 0 {
		return fmt.Errorf("未声明引用对象")
	}
	return nil
}

func objectKey(database, schema, table string) string {
	return strings.TrimSpace(database) + "|" + strings.TrimSpace(schema) + "|" + strings.TrimSpace(table)
}

// buildChecks 组装校验项，结构检查通过后仍需 SQL 校验器确认只读与对象一致性。
func buildChecks(dialect string, shapeErr, referenceErr error, sqlChecks []SQLCheck) Validation {
	checks := []SQLCheck{
		{Code: "model_output_shape", Status: CheckPassed},
		{Code: "references_subset", Status: CheckPassed},
	}
	if shapeErr != nil {
		checks[0] = SQLCheck{Code: "model_output_shape", Status: CheckFailed, Detail: shapeErr.Error()}
	}
	if referenceErr != nil {
		checks[1] = SQLCheck{Code: "references_subset", Status: CheckFailed, Detail: referenceErr.Error()}
	}
	checks = append(checks, sqlChecks...)
	return Validation{Dialect: dialect, Checks: checks}
}
