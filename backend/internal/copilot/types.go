// Package copilot 定义数据库 Copilot 会话与消息的共享类型和仓储接口。
//
// 该包不依赖 db、aiapi 或 sqlparse，用于打破「db → sqlparse → aiapi → db」的导入环：
// 仓储实现放在 db，HTTP 处理器放在 aiapi，双方只依赖这里的类型与接口。
package copilot

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrConversationNotFound = errors.New("会话不存在")
	ErrConversationVersion  = errors.New("会话已被修改，请刷新后重试")
	ErrMessageNotFound      = errors.New("消息不存在")
)

// Conversation 会话摘要。
type Conversation struct {
	ID            string     `json:"id"`
	Title         string     `json:"title"`
	Archived      bool       `json:"archived"`
	LastMessageAt time.Time  `json:"last_message_at"`
	Version       int64      `json:"version"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	MessageCount  int        `json:"message_count"`
	ArchivedAt    *time.Time `json:"-"`
}

// Message 单条消息；Content 保存用户附件快照或助手结构化结果。
type Message struct {
	ID               string          `json:"id"`
	ConversationID   string          `json:"conversation_id"`
	Seq              int             `json:"seq"`
	Role             string          `json:"role"`
	Content          json.RawMessage `json:"content"`
	Status           string          `json:"status"`
	ParentMessageID  *string         `json:"parent_message_id,omitempty"`
	Model            *string         `json:"model,omitempty"`
	PromptTokens     *int            `json:"prompt_tokens,omitempty"`
	CompletionTokens *int            `json:"completion_tokens,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
}

// Repository 会话仓储。实现必须按「空间 + 主体」隔离，并支持软删除与乐观版本。
type Repository interface {
	List(ctx context.Context, archived *bool, keyword string, limit, offset int) ([]Conversation, int, error)
	Create(ctx context.Context, title string) (Conversation, error)
	Get(ctx context.Context, id string) (Conversation, error)
	Update(ctx context.Context, id string, version int64, title *string, archived *bool) (Conversation, error)
	SoftDelete(ctx context.Context, id string) error
	AutoTitle(ctx context.Context, id, title string) error

	Messages(ctx context.Context, conversationID string, beforeSeq, limit int) ([]Message, error)
	Message(ctx context.Context, messageID string) (Message, error)
	AppendMessage(ctx context.Context, conversationID, role string, content json.RawMessage, status string, parentID *string, model *string, promptTokens, completionTokens *int) (Message, error)
	UpdateMessage(ctx context.Context, messageID string, content json.RawMessage, status string, promptTokens, completionTokens *int) (Message, error)
	History(ctx context.Context, conversationID string, limit int) ([]Message, error)
	UserMessageBefore(ctx context.Context, conversationID string, seq int) (Message, error)
}
