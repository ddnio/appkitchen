import {
  ALL_ENGINE_EVENT_TYPES,
  type AuthMeResponse,
  type AuthSessionResponse,
  type ClaimGuestResponse,
  type CompileMsInfo,
  type CreateProjectRequest,
  type EngineEvent,
  type FeaturedExample,
  type HealthResponse,
  type LoginRequest,
  type ProjectDataResponse,
  type ProjectDetailResponse,
  type ProjectEngine,
  type ProjectSummary,
  type PublishedProjectResponse,
  type PublishResponse,
  type QuotaStatus,
  type RegisterRequest,
  type RenderVersionResponse,
  type SiteInfo,
  type StartRunPayload,
  type StartRunResponse,
  type Version,
  type VersionCodeResponse,
  type VersionDocTicketResponse,
  type VersionMeta,
} from "../types";

export const DEFAULT_SITE_INFO: SiteInfo = {
  registration_mode: "open",
  guest_generation: false,
  daily_credit_quota: 100,
  guest_daily_credit_quota: 0,
  home_examples: null,
};

const VALID_EXAMPLE_ICONS = new Set(["wallet", "timer", "vote", "kanban"]);

export function parseHomeExamples(raw: unknown): FeaturedExample[] | null {
  if (!Array.isArray(raw)) return null;
  const valid: FeaturedExample[] = [];
  for (const item of raw) {
    if (!item || typeof item !== "object" || Array.isArray(item)) continue;
    const rec = item as Record<string, unknown>;
    const id = typeof rec.id === "string" ? rec.id.trim() : "";
    const title = typeof rec.title === "string" ? rec.title.trim() : "";
    const prompt = typeof rec.prompt === "string" ? rec.prompt.trim() : "";
    const subtitle = typeof rec.subtitle === "string" ? rec.subtitle : null;
    const tag = typeof rec.tag === "string" ? rec.tag : null;
    const icon = typeof rec.icon === "string" ? rec.icon : "";
    if (
      !id ||
      !title ||
      !prompt ||
      subtitle === null ||
      tag === null ||
      !VALID_EXAMPLE_ICONS.has(icon)
    ) {
      continue;
    }
    valid.push({
      id,
      title,
      subtitle,
      tag,
      prompt,
      icon: icon as FeaturedExample["icon"],
    });
  }
  return valid.length > 0 ? valid : null;
}

export function parseQuotaStatus(raw: unknown): QuotaStatus | undefined {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return undefined;
  const rec = raw as Record<string, unknown>;
  const hasLimit = typeof rec.limit === "number" && Number.isFinite(rec.limit);
  const hasRemaining = typeof rec.remaining === "number" && Number.isFinite(rec.remaining);
  const hasUnlimited = typeof rec.unlimited === "boolean";
  if (!hasLimit && !hasRemaining && !hasUnlimited) return undefined;
  const limit = hasLimit ? (rec.limit as number) : 0;
  const used =
    typeof rec.used === "number" && Number.isFinite(rec.used) ? (rec.used as number) : 0;
  const remaining = hasRemaining ? (rec.remaining as number) : Math.max(0, limit - used);
  return {
    limit,
    used,
    remaining,
    unlimited: hasUnlimited ? (rec.unlimited as boolean) : false,
    unit: typeof rec.unit === "string" && rec.unit ? rec.unit : "credits",
    resets_at: typeof rec.resets_at === "string" ? rec.resets_at : "",
  };
}

export class ApiError extends Error {
  status: number;
  code?: string;
  quota?: QuotaStatus;

  constructor(status: number, message: string, code?: string, quota?: QuotaStatus) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    if (code) {
      this.code = code;
    }
    if (quota) {
      this.quota = quota;
    }
  }
}

const OWNER_STORAGE_KEY = "appkitchen_owner_id";
const OWNER_ID_RE = /^own_[a-f0-9]{16,}$/i;

// Session-scoped random owner fallback when localStorage is unavailable or throws.
let memoryOwnerId: string | null = null;

function generateRandomOwnerId(): string {
  const bytes = new Uint8Array(12);
  crypto.getRandomValues(bytes);
  return (
    "own_" +
    Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("")
  );
}

export function getOwnerId(): string {
  try {
    let id = localStorage.getItem(OWNER_STORAGE_KEY);
    if (!id || !OWNER_ID_RE.test(id)) {
      id = memoryOwnerId ?? generateRandomOwnerId();
      memoryOwnerId = id;
      try {
        localStorage.setItem(OWNER_STORAGE_KEY, id);
      } catch {
        // Storage quota or private mode; keep session-unique memoryOwnerId.
      }
    } else {
      memoryOwnerId = id;
    }
    return id;
  } catch {
    if (!memoryOwnerId) {
      memoryOwnerId = generateRandomOwnerId();
    }
    return memoryOwnerId;
  }
}

export interface AuthInvalidatedInfo {
  status: number;
  path: string;
  message: string;
}

type AuthInvalidatedListener = (info: AuthInvalidatedInfo) => void;
const authInvalidatedListeners = new Set<AuthInvalidatedListener>();

/**
 * Subscribe to owner-scoped requests failing with 401 (or 403 "缺少 X-Owner"), which means the
 * session cookie the UI believes in is gone. AuthContext re-checks /api/auth/me on this signal.
 */
export function onAuthInvalidated(listener: AuthInvalidatedListener): () => void {
  authInvalidatedListeners.add(listener);
  return () => {
    authInvalidatedListeners.delete(listener);
  };
}

/** True for responses that indicate a missing/expired identity rather than a plain permission error. */
export function isAuthInvalidationResponse(path: string, status: number, message: string): boolean {
  if (path.startsWith("/api/auth/")) return false;
  if (status === 401) return true;
  return status === 403 && message.includes("X-Owner");
}

function emitAuthInvalidated(info: AuthInvalidatedInfo) {
  for (const listener of Array.from(authInvalidatedListeners)) {
    try {
      listener(info);
    } catch {
      // A faulty listener must never break the request path.
    }
  }
}

export function isAbortError(err: unknown): boolean {
  if (!err || typeof err !== "object") return false;
  const name = (err as { name?: unknown }).name;
  return name === "AbortError";
}

let clientAuthenticated = false;

/**
 * Toggle account-only request mode. While signed in, normal API requests omit
 * X-Owner so an expired session fails with 401/403 instead of silently falling
 * back to the local guest identity. Auth endpoints still carry X-Owner so
 * guest project counts and claim flows work seamlessly.
 */
export function setClientAuthenticated(authenticated: boolean): void {
  clientAuthenticated = authenticated;
}

export function isClientAuthenticated(): boolean {
  return clientAuthenticated;
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const headers = new Headers(init?.headers);
  const needsGuestHeader = !clientAuthenticated || path.startsWith("/api/auth/");
  if (needsGuestHeader && !headers.has("X-Owner")) {
    headers.set("X-Owner", getOwnerId());
  }
  if (init?.body !== undefined && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json");
  }

  let res: Response;
  try {
    // Session cookie (appkitchen_session) rides along same-origin; X-Owner stays for guest
    // trial mode and so the backend can claim guest projects on login/register.
    res = await fetch(path, { ...init, headers, credentials: "same-origin" });
  } catch (err) {
    if (init?.signal?.aborted || isAbortError(err)) {
      throw err;
    }
    throw new ApiError(0, "无法连接到后端服务，请确认 AppKitchen 后端已启动");
  }

  const text = await res.text();
  let json: unknown = null;
  if (text) {
    try {
      json = JSON.parse(text);
    } catch {
      json = null;
    }
  }

  if (!res.ok) {
    let errMsg = `请求失败 (HTTP ${res.status})`;
    let errCode: string | undefined;
    let errQuota: QuotaStatus | undefined;
    if (json && typeof json === "object") {
      const rec = json as Record<string, unknown>;
      if (typeof rec.code === "string" && rec.code) {
        errCode = rec.code;
      }
      if (typeof rec.error === "string" && rec.error) {
        errMsg = rec.error;
      } else if (typeof rec.message === "string" && rec.message) {
        errMsg = rec.message;
      }
      errQuota = parseQuotaStatus(rec.quota);
    }
    if (isAuthInvalidationResponse(path, res.status, errMsg)) {
      emitAuthInvalidated({ status: res.status, path, message: errMsg });
    }
    throw new ApiError(res.status, errMsg, errCode, errQuota);
  }

  return json as T;
}

export const api = {
  health(): Promise<HealthResponse> {
    return request<HealthResponse>("/api/health");
  },

  async getSiteInfo(init?: { signal?: AbortSignal }): Promise<SiteInfo> {
    try {
      const raw = await request<Partial<SiteInfo>>("/api/site", init);
      if (!raw || typeof raw !== "object") {
        return { ...DEFAULT_SITE_INFO };
      }
      return {
        registration_mode: raw.registration_mode === "closed" ? "closed" : "open",
        guest_generation:
          typeof raw.guest_generation === "boolean"
            ? raw.guest_generation
            : DEFAULT_SITE_INFO.guest_generation,
        daily_credit_quota:
          typeof raw.daily_credit_quota === "number" && Number.isFinite(raw.daily_credit_quota)
            ? raw.daily_credit_quota
            : DEFAULT_SITE_INFO.daily_credit_quota,
        guest_daily_credit_quota:
          typeof raw.guest_daily_credit_quota === "number" &&
          Number.isFinite(raw.guest_daily_credit_quota)
            ? raw.guest_daily_credit_quota
            : DEFAULT_SITE_INFO.guest_daily_credit_quota,
        home_examples: parseHomeExamples(raw.home_examples),
      };
    } catch (err) {
      if (init?.signal?.aborted || isAbortError(err)) {
        throw err;
      }
      return { ...DEFAULT_SITE_INFO };
    }
  },

  authMe(init?: { signal?: AbortSignal }): Promise<AuthMeResponse> {
    return request<AuthMeResponse>("/api/auth/me", init);
  },

  register(payload: RegisterRequest): Promise<AuthSessionResponse> {
    const body: RegisterRequest = { email: payload.email, password: payload.password };
    const name = payload.name?.trim();
    if (name) body.name = name;
    if (payload.claim_guest !== undefined) body.claim_guest = payload.claim_guest;
    return request<AuthSessionResponse>("/api/auth/register", {
      method: "POST",
      body: JSON.stringify(body),
    });
  },

  login(payload: LoginRequest): Promise<AuthSessionResponse> {
    const body: LoginRequest = { email: payload.email, password: payload.password };
    if (payload.claim_guest !== undefined) body.claim_guest = payload.claim_guest;
    return request<AuthSessionResponse>("/api/auth/login", {
      method: "POST",
      body: JSON.stringify(body),
    });
  },

  logout(): Promise<{ ok: boolean }> {
    return request<{ ok: boolean }>("/api/auth/logout", {
      method: "POST",
      body: JSON.stringify({}),
    });
  },

  claimGuestProjects(): Promise<ClaimGuestResponse> {
    return request<ClaimGuestResponse>("/api/auth/claim", {
      method: "POST",
      body: JSON.stringify({}),
    });
  },

  getPublishedProject(
    slug: string,
    init?: { signal?: AbortSignal }
  ): Promise<PublishedProjectResponse> {
    return request<PublishedProjectResponse>(
      `/api/published/${encodeURIComponent(slug)}`,
      init
    );
  },

  listProjects(): Promise<{ projects: ProjectSummary[] }> {
    return request<{ projects: ProjectSummary[] }>("/api/projects");
  },

  listPublishedProjects(): Promise<{ projects: ProjectSummary[] }> {
    return request<{ projects: ProjectSummary[] }>("/api/projects?scope=published");
  },

  createProject(name?: string, engine?: ProjectEngine): Promise<{ project: ProjectSummary }> {
    const body: CreateProjectRequest = {};
    if (name) body.name = name;
    if (engine) body.engine = engine;
    return request<{ project: ProjectSummary }>("/api/projects", {
      method: "POST",
      body: JSON.stringify(body),
    });
  },

  getProject(id: string, init?: { signal?: AbortSignal }): Promise<ProjectDetailResponse> {
    return request<ProjectDetailResponse>(`/api/projects/${encodeURIComponent(id)}`, init);
  },

  renameProject(id: string, name: string): Promise<{ project: ProjectSummary }> {
    return request<{ project: ProjectSummary }>(`/api/projects/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify({ name }),
    });
  },

  deleteProject(id: string): Promise<{ ok: boolean }> {
    return request<{ ok: boolean }>(`/api/projects/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  },

  cloneProject(id: string, name?: string): Promise<{ project: ProjectSummary }> {
    return request<{ project: ProjectSummary }>(`/api/projects/${encodeURIComponent(id)}/clone`, {
      method: "POST",
      body: JSON.stringify(name ? { name } : {}),
    });
  },

  startRun(id: string, payload: StartRunPayload): Promise<StartRunResponse> {
    return request<StartRunResponse>(`/api/projects/${encodeURIComponent(id)}/runs`, {
      method: "POST",
      body: JSON.stringify(payload),
    });
  },

  stopRun(id: string): Promise<{ ok: boolean; stopped: boolean }> {
    return request<{ ok: boolean; stopped: boolean }>(
      `/api/projects/${encodeURIComponent(id)}/stop`,
      { method: "POST" }
    );
  },

  listEvents(
    id: string,
    afterSeq = 0,
    init?: { signal?: AbortSignal }
  ): Promise<{ events: EngineEvent[] }> {
    return request<{ events: EngineEvent[] }>(
      `/api/projects/${encodeURIComponent(id)}/events/list?after_seq=${afterSeq}`,
      init
    );
  },

  getVersion(
    id: string,
    n: number,
    init?: { signal?: AbortSignal }
  ): Promise<{ version: Version }> {
    return request<{ version: Version }>(
      `/api/projects/${encodeURIComponent(id)}/versions/${n}`,
      init
    );
  },

  async getVersionCode(
    id: string,
    n: number,
    init?: { signal?: AbortSignal }
  ): Promise<VersionCodeResponse> {
    const raw = await request<Record<string, unknown>>(
      `/api/projects/${encodeURIComponent(id)}/versions/${n}/code`,
      init
    );
    const code = typeof raw?.code === "string" ? raw.code : "";
    let files: Record<string, string> | undefined;
    if (raw?.files && typeof raw.files === "object" && !Array.isArray(raw.files)) {
      const parsed: Record<string, string> = {};
      for (const [k, v] of Object.entries(raw.files as Record<string, unknown>)) {
        if (typeof v === "string") {
          parsed[k] = v;
        }
      }
      if (Object.keys(parsed).length > 0) {
        files = parsed;
      }
    }
    let compile_ms: CompileMsInfo | undefined;
    if (raw?.compile_ms && typeof raw.compile_ms === "object" && !Array.isArray(raw.compile_ms)) {
      const rec = raw.compile_ms as Record<string, unknown>;
      const esbuild_ms = typeof rec.esbuild_ms === "number" ? rec.esbuild_ms : undefined;
      const tailwind_ms = typeof rec.tailwind_ms === "number" ? rec.tailwind_ms : undefined;
      const total_ms = typeof rec.total_ms === "number" ? rec.total_ms : undefined;
      if (esbuild_ms !== undefined || tailwind_ms !== undefined || total_ms !== undefined) {
        compile_ms = { esbuild_ms, tailwind_ms, total_ms };
      }
    }
    return { code, ...(files ? { files } : {}), ...(compile_ms ? { compile_ms } : {}) };
  },

  renderVersion(
    id: string,
    n: number,
    init?: { signal?: AbortSignal }
  ): Promise<RenderVersionResponse> {
    return request<RenderVersionResponse>(
      `/api/projects/${encodeURIComponent(id)}/versions/${n}/render`,
      init
    );
  },

  createVersionDocTicket(
    id: string,
    n: number,
    init?: { signal?: AbortSignal }
  ): Promise<VersionDocTicketResponse> {
    return request<VersionDocTicketResponse>(
      `/api/projects/${encodeURIComponent(id)}/versions/${n}/doc-ticket`,
      {
        method: "POST",
        signal: init?.signal,
      }
    );
  },

  getVersionDocUrl(id: string, n: number, ticket: string): string {
    const params = new URLSearchParams({
      target: "preview",
      ticket,
    });
    return `/api/projects/${encodeURIComponent(id)}/versions/${n}/doc?${params.toString()}`;
  },

  async getVersionDoc(
    id: string,
    n: number,
    init?: { signal?: AbortSignal; target?: "preview" | "export" }
  ): Promise<string> {
    const headers = new Headers();
    headers.set("X-Owner", getOwnerId());
    const target = init?.target ?? "preview";
    const params = new URLSearchParams({ target });

    let res: Response;
    try {
      res = await fetch(
        `/api/projects/${encodeURIComponent(id)}/versions/${n}/doc?${params.toString()}`,
        {
          method: "GET",
          headers,
          credentials: "same-origin",
          signal: init?.signal,
        }
      );
    } catch (err) {
      if (init?.signal?.aborted || isAbortError(err)) {
        throw err;
      }
      throw new ApiError(0, "无法连接到后端服务，请确认 AppKitchen 后端已启动");
    }

    const text = await res.text();
    if (!res.ok) {
      let errMsg = `导出 HTML 失败 (HTTP ${res.status})`;
      let parsedJson: Record<string, unknown> | null = null;
      if (text) {
        try {
          const parsed = JSON.parse(text) as unknown;
          if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
            parsedJson = parsed as Record<string, unknown>;
          }
        } catch {
          parsedJson = null;
        }
      }
      if (parsedJson) {
        if (typeof parsedJson.error === "string" && parsedJson.error) {
          errMsg = parsedJson.error;
        } else if (typeof parsedJson.message === "string" && parsedJson.message) {
          errMsg = parsedJson.message;
        } else if (parsedJson.code === "compiler_unavailable") {
          errMsg = "当前后端未启用 React 编译器，无法导出可运行 HTML";
        }
      } else if (res.status === 422 && text.trim()) {
        const plain = text.replace(/<[^>]+>/g, " ").replace(/\s+/g, " ").trim();
        if (plain) errMsg = plain;
      }
      throw new ApiError(res.status, errMsg);
    }

    return text;
  },

  screenshotUrl(
    id: string,
    n: number,
    cacheBustOrOptions?:
      | string
      | number
      | { viewport?: string; cacheBust?: string | number }
  ): string {
    const params = new URLSearchParams();
    if (typeof cacheBustOrOptions === "object" && cacheBustOrOptions !== null) {
      if (cacheBustOrOptions.viewport) {
        params.set("viewport", cacheBustOrOptions.viewport);
      }
      if (cacheBustOrOptions.cacheBust !== undefined) {
        params.set("t", String(cacheBustOrOptions.cacheBust));
      }
    } else if (cacheBustOrOptions !== undefined) {
      params.set("t", String(cacheBustOrOptions));
    }
    const base = `/api/projects/${encodeURIComponent(id)}/versions/${n}/screenshot`;
    const qs = params.toString();
    return qs ? `${base}?${qs}` : base;
  },

  restoreVersion(id: string, n: number): Promise<{ version: VersionMeta }> {
    return request<{ version: VersionMeta }>(
      `/api/projects/${encodeURIComponent(id)}/versions/${n}/restore`,
      { method: "POST" }
    );
  },

  getData(
    id: string,
    env: "dev" | "live" = "dev",
    init?: { signal?: AbortSignal }
  ): Promise<ProjectDataResponse> {
    return request<ProjectDataResponse>(
      `/api/projects/${encodeURIComponent(id)}/data?env=${env}`,
      init
    );
  },

  deleteDataRecord(
    id: string,
    coll: string,
    rid: string,
    env: "dev" | "live" = "dev"
  ): Promise<{ ok: boolean }> {
    return request<{ ok: boolean }>(
      `/api/projects/${encodeURIComponent(id)}/data/${encodeURIComponent(coll)}/${encodeURIComponent(rid)}?env=${env}`,
      { method: "DELETE" }
    );
  },

  clearSeedData(id: string, env: "dev" | "live" = "dev"): Promise<{ deleted: number }> {
    return request<{ deleted: number }>(
      `/api/projects/${encodeURIComponent(id)}/data/seed?env=${env}`,
      { method: "DELETE" }
    );
  },

  updateDataRecord(
    appId: string,
    coll: string,
    rid: string,
    patch: Record<string, unknown>
  ): Promise<{ item: Record<string, unknown> }> {
    return request<{ item: Record<string, unknown> }>(
      `/api/db/${encodeURIComponent(appId)}/${encodeURIComponent(coll)}/${encodeURIComponent(rid)}`,
      {
        method: "PATCH",
        body: JSON.stringify(patch),
      }
    );
  },

  replaceDataRecord(
    appId: string,
    coll: string,
    rid: string,
    data: Record<string, unknown>
  ): Promise<{ item: Record<string, unknown> }> {
    return request<{ item: Record<string, unknown> }>(
      `/api/db/${encodeURIComponent(appId)}/${encodeURIComponent(coll)}/${encodeURIComponent(rid)}`,
      {
        method: "PUT",
        body: JSON.stringify(data),
      }
    );
  },

  publish(
    id: string,
    versionN?: number,
    includeSeed?: boolean,
    slug?: string
  ): Promise<PublishResponse> {
    const body: { version_n?: number; include_seed?: boolean; slug?: string } = {};
    if (versionN) body.version_n = versionN;
    if (includeSeed !== undefined) body.include_seed = includeSeed;
    const trimmedSlug = slug?.trim();
    if (trimmedSlug) body.slug = trimmedSlug;
    return request<PublishResponse>(`/api/projects/${encodeURIComponent(id)}/publish`, {
      method: "POST",
      body: JSON.stringify(body),
    });
  },

  publishProject(
    id: string,
    versionN?: number,
    includeSeed?: boolean,
    slug?: string
  ): Promise<PublishResponse> {
    return api.publish(id, versionN, includeSeed, slug);
  },

  unpublish(id: string): Promise<{ ok: boolean }> {
    return request<{ ok: boolean }>(`/api/projects/${encodeURIComponent(id)}/publish`, {
      method: "DELETE",
    });
  },
};

export interface ResolveExportableHtmlOptions {
  projectId: string;
  versionN: number;
  engine?: ProjectEngine;
  cachedCode?: string;
  hasCachedCodeEntry?: boolean;
  fetchVersionCode?: () => Promise<VersionCodeResponse>;
  fetchVersionDoc?: (
    projectId: string,
    versionN: number,
    target?: "preview" | "export"
  ) => Promise<string>;
}

export interface ExportableHtmlResult {
  html: string;
  /** "offline" when served by /doc?target=export with standalone shim; "raw_source" when vanilla fell back to raw stored code */
  mode: "offline" | "raw_source";
  exportError?: string;
}

/**
 * Resolve standalone offline-runnable HTML for export/download along with provenance metadata
 * so callers never falsely toast offline export success when falling back to raw stored source.
 */
export async function resolveExportableHtmlResult({
  projectId,
  versionN,
  engine,
  cachedCode = "",
  hasCachedCodeEntry = false,
  fetchVersionCode,
  fetchVersionDoc = (id, n, target = "export") => api.getVersionDoc(id, n, { target }),
}: ResolveExportableHtmlOptions): Promise<ExportableHtmlResult> {
  let docError: unknown = null;
  try {
    const exportedHtml = await fetchVersionDoc(projectId, versionN, "export");
    if (exportedHtml && exportedHtml.trim()) {
      return { html: exportedHtml, mode: "offline" };
    }
  } catch (err) {
    if (isAbortError(err)) {
      throw err;
    }
    docError = err;
  }

  const exportError =
    docError instanceof Error && docError.message ? docError.message : undefined;

  if (engine !== "react") {
    if (cachedCode) {
      return { html: cachedCode, mode: "raw_source", exportError };
    }
    if (!hasCachedCodeEntry && fetchVersionCode) {
      try {
        const codeRes = await fetchVersionCode();
        if (codeRes.code) {
          return { html: codeRes.code, mode: "raw_source", exportError };
        }
      } catch {
        // Preserve the primary export error below when fallback also fails.
      }
    }
  }

  if (docError) {
    throw docError;
  }
  return { html: "", mode: "offline" };
}

/**
 * Resolve standalone offline-runnable HTML for export/download.
 * Always calls `GET /api/projects/:id/versions/:n/doc?target=export` first (for both React
 * and vanilla projects) so downloaded `.html` files include the standalone `localStorage`
 * `window.db` shim and seed runtime, falling back cleanly to stored `code` for non-React
 * projects only if the export endpoint fails or returns empty.
 */
export async function resolveExportableHtml(
  options: ResolveExportableHtmlOptions
): Promise<string> {
  const res = await resolveExportableHtmlResult(options);
  return res.html;
}

export const DEFAULT_SSE_MAX_RECONNECT_ATTEMPTS = 8;
export const DEFAULT_SSE_PROBE_TIMEOUT_MS = 5000;
const TERMINAL_SSE_HTTP_STATUSES = new Set([401, 403, 404, 410]);

export interface EventStreamErrorInfo {
  reconnecting: boolean;
  attempt: number;
  maxAttempts: number;
  afterSeq: number;
  delayMs: number;
  status?: number;
  exhausted?: boolean;
}

export interface EventStreamDisconnectedInfo {
  reason: "fatal_http" | "max_retries" | "disabled";
  attempt: number;
  afterSeq: number;
  status?: number;
  message: string;
}

export interface EventStreamProbeResult {
  status: number;
  message?: string;
}

export interface EventStreamReconnectOptions {
  enabled?: boolean;
  initialDelayMs?: number;
  maxDelayMs?: number;
  /** Maximum consecutive reconnect attempts before giving up (default: 8) */
  maxAttempts?: number;
  /** Optional auth/existence probe override before scheduling a reconnect */
  probe?: (signal: AbortSignal) => Promise<EventStreamProbeResult | null>;
}

/**
 * SSE URL for a project. Signed-in streams authenticate with the same-origin HttpOnly session
 * cookie, so the reusable guest credential is only put in the URL for guest streams.
 */
export function getEventStreamUrl(
  projectId: string,
  afterSeq: number,
  isAuthenticated: boolean
): string {
  const params = new URLSearchParams({ after_seq: String(Math.max(0, afterSeq)) });
  if (!isAuthenticated) {
    params.set("owner", getOwnerId());
  }
  return `/api/projects/${encodeURIComponent(projectId)}/events?${params.toString()}`;
}

export interface EventStreamHandlers {
  onEvent: (event: EngineEvent) => void;
  onOpen?: () => void;
  onError?: (info: EventStreamErrorInfo) => void;
  onFatalError?: (info: EventStreamDisconnectedInfo) => void;
  onDisconnected?: (info: EventStreamDisconnectedInfo) => void;
  onHeartbeat?: () => void;
  /** Optional dynamic getter for the latest seen sequence number on reconnect */
  getAfterSeq?: () => number;
  /** Whether the viewer is signed in (evaluated on every (re)connect); omits `?owner=` when true. */
  isAuthenticated?: () => boolean;
  /** Automatic reconnect with bounded exponential backoff (default enabled: 1s -> 2s -> 4s -> 8s -> 10s, max 8 attempts) */
  reconnect?: EventStreamReconnectOptions;
}

function terminalSseMessage(status: number, serverMsg?: string): string {
  if (serverMsg && serverMsg.trim()) return serverMsg.trim();
  if (status === 404 || status === 410) return "项目不存在或已被删除，实时连接已停止";
  return "无权访问该项目，实时连接已停止";
}

/**
 * Subscribe to GET /api/projects/:id/events?after_seq=N via SSE.
 * Registers listeners for all 18 named EngineEvent types, "heartbeat", and fallback "message".
 * Reconnects with bounded exponential backoff up to maxAttempts, probing auth/existence first
 * so terminal HTTP errors (401/403/404/410) stop immediately instead of looping forever.
 */
export function subscribeProjectEvents(
  projectId: string,
  afterSeq: number,
  handlers: EventStreamHandlers
): () => void {
  const reconnectEnabled = handlers.reconnect?.enabled ?? true;
  const initialDelayMs = Math.max(50, handlers.reconnect?.initialDelayMs ?? 1000);
  const maxDelayMs = Math.max(initialDelayMs, handlers.reconnect?.maxDelayMs ?? 10000);
  const maxAttempts = Math.max(
    0,
    handlers.reconnect?.maxAttempts ?? DEFAULT_SSE_MAX_RECONNECT_ATTEMPTS
  );

  let disposed = false;
  let lastSeq = Math.max(0, afterSeq);
  let reconnectAttempt = 0;
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  let probeAbort: AbortController | null = null;
  let currentEs: EventSource | null = null;

  const nextAfterSeq = () => {
    const externalSeq = handlers.getAfterSeq?.() ?? 0;
    if (externalSeq > lastSeq) {
      lastSeq = externalSeq;
    }
    return lastSeq;
  };

  const defaultProbe = async (
    signal: AbortSignal,
    resumeSeq: number
  ): Promise<EventStreamProbeResult | null> => {
    if (typeof fetch !== "function") return null;
    try {
      const res = await fetch(
        `/api/projects/${encodeURIComponent(projectId)}/events/list?after_seq=${resumeSeq}`,
        {
          method: "GET",
          headers: { "X-Owner": getOwnerId() },
          credentials: "same-origin",
          signal,
        }
      );
      // Check terminal HTTP status codes immediately from res.status without waiting on body reads.
      if (TERMINAL_SSE_HTTP_STATUSES.has(res.status)) {
        return { status: res.status };
      }
      return { status: res.status };
    } catch {
      // Transient network error, timeout, or offline — let bounded backoff retry handle it
      return null;
    }
  };

  const handleMessage = (ev: MessageEvent) => {
    if (disposed || !ev.data || typeof ev.data !== "string") return;
    reconnectAttempt = 0;
    try {
      const parsed = JSON.parse(ev.data) as EngineEvent;
      if (parsed && typeof parsed === "object" && parsed.type) {
        if (typeof parsed.seq === "number" && parsed.seq > lastSeq) {
          lastSeq = parsed.seq;
        }
        handlers.onEvent(parsed);
      }
    } catch {
      // Ignore heartbeat / malformed frames
    }
  };

  const handleHeartbeat = () => {
    if (disposed) return;
    reconnectAttempt = 0;
    handlers.onHeartbeat?.();
  };

  const closeSource = (es: EventSource | null) => {
    if (!es) return;
    for (const type of ALL_ENGINE_EVENT_TYPES) {
      es.removeEventListener(type, handleMessage as EventListener);
    }
    es.removeEventListener("heartbeat", handleHeartbeat as EventListener);
    es.onmessage = null;
    es.onopen = null;
    es.onerror = null;
    es.close();
  };

  const scheduleAfterProbe = async (resumeSeq: number) => {
    probeAbort?.abort();
    const controller = new AbortController();
    probeAbort = controller;

    // Compose a bounded 5-second timeout AbortController with the subscription's abort controller
    // so an unanswered/hung probe never stalls reconnects forever.
    const probeController = new AbortController();
    const onSubAbort = () => probeController.abort();
    controller.signal.addEventListener("abort", onSubAbort, { once: true });

    let timedOut = false;
    let timeoutId: ReturnType<typeof setTimeout> | null = null;
    let onCancel: (() => void) | null = null;
    const timeoutPromise = new Promise<null>((resolve) => {
      onCancel = () => resolve(null);
      controller.signal.addEventListener("abort", onCancel, { once: true });
      timeoutId = setTimeout(() => {
        timedOut = true;
        probeController.abort();
        resolve(null);
      }, DEFAULT_SSE_PROBE_TIMEOUT_MS);
    });

    let probeResult: EventStreamProbeResult | null = null;
    try {
      const probePromise = handlers.reconnect?.probe
        ? handlers.reconnect.probe(probeController.signal)
        : defaultProbe(probeController.signal, resumeSeq);
      void probePromise.catch(() => {});
      probeResult = await Promise.race([probePromise, timeoutPromise]);
    } catch {
      probeResult = null;
    } finally {
      if (timeoutId !== null) {
        clearTimeout(timeoutId);
      }
      controller.signal.removeEventListener("abort", onSubAbort);
      if (onCancel) {
        controller.signal.removeEventListener("abort", onCancel);
      }
    }

    if (disposed || controller.signal.aborted) return;
    if (probeAbort === controller) {
      probeAbort = null;
    }
    if (timedOut) {
      probeResult = null;
    }

    if (probeResult && TERMINAL_SSE_HTTP_STATUSES.has(probeResult.status)) {
      const discInfo: EventStreamDisconnectedInfo = {
        reason: "fatal_http",
        status: probeResult.status,
        attempt: reconnectAttempt,
        afterSeq: resumeSeq,
        message: terminalSseMessage(probeResult.status, probeResult.message),
      };
      handlers.onError?.({
        reconnecting: false,
        attempt: reconnectAttempt,
        maxAttempts,
        afterSeq: resumeSeq,
        delayMs: 0,
        status: probeResult.status,
      });
      handlers.onFatalError?.(discInfo);
      handlers.onDisconnected?.(discInfo);
      return;
    }

    const delayMs = Math.min(maxDelayMs, initialDelayMs * Math.pow(2, reconnectAttempt));
    reconnectAttempt += 1;
    handlers.onError?.({
      reconnecting: true,
      attempt: reconnectAttempt,
      maxAttempts,
      afterSeq: resumeSeq,
      delayMs,
      status: probeResult?.status,
    });

    if (reconnectTimer !== null) {
      clearTimeout(reconnectTimer);
    }
    reconnectTimer = setTimeout(() => {
      reconnectTimer = null;
      if (!disposed) {
        connect(nextAfterSeq());
      }
    }, delayMs);
  };

  const connect = (seq: number) => {
    if (disposed) return;
    const url = getEventStreamUrl(projectId, seq, handlers.isAuthenticated?.() ?? false);
    const es = new EventSource(url);
    currentEs = es;

    for (const type of ALL_ENGINE_EVENT_TYPES) {
      es.addEventListener(type, handleMessage as EventListener);
    }
    es.addEventListener("heartbeat", handleHeartbeat as EventListener);
    es.onmessage = handleMessage;

    es.onopen = () => {
      if (disposed || currentEs !== es) return;
      handlers.onOpen?.();
    };

    es.onerror = () => {
      if (disposed || currentEs !== es) return;
      const resumeSeq = nextAfterSeq();

      // Close stale EventSource (whether CLOSED or auto-retrying an outdated after_seq URL)
      closeSource(es);
      currentEs = null;

      if (!reconnectEnabled) {
        const discInfo: EventStreamDisconnectedInfo = {
          reason: "disabled",
          attempt: reconnectAttempt,
          afterSeq: resumeSeq,
          message: "实时连接已断开",
        };
        handlers.onError?.({
          reconnecting: false,
          attempt: reconnectAttempt,
          maxAttempts,
          afterSeq: resumeSeq,
          delayMs: 0,
        });
        handlers.onDisconnected?.(discInfo);
        return;
      }

      if (reconnectAttempt >= maxAttempts) {
        const discInfo: EventStreamDisconnectedInfo = {
          reason: "max_retries",
          attempt: reconnectAttempt,
          afterSeq: resumeSeq,
          message: "实时连接已断开，请点击重新连接以继续同步进度",
        };
        handlers.onError?.({
          reconnecting: false,
          attempt: reconnectAttempt,
          maxAttempts,
          afterSeq: resumeSeq,
          delayMs: 0,
          exhausted: true,
        });
        handlers.onDisconnected?.(discInfo);
        return;
      }

      void scheduleAfterProbe(resumeSeq);
    };
  };

  connect(nextAfterSeq());

  return () => {
    disposed = true;
    if (probeAbort) {
      probeAbort.abort();
      probeAbort = null;
    }
    if (reconnectTimer !== null) {
      clearTimeout(reconnectTimer);
      reconnectTimer = null;
    }
    closeSource(currentEs);
    currentEs = null;
  };
}
