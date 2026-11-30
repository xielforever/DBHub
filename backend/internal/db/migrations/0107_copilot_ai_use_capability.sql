-- 0107：登记数据库 Copilot 的 ai.use 能力。
--
-- 代码侧 IAM 目录（backend/internal/iam/catalog.json）已含 ai.use，但运行期判定
-- 读取的是元数据库 sys_iam_capabilities；缺少该行时 iam_validate_actions 触发器
-- 会拒绝角色引用它，权限矩阵因此无法授予。此处补登记：
--   * scope=workspace：与 query.read、catalog.metadata 同域；
--   * implementation_state=planned：兼容（legacy）路径永不自动授予；
--   * legacy_roles / legacy_capabilities 留空：不随旧角色或旧职责下发；
--   * runtime_enabled=true：允许矩阵目标快照按显式分配生效。
INSERT INTO sys_iam_capabilities(
    action_id, scope, dependencies, implementation_state,
    legacy_roles, legacy_capabilities, catalog_version, runtime_enabled
) VALUES (
    'ai.use', 'workspace',
    ARRAY['query.read','catalog.metadata']::TEXT[],
    'planned',
    ARRAY[]::TEXT[], ARRAY[]::TEXT[],
    'DBH-UX-IAM-D1.0',
    true
)
ON CONFLICT (action_id) DO NOTHING;
