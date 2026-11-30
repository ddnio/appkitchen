# AppKitchen 关键技术与产品决策记录（ADR）

> 一条决策一行，按时间倒序追加；旧结论被推翻时注明替代关系。

- **2026-11-30**：项目全仓统一为 **AppKitchen**（简称 **Kitchen**，含 Go module `appkitchen`、二进制 `appkitchen-server`、数据库 `appkitchen.db`、主密钥 `APPKITCHEN_SECRET_KEY`、Compose 服务名与中英双语文档）；内部沙盒/iframe 通信协议名（`atoms-db` / `atoms-file` / `atoms-probe` / `atoms-doc/v1` / `window.atomsHarness`）刻意保持稳定。Docker 生产部署固定非 root `UID/GID 10001`、固定桥接网关（`TRUSTED_PROXIES=172.30.0.1`），并明确 `CHROME_ALLOW_SWIFTSHADER` 显式开关与 `PKG_CACHE_MAX_MB` 离线清缓存运维手册。
- **2026-11-30**：引入**约束质疑官（Constraint Skeptic）**常态红队审查，解除静态 npm 包白名单与人为沙箱/CSP 限制：改为按需隔离安装至 `data/pkg-cache/pkgs/`（单包/总量/产物上限保护 + 核心运行库单例解析 + 跨隔离目录自动解析直接 `peerDependencies`），放开 `wasm-unsafe-eval` / Pointer Lock / Gamepad / Fullscreen 能力，并由预览 iframe 将 422 编译失败经 `postMessage` 回传 `PreviewTab` 支持一键触发 AI 修复。
- **2026-11-30**：根据实测拍板调整游客默认积分 `15 → 0`（注册登录即赠每日 `100 积分`，游客免费浏览演示但需注册登录后才可构建/改造；管理员仍可在 `/admin` 按需开启游客试用额度）；同步加固多文件流式断线续传必带 `src/App.tsx` 入口检查与 `compileFix` `240s` 超时及失败不污染上下文。
- **2026-11-30**：Phase A 落地美元真实计费积分模型（`1 积分 = $0.01 USD`，默认注册用户 `100 积分/天`、游客 `15 积分/天`，按 `cost_usd_micros` 微美元精准入账，主体并发上限注册 2/游客 1，入口门槛免拦截首次合法 `plan_approve`/`clarify_answer` 且防重放，中途 Stop 按实际已用积分结算、流式无 usage 时按 `ceil(UTF-8 字节/3)` 含输入兜底，全站总闸含 30 积分在途预估与退款实耗，`FinishRunWithUsage` 单事务原子结算），开源协议定为 **MIT**。
- **2026-11-29**：生图主模型锁定最新 `gpt-image-2.6-flare`（`1536x1024`, `quality:"low"`，回退 `gpt-image-2.6-sunburst`，单次超时 `85s`、总截止 `115s`，超时不叠跑），全局并发上限收紧至 `2` 且 `c1` 优先，服务端落盘转 JPEG（`.jpg`, q=82，白底合成 + 4096/16M 像素上限）；**替代**短暂降级到 `gpt-image-1` 的方案（因画质不达标）。
- **2026-11-29**：Ideator 同色系冲突改由服务端 `DiversifyConceptThemes` 确定性修复（保留 `c1`，替换撞色 `c2`/`c3`），不再拒绝打回 LLM 重试，避免吃掉 25s 构思预算抬高失败率。
- **2026-11-29**：前端 `WorkspacePage` 全部 4 处运行入口统一收口到 `buildRunFlags()`，消除漏传 `auto_plan` / `plan_gate` 的重复分支。
- **2026-11-29**：权威架构、契约、决策与状态文档迁入受 Git 管理的 `docs/`，`.notes/` 仅存本地过程材料并分 `briefs/`、`reviews/`、`archive/`。
- **2026-11-29**：Plan Gate 视觉方案彻底通用化（AI Ideator + 异步并行生图 + 4 态诚实卡片 + 全跳过/自定义色板路径），删除全部硬编码品类正则与静态假线框图。
- **2026-11-29**：概念图接口强制 base64-only + `image.DecodeConfig` 校验，禁用上游 `url` 回源（防 SSRF）。
- **2026-11-29**：上线轻量真实账号系统（SQLite `users`/`sessions`、PBKDF2 210k 轮、HttpOnly Cookie、CSRF 校验、`usr_*` 命名空间强隔离）与哑光碳黑 UI、`/explore/:slug` 公开展示页。
- **2026-11-29**：React/TSX/Tailwind v4 通过 10/10 真实 LLM Golden Eval，切换为默认引擎（`DEFAULT_ENGINE = "react"`）。
- **2026-11-28**：引入 Headless Chrome L1–L7 视觉对比度验收、10 套 WCAG 主题预设、6 套 Archetype、事务型 `db.batch` v2（`/if`、`/inc`）与 HMAC `/doc-ticket` 预览鉴权。
