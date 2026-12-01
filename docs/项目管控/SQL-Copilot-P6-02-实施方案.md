# DBHub SQL Copilot（P6-02 / P6-03）工程实施方案（v1.2）

> **依据文档**：《DBHub SQL Copilot（P6-02 / P6-03）详细设计文档（v3.1）》  
> **决策基线**：2026-12-01 冲突决策——隐藏目标、移除上下文 chips、双工作区（2026-12-01 修正）；意图分类/模型管理/落稿/超时沿用 v3  
> **工程约定**：遵循仓库 `AGENTS.md`（文档先行、迁移只增不改、本地 Docker 容器验证、`go test -mod=vendor` 与 `vue-tsc + vite build` 门禁）  
> **拆分原则**：按 **7 个可独立编译、独立单测、独立合并的 PR** 切分，支持前后端并行推进，任一 PR 回滚均不影响既有 P6-01 会话与工作台主链路。

---

## 1. 总体交付节奏与依赖关系

```mermaid
flowchart LR
    PR1["PR-1 · A1 (#54)<br/>迁移0109 + 平台模型API<br/>+ 动态Registry"] --> PR2["PR-2 · A3 (#55)<br/>/platform 模型管理UI<br/>(仅平台管理员)"]
    PR1 --> PR3["PR-3 · A2 (#56)<br/>Go原生Pilot Agent<br/>路由/重附/有界ReAct/自修复"]
    PR3 --> PR4["PR-4 · A4-a (#57)<br/>Composer极简重构<br/>+ 多入口联动 + 步骤条"]
    PR4 --> PR5["PR-5 · A4-b (#58)<br/>@快捷提及 + 内联Diff<br/>+ 反馈 + 清理旧组件"]
    PR5 --> PR6["PR-6 · S1 (#59)<br/>EXPLAIN诊断(optimize)<br/>+ 工单跳转"]
    PR5 --> PR7["PR-7 · S2/S3 (#60)<br/>语义层RAG(M05/指标/M01)<br/>+ M07工单AI预审"]
```

**并行建议**：`PR-1` 合入后，**前端可立即并行启动 `PR-2`（平台模型管理 UI）**，**后端同步推进 `PR-3`（Pilot Agent 引擎）**；进入 P6-03 后，`PR-6` 与 `PR-7` 亦可按需并行或独立排期。

### PR 排期总览（工期为单人研发参考估算）

| PR 编号 | 阶段/批次 | 关联 Issue | 主题 | 前置依赖 | 预估工作量 | 风险与回滚 |
| --- | --- | --- | --- | --- | --- | --- |
| **PR-1** | P6-02 / A1 | #54 | 迁移 `0109` + 平台模型管理后端与动态 `ProviderRegistry` | 无 | 2 人天 | 低；纯增量表与接口，兼容环境变量 `DBHUB_AI_PROVIDERS` |
| **PR-2** | P6-02 / A3 | #55 | 前端 `/platform` 平台管理员大模型管理 UI | PR-1 | 1.5 人天 | 低；独立平台分类页，不影响工作台 |
| **PR-3** | P6-02 / A2 | #56 | Go 原生 Pilot Agent（路由、重附、有界 ReAct、AST 自修复） | PR-1 | 3.5 人天 | 中；核心编排改动，须保持 `/ai/chat/stream` 向后兼容 |
| **PR-4** | P6-02 / A4-a | #57 | 前端 Composer 极简化 + 多入口联动 + SSE 步骤提示 | PR-3 | 2 人天 | 低；UI 增量演进，保留浮标主入口与键盘回焦 |
| **PR-5** | P6-02 / A4-b | #58 | 前端 `@` 提及浮层 + Monaco 原位 Diff + 反馈 + 清理旧组件 | PR-4 | 2.5 人天 | 中；涉及 `SqlMonaco` 覆盖层与撤销栈验证 |
| **PR-6** | P6-03 / S1 | #59 | `optimize` 模式（EXPLAIN 计划诊断 + 索引建议跳转工单） | PR-5 | 2 人天 | 低；独立模式与只读卡片 |
| **PR-7** | P6-03 / S2–S3 | #60 | 语义层轻量 RAG（`M05`/`MetricCatalog`/`M01`）+ `M07` 工单预审 | PR-5 | 3 人天 | 中；重点把控跨空间权限过滤与 24KB 预算 |

---

## 2. P6-02 详细实施拆分（PR-1 至 PR-5）

### PR-1（P6-02 / A1 · #54）：迁移 `0109`、加密仓储、动态 `ProviderRegistry` 与平台管理 API

- **目标**：打破仅靠环境变量配置大模型的限制，支持平台管理员动态增删改、启停与连通性探测，同时保持对 `DBHUB_AI_PROVIDERS` 的只读兼容。
- **具体改动清单**：
  1. **数据库迁移**：新增 `backend/internal/db/migrations/0109_ai_copilot_platform_and_feedback.sql`（建 `sys_ai_providers` 与 `sys_ai_message_feedback` 表、唯一默认/路由索引及反馈表 RLS）。
  2. **加密仓储层**：新增 `backend/internal/db/ai_provider_repo.go`，复用 `backend/pkg/crypto` 加密存储 `api_key_ciphertext`，仅生成掩码 `api_key_mask`（如 `••••9f2a`）；补充消息反馈写入方法至 `copilot_repo.go`。
  3. **动态注册表**：在 `backend/internal/aiapi/registry.go` 抽象 `ProviderRegistry`（合并环境变量只读项 + 数据库启用项，提供 `ListVisible()`、`Resolve(id)`、`RouterProvider()`、`Invalidate()`），改造 `aiapi.Handler` 与 `GET /api/v1/ai/status` 改读注册表。
  4. **平台管理员接口与审计**：新增 `backend/internal/adminapi/ai_providers.go`，实现 5 个 `/api/v1/platform/ai/providers*` 接口（强制 `is_platform_admin` 校验、HTTPS/SSRF 校验、上限 8 个、受控探测 `max_tokens=16`、写入平台审计 `AI_PROVIDER_*` 不记密钥）；在 `backend/internal/server/router.go` 注册路由及 `POST /api/v1/ai/messages/{message_id}/feedback`。
- **单测与验收门槛**：
  - 单元测试：非平台管理员返回 `40300`；环境变量托管项修改/删除返回 `40300`；编辑留空不覆盖原密钥；响应体与日志不含明文 API Key；默认/路由唯一约束冲突处理。
  - 容器验证：`go build -mod=vendor ./...`、`go vet -mod=vendor ./...`、`go test -mod=vendor ./internal/db ./internal/aiapi ./internal/adminapi ./internal/server`。

### PR-2（P6-02 / A3 · #55）：前端 `/platform` 平台管理员大模型管理 UI

- **目标**：为平台管理员提供可视化模型配置、启停与在线连通性测试页面（严格不向工作空间开放）。
- **具体改动清单**：
  1. **API 封装**：新增 `frontend/src/api/aiAdmin.ts`，定义 `AIProviderItem`、`AIProviderPayload`、`AIProviderTestResult` 严格类型与请求方法。
  2. **列表页**：新增 `frontend/src/views/governance/PlatformAIProvidersView.vue`，实现顶部概览条（启用数/默认模型/路由模型）、供应方表格、环境变量只读徽标、行内测试连通/设为默认/启停/删除二次确认。
  3. **编辑抽屉**：新增 `frontend/src/views/governance/AIProviderDrawer.vue`（宽 520px），包含基础配置、密码掩码提示、高级折叠区（超时、max_tokens、`流式/JSON/Tools` 能力开关、默认/路由角色勾选）与草稿态「测试连通性」反馈。
  4. **路由挂载**：在 `frontend/src/views/governance/PlatformView.vue` 的 `PageCategoryTabs` 中接入 `ai-providers` 分类。
- **单测与验收门槛**：
  - 对应验收 **T-CP11**：平台管理员全链路 CRUD + 连通性测试；普通用户/空间管理员不可见；`npm run build`（`vue-tsc -b && vite build`）0 错误。

### PR-3（P6-02 / A2 · #56）：Go 原生 Pilot Agent 核心引擎

- **目标**：构建 `backend/internal/aiapi/agent/` 编排引擎，落地三级意图分类、四类上下文重附、有界 ReAct 元数据补齐与 AST 一次自修复。
- **具体改动清单**：
  1. **核心抽象与状态机**：
     - `agent/types.go`：定义 `IntentPlan`、`ContextSnapshot`、`Tool` 接口、`StepEvent`、`LoopBudget`（`MaxToolSteps=2`、`MaxRepairSteps=1`）。
     - `agent/router.go`：实现 L1（显式意图）→ L2（规则启发）→ L3（轻量 JSON 路由，5s 超时自动降级）。
     - `agent/context_manager.go`：实现工作台快照 `SHA-256` 指纹比对、四类重附策略（SQL 变更重附、追问缺表重附、超 12 轮 Pinned Context 置顶防裁、目标库切换硬重置）与 24 KB 槽位预算分配器（3/8/6/7 KB）。
     - `agent/tools.go`：注册受控只读工具 `search_tables`、`get_table_schema`（复用 `queryapi/copilot_metadata.go` 与 `sqlparse` 提表名），所有调用强透传请求权限上下文。
     - `agent/engine.go`：串联「路由 → 上下文装配 → 有界 ReAct 循环（不支持 `supports_tools` 自动降级）→ SSE 流式生成 → AST 校验门禁 → 最多 1 次静默自修复」。
  2. **接口与 SSE 升级**：
     - 更新 `backend/internal/aiapi/chat.go` 委托 `agent.Engine` 执行，向后兼容旧请求体；新增 SSE `event: step` 与扩展 `event: meta`（`resolved_intent`、`reattached_reasons`、`target_switched`、`context_sources`、`context_bytes`）。
     - 新增 `GET /api/v1/ai/context/suggestions`（先返回当前库有权访问的表/视图列表，预留 `metrics[]`/`reports[]` 字段供 P6-03 填充）。
- **单测与验收门槛**：
  - 对应验收 **T-CP9**、**T-CP10（后端部分）**：覆盖 L1/L2/L3 降级测试；4 类上下文重附单测；`supports_tools=true/false` 两条分支单测；Mock 模型首次返回错字段触发 1 次 AST 自修复成功、二次仍失败剥离 SQL 返回 `rejected`；跨空间/无权限表调用工具被严格拒绝。

### PR-4（P6-02 / A4-a · #57）：前端 Composer 极简重构与多入口协同

- **目标**：落地双工作区与极简 2 元素底栏（模型胶囊 + 发送/停止），打通浮标、报错条、选区悬浮条与快捷键 `Cmd/Ctrl+I` 四大入口。
- **具体改动清单**：
  1. **浮标增强（`CopilotFab.vue`）**：新增 `hasError` 外圈轻提示环与悬停 `SQL 助手（⌘I）` Tooltip。
  2. **Composer 极简改造（`CopilotPanel.vue`、`useCopilotChat.ts`、`api/copilot.ts`）**：
     - 移除模式下拉框与 `当前：effectiveMode` 文案，支持输入框 `/` 指令解析（`/fix` `/explain` `/optimize`）。
     - **不展示任何目标/库/方言**（顶栏也不显示）；不展示选区/报错/`@` 对象等任何上下文 Chip，上下文由 Agent 内部读取。
     - 「读取详情」只读入口放在每条助手消息底部（展示选中的上下文源、提示词版本与字节数），不在 Composer 常驻。
     - 底栏收敛为：模型轻量胶囊 + 发送/停止二合一按钮（移除 `+` 批量附加菜单与附件行）。
     - 接入 SSE `event: step` 渲染单行可折叠 Agent 步骤条，以及 `target_switched` 切换分割提示。
  3. **多入口联动（`SqlMonaco.vue`、`SqlWorkspace.vue`）**：
     - 注册 `Cmd/Ctrl+I` 全局工作台快捷键呼出/聚焦面板。
     - 在 `SqlMonaco` 选区上方渲染紧凑悬浮条（解释 / 优化 / 问 AI）。
     - 在查询结果报错条右侧增加「AI 修复」按钮，一键带入报错与 SQL 拉起面板。
  4. **双工作区布局（`SqlWorkspace.vue`、`CopilotPanel.vue`、`useCopilotChat.ts`）**：
     - `SqlWorkspace` 增加 `normal/dual` 布局状态：打开助手时复用现有「收起脚本区」动作，根容器改为 flex 双栏。
     - `CopilotPanel` 去掉绝对定位与阴影，改为布局内 720px 停靠列；中缝 8px 可拖拽 560–900px，比例存 `localStorage`，编辑器保底 520px。
     - 关闭助手恢复用户此前的脚本区开合状态，不强制展开；<1280px 浮层、<1024px sheet。
- **单测与验收门槛**：
  - 对应验收 **T-CP8**：底栏仅模型胶囊与发送/停止 2 个交互位，无模式下拉、无目标展示、无上下文 Chip、无 `+` 菜单；无 `ai.use` 时所有新入口不渲染；流式中断、跨标签与跨空间切换时状态正确隔离；`npm run build` + `npm run test:query` 通过。

### PR-5（P6-02 / A4-b · #58）：`@` 快捷提及、Monaco 原位 Diff、反馈与遗留清理

- **目标**：补齐 IDE 级对象引用与安全对比应用体验，同时清理历史遗留死代码。
- **具体改动清单**：
  1. **`@` 提及浮层**：新增 `frontend/src/views/query/components/CopilotMentionPopover.vue`（防抖 200ms + `AbortController`、分组展示、`↑/↓/Enter/Esc` 键盘导航、8 表上限约束），选中对象以输入内联文本体现、不生成常驻 Chip；接入 `CopilotPanel.vue`。
  2. **原位 Diff 覆盖层**：新增 `frontend/src/views/query/components/SqlDiffOverlay.vue` 封装 Monaco `DiffEditor`，提供「确认应用（走 `executeEdits` 保撤销栈）」「新标签打开」「取消」，只读脚本禁用直接应用；确认应用后静默上报 `applied_diff` 反馈。
  3. **消息质量反馈**：助手卡片增加轻量化点赞/点踩按钮，对接 `POST /api/v1/ai/messages/{id}/feedback`。
  4. **遗留组件清理**：移除路线图已登记但未清理的旧版未引用组件 `AiAssistantPanel.vue`、`AiOptimizePane.vue` 及对应废弃调用，确保无残留引用。
- **单测与验收门槛**：
  - 对应验收 **T-CP10**、**T-CP12（表级部分）**：Playwright 验证 Diff 预览 → 确认应用 → `Cmd/Ctrl+Z` 撤销 → `/query/execute` 请求数为 0；全量 `npm test` 通过。

---

## 3. P6-03 详细实施拆分（PR-6 至 PR-7）

### PR-6（P6-03 / S1 · #59）：`optimize` 模式（EXPLAIN 执行计划诊断与工单跳转）

- **目标**：打通工作台执行计划分析与索引优化建议，同时守住只读边界。
- **具体改动清单**：
  1. **后端**：`copilot_metadata.go` 新增表索引定义读取（MySQL `SHOW INDEX` / PG `pg_indexes`）；`aiapi/model.go` 与 `agent/` 扩展 `optimize` 输出契约（`findings[]`、`index_suggestions[]`），`sqlparse` 校验改写 SQL（严格只读）与索引 DDL 语法（仅文本建议）。
  2. **前端**：`ExplainPlan.vue` 顶栏新增「AI 诊断」按钮；`CopilotPanel.vue` 渲染瓶颈清单与独立索引建议区，提供「复制」与「带入变更工单」跳转至 `/tickets` 预填表单。
- **验收门槛**：对应 **T-CP11（诊断部分）**，验证索引 DDL 无法在工作台直接执行、跳转工单参数完整。

### PR-7（P6-03 / S2–S3 · #60）：轻量语义 RAG 与 `M07` 变更工单 AI 风险预审

- **目标**：将 DBHub 现有治理资产（目录注释、官方指标、已审批报表）喂给 Pilot Agent，并向变更工单延伸 AI 风险预审。
- **具体改动清单**：
  1. **语义检索层**：新增 `backend/internal/aiapi/semantic.go`，在当前空间与用户 RLS 权限范围内检索 `M05` 表/列注释、`MetricCatalog` 官方指标与 `M01` 已审批报表 SQL；接入 `agent/tools.go` 的 `lookup_semantic` 工具与 `GET /api/v1/ai/context/suggestions` 的 `metrics`/`reports` 字段；严格遵守 6 KB 语义配额。
  2. **工单风险预审**：在 `backend/internal/ticketapi/` 新增 `POST /api/v1/tickets/ai-review`（先执行确定性 AST 静态规则检测无 `WHERE` 写操作/大表 `ALTER`/`DROP`，再调模型生成风险摘要与回滚 SQL 草案）；在 `frontend/src/views/ticket/TicketView.vue` 提单/审批页增加可选「AI 风险预审」面板。
- **验收门槛**：对应 **T-CP12**，重点验证跨空间或无权限报表/指标绝对不可被检索或注入上下文；工单预审不绕过既有审批与目标修订核对。

---

## 3.1 本期范围边界（决策记录）

- **做双工作区（决策 5）**：打开助手自动收起脚本区，助手改为布局内 720px 停靠列，编辑器自适应；关闭恢复且不强制展开。
- **不做直接替换/追加（决策 6）**：SQL 落稿统一走 Monaco 原位 Diff「对比并应用」。
- **不做 Composer 上下文附件（决策 1、3）**：无目标展示、无上下文 Chip、无 `+` 批量附加菜单；仅保留 `@` 输入内联引用与模型胶囊。

## 4. 统一验证门禁与文档同步清单（Definition of Done）

每个 PR 合并前须在本地 Docker 开发环境完成以下核对：

1. **后端静态与测试门禁**：
   - `docker compose exec -T backend go build -mod=vendor ./...`
   - `docker compose exec -T backend go vet -mod=vendor ./...`
   - `docker compose exec -T backend go test -mod=vendor -count=1 ./internal/aiapi/... ./internal/sqlparse/... ./internal/db/... ./internal/adminapi/... ./internal/server/...`
2. **前端类型、构建与单测门禁**：
   - `docker compose exec -T frontend npm run build`
   - `docker compose exec -T frontend npm test`
3. **浏览器与安全抽检**（PR-2、PR-5、PR-7 节点必跑）：
   - 桌面（1280px / 1600px）与窄屏（390px）无横向溢出、键盘 Tab/Esc 回焦正常、控制台 0 报错。
   - 抓包核对 `/api/v1/ai/status`、`/api/v1/platform/ai/providers` 与 `AI_ASSIST` 审计记录，确认无明文 API Key、无业务结果行外发。
4. **文档同步**：仅更新本次改动涉及的正式契约——`docs/界面设计/UI设计规范.md`、`docs/接口规范/API接口规范.md`、`docs/数据库设计/数据库模型设计.md` 与 `docs/项目管控/开发路线图与当前任务.md`。
