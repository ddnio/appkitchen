# Deployment & Operations Guide

This guide covers production Docker Compose deployment, Linux permissions, reverse proxy setup (Caddy & Nginx with SSE), Headless Chrome WebGL tuning, dynamic npm cache governance, Admin/Showcase CLIs, backups, and upgrades.

---

## 1. Prerequisites & Resource Baseline

### Local Development
- **Go**: `>= 1.22`
- **Node.js & npm**: `Node >= 22` (with bundled `npm`)
- **Browser (automated visual verification)**: Local Chrome or Chromium (override via `CHROME_PATH`)
- **LLM API**: Any OpenAI-compatible Chat Completions endpoint (plus optional image generation model for Plan Gate visual concepts)

### Docker Production Baseline
- **Host**: Linux `x86_64` or `arm64` with Docker Engine + Docker Compose v2
- **Compute**: Recommended `>= 2 vCPU`, `>= 4 GB RAM` (or `3.4 GB RAM + 4 GB Swap`), `>= 6 GB` free disk for initial Docker build layers + `>= 2 GB` for `/data` (SQLite + screenshots + `pkg-cache`)
- **Network**: Outbound HTTPS access to your LLM API gateway, `https://registry.npmjs.org` (when `ALLOW_DYNAMIC_NPM=true`), and Let's Encrypt ACME (when using Caddy automatic TLS)

---

## 2. Docker Compose Production Setup

### 2.1 Prepare Environment & Linux `./data` Permissions (UID `10001`)

The production container runs as a fixed non-root user (`UID 10001`, `GID 10001`). On Linux hosts, ensure `./data` is owned by `10001:10001` **before** starting Docker Compose so SQLite, screenshots, and `pkg-cache` are writable.

**Fresh install:**

```bash
sudo install -d -m 0700 -o 10001 -g 10001 ./data
cp .env.example .env
# Generate a 32-byte master key and set APPKITCHEN_SECRET_KEY in .env (keeps the key separate from DB backups):
openssl rand -base64 32
```

**Migrating an existing `./data` deployment (preserve your `.env` and master key!):**

```bash
sudo chown -R 10001:10001 ./data && sudo chmod 700 ./data
```

> **Important:** Do **not** overwrite an existing `.env` or generate a new `APPKITCHEN_SECRET_KEY` when upgrading. Rotating the master key makes encrypted LLM API keys already stored in SQLite unreadable (`503 llm_unconfigured` on new builds). Merge any new options from `.env.example` manually, and if moving an auto-generated `./data/secret.key` into `.env`, encode that exact key file (`base64 < ./data/secret.key`) instead of generating a new one.

Optionally configure `PUBLIC_BASE_URL`, `TRUSTED_PROXIES`, and `LLM_*` in `.env` — or leave `LLM_*` commented out to manage models and pricing live in `/admin`.

### 2.2 Start AppKitchen

```bash
docker compose up -d --build
curl -sS http://127.0.0.1:8080/api/health
```

### 2.3 Create Your First Admin Account

Use `-T` when piping the password via stdin:

```bash
printf '%s\n' 'YourStrongPassword' | docker compose exec -T appkitchen \
  /app/bin/appkitchen-server admin create \
  --data /data/appkitchen.db \
  --email admin@example.com \
  --name Admin \
  --password-stdin
```

---

## 3. Reverse Proxy Setup (Caddy / Nginx + SSE)

`docker-compose.yml` binds `127.0.0.1:8080:8080` by default on a fixed Docker bridge subnet (`172.30.0.0/24`) so your host reverse proxy remains the sole public ingress.

Set these values in `.env` (replace `https://kitchen.example.com` with your actual domain):

```dotenv
PUBLIC_BASE_URL=https://kitchen.example.com
TRUSTED_PROXIES=172.30.0.1
COOKIE_SECURE=auto
```

- **`TRUSTED_PROXIES=172.30.0.1`**: Matches the Docker Compose bridge gateway IP so AppKitchen trusts `X-Forwarded-For` / `X-Forwarded-Proto` from the host proxy without trusting spoofed headers from untrusted peers. (If you customized the Compose subnet or run locally without Docker, set this to your proxy's actual source IP/CIDR, e.g., `127.0.0.1`.)
- **`PUBLIC_BASE_URL` & `COOKIE_SECURE=auto`**: Setting an `https://` `PUBLIC_BASE_URL` sets canonical published links + `og:image` URLs and causes `COOKIE_SECURE=auto` to emit `Secure` session cookies. If testing over plain `http://` before enabling TLS, temporarily set `COOKIE_SECURE=false`.
- **SSE Streaming**: `/api/projects/{id}/events` uses Server-Sent Events. Reverse proxies must disable response buffering and allow long-lived connections.

### Caddy Example

Enable compression **only** for static/JSON types (explicitly excluding `text/event-stream` so SSE streams are never buffered), and **do not** add global `X-Frame-Options` or `Content-Security-Policy` headers that would override AppKitchen's built-in preview iframe sandbox and CSP:

```caddyfile
kitchen.example.com {
    header {
        Strict-Transport-Security "max-age=31536000"
        -Server
    }

    encode {
        zstd
        gzip 6
        minimum_length 256
        match {
            header Content-Type text/html*
            header Content-Type text/css*
            header Content-Type application/json*
            header Content-Type application/javascript*
            header Content-Type text/javascript*
            header Content-Type image/svg+xml*
        }
    }

    request_body {
        max_size 25MB
    }

    reverse_proxy 127.0.0.1:8080 {
        flush_interval -1
        header_up X-Real-IP {remote_host}
        transport http {
            read_timeout 0
            write_timeout 0
        }
    }
}
```

### Nginx Example

```nginx
server {
    listen 443 ssl;
    http2 on;
    server_name kitchen.example.com;

    # ssl_certificate / ssl_certificate_key ...

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Connection "";

        # Required for SSE build/event streams
        proxy_buffering off;
        proxy_cache off;
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
        add_header X-Accel-Buffering no;
    }
}
```

---

## 4. Runtime Tuning & Security Controls

### Headless Chrome & WebGL (`CHROME_ALLOW_SWIFTSHADER`)
- In Docker containers, `CHROME_NO_SANDBOX=true` is enabled because unprivileged containers do not expose Chrome's OS namespace sandbox.
- For defense-in-depth, when `CHROME_NO_SANDBOX=true` (or running as UID 0), AppKitchen disables SwiftShader software WebGL by default (`--disable-gpu`) to avoid running software WebGL JIT inside an unsandboxed container.
- If you want Headless Chrome verification & screenshots to render WebGL / Three.js 3D canvases inside Docker, explicitly opt in via `.env`:
  ```dotenv
  CHROME_ALLOW_SWIFTSHADER=true
  ```

### Dynamic npm Package Cache (`PKG_CACHE_MAX_MB`) & Offline Purge Runbook
- On-demand npm libraries imported by generated apps are installed into isolated directories under `<data-dir>/pkg-cache/pkgs/` (inside Docker: `/data/pkg-cache/pkgs/`).
- Total unpacked cache size defaults to `512` MiB and can be tuned via `PKG_CACHE_MAX_MB` in `.env` (range `64..16384`, e.g., `PKG_CACHE_MAX_MB=2048`). Dynamic installs can also be disabled via `ALLOW_DYNAMIC_NPM=false` or pointed to a mirror via `NPM_CONFIG_REGISTRY`.
- **Offline Cache-Purge Runbook** (never delete `pkg-cache/` while builds are running):
  ```bash
  docker compose stop appkitchen
  rm -rf ./data/pkg-cache
  docker compose start appkitchen
  ```
  Existing compiled and published apps remain intact because their self-contained bundles are stored in SQLite/CAS.

---

## 5. Admin & Showcase CLI

```bash
# Local: create admin / promote existing user
printf '%s\n' 'YourStrongPassword' | ./bin/appkitchen-server admin create \
  --data ./data/appkitchen.db --email admin@example.com --name Admin --password-stdin
./bin/appkitchen-server admin promote --data ./data/appkitchen.db --email existing@example.com

# Local: export & import curated Showcase bundles (no LLM calls on import)
./bin/appkitchen-server showcase export --data ./data/appkitchen.db --slug pelican-ride --out ./data/showcase
./bin/appkitchen-server showcase import --data ./data/appkitchen.db --from ./data/showcase

# Docker Compose: import bundles placed in ./data/showcase (owned by 10001:10001)
docker compose exec -T appkitchen /app/bin/appkitchen-server showcase import \
  --data /data/appkitchen.db --from /data/showcase
```

---

## 6. SQLite Online Backup & Upgrades

### WAL-Safe Online Backup

```bash
# Local
mkdir -p ./backups
sqlite3 ./data/appkitchen.db ".backup './backups/appkitchen-$(date -u +%Y%m%dT%H%M%SZ).db'"

# Docker Compose (uses the bundled sqlite3 CLI running as UID 10001)
docker compose exec -T appkitchen sqlite3 /data/appkitchen.db ".backup '/data/appkitchen.backup.db'"

# Linux host cron (writes outside ./data using Python 3 stdlib, zero extra packages)
cd /path/to/appkitchen && sudo mkdir -p /var/backups/appkitchen && sudo python3 -c 'import sqlite3, datetime; src=sqlite3.connect("./data/appkitchen.db", timeout=30); dst=sqlite3.connect(f"/var/backups/appkitchen/appkitchen-{datetime.datetime.now(datetime.timezone.utc):%Y%m%dT%H%M%SZ}.db"); src.backup(dst); dst.close(); src.close()'
```

> **Master Key Separation**: Always inject `APPKITCHEN_SECRET_KEY` via `.env` rather than relying on an auto-generated `/data/secret.key` file so database volume backups never bundle the master key with encrypted API keys.

### Upgrading an Existing Deployment

```bash
# 1. Back up SQLite before upgrading
# 2. Pull updated source (never overwrite .env or ./data)
git pull --ff-only
# 3. Rebuild and recreate (preserving Docker build cache makes incremental builds significantly faster)
docker compose up -d --build
# 4. Verify health
curl -sS http://127.0.0.1:8080/api/health
```
