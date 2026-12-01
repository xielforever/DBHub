-- 0109：平台级 AI 模型供应方与消息采纳反馈。
--
-- 供应方表仅由平台管理员接口读写（无 RLS），API Key 只存密文与掩码；
-- 反馈表按空间 + 主体隔离，供助手消息的采纳/质量反馈使用。

CREATE TABLE sys_ai_providers (
    id TEXT PRIMARY KEY CHECK (id ~ '^[a-z0-9][a-z0-9-]{0,31}$'),
    label TEXT NOT NULL CHECK (btrim(label) <> ''),
    base_url TEXT NOT NULL CHECK (base_url LIKE 'https://%'),
    model TEXT NOT NULL CHECK (btrim(model) <> ''),
    api_key_ciphertext TEXT NOT NULL,
    api_key_mask TEXT NOT NULL DEFAULT '',
    enabled BOOLEAN NOT NULL DEFAULT true,
    is_default BOOLEAN NOT NULL DEFAULT false,
    is_router BOOLEAN NOT NULL DEFAULT false,
    timeout_seconds INT NOT NULL DEFAULT 60 CHECK (timeout_seconds BETWEEN 10 AND 120),
    max_tokens INT NOT NULL DEFAULT 2000 CHECK (max_tokens BETWEEN 256 AND 8192),
    supports_json BOOLEAN NOT NULL DEFAULT true,
    supports_stream BOOLEAN NOT NULL DEFAULT true,
    supports_tools BOOLEAN NOT NULL DEFAULT false,
    last_tested_at TIMESTAMPTZ,
    last_test_ok BOOLEAN,
    last_test_latency_ms INT,
    version BIGINT NOT NULL DEFAULT 1 CHECK (version > 0),
    created_by BIGINT NOT NULL,
    updated_by BIGINT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX ai_provider_single_default ON sys_ai_providers (is_default) WHERE is_default = true;
CREATE UNIQUE INDEX ai_provider_single_router ON sys_ai_providers (is_router) WHERE is_router = true;

CREATE TABLE sys_ai_message_feedback (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id BIGINT NOT NULL,
    user_id BIGINT NOT NULL,
    message_id UUID NOT NULL,
    action TEXT NOT NULL CHECK (action IN ('applied_diff', 'copied', 'thumbs_up', 'thumbs_down')),
    reason TEXT NOT NULL DEFAULT '' CHECK (char_length(reason) <= 200),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (workspace_id, user_id)
        REFERENCES sys_workspace_members(workspace_id, user_id) ON DELETE CASCADE,
    FOREIGN KEY (message_id)
        REFERENCES sys_ai_messages(id) ON DELETE CASCADE
);
CREATE INDEX ai_feedback_by_message ON sys_ai_message_feedback (workspace_id, message_id, created_at DESC);
ALTER TABLE sys_ai_message_feedback ENABLE ROW LEVEL SECURITY;
CREATE POLICY ai_feedback_owner ON sys_ai_message_feedback
    USING (workspace_id = dbhub_workspace() AND user_id = dbhub_actor() AND dbhub_scope_allowed())
    WITH CHECK (workspace_id = dbhub_workspace() AND user_id = dbhub_actor() AND dbhub_scope_allowed());
