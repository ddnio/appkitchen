# AppKitchen 架构总览

> 权威架构索引（受 Git 管理）。产品名：**AppKitchen**（简称 **Kitchen**）。  
> 当前版本：`v2.0`（多文件 React 编译引擎、按需隔离 npm 包缓存、美元积分额度、`/admin` 管理后台、展示厅治理与 Docker 生产加固）

## 1. 系统分层

```text
web/ (React 19 + Vite + Tailwind)
  ├── 首页双态外壳（未登录 Landing / 已登录 Dashboard + 积分余额徽标 + 精选展示厅 + 免费复制改造 CTA）
  ├── /p/:id 工作区（SSE 实时事件流、Plan Gate 视觉概念选择、单次消耗积分展示、Follow Agent、预览/代码/数据/版本/验收，含 iframe 422 编译失败 postMessage 一键修复）
  ├── /explore/:slug 公开展示浏览页（零死胡同返回首页或零积分「复制改造 · 免费」）
  └── /admin 管理后台（React.lazy 独立分包：概览、用户与额度、运行记录、站点与模型热配置、展示厅与示例、审计日志）
        │ HTTP + SSE + HttpOnly Session Cookie / 游客 X-Owner
        ▼
httpapi/ (Go net/http ServeMux)
  ├── 认证与安全边界：PBKDF2-HMAC-SHA256 (210k 轮)、HttpOnly SameSite=Lax + COOKIE_SECURE、CSRF/Origin 校验、TRUSTED_PROXIES（Docker 固定桥接网关 172.30.0.1）、usr_* 隔离
  ├── 额度与运行控制：美元微美元计费（1 积分=$0.01，注册用户默认 100/天，游客默认 0/天 需登录构建）、主体并发上限、全站总闸（含在途预估）、/api/site、/api/projects、/runs、/stop、/events
  ├── 管理与展示厅治理：/api/admin/*（Cookie-only + 写事务内 Session 复验 + 同事务审计）、AES-256-GCM 加密模型热配置、展示厅 curated/open & 原子排序
  ├── 预览与发布：HMAC /doc-ticket、CAS 编译缓存 (BuildCache)、/app/{slug} 不可变发布、公开截图与 og:image
  └── 应用数据 API：/api/db/{app}/{coll}、/_batch 事务批处理、/_query 服务端过滤排序（live_* 每 IP 60次/分限流 + 8KB/2000条上限）
        │
        ▼
platform/runner/ (并发调度与生命周期)
  ├── 项目级串行锁 + Turn 生命周期 + SSE 广播 + 原子 FinishRunWithUsage 结算 + 崩溃恢复 (RecoverRuns)
  ├── llm.Provider 原子快照注入（热切模型/费率不打断在途运行）
  └── 异步 Plan Gate 视觉构思 (visuals.go)：
        ├── 通用 Ideator (LLM) -> 服务端确定性补全 3 色系差异 (DiversifyConceptThemes)
        ├── 全局并发上限 2 路 (imageSem) + c1 主推优先调度 + AddRunUsage 纯 SQL 增量计费
        └── 上游 PNG 落盘转 JPEG (.jpg, q=82, 白底合成 + 4096/16M 像素上限)，方案消费/替换/删项目自动清理
        │
        ▼
engine/ (多 Agent 编译与验收引擎)
  ├── orchestrator/：路由、自动 Plan Gate (auto_plan)、单步/全量构建、多文件流式断线续传（必检 src/App.tsx）、增量补丁恢复
  ├── agents/：Leader / Planner / Engineer / Ideator 提示词与结构化 Schema
  ├── design/：10 套 WCAG 主题预设（7 视觉色系）、6 套 Archetype 布局原型
  ├── bundle/：多文件 React/TSX + Tailwind v4 sidecar + esbuild 亚秒级编译（默认引擎）
  │     └── 隔离按需 npm 依赖缓存 (data/pkg-cache/pkgs/)：按包独立目录、核心运行库单例解析 (react/react-dom/lucide-react/recharts)、跨目录直接 peerDependencies 解析、禁用 Node 内置模块、支持 PKG_CACHE_MAX_MB 总量上限（默认 512 MiB）
  ├── llm/：Chat/Stream(include_usage)/Structured + PricingTable + Provider + SafeHTTPClient(拨号级私网 IP 拦截，放行 TUN 198.18.0.0/15) + OpenAIImageClient
  └── checker/chromecheck/ + engine/verifier/：Headless Chrome L1–L7 视觉对比度与交互验收（CHROME_NO_SANDBOX 默认关闭 SwiftShader，按需通过 CHROME_ALLOW_SWIFTSHADER=true 开启软件 WebGL）、双端预填数据截图
        │
        ▼
store/sqlitestore/ (SQLite 持久化)
  └── users(role/status/daily_quota)、sessions、projects、versions、events、records、reserved_slugs、usage_ledger、admin_audit、site_settings、model_settings、showcase_entries
```

## 2. 关键不变量

1. **认证与命名空间隔离**：`usr_*` 前缀严格保留给已验证 Session；任何未登录请求的 `X-Owner: usr_*` 与 URL `?owner=` 均返回 `403`。游客默认每日 `0 积分`（需登录才可构建/改造，展示厅免费浏览），管理员可在 `/admin` 按需开启游客试用额度。
2. **Plan Gate 零阻塞**：主方案文本立即可看、可编辑、可直接点「确认并开始编写」；视觉概念构思与 3 张参考图完全异步运行，用户确认、改需求或删除项目时立即取消并 drain 所有生图 goroutine。
3. **预览与发布隔离**：预览 iframe 通过短期 HMAC `/doc-ticket` 授权且与宿主隔离，支持按需 `wasm-unsafe-eval` / Pointer Lock / Gamepad / Fullscreen；公开发布使用独立 `live_<slug>` 数据命名空间与不可变编译产物。
4. **单源 Run Flags**：前端所有触发构建的入口（首屏直发、对话发送、澄清提交、中断重试）统一调用 `web/src/utils/planConcepts.ts` 中的 `buildRunFlags()`。
5. **动态包缓存隔离与运维**：按需安装的第三方 npm 包全部落盘到 `<data-dir>/pkg-cache/pkgs/`（不污染 `runtime/node_modules`），单包与总容量受配额保护（`PKG_CACHE_MAX_MB`）；清理缓存必须采用停机离线清空（`stop -> rm -rf ./data/pkg-cache -> start`），不影响已编译和已发布应用。
6. **容器与运行权限**：Docker 镜像以固定非 root 用户 `UID/GID 10001` 运行；Linux 宿主机挂载 `./data` 前需预先 `chown -R 10001:10001 ./data && chmod 700 ./data`。反向代理需关闭 SSE 缓冲并将 `TRUSTED_PROXIES` 设为实际代理网关（默认 Compose 网段为 `172.30.0.1`）。
