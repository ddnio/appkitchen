import type { AuthUser, FeaturedExample } from "../types";
import { ApiError, isAbortError, parseHomeExamples } from "./client";

export interface AdminOverview {
  day: string;
  timezone: string;
  today_runs: number;
  today_done_runs: number;
  today_error_runs: number;
  today_stopped_runs: number;
  today_waiting_runs?: number;
  today_cost_usd: number;
  today_credits: number;
  today_tokens_in: number;
  today_tokens_out: number;
  today_images: number;
  active_users_today: number;
  total_users: number;
  total_projects: number;
  published_projects: number;
  global_daily_cap: number;
  global_used_credits: number;
}

export interface AdminUserRow {
  id: string;
  email: string;
  name: string;
  role: "user" | "admin";
  status: "active" | "disabled";
  daily_quota: number | null;
  effective_daily_quota: number;
  today_used_credits: number;
  project_count: number;
  published_count: number;
  last_login_at: string;
  created_at: string;
}

export interface AdminRunRow {
  run_id: string;
  subject: string;
  user_email: string;
  project_id: string;
  kind: string;
  day: string;
  cost: number;
  tokens_in: number;
  tokens_out: number;
  image_count: number;
  cost_usd: number;
  status: "reserved" | "charged" | "refunded";
  outcome: string;
  model: string;
  duration_ms: number;
  created_at: string;
  settled_at: string;
}

export interface AdminSiteSettings {
  daily_credit_quota: number;
  guest_daily_credit_quota: number;
  global_daily_credit_cap: number;
  guest_global_daily_credit_cap: number;
  registration_mode: "open" | "closed";
}

export interface AdminModelsReadonly {
  base_url: string;
  key_set: boolean;
  key_last4: string;
  model_fast: string;
  model_strong: string;
  model_image: string;
}

export interface AdminModelPricing {
  fast_input_per_1m_usd: number;
  fast_output_per_1m_usd: number;
  strong_input_per_1m_usd: number;
  strong_output_per_1m_usd: number;
  image_per_unit_usd: number;
}

export type AdminModelConnectionSource = "env" | "db" | "none";

export interface AdminModelsConfig {
  base_url: string;
  key_set: boolean;
  key_last4: string;
  connection_source: AdminModelConnectionSource;
  connection_env_locked: boolean;
  model_fast: string;
  model_strong: string;
  model_image: string;
  pricing: AdminModelPricing;
  version: number;
  allow_private_base_url?: boolean;
  allow_insecure_base_url?: boolean;
}

export interface AdminModelsPatch {
  base_url?: string;
  api_key?: string;
  model_fast?: string;
  model_strong?: string;
  model_image?: string;
  pricing?: AdminModelPricing;
}

export interface AdminModelsTestRequest {
  base_url?: string;
  api_key?: string;
  model_fast?: string;
  model_strong?: string;
}

export interface AdminModelsTestResponse {
  ok: boolean;
  http_status: number;
  latency_ms: number;
  model_found: boolean;
  error?: string;
}

export interface AdminSettingsResponse {
  settings: AdminSiteSettings;
  env_locked: Record<keyof AdminSiteSettings, boolean>;
  models_readonly: AdminModelsReadonly;
}

export interface AdminAuditRow {
  id: number;
  actor_id: string;
  actor_email: string;
  action: string;
  target: string;
  detail_json: string;
  ip_hash: string;
  created_at: string;
}

export interface AdminPagedResponse<T> {
  items: T[];
  total: number;
  page: number;
  limit: number;
}

export interface AdminUsersQuery {
  q?: string;
  page?: number;
  limit?: number;
}

export interface AdminUserPatch {
  status?: "active" | "disabled";
  role?: "user" | "admin";
  daily_quota?: number | null;
}

export interface AdminGrantRequest {
  credits: number;
  reason?: string;
}

export interface AdminRunsQuery {
  subject?: string;
  day?: string;
  outcome?: string;
  page?: number;
  limit?: number;
}

export interface AdminAuditQuery {
  page?: number;
  limit?: number;
}

export type AdminSettingsPatch = Partial<AdminSiteSettings>;

export type ShowcaseMode = "curated" | "open";
export type ShowcaseEntryState = "featured" | "hidden" | "default";

export interface AdminShowcaseItem {
  project_id: string;
  slug: string;
  name: string;
  published_name: string;
  owner: string;
  owner_email: string;
  engine: string;
  published_version_n: number;
  published_at: string;
  showcase_state: ShowcaseEntryState;
  rank: number;
  pinned_version_n: number;
  needs_review: boolean;
}

export interface AdminShowcaseResponse {
  showcase_mode: ShowcaseMode;
  items: AdminShowcaseItem[];
  home_examples: FeaturedExample[] | null;
}

/**
 * Cookie-only Admin API request helper.
 * Strictly uses `credentials: "include"` and NEVER attaches `X-Owner`.
 */
async function adminRequest<T>(path: string, init?: RequestInit): Promise<T> {
  const headers = new Headers(init?.headers);
  headers.delete("X-Owner");
  if (init?.body !== undefined && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json");
  }

  let res: Response;
  try {
    res = await fetch(path, {
      ...init,
      headers,
      credentials: "include",
    });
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
    }
    throw new ApiError(res.status, errMsg, errCode);
  }

  return json as T;
}

function normalizePaged<T>(
  raw: Record<string, unknown> | null | undefined,
  altKey: "users" | "runs" | "audit",
  fallbackPage: number,
  fallbackLimit: number
): AdminPagedResponse<T> {
  const rec = raw && typeof raw === "object" ? raw : {};
  const list = Array.isArray(rec.items)
    ? (rec.items as T[])
    : Array.isArray(rec[altKey])
      ? (rec[altKey] as T[])
      : [];
  const total = typeof rec.total === "number" && Number.isFinite(rec.total) ? rec.total : list.length;
  const page = typeof rec.page === "number" && Number.isFinite(rec.page) ? rec.page : fallbackPage;
  const limit = typeof rec.limit === "number" && Number.isFinite(rec.limit) ? rec.limit : fallbackLimit;
  return { items: list, total, page, limit };
}

function readNum(rec: Record<string, unknown>, key: string): number {
  const v = rec[key];
  return typeof v === "number" && Number.isFinite(v) ? v : 0;
}

function normalizeSettingsResponse(raw: Record<string, unknown>): AdminSettingsResponse {
  const source =
    raw.settings && typeof raw.settings === "object" && !Array.isArray(raw.settings)
      ? (raw.settings as Record<string, unknown>)
      : raw;

  const settings: AdminSiteSettings = {
    daily_credit_quota: readNum(source, "daily_credit_quota"),
    guest_daily_credit_quota: readNum(source, "guest_daily_credit_quota"),
    global_daily_credit_cap: readNum(source, "global_daily_credit_cap"),
    guest_global_daily_credit_cap: readNum(source, "guest_global_daily_credit_cap"),
    registration_mode: source.registration_mode === "closed" ? "closed" : "open",
  };

  const rawLocked =
    raw.env_locked && typeof raw.env_locked === "object" && !Array.isArray(raw.env_locked)
      ? (raw.env_locked as Record<string, unknown>)
      : {};

  const env_locked: Record<keyof AdminSiteSettings, boolean> = {
    daily_credit_quota: Boolean(rawLocked.daily_credit_quota),
    guest_daily_credit_quota: Boolean(rawLocked.guest_daily_credit_quota),
    global_daily_credit_cap: Boolean(rawLocked.global_daily_credit_cap),
    guest_global_daily_credit_cap: Boolean(rawLocked.guest_global_daily_credit_cap),
    registration_mode: Boolean(rawLocked.registration_mode),
  };

  const rawModels =
    raw.models_readonly &&
    typeof raw.models_readonly === "object" &&
    !Array.isArray(raw.models_readonly)
      ? (raw.models_readonly as Record<string, unknown>)
      : {};

  const models_readonly: AdminModelsReadonly = {
    base_url: typeof rawModels.base_url === "string" ? rawModels.base_url : "",
    key_set: Boolean(rawModels.key_set),
    key_last4: typeof rawModels.key_last4 === "string" ? rawModels.key_last4 : "",
    model_fast: typeof rawModels.model_fast === "string" ? rawModels.model_fast : "",
    model_strong: typeof rawModels.model_strong === "string" ? rawModels.model_strong : "",
    model_image: typeof rawModels.model_image === "string" ? rawModels.model_image : "",
  };

  return { settings, env_locked, models_readonly };
}

function normalizeModelsConfig(raw: Record<string, unknown> | null | undefined): AdminModelsConfig {
  const rec = raw && typeof raw === "object" ? raw : {};
  const rawPricing =
    rec.pricing && typeof rec.pricing === "object" && !Array.isArray(rec.pricing)
      ? (rec.pricing as Record<string, unknown>)
      : {};

  const connectionSource: AdminModelConnectionSource =
    rec.connection_source === "env" || rec.connection_source === "db"
      ? rec.connection_source
      : "none";

  const config: AdminModelsConfig = {
    base_url: typeof rec.base_url === "string" ? rec.base_url : "",
    key_set: Boolean(rec.key_set),
    key_last4: typeof rec.key_last4 === "string" ? rec.key_last4 : "",
    connection_source: connectionSource,
    connection_env_locked: Boolean(rec.connection_env_locked),
    model_fast: typeof rec.model_fast === "string" ? rec.model_fast : "",
    model_strong: typeof rec.model_strong === "string" ? rec.model_strong : "",
    model_image: typeof rec.model_image === "string" ? rec.model_image : "",
    pricing: {
      fast_input_per_1m_usd: readNum(rawPricing, "fast_input_per_1m_usd"),
      fast_output_per_1m_usd: readNum(rawPricing, "fast_output_per_1m_usd"),
      strong_input_per_1m_usd: readNum(rawPricing, "strong_input_per_1m_usd"),
      strong_output_per_1m_usd: readNum(rawPricing, "strong_output_per_1m_usd"),
      image_per_unit_usd: readNum(rawPricing, "image_per_unit_usd"),
    },
    version: readNum(rec, "version"),
  };

  if (typeof rec.allow_private_base_url === "boolean") {
    config.allow_private_base_url = rec.allow_private_base_url;
  }
  if (typeof rec.allow_insecure_base_url === "boolean") {
    config.allow_insecure_base_url = rec.allow_insecure_base_url;
  }

  return config;
}

function normalizeModelsTestResponse(
  raw: Record<string, unknown> | null | undefined
): AdminModelsTestResponse {
  const rec = raw && typeof raw === "object" ? raw : {};
  const res: AdminModelsTestResponse = {
    ok: Boolean(rec.ok),
    http_status: readNum(rec, "http_status"),
    latency_ms: readNum(rec, "latency_ms"),
    model_found: Boolean(rec.model_found),
  };
  if (typeof rec.error === "string" && rec.error) {
    res.error = rec.error;
  }
  return res;
}

function normalizeShowcaseMode(raw: unknown): ShowcaseMode {
  return raw === "open" ? "open" : "curated";
}

function normalizeShowcaseItem(raw: Record<string, unknown>): AdminShowcaseItem {
  const state: ShowcaseEntryState =
    raw.showcase_state === "featured" || raw.showcase_state === "hidden"
      ? raw.showcase_state
      : "default";
  return {
    project_id: typeof raw.project_id === "string" ? raw.project_id : "",
    slug: typeof raw.slug === "string" ? raw.slug : "",
    name: typeof raw.name === "string" ? raw.name : "",
    published_name: typeof raw.published_name === "string" ? raw.published_name : "",
    owner: typeof raw.owner === "string" ? raw.owner : "",
    owner_email: typeof raw.owner_email === "string" ? raw.owner_email : "",
    engine: typeof raw.engine === "string" ? raw.engine : "",
    published_version_n: readNum(raw, "published_version_n"),
    published_at: typeof raw.published_at === "string" ? raw.published_at : "",
    showcase_state: state,
    rank: readNum(raw, "rank"),
    pinned_version_n: readNum(raw, "pinned_version_n"),
    needs_review: Boolean(raw.needs_review),
  };
}

function normalizeShowcaseResponse(
  raw: Record<string, unknown> | null | undefined
): AdminShowcaseResponse {
  const rec = raw && typeof raw === "object" ? raw : {};
  const rawItems = Array.isArray(rec.items) ? rec.items : [];
  const items: AdminShowcaseItem[] = [];
  for (const entry of rawItems) {
    if (entry && typeof entry === "object" && !Array.isArray(entry)) {
      items.push(normalizeShowcaseItem(entry as Record<string, unknown>));
    }
  }
  return {
    showcase_mode: normalizeShowcaseMode(rec.showcase_mode),
    items,
    home_examples: parseHomeExamples(rec.home_examples),
  };
}

export const adminApi = {
  getOverview(init?: { signal?: AbortSignal }): Promise<AdminOverview> {
    return adminRequest<AdminOverview>("/api/admin/overview", {
      method: "GET",
      signal: init?.signal,
    });
  },

  async listUsers(
    query: AdminUsersQuery = {},
    init?: { signal?: AbortSignal }
  ): Promise<AdminPagedResponse<AdminUserRow>> {
    const page = query.page ?? 1;
    const limit = query.limit ?? 20;
    const params = new URLSearchParams();
    if (query.q?.trim()) params.set("q", query.q.trim());
    params.set("page", String(page));
    params.set("limit", String(limit));
    const raw = await adminRequest<Record<string, unknown>>(
      `/api/admin/users?${params.toString()}`,
      {
        method: "GET",
        signal: init?.signal,
      }
    );
    return normalizePaged<AdminUserRow>(raw, "users", page, limit);
  },

  updateUser(id: string, patch: AdminUserPatch): Promise<{ user: AuthUser }> {
    return adminRequest<{ user: AuthUser }>(
      `/api/admin/users/${encodeURIComponent(id)}`,
      {
        method: "PATCH",
        body: JSON.stringify(patch),
      }
    );
  },

  grantCredits(id: string, payload: AdminGrantRequest): Promise<{ ok: true }> {
    const body: AdminGrantRequest = { credits: payload.credits };
    const reason = payload.reason?.trim();
    if (reason) body.reason = reason;
    return adminRequest<{ ok: true }>(
      `/api/admin/users/${encodeURIComponent(id)}/grant`,
      {
        method: "POST",
        body: JSON.stringify(body),
      }
    );
  },

  resetPassword(id: string): Promise<{ temp_password: string }> {
    return adminRequest<{ temp_password: string }>(
      `/api/admin/users/${encodeURIComponent(id)}/reset-password`,
      {
        method: "POST",
        body: JSON.stringify({}),
      }
    );
  },

  async listRuns(
    query: AdminRunsQuery = {},
    init?: { signal?: AbortSignal }
  ): Promise<AdminPagedResponse<AdminRunRow>> {
    const page = query.page ?? 1;
    const limit = query.limit ?? 30;
    const params = new URLSearchParams();
    if (query.subject?.trim()) params.set("subject", query.subject.trim());
    if (query.day?.trim()) params.set("day", query.day.trim());
    if (query.outcome?.trim()) params.set("outcome", query.outcome.trim());
    params.set("page", String(page));
    params.set("limit", String(limit));
    const raw = await adminRequest<Record<string, unknown>>(
      `/api/admin/runs?${params.toString()}`,
      {
        method: "GET",
        signal: init?.signal,
      }
    );
    return normalizePaged<AdminRunRow>(raw, "runs", page, limit);
  },

  async getSettings(init?: { signal?: AbortSignal }): Promise<AdminSettingsResponse> {
    const raw = await adminRequest<Record<string, unknown>>("/api/admin/settings", {
      method: "GET",
      signal: init?.signal,
    });
    return normalizeSettingsResponse(raw);
  },

  async updateSettings(patch: AdminSettingsPatch): Promise<AdminSettingsResponse> {
    const raw = await adminRequest<Record<string, unknown>>("/api/admin/settings", {
      method: "PATCH",
      body: JSON.stringify(patch),
    });
    return normalizeSettingsResponse(raw);
  },

  async getModels(init?: { signal?: AbortSignal }): Promise<AdminModelsConfig> {
    const raw = await adminRequest<Record<string, unknown>>("/api/admin/models", {
      method: "GET",
      signal: init?.signal,
    });
    return normalizeModelsConfig(raw);
  },

  async updateModels(patch: AdminModelsPatch): Promise<AdminModelsConfig> {
    const raw = await adminRequest<Record<string, unknown>>("/api/admin/models", {
      method: "PATCH",
      body: JSON.stringify(patch),
    });
    return normalizeModelsConfig(raw);
  },

  async testModelsConnection(
    payload: AdminModelsTestRequest = {}
  ): Promise<AdminModelsTestResponse> {
    const raw = await adminRequest<Record<string, unknown>>("/api/admin/models/test", {
      method: "POST",
      body: JSON.stringify(payload),
    });
    return normalizeModelsTestResponse(raw);
  },

  async listAudit(
    query: AdminAuditQuery = {},
    init?: { signal?: AbortSignal }
  ): Promise<AdminPagedResponse<AdminAuditRow>> {
    const page = query.page ?? 1;
    const limit = query.limit ?? 30;
    const params = new URLSearchParams();
    params.set("page", String(page));
    params.set("limit", String(limit));
    const raw = await adminRequest<Record<string, unknown>>(
      `/api/admin/audit?${params.toString()}`,
      {
        method: "GET",
        signal: init?.signal,
      }
    );
    return normalizePaged<AdminAuditRow>(raw, "audit", page, limit);
  },

  async getShowcase(init?: { signal?: AbortSignal }): Promise<AdminShowcaseResponse> {
    const raw = await adminRequest<Record<string, unknown>>("/api/admin/showcase", {
      method: "GET",
      signal: init?.signal,
    });
    return normalizeShowcaseResponse(raw);
  },

  async setShowcaseMode(mode: ShowcaseMode): Promise<{ showcase_mode: ShowcaseMode }> {
    const raw = await adminRequest<Record<string, unknown>>("/api/admin/showcase/mode", {
      method: "PUT",
      body: JSON.stringify({ showcase_mode: mode }),
    });
    return { showcase_mode: normalizeShowcaseMode(raw?.showcase_mode ?? mode) };
  },

  upsertShowcaseEntry(
    projectId: string,
    state: "featured" | "hidden",
    rank?: number,
    expectedVersion?: number
  ): Promise<{ ok: true }> {
    const body: {
      state: "featured" | "hidden";
      rank?: number;
      expected_version?: number;
    } = { state };
    if (rank !== undefined) {
      body.rank = rank;
    }
    if (expectedVersion !== undefined) {
      body.expected_version = expectedVersion;
    }
    return adminRequest<{ ok: true }>(
      `/api/admin/showcase/${encodeURIComponent(projectId)}`,
      {
        method: "PUT",
        body: JSON.stringify(body),
      }
    );
  },

  async reorderShowcase(items: Array<{ project_id: string; rank: number }>): Promise<void> {
    await adminRequest<unknown>("/api/admin/showcase/reorder", {
      method: "PUT",
      body: JSON.stringify({ items }),
    });
  },

  deleteShowcaseEntry(projectId: string): Promise<{ ok: true }> {
    return adminRequest<{ ok: true }>(
      `/api/admin/showcase/${encodeURIComponent(projectId)}`,
      {
        method: "DELETE",
      }
    );
  },

  takedownShowcaseProject(projectId: string): Promise<{ ok: true }> {
    return adminRequest<{ ok: true }>(
      `/api/admin/showcase/${encodeURIComponent(projectId)}/takedown`,
      {
        method: "POST",
        body: JSON.stringify({}),
      }
    );
  },

  resetShowcaseData(projectId: string): Promise<{ ok: true }> {
    return adminRequest<{ ok: true }>(
      `/api/admin/showcase/${encodeURIComponent(projectId)}/reset-data`,
      {
        method: "POST",
        body: JSON.stringify({}),
      }
    );
  },

  async setHomeExamples(
    examples: FeaturedExample[] | null
  ): Promise<{ home_examples: FeaturedExample[] | null }> {
    const raw = await adminRequest<Record<string, unknown>>("/api/admin/showcase/examples", {
      method: "PUT",
      body: JSON.stringify({ home_examples: examples }),
    });
    return {
      home_examples:
        raw && "home_examples" in raw ? parseHomeExamples(raw.home_examples) : examples,
    };
  },
};
