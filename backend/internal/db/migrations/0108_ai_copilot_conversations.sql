-- 0108：数据库 Copilot 会话式存储。
--
-- 设计依据见 .local-docs/ai-copilot-20261130/copilot-final-design.md（不入库）。
-- 仅新增表与索引，不回填旧数据；会话永久保留（软删除），不做自动清理。
-- 隔离规则与现有 sys_* 一致：空间 + 主体，RLS 使用 dbhub_workspace()/dbhub_actor()。

CREATE TABLE sys_ai_conversations (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id BIGINT NOT NULL,
    user_id BIGINT NOT NULL,
    title TEXT NOT NULL CHECK (btrim(title) <> ''),
    archived_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ,
    last_message_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    version BIGINT NOT NULL DEFAULT 1 CHECK (version > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE(workspace_id,user_id,id),
    FOREIGN KEY (workspace_id,user_id) REFERENCES sys_workspace_members(workspace_id,user_id) ON DELETE CASCADE
);
CREATE INDEX ai_conversation_list
    ON sys_ai_conversations (workspace_id,user_id,deleted_at,archived_at,last_message_at DESC,id DESC);

ALTER TABLE sys_ai_conversations ENABLE ROW LEVEL SECURITY;
CREATE POLICY ai_conversation_owner ON sys_ai_conversations
    USING (workspace_id=dbhub_workspace() AND user_id=dbhub_actor() AND dbhub_scope_allowed())
    WITH CHECK (workspace_id=dbhub_workspace() AND user_id=dbhub_actor() AND dbhub_scope_allowed());

CREATE TABLE sys_ai_messages (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    conversation_id UUID NOT NULL,
    workspace_id BIGINT NOT NULL,
    user_id BIGINT NOT NULL,
    seq INT NOT NULL CHECK (seq > 0),
    role TEXT NOT NULL CHECK (role IN ('user','assistant')),
    content JSONB NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('streaming','complete','failed','cancelled','rejected')),
    parent_message_id UUID,
    model TEXT,
    prompt_tokens INT CHECK (prompt_tokens IS NULL OR prompt_tokens >= 0),
    completion_tokens INT CHECK (completion_tokens IS NULL OR completion_tokens >= 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (pg_column_size(content) <= 262144),
    UNIQUE(conversation_id,seq),
    FOREIGN KEY (workspace_id,user_id,conversation_id)
        REFERENCES sys_ai_conversations(workspace_id,user_id,id) ON DELETE CASCADE
);
CREATE INDEX ai_message_by_conversation ON sys_ai_messages (conversation_id,seq);
CREATE INDEX ai_message_by_parent ON sys_ai_messages (conversation_id,parent_message_id) WHERE parent_message_id IS NOT NULL;

ALTER TABLE sys_ai_messages ENABLE ROW LEVEL SECURITY;
CREATE POLICY ai_message_owner ON sys_ai_messages
    USING (workspace_id=dbhub_workspace() AND user_id=dbhub_actor() AND dbhub_scope_allowed())
    WITH CHECK (workspace_id=dbhub_workspace() AND user_id=dbhub_actor() AND dbhub_scope_allowed());
