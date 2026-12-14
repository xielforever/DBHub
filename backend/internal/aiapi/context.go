package aiapi

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/user/dbhub/internal/httpx"
)

// 预算与期限常量，与执行契约第 9 节保持一致。
const (
	// PreviewBodyLimit 单次预览请求体上限。
	PreviewBodyLimit = 24 << 10
	// MaxPromptBytes generate 任务描述上限。
	MaxPromptBytes = 2000
	// MaxSQLBytes explain／fix／optimize 的 SQL 上限。
	MaxSQLBytes = 16000
	// MaxErrorBytes fix 的错误摘要上限。
	MaxErrorBytes = 4000
	// MaxObjects 单次任务可选对象上限。
	MaxObjects = 8
	// MaxColumns 单次任务字段总数上限。
	MaxColumns = 200
	// MaxModelInputBytes 发送给模型的用户消息上限。
	MaxModelInputBytes = 24000
	// PreviewTTL 外发预览上下文的存活时间。
	PreviewTTL = 5 * time.Minute
)

// 任务模式。
const (
	ModeGenerate = "generate"
	ModeExplain  = "explain"
	ModeFix      = "fix"
	ModeOptimize = "optimize"
	ModeChat     = "chat"
)

// SQL 来源范围。
const (
	SQLSourceSelection = "selection"
	SQLSourceFull      = "full"
)

// ObjectRef 一次任务中用户选定的表或视图。
type ObjectRef struct {
	Database string `json:"database"`
	Schema   string `json:"schema"`
	Table    string `json:"table"`
}

// Column 是发给模型的字段结构，只含名称、类型与可空性。
type Column struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Nullable bool   `json:"nullable"`
}

// IndexSchema 是发给模型的表索引定义，只含索引名、列序与唯一/主键标记。
type IndexSchema struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
	Unique  bool     `json:"unique,omitempty"`
	Primary bool     `json:"primary,omitempty"`
}

// ObjectSchema 是经服务端重新读取并授权的对象结构。
type ObjectSchema struct {
	Database string        `json:"database"`
	Schema   string        `json:"schema"`
	Table    string        `json:"table"`
	Columns  []Column      `json:"columns"`
	Indexes  []IndexSchema `json:"indexes,omitempty"`
}

// TargetSchema 是一次授权读取的结果，包含实际方言。
type TargetSchema struct {
	Dialect string
	Objects []ObjectSchema
}

// MetadataSource 由 queryapi 实现：以当前请求主体与目标重新读取对象结构。
// 实现方必须复用现有连接归属、来源修订与元数据能力检查，不得接受客户端自报
// 方言、角色或权限。
type MetadataSource interface {
	SchemaObjects(r *http.Request, connectionID int64, database string, refs []ObjectRef) (TargetSchema, error)
}

// PreviewRequest 是 POST /ai/sql/previews 的请求体。
type PreviewRequest struct {
	Mode         string      `json:"mode"`
	Provider     string      `json:"provider"`
	ConnectionID int64       `json:"connection_id"`
	Database     string      `json:"database"`
	Objects      []ObjectRef `json:"objects"`
	Prompt       string      `json:"prompt"`
	SQL          string      `json:"sql"`
	SQLSource    string      `json:"sql_source"`
	ErrorMessage string      `json:"error_message"`
}

// ModelInput 是发送给模型的实际用户消息。字段顺序固定，序列化结果即上下文指纹
// 的输入；不要在中间插入会随版本变化的字段而不升级 PromptVersion。
type ModelInput struct {
	Mode          string         `json:"mode"`
	Dialect       string         `json:"dialect"`
	Database      string         `json:"database"`
	Prompt        string         `json:"prompt,omitempty"`
	SQL           string         `json:"sql,omitempty"`
	SQLSource     string         `json:"sql_source,omitempty"`
	ErrorMessage  string         `json:"error_message,omitempty"`
	ResultSummary string         `json:"result_summary,omitempty"`
	ExplainPlan   string         `json:"explain_plan,omitempty"`
	Repair        *RepairInfo    `json:"repair,omitempty"`
	Objects       []ObjectSchema `json:"objects"`
}

// RepairInfo 是首次校验失败后回喂给模型的确定性修正信息。
type RepairInfo struct {
	Reason string   `json:"reason"`
	Checks []string `json:"checks,omitempty"`
}

// PreviewResponse 是外发预览的成功响应；ModelInput 与实际外发内容逐字节一致。
type PreviewResponse struct {
	ContextID   string        `json:"context_id"`
	ContextHash string        `json:"context_hash"`
	ExpiresAt   time.Time     `json:"expires_at"`
	Mode        string        `json:"mode"`
	Dialect     string        `json:"dialect"`
	Provider    string        `json:"provider"`
	Target      PreviewTarget `json:"target"`
	ModelInput  ModelInput    `json:"model_input"`
	Warnings    []string      `json:"warnings"`
}

// PreviewTarget 只含定位所需的非敏感字段。
type PreviewTarget struct {
	ConnectionID int64  `json:"connection_id"`
	Database     string `json:"database"`
}

// String 返回脱敏描述，避免误把凭据写进日志。
func (p PreviewRequest) String() string {
	return fmt.Sprintf("mode=%s provider=%s connection=%d objects=%d", p.Mode, p.Provider, p.ConnectionID, len(p.Objects))
}

// normalize 校验模式约束并返回规范化请求与提示。它不读取目标数据库。
func (in *PreviewRequest) normalize() ([]string, error) {
	warnings := []string{}
	in.Mode = strings.TrimSpace(in.Mode)
	switch in.Mode {
	case ModeGenerate:
		if len(in.Objects) == 0 {
			return nil, httpx.BadRequest("生成 SQL 时必须至少选择一个上下文对象")
		}
		if strings.TrimSpace(in.SQL) != "" || strings.TrimSpace(in.ErrorMessage) != "" {
			return nil, httpx.BadRequest("生成任务不能携带 SQL 或错误摘要")
		}
	case ModeChat:
		if strings.TrimSpace(in.Prompt) == "" {
			return nil, httpx.BadRequest("请描述你的问题")
		}
	case ModeExplain, ModeFix, ModeOptimize:
		if strings.TrimSpace(in.SQL) == "" {
			return nil, httpx.BadRequest("解释、纠错或优化诊断必须提供 SQL")
		}
		// 解释/纠错/优化的 prompt 表示用户针对这段 SQL 提出的问题，可选。
		if runes := []rune(strings.TrimSpace(in.Prompt)); len(runes) > 2000 {
			return nil, httpx.BadRequest("问题描述过长，请精简到 2000 字以内")
		}
		switch in.SQLSource {
		case "":
			in.SQLSource = SQLSourceFull
		case SQLSourceFull, SQLSourceSelection:
		default:
			return nil, httpx.BadRequest("sql_source 只能是 selection 或 full")
		}
		if in.Mode == ModeFix {
			if strings.TrimSpace(in.ErrorMessage) == "" {
				return nil, httpx.BadRequest("纠错任务必须提供同次执行的错误摘要")
			}
		} else if strings.TrimSpace(in.ErrorMessage) != "" {
			return nil, httpx.BadRequest("解释或优化诊断任务不能携带错误摘要")
		}
		if len(in.Objects) == 0 {
			if in.Mode == ModeOptimize {
				warnings = append(warnings, "未提供对象结构与索引定义，模型只能依据 SQL 与执行计划分析，索引建议可能不准确。")
			} else {
				warnings = append(warnings, "未提供对象结构，模型只能依据 SQL 文本分析，字段与类型可能不准确。")
			}
		}
	default:
		return nil, httpx.BadRequest("mode 只能是 generate、explain、fix、optimize 或 chat")
	}
	if len(in.Objects) > MaxObjects {
		return nil, httpx.BadRequest(fmt.Sprintf("上下文对象最多 %d 个", MaxObjects))
	}
	if n := utf8.RuneCountInString(strings.TrimSpace(in.Prompt)); in.Mode == ModeGenerate && (n == 0 || len(in.Prompt) > MaxPromptBytes) {
		return nil, httpx.BadRequest(fmt.Sprintf("任务描述必须是 1–%d 字节", MaxPromptBytes))
	}
	if len(in.SQL) > MaxSQLBytes {
		return nil, httpx.BadRequest(fmt.Sprintf("SQL 不能超过 %d 字节", MaxSQLBytes))
	}
	if len(in.ErrorMessage) > MaxErrorBytes {
		return nil, httpx.BadRequest(fmt.Sprintf("错误摘要不能超过 %d 字节", MaxErrorBytes))
	}
	if in.ConnectionID <= 0 || strings.TrimSpace(in.Database) == "" {
		return nil, httpx.BadRequest("必须提供有效的连接和数据库")
	}
	if strings.TrimSpace(in.Provider) == "" {
		return nil, httpx.BadRequest("必须选择模型供应方")
	}
	if len(warnings) == 0 {
		warnings = []string{}
	}
	return warnings, nil
}

// canonical 序列化模型输入并计算上下文指纹。
func canonical(input ModelInput) ([]byte, string, error) {
	for i := range input.Objects {
		if input.Objects[i].Columns == nil {
			input.Objects[i].Columns = []Column{}
		}
	}
	if input.Objects == nil {
		input.Objects = []ObjectSchema{}
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, "", fmt.Errorf("模型输入无法序列化: %w", err)
	}
	if len(raw) > MaxModelInputBytes {
		return nil, "", httpx.BadRequest(fmt.Sprintf("上下文超过 %d 字节，请减少对象或内容", MaxModelInputBytes))
	}
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:]), nil
}

// newContextID 生成至少 128 位的随机上下文编号。
func newContextID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// countColumns 统计字段总数，用于整体预算检查。
func countColumns(objects []ObjectSchema) int {
	total := 0
	for _, o := range objects {
		total += len(o.Columns)
	}
	return total
}
