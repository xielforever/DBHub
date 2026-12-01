package db

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/user/dbhub/pkg/crypto"
)

var (
	ErrAIProviderNotFound   = errors.New("供应方不存在")
	ErrAIProviderVersion    = errors.New("供应方已被修改，请刷新后重试")
	ErrAIProviderLimit      = errors.New("供应方数量已达上限")
	ErrAIProviderValidation = errors.New("供应方配置不合法")
)

var aiProviderIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// AIProvider 平台级模型供应方；APIKeyCiphertext 不进入任何响应。
type AIProvider struct {
	ID                string     `json:"id"`
	Label             string     `json:"label"`
	BaseURL           string     `json:"base_url"`
	Model             string     `json:"model"`
	APIKeyCiphertext  string     `json:"-"`
	APIKeyMask        string     `json:"api_key_mask"`
	Enabled           bool       `json:"enabled"`
	IsDefault         bool       `json:"is_default"`
	IsRouter          bool       `json:"is_router"`
	TimeoutSeconds    int        `json:"timeout_seconds"`
	MaxTokens         int        `json:"max_tokens"`
	SupportsJSON      bool       `json:"supports_json"`
	SupportsStream    bool       `json:"supports_stream"`
	SupportsTools     bool       `json:"supports_tools"`
	LastTestedAt      *time.Time `json:"last_tested_at,omitempty"`
	LastTestOK        *bool      `json:"last_test_ok,omitempty"`
	LastTestLatencyMS *int       `json:"last_test_latency_ms,omitempty"`
	Version           int64      `json:"version"`
	CreatedBy         int64      `json:"created_by"`
	UpdatedBy         int64      `json:"updated_by"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

// AIProviderInput 新建或更新供应方；Update 时 APIKey 为空表示保持原密钥。
type AIProviderInput struct {
	ID             string
	Label          string
	BaseURL        string
	Model          string
	APIKey         string
	TimeoutSeconds int
	MaxTokens      int
	SupportsJSON   bool
	SupportsStream bool
	SupportsTools  bool
	Enabled        *bool
	IsDefault      *bool
	IsRouter       *bool
}

// AIProviderRepository 平台级供应方仓储。供应方表无 RLS，仅平台管理员接口访问。
type AIProviderRepository struct {
	pool   *ScopedPool
	cipher *crypto.Cipher
}

// NewAIProviderRepository 构造仓储。
func NewAIProviderRepository(pool *pgxpool.Pool, cipher *crypto.Cipher) *AIProviderRepository {
	return &AIProviderRepository{pool: scopedPool(pool), cipher: cipher}
}

const aiProviderColumns = `id,label,base_url,model,api_key_ciphertext,api_key_mask,enabled,is_default,is_router,
	timeout_seconds,max_tokens,supports_json,supports_stream,supports_tools,
	last_tested_at,last_test_ok,last_test_latency_ms,version,created_by,updated_by,created_at,updated_at`

func scanAIProvider(row pgx.Row) (AIProvider, error) {
	var p AIProvider
	err := row.Scan(&p.ID, &p.Label, &p.BaseURL, &p.Model, &p.APIKeyCiphertext, &p.APIKeyMask,
		&p.Enabled, &p.IsDefault, &p.IsRouter, &p.TimeoutSeconds, &p.MaxTokens,
		&p.SupportsJSON, &p.SupportsStream, &p.SupportsTools,
		&p.LastTestedAt, &p.LastTestOK, &p.LastTestLatencyMS, &p.Version,
		&p.CreatedBy, &p.UpdatedBy, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return AIProvider{}, ErrAIProviderNotFound
	}
	return p, err
}

// List 返回平台供应方；includeDisabled 为 true 时包含已停用项。
func (r *AIProviderRepository) List(ctx context.Context, includeDisabled bool) ([]AIProvider, error) {
	query := `SELECT ` + aiProviderColumns + ` FROM sys_ai_providers`
	if !includeDisabled {
		query += ` WHERE enabled = true`
	}
	query += ` ORDER BY is_default DESC,is_router DESC,updated_at DESC,id`
	rows, err := r.pool.maintenance.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("读取供应方失败: %w", err)
	}
	defer rows.Close()
	out := []AIProvider{}
	for rows.Next() {
		p, err := scanAIProvider(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Get 读取单个供应方。
func (r *AIProviderRepository) Get(ctx context.Context, id string) (AIProvider, error) {
	row := r.pool.maintenance.QueryRow(ctx, `SELECT `+aiProviderColumns+` FROM sys_ai_providers WHERE id=$1`, id)
	return scanAIProvider(row)
}

// Count 返回数据库中的供应方数量。
func (r *AIProviderRepository) Count(ctx context.Context) (int, error) {
	var count int
	if err := r.pool.maintenance.QueryRow(ctx, `SELECT count(*) FROM sys_ai_providers`).Scan(&count); err != nil {
		return 0, fmt.Errorf("统计供应方失败: %w", err)
	}
	return count, nil
}

// Create 新建供应方；默认/路由标记在事务内保持唯一。
func (r *AIProviderRepository) Create(ctx context.Context, in AIProviderInput, actor int64) (AIProvider, error) {
	in = normalizeAIProviderInput(in)
	if err := validateAIProviderInput(in, true); err != nil {
		return AIProvider{}, err
	}
	cipherText, mask, err := r.seal(in.APIKey)
	if err != nil {
		return AIProvider{}, err
	}
	tx, err := r.pool.maintenance.Begin(ctx)
	if err != nil {
		return AIProvider{}, fmt.Errorf("开启事务失败: %w", err)
	}
	defer tx.Rollback(ctx)
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM sys_ai_providers`).Scan(&count); err != nil {
		return AIProvider{}, fmt.Errorf("统计供应方失败: %w", err)
	}
	if count >= 8 {
		return AIProvider{}, ErrAIProviderLimit
	}
	if in.IsDefault != nil && *in.IsDefault {
		if _, err := tx.Exec(ctx, `UPDATE sys_ai_providers SET is_default=false WHERE is_default`); err != nil {
			return AIProvider{}, fmt.Errorf("清理默认标记失败: %w", err)
		}
	}
	if in.IsRouter != nil && *in.IsRouter {
		if _, err := tx.Exec(ctx, `UPDATE sys_ai_providers SET is_router=false WHERE is_router`); err != nil {
			return AIProvider{}, fmt.Errorf("清理路由标记失败: %w", err)
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO sys_ai_providers
		(id,label,base_url,model,api_key_ciphertext,api_key_mask,enabled,is_default,is_router,
		 timeout_seconds,max_tokens,supports_json,supports_stream,supports_tools,created_by,updated_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$15)`,
		in.ID, in.Label, in.BaseURL, in.Model, cipherText, mask,
		boolValue(in.Enabled, true), boolValue(in.IsDefault, false), boolValue(in.IsRouter, false),
		in.TimeoutSeconds, in.MaxTokens, in.SupportsJSON, in.SupportsStream, in.SupportsTools, actor)
	if err != nil {
		return AIProvider{}, fmt.Errorf("新建供应方失败: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return AIProvider{}, fmt.Errorf("提交供应方失败: %w", err)
	}
	return r.Get(ctx, in.ID)
}

// Update 按版本更新供应方；APIKey 为空保持原密钥。
func (r *AIProviderRepository) Update(ctx context.Context, id string, in AIProviderInput, version int64, actor int64) (AIProvider, error) {
	in.ID = id
	in = normalizeAIProviderInput(in)
	if err := validateAIProviderInput(in, false); err != nil {
		return AIProvider{}, err
	}
	tx, err := r.pool.maintenance.Begin(ctx)
	if err != nil {
		return AIProvider{}, fmt.Errorf("开启事务失败: %w", err)
	}
	defer tx.Rollback(ctx)
	var currentVersion int64
	if err := tx.QueryRow(ctx, `SELECT version FROM sys_ai_providers WHERE id=$1 FOR UPDATE`, id).Scan(&currentVersion); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AIProvider{}, ErrAIProviderNotFound
		}
		return AIProvider{}, fmt.Errorf("锁定供应方失败: %w", err)
	}
	if version != currentVersion {
		return AIProvider{}, ErrAIProviderVersion
	}
	if in.IsDefault != nil && *in.IsDefault {
		if _, err := tx.Exec(ctx, `UPDATE sys_ai_providers SET is_default=false WHERE is_default AND id<>$1`, id); err != nil {
			return AIProvider{}, fmt.Errorf("清理默认标记失败: %w", err)
		}
	}
	if in.IsRouter != nil && *in.IsRouter {
		if _, err := tx.Exec(ctx, `UPDATE sys_ai_providers SET is_router=false WHERE is_router AND id<>$1`, id); err != nil {
			return AIProvider{}, fmt.Errorf("清理路由标记失败: %w", err)
		}
	}
	sets := []string{
		"label=$2", "base_url=$3", "model=$4", "timeout_seconds=$5", "max_tokens=$6",
		"supports_json=$7", "supports_stream=$8", "supports_tools=$9",
		"enabled=COALESCE($10,enabled)", "is_default=COALESCE($11,is_default)", "is_router=COALESCE($12,is_router)",
		"updated_by=$13", "version=version+1", "updated_at=now()",
	}
	args := []any{id, in.Label, in.BaseURL, in.Model, in.TimeoutSeconds, in.MaxTokens,
		in.SupportsJSON, in.SupportsStream, in.SupportsTools, in.Enabled, in.IsDefault, in.IsRouter, actor}
	if strings.TrimSpace(in.APIKey) != "" {
		cipherText, mask, err := r.seal(in.APIKey)
		if err != nil {
			return AIProvider{}, err
		}
		args = append(args, cipherText, mask)
		sets = append(sets, "api_key_ciphertext=$14", "api_key_mask=$15")
	}
	tag, err := tx.Exec(ctx, `UPDATE sys_ai_providers SET `+strings.Join(sets, ",")+` WHERE id=$1`, args...)
	if err != nil {
		return AIProvider{}, fmt.Errorf("更新供应方失败: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return AIProvider{}, ErrAIProviderNotFound
	}
	if err := tx.Commit(ctx); err != nil {
		return AIProvider{}, fmt.Errorf("提交供应方失败: %w", err)
	}
	return r.Get(ctx, id)
}

// Delete 删除供应方记录。
func (r *AIProviderRepository) Delete(ctx context.Context, id string) error {
	tag, err := r.pool.maintenance.Exec(ctx, `DELETE FROM sys_ai_providers WHERE id=$1`, id)
	if err != nil {
		return fmt.Errorf("删除供应方失败: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrAIProviderNotFound
	}
	return nil
}

// TouchTest 记录最近一次连通性探测结果。
func (r *AIProviderRepository) TouchTest(ctx context.Context, id string, ok bool, latencyMS int) error {
	tag, err := r.pool.maintenance.Exec(ctx, `UPDATE sys_ai_providers
		SET last_tested_at=now(),last_test_ok=$2,last_test_latency_ms=$3,updated_at=now()
		WHERE id=$1`, id, ok, latencyMS)
	if err != nil {
		return fmt.Errorf("记录探测结果失败: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrAIProviderNotFound
	}
	return nil
}

// DecryptKey 解密供应方 API Key；仅用于服务端调用上游。
func (r *AIProviderRepository) DecryptKey(p AIProvider) (string, error) {
	if r.cipher == nil {
		return "", errors.New("凭据加密器未配置")
	}
	key, err := r.cipher.Decrypt(p.APIKeyCiphertext)
	if err != nil {
		return "", fmt.Errorf("解密供应方密钥失败: %w", err)
	}
	return key, nil
}

// Feedback 记录助手消息的采纳/质量反馈（走空间 RLS）。
func (r *AIProviderRepository) Feedback(ctx context.Context, messageID, action, reason string) error {
	_, err := r.pool.Exec(ctx, `INSERT INTO sys_ai_message_feedback
		(workspace_id,user_id,message_id,action,reason) VALUES ($1,$2,$3,$4,$5)`,
		WorkspaceID(ctx), ActorID(ctx), messageID, action, reason)
	if err != nil {
		return fmt.Errorf("写入反馈失败: %w", err)
	}
	return nil
}

func (r *AIProviderRepository) seal(plain string) (string, string, error) {
	if r.cipher == nil {
		return "", "", errors.New("凭据加密器未配置")
	}
	cipherText, err := r.cipher.Encrypt(plain)
	if err != nil {
		return "", "", fmt.Errorf("加密供应方密钥失败: %w", err)
	}
	return cipherText, maskSecret(plain), nil
}

func maskSecret(plain string) string {
	runes := []rune(plain)
	if len(runes) <= 4 {
		return "••••"
	}
	return "••••" + string(runes[len(runes)-4:])
}

func normalizeAIProviderInput(in AIProviderInput) AIProviderInput {
	in.ID = strings.TrimSpace(in.ID)
	in.Label = strings.TrimSpace(in.Label)
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	in.Model = strings.TrimSpace(in.Model)
	if in.TimeoutSeconds == 0 {
		in.TimeoutSeconds = 60
	}
	if in.MaxTokens == 0 {
		in.MaxTokens = 2000
	}
	return in
}

func boolValue(v *bool, fallback bool) bool {
	if v == nil {
		return fallback
	}
	return *v
}

func validateAIProviderInput(in AIProviderInput, requireKey bool) error {
	if !aiProviderIDPattern.MatchString(in.ID) {
		return fmt.Errorf("%w: 编号只能是 1–32 位小写字母、数字或连字符", ErrAIProviderValidation)
	}
	if in.Label == "" || len(in.Label) > 64 {
		return fmt.Errorf("%w: 显示名称必须是 1–64 字符", ErrAIProviderValidation)
	}
	if in.Model == "" || len(in.Model) > 128 {
		return fmt.Errorf("%w: 模型名称必须是 1–128 字符", ErrAIProviderValidation)
	}
	if requireKey && strings.TrimSpace(in.APIKey) == "" {
		return fmt.Errorf("%w: 缺少 API Key", ErrAIProviderValidation)
	}
	if in.TimeoutSeconds < 10 || in.TimeoutSeconds > 120 {
		return fmt.Errorf("%w: 超时必须在 10–120 秒", ErrAIProviderValidation)
	}
	if in.MaxTokens < 256 || in.MaxTokens > 8192 {
		return fmt.Errorf("%w: 最大 Token 必须在 256–8192", ErrAIProviderValidation)
	}
	u, err := url.Parse(in.BaseURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("%w: Base URL 必须是 HTTPS 地址", ErrAIProviderValidation)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%w: Base URL 不能包含账号、查询串或片段", ErrAIProviderValidation)
	}
	if blockedProviderHost(u.Hostname()) {
		return fmt.Errorf("%w: Base URL 指向本地或云元数据地址", ErrAIProviderValidation)
	}
	return nil
}

// blockedProviderHost 拦截明显的 SSRF 目标；域名解析在调用侧另行校验。
func blockedProviderHost(host string) bool {
	lower := strings.ToLower(strings.TrimSpace(host))
	switch lower {
	case "localhost", "localhost.localdomain", "metadata.google.internal", "metadata":
		return true
	}
	ip := net.ParseIP(lower)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()
}
