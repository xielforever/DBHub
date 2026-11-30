package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/user/dbhub/internal/copilot"
)

// 数据库 Copilot 会话与消息仓储实现；共享类型与接口见 internal/copilot。

type (
	// AIConversation 会话摘要（共享类型别名）。
	AIConversation = copilot.Conversation
	// AIMessage 单条消息（共享类型别名）。
	AIMessage = copilot.Message
)

var (
	ErrAIConversationNotFound = copilot.ErrConversationNotFound
	ErrAIConversationVersion  = copilot.ErrConversationVersion
	ErrAIMessageNotFound      = copilot.ErrMessageNotFound
)

// AIConversationRepository 会话仓储。
type AIConversationRepository struct{ pool *ScopedPool }

// NewAIConversationRepository 构造仓储。
func NewAIConversationRepository(pool *pgxpool.Pool) *AIConversationRepository {
	return &AIConversationRepository{pool: scopedPool(pool)}
}

const aiConversationColumns = `c.id,c.title,c.archived_at IS NOT NULL,c.last_message_at,c.version,c.created_at,c.updated_at,
	(SELECT count(*) FROM sys_ai_messages m WHERE m.conversation_id=c.id AND m.workspace_id=c.workspace_id)`

func scanAIConversation(row pgx.Row) (AIConversation, error) {
	var c AIConversation
	err := row.Scan(&c.ID, &c.Title, &c.Archived, &c.LastMessageAt, &c.Version, &c.CreatedAt, &c.UpdatedAt, &c.MessageCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return AIConversation{}, ErrAIConversationNotFound
	}
	return c, err
}

// List 返回未删除的会话；archived 为 nil 表示全部，true/false 表示按归档筛选。
func (r *AIConversationRepository) List(ctx context.Context, archived *bool, keyword string, limit, offset int) ([]AIConversation, int, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	patterns := []string{"c.workspace_id=$1", "c.user_id=$2", "c.deleted_at IS NULL"}
	args := []any{WorkspaceID(ctx), ActorID(ctx)}
	if archived != nil {
		if *archived {
			patterns = append(patterns, "c.archived_at IS NOT NULL")
		} else {
			patterns = append(patterns, "c.archived_at IS NULL")
		}
	}
	if q := strings.TrimSpace(keyword); q != "" {
		args = append(args, "%"+q+"%")
		patterns = append(patterns, fmt.Sprintf("c.title ILIKE $%d", len(args)))
	}
	where := strings.Join(patterns, " AND ")

	var total int
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM sys_ai_conversations c WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("统计会话失败: %w", err)
	}
	args = append(args, limit, offset)
	rows, err := r.pool.Query(ctx, `SELECT `+aiConversationColumns+` FROM sys_ai_conversations c
		WHERE `+where+` ORDER BY c.last_message_at DESC,c.id DESC LIMIT $`+fmt.Sprint(len(args)-1)+` OFFSET $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, 0, fmt.Errorf("查询会话失败: %w", err)
	}
	defer rows.Close()
	out := []AIConversation{}
	for rows.Next() {
		c, err := scanAIConversation(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, c)
	}
	return out, total, rows.Err()
}

// Create 新建空会话；标题在首条用户消息后自动生成，因此初始允许占位标题。
func (r *AIConversationRepository) Create(ctx context.Context, title string) (AIConversation, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		title = "新对话"
	}
	row := r.pool.QueryRow(ctx, `INSERT INTO sys_ai_conversations (workspace_id,user_id,title)
		VALUES ($1,$2,$3) RETURNING id`, WorkspaceID(ctx), ActorID(ctx), title)
	var id string
	if err := row.Scan(&id); err != nil {
		return AIConversation{}, fmt.Errorf("新建会话失败: %w", err)
	}
	return r.Get(ctx, id)
}

// Get 读取会话；越权或已删除返回 NotFound。
func (r *AIConversationRepository) Get(ctx context.Context, id string) (AIConversation, error) {
	row := r.pool.QueryRow(ctx, `SELECT `+aiConversationColumns+` FROM sys_ai_conversations c
		WHERE c.workspace_id=$1 AND c.user_id=$2 AND c.id=$3 AND c.deleted_at IS NULL`,
		WorkspaceID(ctx), ActorID(ctx), id)
	return scanAIConversation(row)
}

// Update 按版本更新标题或归档状态；版本不一致返回 ErrAIConversationVersion。
func (r *AIConversationRepository) Update(ctx context.Context, id string, version int64, title *string, archived *bool) (AIConversation, error) {
	sets := []string{"version=version+1", "updated_at=now()"}
	args := []any{WorkspaceID(ctx), ActorID(ctx), id, version}
	if title != nil {
		cleaned := strings.TrimSpace(*title)
		if cleaned == "" || len(cleaned) > 200 {
			return AIConversation{}, fmt.Errorf("标题必须是 1–200 字符")
		}
		args = append(args, cleaned)
		sets = append(sets, fmt.Sprintf("title=$%d", len(args)))
	}
	if archived != nil {
		if *archived {
			sets = append(sets, "archived_at=now()")
		} else {
			sets = append(sets, "archived_at=NULL")
		}
	}
	row := r.pool.QueryRow(ctx, `UPDATE sys_ai_conversations SET `+strings.Join(sets, ",")+`
		WHERE workspace_id=$1 AND user_id=$2 AND id=$3 AND version=$4 AND deleted_at IS NULL
		RETURNING id`, args...)
	var updated string
	if err := row.Scan(&updated); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AIConversation{}, ErrAIConversationVersion
		}
		return AIConversation{}, fmt.Errorf("更新会话失败: %w", err)
	}
	return r.Get(ctx, id)
}

// SoftDelete 软删除会话。
func (r *AIConversationRepository) SoftDelete(ctx context.Context, id string) error {
	tag, err := r.pool.Exec(ctx, `UPDATE sys_ai_conversations SET deleted_at=now(),updated_at=now()
		WHERE workspace_id=$1 AND user_id=$2 AND id=$3 AND deleted_at IS NULL`,
		WorkspaceID(ctx), ActorID(ctx), id)
	if err != nil {
		return fmt.Errorf("删除会话失败: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrAIConversationNotFound
	}
	return nil
}

// AutoTitle 在会话仍为占位标题时写入自动标题。
func (r *AIConversationRepository) AutoTitle(ctx context.Context, id, title string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return nil
	}
	if runes := []rune(title); len(runes) > 24 {
		title = string(runes[:24])
	}
	_, err := r.pool.Exec(ctx, `UPDATE sys_ai_conversations SET title=$4,updated_at=now()
		WHERE workspace_id=$1 AND user_id=$2 AND id=$3 AND title='新对话' AND deleted_at IS NULL`,
		WorkspaceID(ctx), ActorID(ctx), id, title)
	return err
}

const aiMessageColumns = `id,conversation_id,seq,role,content,status,parent_message_id,model,prompt_tokens,completion_tokens,created_at`

func scanAIMessage(row pgx.Row) (AIMessage, error) {
	var m AIMessage
	err := row.Scan(&m.ID, &m.ConversationID, &m.Seq, &m.Role, &m.Content, &m.Status,
		&m.ParentMessageID, &m.Model, &m.PromptTokens, &m.CompletionTokens, &m.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return AIMessage{}, ErrAIMessageNotFound
	}
	return m, err
}

// Messages 按 seq 升序返回会话消息；beforeSeq>0 时返回其之前的一页。
func (r *AIConversationRepository) Messages(ctx context.Context, conversationID string, beforeSeq, limit int) ([]AIMessage, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	where := "workspace_id=$1 AND user_id=$2 AND conversation_id=$3"
	args := []any{WorkspaceID(ctx), ActorID(ctx), conversationID}
	if beforeSeq > 0 {
		args = append(args, beforeSeq)
		where += fmt.Sprintf(" AND seq<$%d", len(args))
	}
	args = append(args, limit)
	rows, err := r.pool.Query(ctx, `SELECT `+aiMessageColumns+` FROM sys_ai_messages
		WHERE `+where+` ORDER BY seq DESC LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, fmt.Errorf("查询消息失败: %w", err)
	}
	defer rows.Close()
	out := []AIMessage{}
	for rows.Next() {
		m, err := scanAIMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	// 反转为时间正序，保持聊天渲染顺序。
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}

// AppendMessage 追加消息并推进会话时间戳，seq 在会话行锁内分配。
func (r *AIConversationRepository) AppendMessage(ctx context.Context, conversationID, role string, content json.RawMessage, status string, parentID *string, model *string, promptTokens, completionTokens *int) (AIMessage, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return AIMessage{}, fmt.Errorf("开启事务失败: %w", err)
	}
	defer tx.Rollback(ctx)

	var exists int
	if err := tx.QueryRow(ctx, `SELECT 1 FROM sys_ai_conversations
		WHERE workspace_id=$1 AND user_id=$2 AND id=$3 AND deleted_at IS NULL FOR UPDATE`,
		WorkspaceID(ctx), ActorID(ctx), conversationID).Scan(&exists); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AIMessage{}, ErrAIConversationNotFound
		}
		return AIMessage{}, fmt.Errorf("锁定会话失败: %w", err)
	}
	var seq int
	if err := tx.QueryRow(ctx, `SELECT COALESCE(max(seq),0)+1 FROM sys_ai_messages
		WHERE workspace_id=$1 AND user_id=$2 AND conversation_id=$3`,
		WorkspaceID(ctx), ActorID(ctx), conversationID).Scan(&seq); err != nil {
		return AIMessage{}, fmt.Errorf("分配消息序号失败: %w", err)
	}
	var messageID string
	if err := tx.QueryRow(ctx, `INSERT INTO sys_ai_messages
		(conversation_id,workspace_id,user_id,seq,role,content,status,parent_message_id,model,prompt_tokens,completion_tokens)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING id`,
		conversationID, WorkspaceID(ctx), ActorID(ctx), seq, role, string(content), status, parentID, model, promptTokens, completionTokens).Scan(&messageID); err != nil {
		return AIMessage{}, fmt.Errorf("写入消息失败: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE sys_ai_conversations
		SET last_message_at=now(),updated_at=now(),version=version+1
		WHERE workspace_id=$1 AND user_id=$2 AND id=$3`,
		WorkspaceID(ctx), ActorID(ctx), conversationID); err != nil {
		return AIMessage{}, fmt.Errorf("更新会话时间失败: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return AIMessage{}, fmt.Errorf("提交消息失败: %w", err)
	}
	row := r.pool.QueryRow(ctx, `SELECT `+aiMessageColumns+` FROM sys_ai_messages WHERE id=$1`, messageID)
	return scanAIMessage(row)
}

// UpdateMessage 更新消息状态与内容（流式结束、停止、失败）。
func (r *AIConversationRepository) UpdateMessage(ctx context.Context, messageID string, content json.RawMessage, status string, promptTokens, completionTokens *int) (AIMessage, error) {
	var updated string
	err := r.pool.QueryRow(ctx, `UPDATE sys_ai_messages
		SET content=COALESCE($4,content),status=$5,
		    prompt_tokens=COALESCE($6,prompt_tokens),completion_tokens=COALESCE($7,completion_tokens)
		WHERE workspace_id=$1 AND user_id=$2 AND id=$3
		RETURNING id`, WorkspaceID(ctx), ActorID(ctx), messageID, string(content), status, promptTokens, completionTokens).Scan(&updated)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AIMessage{}, ErrAIMessageNotFound
		}
		return AIMessage{}, fmt.Errorf("更新消息失败: %w", err)
	}
	row := r.pool.QueryRow(ctx, `SELECT `+aiMessageColumns+` FROM sys_ai_messages WHERE id=$1`, messageID)
	return scanAIMessage(row)
}

// Message 读取单条消息。
func (r *AIConversationRepository) Message(ctx context.Context, messageID string) (AIMessage, error) {
	row := r.pool.QueryRow(ctx, `SELECT `+aiMessageColumns+` FROM sys_ai_messages
		WHERE workspace_id=$1 AND user_id=$2 AND id=$3`, WorkspaceID(ctx), ActorID(ctx), messageID)
	return scanAIMessage(row)
}

// History 供多轮上下文使用：返回会话最近 limit 条已完成消息（时间正序）。
func (r *AIConversationRepository) History(ctx context.Context, conversationID string, limit int) ([]AIMessage, error) {
	if limit <= 0 || limit > 40 {
		limit = 12
	}
	rows, err := r.pool.Query(ctx, `SELECT `+aiMessageColumns+` FROM sys_ai_messages
		WHERE workspace_id=$1 AND user_id=$2 AND conversation_id=$3 AND status IN ('complete','cancelled','rejected')
		ORDER BY seq DESC LIMIT $4`, WorkspaceID(ctx), ActorID(ctx), conversationID, limit)
	if err != nil {
		return nil, fmt.Errorf("读取历史失败: %w", err)
	}
	defer rows.Close()
	out := []AIMessage{}
	for rows.Next() {
		m, err := scanAIMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}

// UserMessageBefore 返回 seq 之前最近的一条用户消息，用于兼容旧数据的重新生成。
func (r *AIConversationRepository) UserMessageBefore(ctx context.Context, conversationID string, seq int) (AIMessage, error) {
	row := r.pool.QueryRow(ctx, `SELECT `+aiMessageColumns+` FROM sys_ai_messages
		WHERE workspace_id=$1 AND user_id=$2 AND conversation_id=$3 AND role='user' AND seq<$4
		ORDER BY seq DESC LIMIT 1`, WorkspaceID(ctx), ActorID(ctx), conversationID, seq)
	return scanAIMessage(row)
}
