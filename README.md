# AppKitchen

English | [简体中文](README.zh-CN.md)

[![CI](https://github.com/ddnio/appkitchen/actions/workflows/ci.yml/badge.svg)](https://github.com/ddnio/appkitchen/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go 1.22+](https://img.shields.io/badge/Go-1.22+-00ADD8.svg)](go.mod)
[![React 19](https://img.shields.io/badge/React-19-61DAFB.svg)](web/package.json)

**Describe an idea in plain language — get a real, database-backed, browser-verified React + Tailwind v4 web application you can publish with one click.**

AppKitchen (**Kitchen**) is an open-source, self-hosted AI multi-agent web application builder packaged as a single Go binary + SQLite (`appkitchen-server`). It ships with a full agent harness: visual style planning, multi-file incremental compilation, isolated on-demand npm packages, automated Headless Chrome verification & repair, real micro-USD credit accounting, and an encrypted `/admin` console.

<p align="center">
  <img src="docs/assets/home-showcase.png" alt="AppKitchen Landing and Showcase Gallery" width="100%" />
</p>

<p align="center">
  <img src="docs/assets/workspace-preview.png" alt="AppKitchen Multi-Agent Build Workspace and Live Preview" width="100%" />
</p>

---

## How It Works (End-to-End Agent Harness)

```mermaid
flowchart LR
    P["User Prompt"] --> G["Plan Gate\n(Brief + 3 Visual Style Concepts)"]
    G --> C["Multi-File Codegen\n(React 19 + Tailwind v4 + Seed Data)"]
    C --> B["Server Compiler\n(esbuild + Tailwind Sidecar +\nIsolated On-Demand npm Cache)"]
    B --> V["Headless Chrome Verifier\n(Desktop/Mobile Render +\nLayout/Contrast/Flow Checks)"]
    V -->|"Fail (Bounded Retry)"| F["Structured Repair\n(Compile / Runtime Feedback)"]
    F --> B
    V -->|"Pass"| VER["Immutable Version\n(CAS Artifact + Screenshots)"]
    VER --> PUB["One-Click Publish\n(/app/{slug} + live_{slug} SQLite)"]
```

1. **Plan Gate (Zero-Blocking Visual Ideation)**: Before writing code, the planner produces a structured brief plus 3 distinct color-family visual concepts with asynchronously generated mood images (server-enforced color diversity so palette collisions never stall LLM retries). Users can approve a direction, pick custom colors, or skip straight to coding.
2. **Multi-File React + Tailwind v4 Compilation**: Generates modular TypeScript/React projects (`src/App.tsx`, components, hooks, styles) compiled server-side via `esbuild` + a persistent Tailwind v4 sidecar with content-addressed caching (`CAS`) and incremental patch edits on follow-up turns.
3. **Real Browser Verification & Self-Healing**: Every version is loaded in Headless Chrome across desktop (`1280px`) and mobile (`375px`) viewports to check runtime errors, visual contrast, layout bounds, and interactive flows. Compile or runtime failures feed structured diagnostics back into bounded auto-repair loops — and preview `422` errors surface directly in the workspace for one-click repair.
4. **One-Click Publish & Live Database**: Published apps run as immutable artifacts under `/app/{slug}` with isolated `live_{slug}` SQLite namespaces, per-IP rate limits, `og:image` previews, standalone offline HTML export, and zero-credit Showcase remixing.

---

## Engineering Highlights & Key Trade-Offs

| Capability | Architectural Choice | Why This Trade-Off |
|---|---|---|
| **Server-Side Compiler** | Go + `esbuild` + persistent Tailwind v4 sidecar + CAS cache | Avoids WebContainers/COOP-COEP browser limits and heavy per-app containers; yields fast, deterministic, directly publishable immutable bundles. |
| **Universal On-Demand npm** | Isolated per-package cache (`data/pkg-cache/pkgs/`), atomic rename, singleton core dedupe (`react`, `react-dom`, `lucide-react`, `recharts`), cross-package `peerDependencies` resolution, configurable `PKG_CACHE_MAX_MB` | Removes static package whitelists (apps freely use `three`, `framer-motion`, `canvas-confetti`, etc.) without bloating the base runtime or breaking React singletons. |
| **Built-In Persistence** | Single-file SQLite (WAL) + transactional `window.db.batch` (`/if` preconditions, atomic `/inc`) + server-side `/_query` + isolated `live_{slug}` public namespaces (`60 writes/min/IP`, `2,000 rows/app`) | Zero external DB/BaaS dependencies for self-hosting while supporting real multi-table CRUD apps (POS atomic stock deduction, CRM pipelines, habit trackers). |
| **Deterministic Verification** | Headless Chrome runner capturing desktop/mobile screenshots + contrast/layout/interaction checks + bounded compile/fix loops + `422` iframe error `postMessage` bridge | "Compiles cleanly" is not "actually works" — real browser verification catches blank screens, broken imports, and broken interactive states before committing a version. |
| **Real-Cost Credit Ledger** | Integer micro-USD accounting (`1 credit = $0.01 USD`) for tokens + image generation, single-transaction `FinishRunWithUsage`, startup `RecoverRuns` for crash safety, live `/admin` quota & global daily cap | Quotas map directly to real API spend; stopping mid-run settles exact actual usage instead of leaking credits or hiding spend. |
| **Production Security** | Sandboxed preview/published iframes (`connect-src 'none'`, no `allow-same-origin`), PBKDF2 (`210k` rounds) + `HttpOnly`/`Secure` cookies + CSRF checks, AES-256-GCM encrypted model keys in SQLite (AAD-bound to `base_url`), dial-time SSRF guard, non-root `UID 10001` Docker container with `cap_drop: ALL` | Safe for untrusted LLM-generated code and multi-user self-hosted deployments out of the box. |

### Codebase & Verification Quality
- **Backend**: Go (`~28k` LOC source + `~24k` LOC tests across **89 `*_test.go` files**, gated by `go test -race -p 2 ./...`)
- **Frontend**: React 19 + TypeScript + Vite (`~26k` LOC + **16 Vitest test suites / 189 tests**)
- **End-to-End Smoke Gate**: `./scripts/smoke.sh` verifies Go `-race` tests, frontend TypeScript/Vitest, production Vite build, and live loopback HTTP startup in one command.

---

## Quick Start

### Option 1: Docker Compose (Recommended)

```bash
# 1. Prepare data directory (Linux: owned by container UID 10001) and environment
sudo install -d -m 0700 -o 10001 -g 10001 ./data
cp .env.example .env
# Set APPKITCHEN_SECRET_KEY in .env (generate with: openssl rand -base64 32)
# Optional: set LLM_* in .env, or leave them commented out to configure live in /admin

# 2. Build and start
docker compose up -d --build

# 3. Create your first admin account
printf '%s\n' 'YourStrongPassword' | docker compose exec -T appkitchen \
  /app/bin/appkitchen-server admin create \
  --data /data/appkitchen.db --email admin@example.com --name Admin --password-stdin
```

Open `http://127.0.0.1:8080` (and `/admin` to configure models, pricing, quotas, and curated Showcase apps live).

### Option 2: Local Development

Requires **Go >= 1.22**, **Node >= 22 (with npm)**, and local Chrome/Chromium:

```bash
cp .env.example .env
(cd web && npm ci && npm run build)
(cd runtime && npm ci)
go build -o bin/appkitchen-server ./cmd/server
./bin/appkitchen-server -addr 127.0.0.1:8080 -data ./data/appkitchen.db -web-dir ./web/dist
```

Run the full verification suite anytime:

```bash
./scripts/smoke.sh
```

> For production reverse proxy configuration (Caddy/Nginx + SSE + compression), Linux UID `10001` migrations, Headless Chrome WebGL (`CHROME_ALLOW_SWIFTSHADER`), `PKG_CACHE_MAX_MB` cache-purge runbook, Showcase export/import CLI, and WAL-safe SQLite backups, see **[docs/DEPLOYMENT.md](docs/DEPLOYMENT.md)**.

---

## System Architecture

```text
web/ (React 19 + TypeScript + Vite + Tailwind)
  ├── Dual-state Home (Public Landing + Curated Showcase / Authenticated Dashboard)
  ├── /p/:id Workspace (SSE timeline, Plan Gate, Preview/Code/Data/Versions/Verify, 1-click repair)
  ├── /explore/:slug Showcase Viewer (Live interactive preview + free Remix)
  └── /admin Console (Lazy-loaded: Overview, Users & Quotas, Runs, Encrypted Models, Showcase, Audit)
        │ HTTP + SSE + HttpOnly Session Cookie
        ▼
cmd/server + httpapi/ + platform/runner/
  ├── Auth, CSRF, Trusted Proxies, Per-Subject & Global Daily Micro-USD Quotas
  ├── Build Runner (SSE fan-out, cancellation, crash recovery, concurrent admission)
  └── Published App Gateway (/app/{slug}, HMAC doc tickets, live_{slug} rate-limited DB bridge)
        │
        ├──▶ engine/ (Planner, Ideator, Multi-File Coder, Patch, esbuild + Tailwind Sidecar, Isolated npm Cache)
        ├──▶ checker/chromecheck/ (Headless Chrome Desktop/Mobile Visual & Flow Verification)
        └──▶ store/sqlitestore/ + store/cas/ (SQLite WAL, AES-256-GCM Model Settings, Content-Addressed Artifacts)
```

### Further Documentation
- **[Deployment & Operations Guide](docs/DEPLOYMENT.md)** — Docker, Caddy/Nginx SSE, backups, upgrades, Admin & Showcase CLIs
- **[Architecture Overview](docs/ARCHITECTURE.md)** — Layer boundaries and runtime data flow
- **[HTTP & Event Contract](docs/HTTP-CONTRACT.md)** — REST endpoints, SSE events, and quota/admin APIs
- **[Architecture Decision Log](docs/DECISIONS.md)** — Key engineering decisions and rationale
- **[Project Status](docs/STATUS.md)** — Completed milestones and development gates

---

## Roadmap

- **Public Anti-Abuse & Growth**: Email verification / invite codes, custom domain mapping for published apps, and public share templates
- **Visual Editing & Iteration**: Click-to-select visual element editing in Preview and side-by-side multi-model comparison runs
- **Runtime & Storage Evolution**: Automatic LRU eviction for `pkg-cache`, optional pluggable backend storage for multi-instance deployments, and richer third-party API integrations
- **Developer Experience**: Exportable standalone Vite/React project zip alongside single-file offline HTML export

---

## Acknowledgements

AppKitchen was inspired by multi-agent app builders such as [atoms.dev](https://atoms.dev). It stands on the shoulders of [esbuild](https://esbuild.github.io), [Tailwind CSS](https://tailwindcss.com), [React](https://react.dev), [SQLite](https://sqlite.org), and [chromedp](https://github.com/chromedp/chromedp).

## License

[MIT](LICENSE)
