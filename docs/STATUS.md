# AppKitchen 当前状态与开发规范

> **单一真相源（Single Source of Truth）**：所有架构与接口变更均以 `docs/` 下的受控文档为准。  
> 产品名：**AppKitchen**（简称 **Kitchen**）。  
> 最后更新：2026-11-30

## 1. 当前状态

* **已完成里程碑**：
  * **核心构建引擎**：默认 React + Tailwind v4 多文件编译引擎、SQLite `db.batch` v2、Headless Chrome L1–L7 视觉与交互验收、轻量真实账号体系、通用 Plan Gate 视觉构思与概念图生成。
  * **美元积分额度与权限**：`1 积分 = $0.01 USD` 真实成本计费（默认注册用户 `100 积分/天`、游客 `0 积分` 免登录浏览展示厅/登录后构建，均支持后台热调），主体并发上限、全站每日总闸、`TRUSTED_PROXIES`、`admin` CLI。
  * **懒加载 `/admin` 管理后台**：运行概览、用户与额度、运行记录、运行时站点设置、同事务审计日志与写事务内 Session 复验；AES-256-GCM 加密模型与费率热配置（AAD 绑定 `base_url`、`llm.Provider` 原子热切、拨号级 SSRF 守卫、响应体错误脱敏）。
  * **展示厅（Showcase）治理**：`curated`/`open` 双模式、`pinned_version_n`、原子 `reorder`、强制下架、一键重置演示数据、`home_examples` 在线编辑、`og:image`、公开 `live_*` 限流与容量上限、`showcase export/import` CLI；首页采用无冗余外框 16:10 满幅展示卡片。
  * **通用按需 npm 依赖与运行时能力**：隔离式按需包缓存 `data/pkg-cache/pkgs/`（`PKG_CACHE_MAX_MB` 容量上限、跨隔离目录自动解析直接 `peerDependencies`、核心运行库单例去重、`wasm-unsafe-eval` / Pointer Lock / Gamepad / Fullscreen 沙箱能力）、3D Pointer Lock 降级、iframe 422 编译错误 `postMessage` 回传一键修复与懒加载 `RouteErrorBoundary`。
  * **生产容器化与 CI**：多阶段 `Dockerfile`（`Node 22` + `npm@11.19.1` + 非 root `UID/GID 10001`）、`docker-compose.yml`（`cap_drop: ALL`、`no-new-privileges`、固定桥接子网）、中英双语文档（`README.md` / `README.zh-CN.md`）与 GitHub Actions CI（`.github/workflows/ci.yml`）。
* **本地冒烟门禁**：`./scripts/smoke.sh`。

## 2. 开发与发版门禁

1. **核心模块变更**：修改 `engine/`、`httpapi/`、`platform/`、`store/` 后必须通过全量 `go test -race -p 2 ./...` 与回归单测。
2. **契约同步**：任何 HTTP 接口、SSE 事件或持久化结构变更需同步更新 `docs/HTTP-CONTRACT.md`、`docs/ARCHITECTURE.md` 与 `docs/DECISIONS.md`。
3. **发版前验证**：运行 `./scripts/smoke.sh` 验证后端、前端单测、生产构建与端到端 HTTP 探活全部通过。
