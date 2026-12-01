# DBHub SQL Copilot（P6-02 / P6-03）详细设计文档（修订版 v3.2）

> **文档状态**：设计定稿 v3.2（2026-12-01 决策修订：隐藏目标、移除上下文 chips、双工作区；其余沿用 v3）  
> **适用基线**：DBHub `main`（P6-01 会话式改造 E1–E6，数据库迁移 `0108`，UI 规范 A2 数据编辑室）  
> **更新日期**：2026-11-30  
> **关联参考**：[Bytebase AI Assistant](https://docs.bytebase.com/sql-editor/ai-assistant)、[JetBrains DataGrip AI Agents](https://www.jetbrains.com/help/datagrip/use-ai-agents-with-datagrip.html)、[DBeaver Team AI Settings](https://dbeaver.com/docs/team-edition/web/AI-Assistance-settings/)、[Databricks Genie Code](https://docs.databricks.com/aws/en/genie-code/features-capabilities)、[Wren AI Context](https://docs.getwren.ai/oss/concepts/what_is_context)、[dbt Labs 2026 Benchmark](https://docs.getdbt.com/blog/semantic-layer-vs-text-to-sql-2026)

---

## 0. 2026-12-01 冲突决策记录

P6-02 v3 与此前 v5 讨论稿存在 7 处冲突，逐项决策如下（编号沿用冲突清单）：

| # | 冲突点 | 决策 | 落地方式 |
| --- | --- | --- | --- |
| 1 | 当前目标展示 | **按 V5：完全隐藏** | 面板顶栏不展示目标/库/方言；目标仅作内部上下文 |
| 2 | 意图分类 | **按 V3** | L1 显式 / L2 规则 / L3 轻量路由，L3 超时 5s |
| 3 | 上下文 chips | **按 V5：移除** | Composer 不出现任何上下文章节；上下文由 Agent 按意图读取 |
| 4 | 模型选择 | **按 V3** | Composer 模型胶囊 + 平台供应方 CRUD（仅平台管理员） |
| 5 | 布局 | **按 V5（2026-12-01 修正）** | 打开助手进入双工作区：自动收起脚本区、编辑器自适应、右侧 720px 停靠；关闭恢复且不强制展开 |
| 6 | SQL 落稿 | **按 V3** | Monaco 原位 Diff「对比并应用」，不做直接替换/追加按钮 |
| 7 | 意图分类超时 | **按 V3** | 5 秒 |

> 说明：第 6 项（Diff）与更早“替换/追加”的要求不同，以本表为准；第 5 项按更早的双工作区要求执行（2026-12-01 修正）。第 1、3 项覆盖 v3 原文中的目标副标题与动态 Chip 设计。

## 1. 背景、现状基线与设计范围

### 1.1 当前实现基线（P6-01 + E1–E6）

- **交互形态**：右下角 56px 圆形浮标（`CopilotFab.vue`）鼠标点击呼出右侧 720px 可拖拽停靠面板（`CopilotPanel.vue`，宽 560–900px），内含 200px 会话列表与对话区。
- **能力与安全边界**：支持多轮 SSE 对话（`/api/v1/ai/chat/stream`）、停止生成、版本分支、持久化会话（迁移 `0108`）、`ai.use` 细粒度权限与真实 AST 只读校验（`internal/sqlparse/copilot.go`）。

### 1.2 本期演进范围与安全红线

| 阶段 | 核心目标 | 交付模块 |
| --- | --- | --- |
| **P6-02（极简交互 + 有界 Pilot Agent + 平台模型管理）** | 降低操作门槛，建立有界工具调用编排与平台级模型管理 | ① 浮标主入口 + 多场景直达 + Composer 极简化；② Go 原生有界 Pilot Agent（意图路由 + 上下文重附 + 有界 ReAct 元数据补齐 + AST 自修复）；③ `@` 快捷提及与 Monaco 内联 Diff；④ `/platform` 平台管理员专属大模型管理 UI |
| **P6-03（执行诊断 + 语义层 + 工单预审）** | 提升复杂多表准确率并打通 DBA 治理闭环 | ① `optimize` 执行计划诊断；② 指标契约 + 目录注释 + 已审批报表 SQL 轻量 RAG；③ `M07` 变更工单 AI 风险预审 |

**安全红线（不可突破）**：不自动执行 SQL；不在工作台直接执行 DDL/DML；不外发业务结果行、数据库凭据或连接串；大模型配置仅对平台管理员开放；审计 `AI_ASSIST` 不记录提示词与 SQL 正文。

---

## 2. UI 与交互详细设计（浮标呼出 + Composer 极简化）

沿用 A2 数据编辑室视觉令牌（`--db-*`）与「浮标点击呼出 + 右侧 720px 停靠面板」主形态，不新造第二套对话窗口。打开助手进入**双工作区**：自动触发现有「收起脚本区」，左侧编辑器/结果与右侧 720px 助手并排；关闭后恢复用户此前的脚本区状态（决策 5）。

### 2.1 呼出入口协同：浮标为主，痛点直达

| 入口 | 触发方式 | 视觉与交互 | 拉起面板后的行为 |
| --- | --- | --- | --- |
| **右下角浮标（主入口）** | 鼠标点击 / `Cmd+I`（Win 为 `Ctrl+I`） | 保持 56px 圆形（`--db-action-primary`）。悬停显示 `SQL 助手（⌘I）`；当前标签存在未处理执行报错时，外圈显示 2px `--db-status-danger` 轻提示环；展开面板后浮标隐藏。 | 恢复最近活跃会话；若存在未读报错，则以隐式上下文携带报错摘要（界面不显示 Chip）。 |
| **执行报错条直达** | 点击查询报错条右侧「AI 修复」按钮 | 轻量幽灵按钮（`Sparkles` 图标），仅在查询失败且具 `ai.use` 时出现。 | 展开面板，隐式携带当前 SQL 与报错信息，传入显式意图 `fix`，聚焦输入框。 |
| **编辑器选区悬浮条** | 在 `SqlMonaco` 选中非空 SQL 浮现 | 选区上方紧凑胶囊（高 30px），仅放 **解释 / 优化 / 问 AI** 三个微动作；取消选区即消失。 | 展开面板，隐式携带选区与显式意图（界面不显示 Chip）。 |
| **EXPLAIN 面板直达** | 点击 `ExplainPlan.vue` 顶栏「AI 诊断」 | 与刷新按钮并列，有执行计划时可用。 | 展开面板，隐式携带当前执行计划摘要，传入显式意图 `optimize`。 |

### 2.2 Composer 底栏极简重构（消除过度设计）

对现版 `CopilotPanel.vue` Composer 做减法，用户只需**“直接输入问题 → 回车”**：

| 改造项 | 原设计（偏重） | v3 极简方案 | 简化收益 |
| --- | --- | --- | --- |
| **任务模式下拉框** | 底栏常驻 `<select> 自动/生成/解释/纠错` + `当前：xxx` 文字 | **彻底移除下拉框**。意图分类由 Pilot Agent 自动完成；高阶用户可在输入框键入 `/fix` `/explain` `/optimize` 手动指定。 | 消除提问前的手动选模式负担。 |
| **目标库与上下文中 Chip** | Composer 顶部固定占 2 个常驻 Chip，选区/报错/对象时再出现动态 Chip | **全部移除**：面板与 Composer 均不展示目标、库、方言，也不展示选区/报错/对象 Chip。目标与上下文由 Agent 在内部读取，用户无需感知或手动附加。 | 输入区完全干净，避免“先选上下文再提问”的负担。 |
| **查看本次上下文按钮** | 常驻在 Composer 芯片区末尾 | **移出 Composer**；仅在每条助手消息底部保留只读的「读取详情」入口（展示实际选中的上下文源、提示词版本与字节数）。 | 保持日常对话清爽，同时保留合规追溯。 |
| **发送与停止按钮** | 流式期间「停止」与「发送」并排显示 | **原地二合一图标按钮**：常态为「发送」箭头，流式生成中变为「停止」方块。 | 底栏元素极简，视觉焦点唯一。 |

**重构后的 Composer 仅保留 2 个底栏交互位**：
- **中部多行输入框**：占位文案 `直接提问，输入 @ 引用表或指标，/ 切换指令…`，回车发送、`Shift+Enter` 换行。
- **底部工具栏（左 1 + 右 1）**：
  - 左侧：**模型轻量胶囊**（如 `DeepSeek ▾`，列出平台已启用的供应方；仅 1 个时纯文本展示）。
  - 右侧：**发送 / 停止二合一主按钮**。
- 不再提供 `+` 批量附加菜单、附件 Chip 行与目标展示；上下文完全由 Agent 根据意图读取。

### 2.3 关键辅助交互：`@` 提及与内联 Diff 预览

- **`@` 快捷提及浮层（`CopilotMentionPopover`）**：输入 `@` 呼出 360px 浮层，分「表/视图」「官方指标」「已审批报表」三组，支持 `↑/↓/Enter/Esc` 键盘操作；物理表上限 8 个，语义引用上限 4 个。原 `CopilotObjectPicker` 保留在 `+` 菜单的「批量选择对象」入口中。
- **编辑器内联 Diff（`SqlDiffOverlay`）**：点击助手消息的「对比并应用」后，在工作台编辑区原位切换为 `Monaco DiffEditor`（左原 SQL / 右建议 SQL），顶栏提供「确认应用（保留 `Cmd/Ctrl+Z` 撤销栈）」「新标签打开」「取消」；应用后仅提示审阅，**不触发 `/query/execute`**；只读脚本禁用直接应用。
- **Agent 步骤极简提示**：流式输出前若经过意图路由、工具补表或 AST 自修复，消息顶部仅展示一行可折叠进度条（如 `已识别意图：生成 SQL → 自动补齐 orders / users 结构 → AST 校验通过`）。

---

### 2.4 双工作区布局（决策 5）

打开助手时布局从 `normal` 进入 `dual`，关闭时恢复，不新造第二套窗口：

```
normal： [脚本区 | 编辑器 + 结果]
dual  ： [脚本区(自动收起) | 编辑器 + 结果 | SQL 助手 720px]
```

| 项 | 规则 |
| --- | --- |
| 自动收起 | 打开助手时若脚本区处于展开状态，**复用现有「收起脚本区」动作与动画**；若已收起则不重复触发 |
| 关闭恢复 | 关闭助手后保持用户离开时的脚本区开合状态，**不强制展开**，避免抢布局 |
| 面板定位 | 助手从覆盖层改为布局内的停靠列（`display:flex`），不再绝对定位遮挡编辑器 |
| 宽度 | 默认 `min(42%, 760px)`，范围 560–900px；编辑器保底 520px；中缝 8px 可拖拽（鼠标 + 键盘 ←/→ 16px），比例记忆 |
| 断点 | ≥1280px 并排双栏；<1280px 助手浮层并自动收起脚本区；<1024px 全屏 sheet |
| 结果区 | 与编辑器保持现有上下分栏，不因助手打开而改变结构 |

组件影响：`SqlWorkspace` 增加 `normal/dual` 布局状态与 flex 容器、复用 `showResources` 收起动作、实现中缝拖拽与比例持久化；`CopilotPanel` 去掉自身绝对定位与阴影，改为普通 flex 列。

## 3. Pilot Agent 框架详细设计（含架构选型评估）

### 3.1 架构选型评估：人工状态机 vs 有界 ReAct vs 外部 Agent 框架

先厘清两个容易混淆的概念：**ReAct（Reasoning + Acting）是一种编排模式**，而 LangGraph / CrewAI / Eino / ADK-Go 是**第三方编排框架**。结合 DBHub 现状（Go 1.26.9、`net/http`、全量 `vendor` 离线构建、强 RLS 与 AST 门禁），评估结论如下：

| 对比维度 | 纯人工固定流水线 | 开放式自由 ReAct | 外部 Agent 框架（LangGraph / Eino 等） | **推荐方案：Go 原生状态机 + 有界 ReAct** |
| --- | --- | --- | --- | --- |
| **用户不选表时的补齐能力** | 弱（漏选表容易猜错字段） | 强（自主多步找表） | 强 | **强（最多 2 步只读元数据 Tool-Calling 自主找表）** |
| **安全与权限边界** | 极高 | 较难收敛（易受提示词注入循环探查） | 中（需额外封装 DBHub RLS/审计适配） | **极高（工具集硬编码只读、强绑定当前用户权限与步数上限）** |
| **响应延迟与成本** | 最低（1 次调用） | 不可控（常达 4–6 轮 / 15–30s） | 取决于图结构 | **可控（常态 1 次，缺表/自修复上限 3 步）** |
| **与 DBHub 工程栈契合度** | 极高 | 中（部分国产代理模型 `tool_calling` 稳定性不一） | 低（引入 Python 服务或大量 Go `vendor` 传递依赖） | **极高（零外部框架依赖，不支持 `tool_calling` 的模型自动降级）** |

**最终选型结论**：
1. **模式层：引入「有界 ReAct（Bounded Tool-Calling）」取代纯静态直透**——把 ReAct 严格收敛在「只读元数据/语义检索」与「AST 校验自修复」两个高价值环节，设置硬上限 `max_steps = 3`，不开放任意 SQL 执行。
2. **框架层：当前阶段（P6-02 / P6-03）不引入重型外部 Agent 框架**，在 `backend/internal/aiapi/agent/` 内用约 400–600 行纯 Go 代码实现轻量 `Engine + ToolRegistry + LoopGuard`；仅当未来演进到“异步多 Agent 协同 + 长时任务检查点恢复（Human-in-the-loop Checkpoint）”时，再评估引入 Go 原生图编排框架。

### 3.2 Agent 编排流水线（状态机 + 有界 ReAct 闭环）

```mermaid
flowchart TB
    Req["用户提问 + 工作台快照"] --> Router["1. Intent Router<br/>L1显式 / L2规则 / L3轻量路由"]
    Router --> CtxMgr["2. Context Manager<br/>指纹比对 · 四类重附 · Pinned防裁 · 24KB预算"]
    CtxMgr --> Loop["3. Bounded ReAct Loop (max_steps = 3)<br/>只读元数据工具: search_tables / get_schema / lookup_semantic"]
    Loop -->|上下文齐备| Gen["4. Structured Generator<br/>SSE 流式输出 + 严格 JSON 契约"]
    Gen --> Gate{"5. AST 校验门禁<br/>internal/sqlparse/copilot.go"}
    Gate -->|通过| Deliver["返回 ready 结果 + 落库 + AI_ASSIST 审计"]
    Gate -->|失败且修复次数=0| Repair["Bounded Self-Repair (上限1次)<br/>回喂确定性 AST 报错与真实字段"]
    Repair --> Gate
    Gate -->|二次失败| Reject["标记 rejected 并剥离 SQL"]
```

### 3.3 Stage 1：三级混合意图分类器（Intent Router）

| 层级 | 触发条件 | 判定逻辑与输出 | 耗时 |
| --- | --- | --- | --- |
| **L1 显式意图** | 携带 `explicit_intent`（来自报错条、选区悬浮条、EXPLAIN 按钮或 `/指令`） | 直接采信，跳过分类器。 | `0 ms` |
| **L2 确定性规则** | 未指定显式意图但存在明确信号 | 含 `error_message` → `fix`；含 `explain_plan` → `optimize`；输入为空但附带 SQL → `explain`。 | `< 1 ms` |
| **L3 轻量路由** | 常规自由文本或多轮追问 | 调用平台指定的路由模型（未配置则复用当前模型），输出严格 JSON（`max_tokens=256`，超时 `5s`）：`{intent, needs_schema_lookup, missing_entities[], needs_sql_refresh}`；超时自动降级，不阻塞主请求。 | `200–500 ms` |

### 3.4 Stage 2：上下文生命周期与“重新附带（Re-attach）”机制

针对多轮对话中最常见的“编辑器已改写、追问新表、滑窗裁掉早期 DDL、切换目标库”四类漂移问题，`Context Manager` 每轮基于工作台快照计算 `SHA-256` 指纹并与上一轮 `context_meta` 比对，执行四类重附策略：

| 场景 | 检测依据 | 服务端重新附带（Re-attach）策略 |
| --- | --- | --- |
| **编辑器 SQL 变更重附** | `editor_sql_hash` 或 `selection_hash` 与上轮不同 | 放弃历史消息里的旧 SQL，在本轮显式注入最新 SQL 并标注 `[最新编辑器正文已更新，以此为准]`。 |
| **追问缺表自动重附** | L3 路由识别出 `missing_entities`，或 `parse_sql_refs` 从新 SQL 解析出未附带的表，或有界 ReAct 触发 `search_tables` | 在当前连接与用户权限范围内重新拉取目标表 DDL 并附带；合计超 8 表时按「本轮提及 > 显式 `@` > LRU」淘汰最久未用表。 |
| **滑窗裁剪防失忆重附（Pinned Context）** | 对话超 12 轮或 24KB 触发 `history_truncated=true` | 将「当前活跃物理表 DDL + 显式 `@` 指标口径 + 最新一版基准 SQL」固定为 **Pinned Context**，每轮置于历史滑窗之前重新注入，永不被裁剪。 |
| **目标库切换硬重置** | `connection_id` 或 `database` 与上轮不一致 | 立即清空旧目标库 Pinned DDL，强制按新库重新拉取结构，并通过 `event: meta` 返回 `target_switched: true` 通知前端展示上下文切换分割线。 |

**24 KB 预算槽位分配**：系统提示词 `3 KB` → Pinned 表结构与索引 `8 KB` → 语义指标与报表范例（P6-03）`6 KB` → 滚动历史（最多 12 轮）`7 KB`。

### 3.5 Stage 3：有界 ReAct 工具集与模型兼容降级

在 `backend/internal/aiapi/agent/tools.go` 中定义强类型只读工具接口，**所有工具调用必须透传当前请求 `ctx`（含 `workspace_id`、`user_id` 与连接权限）**：

- `search_tables(keyword, limit=10)`：在当前连接与数据库内按表名/注释模糊检索有权访问的表清单。
- `get_table_schema(tables[])`：复用 `queryapi/copilot_metadata.go` 拉取列定义、注释、主键与索引（受单轮 8 表总上限约束）。
- `lookup_semantic(keyword, limit=4)`：（P6-03）检索当前空间有权查看的 `MetricCatalog` 指标与 `M01` 已审批报表范例。

**执行护栏与降级策略**：
- **硬步数与总耗时上限**：ReAct 工具轮次上限 `max_steps = 2`（叠加最后 1 次 AST 自修复，单次请求全链路最多 3 轮内部交互），总超时受供应方 `timeout_seconds` 约束。
- **能力降级**：当所选供应方在平台配置中关闭 `supports_tools`（或上游返回不支持 `tools` 参数）时，Engine 自动退化为「L3 路由 `missing_entities` 预拉取 + 单次生成 + AST 自修复」确定性流水线，保证所有 OpenAI 兼容模型均可用。

### 3.6 Stage 4–5：AST 校验门禁与有界自修复

模型生成 SQL 后，服务端立即运行 `internal/sqlparse/copilot.go` 五项校验（单条、只读、物理表白名单、字段/别名作用域、只读函数白名单）。若首次失败，通过 SSE 发送 `event: step`（`stage="repairing"`），将确定性 AST 报错与该表真实列清单回喂模型触发 **最多 1 次静默修正**；二次仍失败则严格返回 `rejected` 并剥离 `sql`。

---

## 4. 大模型管理 UI 与后端治理设计（仅平台管理员）

大模型 API Key 与上游端点属于平台级高敏基础设施配置。遵循 DBHub「平台管理（`/platform`）与工作空间业务严格分离」原则，**大模型配置页面仅开放给平台管理员（`is_platform_admin=true`），工作空间及普通成员不提供任何模型配置或管理入口**。

### 4.1 平台管理页面：`/platform` →「AI 模型供应方」

在现有 `PlatformView.vue` 的 `PageCategoryTabs` 中新增 `ai-providers` 分类页（`PlatformAIProvidersView.vue`），仅平台管理员可见可访问；非平台管理员直达 API 返回 `40300`。

#### 页面结构与交互

1. **顶部概览与操作条**：
   - 展示：已启用供应方数（上限 `8` 个）、当前平台默认对话供应方、当前意图路由模型（可选，未指定则默认复用对话模型）。
   - 右侧主按钮：**新增模型供应方**（达 8 个上限时禁用并提示）。
2. **供应方列表表格**：

| 列名 | 展示与交互规则 |
| --- | --- |
| **供应方名称与 ID** | 显示 `label` 与等宽 `id`；默认项带 `默认` 标签，路由项带 `路由` 标签；来自环境变量 `DBHUB_AI_PROVIDERS` 的行带 `环境变量托管` 只读徽标。 |
| **模型与协议** | 模型名称（如 `deepseek-chat`、`kimi-k2`）+ 协议（`OpenAI 兼容`）。 |
| **接口地址** | 仅展示 `https://host/path`，严禁显示查询串或内嵌凭据。 |
| **能力与健康状态** | 状态灯（`已启用 / 已停用 / 探测异常`）+ 能力徽标（`流式`、`JSON`、`Tools`）+ 最近连通性测试耗时（如 `380 ms`）。 |
| **操作** | **测试连通**、**设为默认**、**编辑**、**启停**、**删除**（二次确认；环境变量托管项仅允许「测试连通」，其余禁用并提示通过部署环境变量维护）。 |

3. **新增 / 编辑抽屉（`AIProviderDrawer.vue`，宽 520px）**：
   - **基础配置**：
     - 供应方 ID（新建必填，正则 `^[a-z0-9][a-z0-9-]{0,31}$`，创建后只读）。
     - 显示名称（`label`）与模型名称（`model`）。
     - Base URL（强制校验 `https://`，禁内嵌账号与查询串，服务端防 SSRF 拦截云元数据地址）。
     - API Key（密码输入框；**编辑时留空表示保持原密钥不变，接口永不回传明文，仅展示掩码 `••••xxxx`**）。
   - **高级与角色配置（默认折叠）**：
     - 单次超时（`10–120s`，默认 `60s`）、最大输出 Token（`256–8192`，默认 `2000`）。
     - 能力开关：`支持 SSE 流式`、`支持 json_object`、`支持 Tool Calling（用于有界 ReAct 自动补表）`。
     - 角色勾选：`设为平台默认对话供应方`、`设为 Agent 意图路由模型`。
   - **底部栏**：左侧 **测试连通性**（对当前草稿或已存项发起受控合成探测，实时返回耗时与三项能力兼容性结果，报错仅返安全摘要不泄露密钥），右侧 **取消 / 保存**。

### 4.2 工作台侧消费方式与后端动态热加载

- **工作台零配置消费**：拥有 `ai.use` 权限的用户打开 Copilot 面板时，前端通过既有 `GET /api/v1/ai/status` 获取平台已启用的供应方展示列表（仅含 `id / label / model / is_default`，不含端点与密钥），默认选中平台默认项，多模型时可在 Composer 左下角轻量胶囊切换。
- **加密存储与热更新**：API Key 经 `backend/pkg/crypto` 加密后存入 `sys_ai_providers.api_key_ciphertext`；`aiapi.ProviderRegistry` 合并环境变量（只读高优）与数据库启用项，平台保存或启停后立即刷新缓存（多副本下辅以 30 秒 TTL 或 Redis 广播），无需重启服务；全量写操作与测试记入平台审计（`AI_PROVIDER_CREATE/UPDATE/DELETE/TEST`，严禁记密钥）。

---

## 5. API 接口契约设计

统一认证：`Authorization: Bearer <token>`；工作台接口带 `X-Workspace-ID`；Cookie 写操作带 `X-DBHub-CSRF: 1`。平台接口严格校验 `is_platform_admin=true`。

### 5.1 Pilot Agent 与工作台接口（权限：`ai.use`）

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `POST` | `/api/v1/ai/chat/stream` | SSE 流式对话。请求体新增：`explicit_intent?`、`editor_sql?`、`explain_plan?`、`semantic_refs?[]`。SSE 新增 `event: step`（`{stage: "routing"|"tool_call"|"generating"|"validating"|"repairing", label}`）；`event: meta` 新增 `resolved_intent`、`context_sources[]`、`context_bytes`、`reattached_reasons[]`、`target_switched`。 |
| `GET` | `/api/v1/ai/context/suggestions` | `@` 提及检索（`connection_id`、`database`、`q`、`limit`），返回 `{tables[], metrics[], reports[]}`，按当前空间与用户权限过滤。 |
| `POST` | `/api/v1/ai/messages/{message_id}/feedback` | 记录采纳与质量反馈：`{action: "applied_diff"|"copied"|"thumbs_up"|"thumbs_down", reason?}`。 |
| `POST` | `/api/v1/tickets/ai-review` | （P6-03）变更工单 AI 风险预审，需 `ai.use` + 工单权限。 |

### 5.2 平台大模型管理接口（仅平台管理员）

| 方法 | 路径 | 请求 / 响应要点 |
| --- | --- | --- |
| `GET` | `/api/v1/platform/ai/providers` | 返回平台所有供应方（合并环境变量只读项与数据库项），仅含 `has_api_key` 与 `api_key_mask`。 |
| `POST` | `/api/v1/platform/ai/providers` | 新建供应方（HTTPS 校验、总数 ≤ 8、加密落库），写审计 `AI_PROVIDER_CREATE`。 |
| `PATCH` | `/api/v1/platform/ai/providers/{id}` | 更新配置（`api_key` 为空不覆盖；环境变量项返回 `40300`），支持启停与 `is_default` / `is_router` 切换，写审计 `AI_PROVIDER_UPDATE`。 |
| `DELETE` | `/api/v1/platform/ai/providers/{id}` | 删除数据库供应方（环境变量项返回 `40300`），写审计 `AI_PROVIDER_DELETE`。 |
| `POST` | `/api/v1/platform/ai/providers/test` | 受控连通性探测（支持未保存草稿或已存 `id`），返回 `{ok, latency_ms, supports_json, supports_stream, supports_tools, message}`，写审计 `AI_PROVIDER_TEST`。 |

---

## 6. 数据库模型与迁移设计（迁移 `0109`）

沿用迁移规范，不改写 `0001`–`0108`，新增 `backend/internal/db/migrations/0109_ai_copilot_platform_and_feedback.sql`：

```sql
-- 0109：平台级 AI 模型供应方表（仅平台管理员访问）与消息采纳反馈表。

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
```

---

## 7. 实施拆分与验收标准

### 7.1 任务拆分与代码影响清单

| 批次 | 内容 | 核心涉及文件 |
| --- | --- | --- |
| **P6-02 / A1** | 迁移 `0109`、平台供应方加密仓储与动态 `ProviderRegistry`、平台管理员接口 | `backend/internal/db/migrations/0109_*.sql`、`backend/internal/db/ai_provider_repo.go`、`backend/internal/aiapi/registry.go`、`backend/internal/adminapi/ai_providers.go`、`backend/internal/server/router.go` |
| **P6-02 / A2** | Go 原生 Pilot Agent（三级路由、四类上下文重附与 Pinned 防裁、有界 ReAct 只读工具循环、AST 1 次自修复、`event: step`） | `backend/internal/aiapi/agent/`、`backend/internal/aiapi/chat.go`、`backend/internal/queryapi/copilot_metadata.go`、`backend/internal/sqlparse/copilot.go` |
| **P6-02 / A3** | 前端 `/platform` 平台管理员大模型管理 UI 与抽屉 | `frontend/src/views/governance/PlatformView.vue`、`PlatformAIProvidersView.vue`、`AIProviderDrawer.vue`、`frontend/src/api/aiAdmin.ts` |
| **P6-02 / A4** | 前端 Composer 极简重构、多入口联动、`@` 提及浮层、`SqlDiffOverlay` 与步骤提示条 | `frontend/src/views/query/components/CopilotFab.vue`、`CopilotPanel.vue`、`CopilotMentionPopover.vue`、`SqlDiffOverlay.vue`、`SqlMonaco.vue`、`ExplainPlan.vue`、`useCopilotChat.ts` |
| **P6-03 / S1–S3** | `optimize` 诊断卡片、语义层轻量 RAG（`M05`/`MetricCatalog`/`M01`）与 `M07` 工单 AI 风险预审 | `backend/internal/aiapi/semantic.go`、`backend/internal/ticketapi/`、`frontend/src/views/ticket/TicketView.vue` |

### 7.2 核心验收标准（承接既有 `T-CP1`–`T-CP7`）

| 验收编号 | 验收项 | 通过标准 |
| --- | --- | --- |
| **T-CP13** | 双工作区布局 | 打开助手自动收起脚本区、助手改为布局内停靠列、编辑器自适应且无横向滚动；关闭后恢复原开合状态且不强制展开；拖拽宽度刷新后保持；1280/1024 断点符合规则。 |
| **T-CP8** | Composer 极简化与多入口 | 底栏仅保留模型胶囊与发送/停止 2 个交互位；无模式下拉框、无上下文 Chip、不展示目标/库、无 `+` 批量附加菜单；浮标、报错条、选区悬浮条、`Cmd/Ctrl+I` 与 EXPLAIN 入口均准确联动同一面板。 |
| **T-CP9** | Agent 路由、重附与有界 ReAct | 自由提问自动识别意图；不手动选表时通过有界 ReAct（≤ 2 步）自动补齐表 DDL，不支持 `tools` 的模型平稳降级；改写编辑器 SQL、超 12 轮裁剪与切换目标库均正确触发重附或硬重置。 |
| **T-CP10** | AST 有界自修复与内联 Diff | 首次生成触发字段/语法 AST 失败时，静默完成最多 1 次修正并输出 `ready`；点击「对比并应用」在原位展示 Monaco Diff，应用后可一键撤销且 `/query/execute` 请求数为 0。 |
| **T-CP11** | 平台管理员大模型管理 UI | 仅平台管理员可见 `/platform`「AI 模型供应方」分类页，支持增删改、启停、默认/路由切换与在线连通性测试；编辑不回显明文 API Key；环境变量托管项只读；普通用户与空间管理员访问接口返回 `40300`。 |
| **T-CP12** | 语义检索权限隔离与审计 | `@` 提及与自动语义检索严格受当前空间与用户权限约束，不跨空间泄露对象、指标或报表；`AI_ASSIST` 与 `AI_PROVIDER_*` 审计不含正文与密钥。 |
