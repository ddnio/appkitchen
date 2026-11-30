# AppKitchen HTTP 与事件契约

> 对外产品名：**AppKitchen**（简称 **Kitchen**）；与 `httpapi/platform.go`、`engine/types.go`、`web/src/types.ts` 保持同步。  
> *(Session Cookie 名 `appkitchen_session` 及内部协议字段保持向后兼容不变。)*

## 1. 认证与健康检查

| 方法与路径 | 说明 | 认证 |
|---|---|---|
| `GET /api/health` | 返回 `ok`, `llm_configured`, `model_fast`, `model_strong`, `react_ready` | 公开 |
| `GET /api/auth/me` | 查询当前登录用户（含 `role`）、待认领游客项目数与今日积分额度 `quota`（支持游客按 IP 哈希计额） | Cookie / 游客 |
| `GET /api/site` | 公开站点配置：`registration_mode`、`guest_generation`、`daily_credit_quota`、`guest_daily_credit_quota`、`home_examples` | 公开 |
| `POST /api/auth/register` | 注册并签发 `appkitchen_session`（`HttpOnly; SameSite=Lax`） | CSRF Origin 校验 + IP 限流 |
| `POST /api/auth/login` | 登录并签发 Session Cookie | CSRF Origin 校验 + IP 限流 |
| `POST /api/auth/logout` | 注销 Session、清 Cookie 并断开对应 SSE 流 | Cookie + CSRF |
| `POST /api/auth/claim` | 将游客 `X-Owner` 项目认领到当前账号 | Cookie + CSRF |

## 2. 项目、运行与 Plan Gate

| 方法与路径 | 说明 |
|---|---|
| `GET /api/projects` / `POST /api/projects` | 列表（含 `published` 公开展示）/ 创建项目（默认 `react`） |
| `GET/PATCH/DELETE /api/projects/{id}` | 详情（含 `state.pending_plan`）/ 重命名 / 删除（先 drain 在途视觉任务） |
| `POST /api/projects/{id}/clone` | 复制已有/公开项目到当前用户工作台 |
| `POST /api/projects/{id}/runs` | 发起运行（`source`: `chat`/`chip`/`clarify_answer`/`plan_approve`；支持 `plan_gate`/`auto_plan`/`concept_id`/`theme_*`/`edited_features`；额度超限返回 `429 quota_exceeded` / `429 too_many_concurrent_runs`，全站总闸返回 `503 capacity_exhausted`，游客禁止构建返回 `403 login_required`，无效澄清返回 `409 clarify_not_pending`） |
| `POST /api/projects/{id}/stop` | 中止当前运行 |
| `GET /api/projects/{id}/events` | SSE 实时事件流（支持 `Last-Event-ID` 断点续传与心跳） |
| `GET /api/projects/{id}/events/list` | 历史事件列表 |
| `GET /api/projects/{id}/plans/{runId}/concepts/{conceptId}/image` | 鉴权读取概念参考图（优先 `.jpg`，兼容 `.png`，禁止 `?owner=`，`Content-Type` 基于魔数检测 + `nosniff`） |

## 2.5 Admin 管理端（`/api/admin/*`，仅 Cookie Session + `role=admin` + CSRF）

| 方法与路径 | 说明 |
|---|---|
| `GET /api/admin/overview` | 今日运行数/成功率、积分与估算美元成本、Token/生图统计、活跃/总用户、全站总闸使用率 |
| `GET /api/admin/users?q=&page=&limit=` | 用户分页搜索（角色、状态、今日用量/个人上限、项目与发布数、最近登录） |
| `PATCH /api/admin/users/{id}` | 修改 `status` / `role` / `daily_quota`（禁自封自降、禁删最后管理员，封禁即删全部 Session，同事务审计） |
| `POST /api/admin/users/{id}/grant` | 赠送今日积分（1..10000，写负 `cost` 流水 + 审计） |
| `POST /api/admin/users/{id}/reset-password` | 重置一次性随机临时密码、撤销全部 Session + 脱敏审计 |
| `GET /api/admin/runs?subject=&day=&outcome=&page=&limit=` | 运行与用量流水列表（Token、生图、美元、积分、耗时、结果） |
| `GET /api/admin/settings` / `PATCH /api/admin/settings` | 读写站点额度与注册模式（env 锁定项只读，未锁定项实时生效） |
| `GET /api/admin/models` / `PATCH /api/admin/models` | 读写模型网关、模型槽位（fast/strong/image）与 USD 费率表；env 配置了网关或 Key 时锁定连接组只允许改模型名与费率；DB Key 采用 AES-256-GCM 加密（AAD 绑定 `base_url`），改 URL 强制重填 Key，保存后经 `llm.Provider` 原子热生效 |
| `POST /api/admin/models/test` | 管理员测试网关连接（10次/分限流、拨号级私网 IP 拦截防 SSRF、改 URL 禁复用已存 Key、禁跟随重定向、仅返回脱敏状态与延迟） |
| `GET /api/admin/showcase` | 展示厅模式、全部已发布项目治理列表（含 `needs_review` 标示）与自定义 `home_examples` |
| `PUT /api/admin/showcase/mode` | 切换展示厅模式：`curated`（仅展示精选且版本未变更项目）或 `open`（排除隐藏项，精选置顶） |
| `PUT /api/admin/showcase/{projectId}` / `DELETE` | 设精选/隐藏（精选支持 `expected_version` 防版本竞争，冲突返回 `409`），或恢复默认 |
| `PUT /api/admin/showcase/reorder` | 原子批量调整精选 `rank`（绝不修改 `pinned_version_n`，不误批待复核版本） |
| `POST /api/admin/showcase/{projectId}/takedown` | 管理员强制下架（取消发布 + 清 `live_*` 数据 + 标记 `hidden`） |
| `POST /api/admin/showcase/{projectId}/reset-data` | 一键重置演示应用 `live_<slug>` 数据回到发布版本 `seed_json` |
| `PUT /api/admin/showcase/examples` | 在线更新首页快捷示例提示词（≤ 8 条，`null` 恢复内置默认） |
| `GET /api/admin/audit?page=&limit=` | 管理员只读审计日志 |

### PendingPlan 与 Concept 状态枚举（前后端共享契约）

* `PendingPlan.concepts_status`：`pending` | `ready` | `failed`
* `PlanConcept.image_status`：`pending` | `ready` | `failed` | `disabled`
* `PlanConcept.image_prompt`：仅后端内部保留（JSON `json:"-"`），绝不下发给前端。
* 视觉自定义事件（`agent: "planner"`）：`concepts_ready`、`concepts_failed`、`concept_image_ready`、`concept_image_failed`。

## 3. 版本、预览、数据与发布

| 方法与路径 | 说明 |
|---|---|
| `GET /api/projects/{id}/versions/{n}` | 版本详情（spec、验收报告、截图元信息） |
| `GET /api/projects/{id}/versions/{n}/code` / `files` | 源码 / 多文件树 |
| `POST /api/projects/{id}/versions/{n}/doc-ticket` | 签发短期预览票据 |
| `GET /api/projects/{id}/versions/{n}/doc` | 按票据渲染编译产物（iframe 加载；编译失败返回 `422` 并经 `postMessage` 上报给宿主预览页支持一键修复） |
| `GET /api/projects/{id}/versions/{n}/screenshot` | 版本验收截图（桌面 `d1280` / 移动 `m375`） |
| `POST /api/projects/{id}/versions/{n}/restore` | 回滚到指定版本 |
| `GET/DELETE /api/projects/{id}/data...` | 读写/重置项目数据集合 |
| `POST/DELETE /api/projects/{id}/publish` | 发布（支持可读自定义 `slug` 与原子迁移）/ 取消发布 |
| `GET /api/published/{slug}` | 公开展示项目元数据 |
| `GET /app/{slug}` / `/doc` / `/screenshot` | 公开发布页、编译文档与公开首屏截图 |
| `/api/db/{app}/{coll}` / `/{rid}` / `/_batch` / `/_query` | 应用运行时 SQLite 数据接口（支持事务条件 `/if` 与原子自增 `/inc`） |
