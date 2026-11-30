package aiapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// SQLValidator 由 sqlparse 的 Copilot 校验实现提供：它必须用真实方言 AST
// 判定单条只读语句、物理表与字段范围、函数安全性。返回的检查项中任一 failed
// 都不得交付候选 SQL。
type SQLValidator interface {
	Validate(dialect, database, sql string, objects []ObjectSchema) []SQLCheck
}

// 完成请求状态。
const (
	RequestRunning   = "running"
	RequestSucceeded = "succeeded"
	RequestFailed    = "failed"
	RequestUnknown   = "unknown"
)

// RequestTTL 成功或失败结果的短期保留时间。
const RequestTTL = 15 * time.Minute

// RunningLease 单次模型调用的运行租约；超过即视为未知，不自动重放。
const RunningLease = 90 * time.Second

// RequestRecord 是一次完成请求的短期状态，不含模型提示或业务结果行。
type RequestRecord struct {
	SubjectID    int64           `json:"subject_id"`
	WorkspaceID  int64           `json:"workspace_id"`
	ConnectionID int64           `json:"connection_id"`
	Database     string          `json:"database"`
	Mode         string          `json:"mode"`
	Provider     string          `json:"provider"`
	Model        string          `json:"model"`
	Dialect      string          `json:"dialect"`
	ContextHash  string          `json:"context_hash"`
	State        string          `json:"state"`
	Result       json.RawMessage `json:"result,omitempty"`
	Error        string          `json:"error,omitempty"`
	StartedAt    time.Time       `json:"started_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

// RequestStore 保存完成请求的防重与短期结果。
type RequestStore interface {
	// Begin 仅在键不存在时写入初始记录；返回最终记录及是否由本次创建。
	Begin(ctx context.Context, key string, rec RequestRecord) (RequestRecord, bool, error)
	// Finish 覆盖为终态记录并设置保留期限。
	Finish(ctx context.Context, key string, rec RequestRecord, ttl time.Duration) error
	// Get 读取当前记录；不存在时返回 false。
	Get(ctx context.Context, key string) (RequestRecord, bool, error)
}

// redisRequestStore 用 Redis 保存完成请求状态。
type redisRequestStore struct {
	client *redis.Client
	prefix string
}

// NewRedisRequestStore 构造 Redis 完成请求存储；client 为空时返回 nil。
func NewRedisRequestStore(client *redis.Client) RequestStore {
	if client == nil {
		return nil
	}
	return &redisRequestStore{client: client, prefix: "dbhub:copilot:req:"}
}

func (s *redisRequestStore) Begin(ctx context.Context, key string, rec RequestRecord) (RequestRecord, bool, error) {
	payload, err := json.Marshal(rec)
	if err != nil {
		return RequestRecord{}, false, err
	}
	ok, err := s.client.SetNX(ctx, s.prefix+key, payload, RunningLease).Result()
	if err != nil {
		return RequestRecord{}, false, fmt.Errorf("登记 AI 请求失败: %w", err)
	}
	if ok {
		return rec, true, nil
	}
	existing, found, err := s.Get(ctx, key)
	if err != nil {
		return RequestRecord{}, false, err
	}
	if !found {
		// 租约刚过期且被清理，按未登记处理，调用方可安全重试一次。
		return RequestRecord{}, false, errors.New("请求状态已失效")
	}
	return existing, false, nil
}

func (s *redisRequestStore) Finish(ctx context.Context, key string, rec RequestRecord, ttl time.Duration) error {
	payload, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := s.client.Set(ctx, s.prefix+key, payload, ttl).Err(); err != nil {
		return fmt.Errorf("保存 AI 请求结果失败: %w", err)
	}
	return nil
}

func (s *redisRequestStore) Get(ctx context.Context, key string) (RequestRecord, bool, error) {
	raw, err := s.client.Get(ctx, s.prefix+key).Bytes()
	if errors.Is(err, redis.Nil) {
		return RequestRecord{}, false, nil
	}
	if err != nil {
		return RequestRecord{}, false, fmt.Errorf("读取 AI 请求状态失败: %w", err)
	}
	var rec RequestRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return RequestRecord{}, false, fmt.Errorf("解析 AI 请求状态失败: %w", err)
	}
	return rec, true, nil
}

// memoryRequestStore 仅供测试与本地装配。
type memoryRequestStore struct {
	data map[string]memoryRequest
}

type memoryRequest struct {
	rec RequestRecord
}

// NewMemoryRequestStore 构造进程内完成请求存储。
func NewMemoryRequestStore() RequestStore {
	return &memoryRequestStore{data: map[string]memoryRequest{}}
}

func (s *memoryRequestStore) Begin(_ context.Context, key string, rec RequestRecord) (RequestRecord, bool, error) {
	if existing, ok := s.data[key]; ok {
		return existing.rec, false, nil
	}
	s.data[key] = memoryRequest{rec: rec}
	return rec, true, nil
}

func (s *memoryRequestStore) Finish(_ context.Context, key string, rec RequestRecord, _ time.Duration) error {
	s.data[key] = memoryRequest{rec: rec}
	return nil
}

func (s *memoryRequestStore) Get(_ context.Context, key string) (RequestRecord, bool, error) {
	item, ok := s.data[key]
	if !ok {
		return RequestRecord{}, false, nil
	}
	return item.rec, true, nil
}
