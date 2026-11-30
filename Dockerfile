# Stage 1: Build Frontend SPA
FROM node:22-bookworm-slim AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# Stage 2: Build Go Server Binary
FROM golang:1.24-bookworm AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . ./
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/appkitchen-server ./cmd/server \
    && chmod 0755 /out/appkitchen-server

# Stage 3: Install React Compiler Runtime Dependencies
FROM node:22-bookworm-slim AS runtime-builder
WORKDIR /src/runtime
COPY runtime/package.json runtime/package-lock.json ./
RUN npm ci --omit=dev
COPY runtime/ ./

# Stage 4: Production Runtime (Go binary + Web SPA + React/Tailwind Sidecar + Headless Chromium)
FROM node:22-bookworm-slim AS final
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates \
      chromium \
      curl \
      fonts-noto-cjk \
      fonts-noto-color-emoji \
      sqlite3 \
      tini \
      tzdata \
    && rm -rf /var/lib/apt/lists/* \
    && npm install -g npm@11.19.1 \
    && npm --version | grep -q '^11\.' \
    && groupadd --system --gid 10001 appkitchen \
    && useradd --system --uid 10001 --gid 10001 --create-home --home-dir /home/appkitchen --shell /usr/sbin/nologin appkitchen

ENV CHROME_PATH=/usr/bin/chromium \
    CHROME_NO_SANDBOX=true \
    NODE_ENV=production

WORKDIR /app
COPY --from=go-builder /out/appkitchen-server /app/bin/appkitchen-server
COPY --from=web-builder /src/web/dist /app/web/dist
COPY --from=runtime-builder /src/runtime /app/runtime

RUN mkdir -p /data && chown 10001:10001 /data && chmod 0700 /data

USER appkitchen

EXPOSE 8080
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
  CMD curl -fsS http://127.0.0.1:8080/api/health || exit 1

ENTRYPOINT ["/usr/bin/tini", "--", "/app/bin/appkitchen-server"]
CMD ["-addr", ":8080", "-data", "/data/appkitchen.db", "-web-dir", "/app/web/dist", "-runtime-dir", "/app/runtime"]
