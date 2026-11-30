# AppKitchen

[English](README.md) | 简体中文

[![CI](https://github.com/ddnio/appkitchen/actions/workflows/ci.yml/badge.svg)](https://github.com/ddnio/appkitchen/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go 1.22+](https://img.shields.io/badge/Go-1.22+-00ADD8.svg)](go.mod)
[![React 19](https://img.shields.io/badge/React-19-61DAFB.svg)](web/package.json)

**一句话描述想法，自动产出带真实 SQLite 数据库、经过真实浏览器自动验收、支持一键上线的全栈 React + Tailwind v4 Web 应用。**

AppKitchen（简称 **Kitchen**）是一款开源、可自托管的 AI 多智能体应用构建平台——单 Go 二进制 + SQLite 开箱即用，内置可视化风格规划（Plan Gate）、多文件增量编译、隔离式按需 npm 生态、Headless Chrome 自动化验收与自愈修复、微美元级真实计费额度体系，以及加密热配置的 `/admin` 管理后台。

<p align="center">
  <img src="docs/assets/home-showcase.png" alt="AppKitchen 首页与精选作品展示墙" width="100%" />
</p>

<p align="center">
  <img src="docs/assets/workspace-preview.png" alt="AppKitchen 多智能体构建工作区与实时预览" width="100%" />
</p>

---

## 端到端构建闭环

```mermaid
flowchart LR
    P["一句话需求"] --> G["Plan Gate 视觉规划\n（方案简报 + 3 套差异化风格概念）"]
    G --> C["多文件流式生成\n（React 19 + Tailwind v4 + 种子数据）"]
    C --> B["服务端编译\n（esbuild + Tailwind Sidecar +\n隔离式按需 npm 缓存）"]
    B --> V["Headless Chrome 自动验收\n（桌面/移动截图 +\n对比度/布局/交互流程检查）"]
    V -->|"不通过（有上限重试）"| F["结构化自修复\n（编译 / 运行时错误回传）"]
    F --> B
    V -->|"通过"| VER["不可变版本落库\n（CAS 产物 + 双端截图）"]
    VER --> PUB["一键发布上线\n（/app/{slug} + live_{slug} 独立数据库）"]
```

1. **Plan Gate 零阻塞视觉规划**：写代码前先输出结构化简报与 3 套差异化色系视觉概念，后台异步并行生图，并由服务端确定性修正撞色冲突（绝不因撞色打回 LLM 浪费构思时间）；支持一键拍板、自定义色板或直接跳过。
2. **多文件 React + Tailwind v4 增量编译**：生成模块化 TypeScript/React 工程，由 Go 进程内 `esbuild` 与常驻 Tailwind v4 Sidecar 编译打包，结合内容寻址缓存（CAS）与多轮局部补丁编辑，避免改一个小需求重写整个页面。
3. **真实浏览器验收与一键修复**：每个版本都在 Headless Chrome 的桌面（`1280px`）与移动端（`375px`）视口中真实加载，检查运行时报错、视觉对比度、布局边界和核心交互路径；编译失败（422）会通过 `postMessage` 回传工作台，支持一键交给 AI 补全修复。
4. **一键发布与真实数据持久化**：发布后成为不可变静态产物，挂载独立的 `live_{slug}` SQLite 命名空间（带按 IP 写限流与容量保护），支持 `og:image` 分享预览、离线单文件 HTML 导出与免积分 Remix 复制改造。

---

## 核心工程亮点与关键取舍

| 能力模块 | 实现方案 | 为什么这样取舍（Why X over Y） |
|---|---|---|
| **服务端编译引擎** | Go + `esbuild` + 常驻 Tailwind v4 Sidecar + CAS 内容寻址缓存 | 相比 WebContainers（受 COOP/COEP 浏览器限制）或每应用起独立容器，服务端编译更轻量稳定，且产物不可变、可直接发布。 |
| **通用按需 npm 生态** | 隔离式单包目录缓存（`data/pkg-cache/pkgs/`）、原子重命名、核心运行库单例去重（`react` / `react-dom` / `lucide-react` / `recharts`）、跨目录自动解析直接 `peerDependencies`、可配置 `PKG_CACHE_MAX_MB` | 相比静态包白名单，不再把生成能力锁死在固定包列表里（可自由按需使用 `three`、`framer-motion`、`canvas-confetti` 等），同时不膨胀基础镜像且磁盘上限可控。 |
| **内置事务数据库** | 单文件 SQLite（WAL 模式）+ 事务级 `window.db.batch`（支持 `/if` 前置条件与原子 `/inc`）+ 服务端 `/_query` + 公开 `live_{slug}` 隔离空间（`60 次/分/IP`、`2000 条/应用`） | 相比引入 Postgres/BaaS，零外部运维依赖即可跑通真实多表业务（如 POS 原子扣库存拦截、CRM 多表关联、习惯打卡统计）。 |
| **真实浏览器自动验收** | Headless Chrome 双端截图 + 对比度/布局/交互自动检查 + 有上限编译/修复循环 + 预览 iframe 422 报错回传 | 「能编译」不等于「能用」——通过真实渲染把白屏、断链、交互失效拦在版本提交之前，并防止无限自修烧钱。 |
| **微美元真实计费与恢复** | 微美元整型入账（`1 积分 = $0.01 USD`），覆盖 Token 与生图成本；`FinishRunWithUsage` 单事务结算；崩溃重启 `RecoverRuns` 恢复；`/admin` 实时热调额度与全站日总闸 | 额度严格锚定真实上游花费，中途点击停止按实际用量结算，杜绝静默超支。 |
| **默认生产级安全底座** | 沙盒化预览/发布 iframe（`connect-src 'none'`，禁 `allow-same-origin`）、PBKDF2（21 万轮）+ `HttpOnly`/`Secure` Cookie + CSRF、SQLite 内 AES-256-GCM 加密存 Key（AAD 绑定 `base_url`）、拨号级 SSRF 拦截、非 root `UID 10001` 容器 + `cap_drop: ALL` | 默认具备隔离不可信 AI 生成代码和多人公网部署所需的安全防线。 |

### 工程规模与质量门禁
- **后端**：Go 核心代码约 **2.8 万行** + 测试约 **2.4 万行**（**89 个 `*_test.go`**，默认以 `go test -race -p 2 ./...` 作为并发竞态门禁）
- **前端**：React 19 + TypeScript + Vite（约 **2.6 万行** + **16 套 Vitest / 189 个单测**）
- **一键冒烟验收**：执行 `./scripts/smoke.sh` 一次跑完 Go `-race`、前端类型检查与单测、生产构建和本机回环 HTTP 探活。

---

## 快速启动

### 方式一：Docker Compose（推荐）

```bash
# 1. 准备数据目录（Linux 需归属容器 UID 10001）与环境变量
sudo install -d -m 0700 -o 10001 -g 10001 ./data
cp .env.example .env
# 在 .env 中设置 APPKITCHEN_SECRET_KEY（生成命令：openssl rand -base64 32）
# LLM_* 可直接填在 .env，也可留空并在启动后通过 /admin 在线热配置

# 2. 构建并启动
docker compose up -d --build

# 3. 创建首个管理员账号
printf '%s\n' 'YourStrongPassword' | docker compose exec -T appkitchen \
  /app/bin/appkitchen-server admin create \
  --data /data/appkitchen.db --email admin@example.com --name Admin --password-stdin
```

浏览器访问 `http://127.0.0.1:8080`（访问 `/admin` 即可在线热配置模型、费率、额度与首页精选展示厅）。

### 方式二：本地源码开发

前置依赖：**Go >= 1.22**、**Node >= 22（自带 npm）** 与本机 Chrome/Chromium：

```bash
cp .env.example .env
(cd web && npm ci && npm run build)
(cd runtime && npm ci)
go build -o bin/appkitchen-server ./cmd/server
./bin/appkitchen-server -addr 127.0.0.1:8080 -data ./data/appkitchen.db -web-dir ./web/dist
```

随时运行全量回归冒烟：

```bash
./scripts/smoke.sh
```

> 生产环境反向代理配置（Caddy / Nginx + SSE + 压缩）、Linux `UID 10001` 权限迁移、容器内 WebGL（`CHROME_ALLOW_SWIFTSHADER`）、`PKG_CACHE_MAX_MB` 离线清理、Admin/Showcase CLI 与 SQLite 在线备份升级手册，请查阅 **[docs/DEPLOYMENT.md](docs/DEPLOYMENT.md)**（英文）。

---

## 系统分层架构

```text
web/ (React 19 + TypeScript + Vite + Tailwind)
  ├── 首页双态外壳（未登录展示页与精选作品墙 / 已登录个人工作台）
  ├── /p/:id 构建工作区（SSE 实时流、Plan Gate、预览/代码/数据/版本/验收、一键修复）
  ├── /explore/:slug 作品展示页（直接交互试玩 + 免费复制改造）
  └── /admin 管理后台（独立懒加载：概览、用户与额度、运行记录、加密模型配置、展示厅治理、审计日志）
        │ HTTP + SSE + HttpOnly Session Cookie
        ▼
cmd/server + httpapi/ + platform/runner/
  ├── 登录鉴权、CSRF、可信反代、主体与全站微美元额度控制
  ├── 构建运行器（SSE 多端分发、随时中止、崩溃恢复、并发准入）
  └── 发布应用网关（/app/{slug}、HMAC 预览票据、live_{slug} 限流数据桥）
        │
        ├──▶ engine/（规划、概念生图、多文件编码、局部补丁、esbuild + Tailwind Sidecar、隔离按需 npm 缓存）
        ├──▶ checker/chromecheck/（Headless Chrome 桌面/移动双端视觉与交互验收）
        └──▶ store/sqlitestore/ + store/cas/（SQLite WAL、AES-256-GCM 密钥存储、内容寻址产物库）
```

### 进阶文档
- **[生产部署与运维手册（英文）](docs/DEPLOYMENT.md)** — Docker、Caddy/Nginx SSE、SQLite 备份、升级与 CLI
- **[系统架构总览](docs/ARCHITECTURE.md)** — 模块分层边界与核心数据流
- **[HTTP 与 SSE 事件契约](docs/HTTP-CONTRACT.md)** — REST API、SSE 事件、额度与管理后台接口
- **[架构决策日志](docs/DECISIONS.md)** — 关键技术与产品取舍记录
- **[项目状态与开发规范](docs/STATUS.md)** — 已完成里程碑与质量门禁

---

## 演进路线（Roadmap）

- **公开运营与防刷**：邮箱验证 / 邀请码机制、已发布应用绑定自定义域名、公开模板市场
- **更直观的迭代体验**：预览画布点选元素可视化微调、多模型并行生成结果对比
- **运行时与存储扩展**：`pkg-cache` 自动 LRU 淘汰、多实例可插拔后端存储与更多第三方接口能力集成
- **开发者工作流**：除离线单文件 HTML 导出外，支持导出完整可二次开发的 Vite + React 工程压缩包

---

## 致谢

本项目的灵感来自 [atoms.dev](https://atoms.dev) 等多智能体应用构建平台，并构建在 [esbuild](https://esbuild.github.io)、[Tailwind CSS](https://tailwindcss.com)、[React](https://react.dev)、[SQLite](https://sqlite.org) 与 [chromedp](https://github.com/chromedp/chromedp) 等优秀开源项目之上，在此致谢。

## 开源协议

[MIT](LICENSE)
