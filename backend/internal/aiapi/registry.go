package aiapi

import (
	"context"
	"sync"
	"time"
)

// ProviderLoader 从平台配置加载已启用的供应方；实现方负责解密与字段映射。
type ProviderLoader func(ctx context.Context) ([]Provider, error)

// Registry 合并环境变量（只读、优先）与平台数据库中的供应方，带短 TTL 缓存。
// 平台保存、启停或删除后调用 Invalidate 立即失效；多副本下最多 30 秒收敛。
type Registry struct {
	mu       sync.RWMutex
	env      []Provider
	envIDs   map[string]struct{}
	loader   ProviderLoader
	cached   []Provider
	loadedAt time.Time
	ttl      time.Duration
}

// NewRegistry 构造注册表；loader 为空时只使用 env。
func NewRegistry(env []Provider, loader ProviderLoader) *Registry {
	envIDs := make(map[string]struct{}, len(env))
	normalized := make([]Provider, 0, len(env))
	for _, p := range env {
		p = normalizeProvider(p)
		p.EnvManaged = true
		normalized = append(normalized, p)
		envIDs[p.ID] = struct{}{}
	}
	return &Registry{
		env:      normalized,
		envIDs:   envIDs,
		loader:   loader,
		cached:   append([]Provider(nil), normalized...),
		loadedAt: time.Time{},
		ttl:      30 * time.Second,
	}
}

// List 返回合并后的供应方列表；加载失败时保留上一次成功快照（至少是 env）。
func (r *Registry) List() []Provider {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	cached, loadedAt, ttl, loader := r.cached, r.loadedAt, r.ttl, r.loader
	r.mu.RUnlock()

	if loader == nil {
		return cached
	}
	if !loadedAt.IsZero() && time.Since(loadedAt) < ttl {
		return cached
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	providers, err := loader(ctx)
	if err != nil {
		return cached
	}
	merged := r.merge(providers)
	r.mu.Lock()
	r.cached = merged
	r.loadedAt = time.Now()
	r.mu.Unlock()
	return merged
}

// merge 以环境变量为准：同编号的环境变量项覆盖数据库项。
func (r *Registry) merge(fromDB []Provider) []Provider {
	out := append([]Provider(nil), r.env...)
	seen := make(map[string]struct{}, len(r.envIDs)+len(fromDB))
	for id := range r.envIDs {
		seen[id] = struct{}{}
	}
	for _, p := range fromDB {
		p = normalizeProvider(p)
		if _, exists := seen[p.ID]; exists {
			continue
		}
		p.EnvManaged = false
		out = append(out, p)
		seen[p.ID] = struct{}{}
	}
	return out
}

// Resolve 按编号解析供应方。
func (r *Registry) Resolve(id string) (Provider, bool) {
	for _, p := range r.List() {
		if p.ID == id {
			return p, true
		}
	}
	return Provider{}, false
}

// EnvManaged 表示该编号由环境变量托管，平台接口不得修改或删除。
func (r *Registry) EnvManaged(id string) bool {
	if r == nil {
		return false
	}
	_, ok := r.envIDs[id]
	return ok
}

// Invalidate 使缓存立即失效，下次 List 重新加载。
func (r *Registry) Invalidate() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.loadedAt = time.Time{}
	r.mu.Unlock()
}
