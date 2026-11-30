package aiapi

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// ContextStore 保存有期限的外发预览上下文。实现必须支持“取一次即失效”，
// 不能允许同一上下文被不同请求编号反复消费。
type ContextStore interface {
	// Save 写入上下文；键已存在时返回错误，不覆盖。
	Save(ctx context.Context, key string, payload []byte, ttl time.Duration) error
	// Take 原子读取并删除上下文；不存在时返回 (nil, nil)。
	Take(ctx context.Context, key string) ([]byte, error)
}

// ErrContextExists 表示随机上下文编号冲突，需要重新生成。
var ErrContextExists = errors.New("上下文编号已存在")

// redisContextStore 使用 Redis 保存短期上下文。
// 键名只含随机编号，不含用户输入、SQL、连接名或对象名。
type redisContextStore struct {
	client *redis.Client
	prefix string
}

// NewRedisContextStore 构造 Redis 短期上下文存储。client 为空时返回 nil，
// 调用方应把 AI 预览视为未启用。
func NewRedisContextStore(client *redis.Client) ContextStore {
	if client == nil {
		return nil
	}
	return &redisContextStore{client: client, prefix: "dbhub:copilot:ctx:"}
}

func (s *redisContextStore) Save(ctx context.Context, key string, payload []byte, ttl time.Duration) error {
	ok, err := s.client.SetNX(ctx, s.prefix+key, payload, ttl).Result()
	if err != nil {
		return fmt.Errorf("保存 AI 上下文失败: %w", err)
	}
	if !ok {
		return ErrContextExists
	}
	return nil
}

func (s *redisContextStore) Take(ctx context.Context, key string) ([]byte, error) {
	raw, err := s.client.GetDel(ctx, s.prefix+key).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取 AI 上下文失败: %w", err)
	}
	return raw, nil
}

// memoryContextStore 仅供测试与本地装配，不用于生产。
type memoryContextStore struct {
	mu   sync.Mutex
	data map[string]memoryContext
}

type memoryContext struct {
	payload   []byte
	expiresAt time.Time
}

// NewMemoryContextStore 构造一个进程内的短期上下文存储。
func NewMemoryContextStore() ContextStore {
	return &memoryContextStore{data: map[string]memoryContext{}}
}

func (s *memoryContextStore) Save(_ context.Context, key string, payload []byte, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.data[key]; ok && time.Now().Before(existing.expiresAt) {
		return ErrContextExists
	}
	s.data[key] = memoryContext{payload: append([]byte{}, payload...), expiresAt: time.Now().Add(ttl)}
	return nil
}

func (s *memoryContextStore) Take(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.data[key]
	if !ok {
		return nil, nil
	}
	delete(s.data, key)
	if !time.Now().Before(item.expiresAt) {
		return nil, nil
	}
	return item.payload, nil
}
