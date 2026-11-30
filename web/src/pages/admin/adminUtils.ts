import type { FeaturedExample } from "../../types";
import type {
  AdminModelPricing,
  AdminModelsConfig,
  AdminModelsPatch,
  AdminModelsTestRequest,
  AdminSettingsPatch,
  AdminShowcaseItem,
  AdminSiteSettings,
  AdminUserRow,
} from "../../api/admin";

export type AdminTab = "overview" | "users" | "runs" | "settings" | "showcase" | "audit";

export type AdminUserAction =
  | "toggle_status"
  | "toggle_role"
  | "quota"
  | "grant"
  | "reset_password";

export const SITE_SETTING_KEYS: readonly (keyof AdminSiteSettings)[] = [
  "daily_credit_quota",
  "guest_daily_credit_quota",
  "global_daily_credit_cap",
  "guest_global_daily_credit_cap",
  "registration_mode",
] as const;

export function parseAdminTab(raw: string | null | undefined): AdminTab {
  switch (raw) {
    case "users":
    case "runs":
    case "settings":
    case "showcase":
    case "audit":
      return raw;
    default:
      return "overview";
  }
}

/**
 * Format USD cost with crisp precision.
 * - When `digits` is provided, always uses fixed `digits` decimal places (e.g. `$0.0000`).
 * - Otherwise uses 2 decimals for `$0` and `>= $0.01`, and 4 decimals for small sub-cent values.
 */
export function formatUSD(amount: number, digits?: number): string {
  if (!Number.isFinite(amount)) {
    return `$${(0).toFixed(digits ?? 2)}`;
  }
  const negative = amount < 0;
  const abs = Math.abs(amount);
  const resolvedDigits =
    digits !== undefined ? digits : abs > 0 && abs < 0.01 ? 4 : 2;
  const formatted = abs.toFixed(resolvedDigits);
  return `${negative ? "-" : ""}$${formatted}`;
}

/**
 * Format token count into compact human-readable notation (`0`, `840`, `1.5K`, `125K`, `1.25M`).
 */
export function formatTokens(count: number): string {
  if (!Number.isFinite(count) || count <= 0) return "0";
  if (count < 1_000) return String(Math.round(count));
  if (count < 1_000_000) {
    const val = count / 1_000;
    if (val >= 100) return `${val.toFixed(0)}K`;
    return `${val.toFixed(1).replace(/\.0$/, "")}K`;
  }
  const val = count / 1_000_000;
  if (val >= 100) return `${val.toFixed(0)}M`;
  return `${val.toFixed(2).replace(/(\.\d*?[1-9])0+$/, "$1").replace(/\.0+$/, "")}M`;
}

/**
 * Compute completion percentage (`0` to `100`, rounded to 1 decimal place).
 * Returns `null` when total runs is 0 or invalid.
 */
export function computeSuccessRate(done: number, total: number): number | null {
  if (!Number.isFinite(done) || !Number.isFinite(total) || total <= 0) {
    return null;
  }
  const clamped = Math.max(0, Math.min(done, total));
  return Math.round((clamped / total) * 1000) / 10;
}

/**
 * Guard against self-ban or self-demotion by the currently signed-in admin.
 */
export function canMutateAdminUser(
  targetUser: Pick<AdminUserRow, "id" | "role" | "status">,
  currentAdminId: string | null | undefined,
  action: AdminUserAction
): boolean {
  if (!currentAdminId) return false;
  if (targetUser.id === currentAdminId) {
    if (action === "toggle_status" || action === "toggle_role") {
      return false;
    }
  }
  return true;
}

/**
 * Build a minimal PATCH payload for site settings:
 * - Strictly omits any field locked by environment variables (`envLocked[key] === true`)
 * - Strictly omits unchanged fields (`draft[key] === original[key]`)
 */
export function buildSettingsPatch(
  draft: AdminSiteSettings,
  original: AdminSiteSettings,
  envLocked: Partial<Record<keyof AdminSiteSettings, boolean>>
): AdminSettingsPatch {
  const patch: AdminSettingsPatch = {};
  for (const key of SITE_SETTING_KEYS) {
    if (envLocked[key]) continue;
    if (draft[key] !== original[key]) {
      (patch as Record<string, unknown>)[key] = draft[key];
    }
  }
  return patch;
}

/**
 * Parse personal daily quota input. Empty string restores the site default (`null`).
 */
export function parseQuotaInput(
  raw: string
): { ok: true; value: number | null } | { ok: false; error: string } {
  const trimmed = raw.trim();
  if (trimmed === "") {
    return { ok: true, value: null };
  }
  if (!/^\d+$/.test(trimmed)) {
    return { ok: false, error: "请输入非负整数，或留空恢复默认" };
  }
  const parsed = Number.parseInt(trimmed, 10);
  if (!Number.isSafeInteger(parsed) || parsed < 0) {
    return { ok: false, error: "请输入有效的非负整数" };
  }
  return { ok: true, value: parsed };
}

/**
 * Parse temporary bonus credit grant input (positive integer).
 */
export function parseGrantCredits(
  raw: string
): { ok: true; value: number } | { ok: false; error: string } {
  const trimmed = raw.trim();
  if (!/^\d+$/.test(trimmed)) {
    return { ok: false, error: "请输入正整数积分" };
  }
  const parsed = Number.parseInt(trimmed, 10);
  if (!Number.isSafeInteger(parsed) || parsed <= 0 || parsed > 10_000) {
    return { ok: false, error: "赠送积分需在 1 到 10,000 之间" };
  }
  return { ok: true, value: parsed };
}

export function formatAdminDateTime(iso?: string | null): string {
  if (!iso) return "—";
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "—";
  const y = date.getFullYear();
  const m = String(date.getMonth() + 1).padStart(2, "0");
  const d = String(date.getDate()).padStart(2, "0");
  const hh = String(date.getHours()).padStart(2, "0");
  const mm = String(date.getMinutes()).padStart(2, "0");
  const ss = String(date.getSeconds()).padStart(2, "0");
  return `${y}-${m}-${d} ${hh}:${mm}:${ss}`;
}

export function formatAdminShortTime(iso?: string | null): string {
  if (!iso) return "—";
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "—";
  const m = String(date.getMonth() + 1).padStart(2, "0");
  const d = String(date.getDate()).padStart(2, "0");
  const hh = String(date.getHours()).padStart(2, "0");
  const mm = String(date.getMinutes()).padStart(2, "0");
  const ss = String(date.getSeconds()).padStart(2, "0");
  return `${m}-${d} ${hh}:${mm}:${ss}`;
}

export function formatDetailJson(raw?: string | null): string {
  if (!raw) return "—";
  const trimmed = raw.trim();
  if (!trimmed || trimmed === "{}" || trimmed === "null") return "—";
  try {
    const parsed = JSON.parse(trimmed) as unknown;
    if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
      const entries = Object.entries(parsed as Record<string, unknown>);
      if (entries.length === 0) return "—";
      return entries
        .map(([k, v]) => {
          const val =
            v === null
              ? "null"
              : typeof v === "object"
                ? JSON.stringify(v)
                : String(v);
          return `${k}: ${val}`;
        })
        .join(" · ");
    }
    return String(parsed);
  } catch {
    return trimmed;
  }
}

export function computeTotalPages(total: number, limit: number): number {
  if (!Number.isFinite(total) || total <= 0 || !Number.isFinite(limit) || limit <= 0) {
    return 1;
  }
  return Math.max(1, Math.ceil(total / limit));
}

export type ModelPricingField = keyof AdminModelPricing;

export const MODEL_PRICING_FIELDS: readonly ModelPricingField[] = [
  "fast_input_per_1m_usd",
  "fast_output_per_1m_usd",
  "strong_input_per_1m_usd",
  "strong_output_per_1m_usd",
  "image_per_unit_usd",
] as const;

export const MAX_MODEL_PRICING_USD = 10_000;

export interface ModelPricingValidationResult {
  valid: boolean;
  errors: Partial<Record<ModelPricingField, string>>;
}

/**
 * Validate all 5 USD model pricing fields (must be finite, >= 0, <= MAX_MODEL_PRICING_USD).
 */
export function validateModelPricing(pricing: AdminModelPricing): ModelPricingValidationResult {
  const errors: Partial<Record<ModelPricingField, string>> = {};
  for (const field of MODEL_PRICING_FIELDS) {
    const val = pricing[field];
    if (typeof val !== "number" || !Number.isFinite(val)) {
      errors[field] = "请输入有效数字";
    } else if (val < 0) {
      errors[field] = "费率不能为负数";
    } else if (val > MAX_MODEL_PRICING_USD) {
      errors[field] = `费率不能超过 ${MAX_MODEL_PRICING_USD}`;
    }
  }
  return {
    valid: Object.keys(errors).length === 0,
    errors,
  };
}

/**
 * Parse a decimal USD pricing text input (non-negative finite number).
 */
export function parsePricingInput(
  raw: string
): { ok: true; value: number } | { ok: false; error: string } {
  const trimmed = raw.trim();
  if (!trimmed || !/^(?:\d+(?:\.\d+)?|\.\d+)$/.test(trimmed)) {
    return { ok: false, error: "请输入非负数字" };
  }
  const parsed = Number(trimmed);
  if (!Number.isFinite(parsed) || parsed < 0) {
    return { ok: false, error: "请输入非负数字" };
  }
  if (parsed > MAX_MODEL_PRICING_USD) {
    return { ok: false, error: `费率不能超过 ${MAX_MODEL_PRICING_USD}` };
  }
  return { ok: true, value: parsed };
}

export interface AdminModelsDraft {
  base_url: string;
  api_key: string;
  model_fast: string;
  model_strong: string;
  model_image: string;
  pricing: AdminModelPricing;
}

export type BuildModelsPatchResult =
  | { ok: true; patch: AdminModelsPatch; hasChanges: boolean }
  | {
      ok: false;
      error: string;
      field?: "base_url" | "api_key" | "model_fast" | "model_strong" | "pricing";
    };

export type BuildModelsTestResult =
  | { ok: true; payload: AdminModelsTestRequest }
  | { ok: false; error: string; field?: "base_url" | "api_key" };

export function isModelBaseUrlChanged(
  current: Pick<AdminModelsConfig, "base_url" | "connection_env_locked">,
  draftBaseUrl: string
): boolean {
  if (current.connection_env_locked) return false;
  return draftBaseUrl.trim() !== current.base_url.trim();
}

/**
 * Build a minimal PATCH payload for `/api/admin/models`:
 * - Strictly omits `base_url` and `api_key` when `current.connection_env_locked === true`.
 * - Requires non-empty `api_key` whenever `!connection_env_locked` and `base_url` changed.
 * - Validates pricing and includes full `pricing` object only when at least one rate changed.
 */
export function buildModelsPatch(
  current: AdminModelsConfig,
  draft: AdminModelsDraft
): BuildModelsPatchResult {
  const patch: AdminModelsPatch = {};

  if (!current.connection_env_locked) {
    const currUrl = current.base_url.trim();
    const nextUrl = draft.base_url.trim();
    const nextKey = draft.api_key.trim();
    const urlChanged = nextUrl !== currUrl;

    if (urlChanged) {
      if (!nextKey) {
        return {
          ok: false,
          error: "修改网关地址时必须重新填写 API Key",
          field: "api_key",
        };
      }
      if (!nextUrl) {
        return {
          ok: false,
          error: "网关地址不能为空",
          field: "base_url",
        };
      }
      patch.base_url = nextUrl;
      patch.api_key = nextKey;
    } else if (nextKey) {
      if (!nextUrl) {
        return {
          ok: false,
          error: "请先填写网关地址 (Base URL)",
          field: "base_url",
        };
      }
      patch.api_key = nextKey;
    }
  }

  const currFast = current.model_fast.trim();
  const nextFast = draft.model_fast.trim();
  if (nextFast !== currFast) {
    if (!nextFast) {
      return {
        ok: false,
        error: "快模型名称不能为空",
        field: "model_fast",
      };
    }
    patch.model_fast = nextFast;
  }

  const currStrong = current.model_strong.trim();
  const nextStrong = draft.model_strong.trim();
  if (nextStrong !== currStrong) {
    if (!nextStrong) {
      return {
        ok: false,
        error: "强模型名称不能为空",
        field: "model_strong",
      };
    }
    patch.model_strong = nextStrong;
  }

  const currImage = current.model_image.trim();
  const nextImage = draft.model_image.trim();
  if (nextImage !== currImage) {
    patch.model_image = nextImage;
  }

  const pricingValidation = validateModelPricing(draft.pricing);
  if (!pricingValidation.valid) {
    const firstErr = Object.values(pricingValidation.errors)[0] ?? "费率配置无效";
    return {
      ok: false,
      error: firstErr,
      field: "pricing",
    };
  }

  const pricingChanged = MODEL_PRICING_FIELDS.some(
    (field) => draft.pricing[field] !== current.pricing[field]
  );
  if (pricingChanged) {
    patch.pricing = {
      fast_input_per_1m_usd: draft.pricing.fast_input_per_1m_usd,
      fast_output_per_1m_usd: draft.pricing.fast_output_per_1m_usd,
      strong_input_per_1m_usd: draft.pricing.strong_input_per_1m_usd,
      strong_output_per_1m_usd: draft.pricing.strong_output_per_1m_usd,
      image_per_unit_usd: draft.pricing.image_per_unit_usd,
    };
  }

  return {
    ok: true,
    patch,
    hasChanges: Object.keys(patch).length > 0,
  };
}

/**
 * Build a safe payload for `POST /api/admin/models/test`:
 * - Strictly omits `base_url` and `api_key` when `current.connection_env_locked === true`.
 * - Blocks testing a changed `base_url` without a freshly entered `api_key`.
 */
export function buildModelsTestPayload(
  current: AdminModelsConfig,
  draft: AdminModelsDraft
): BuildModelsTestResult {
  const payload: AdminModelsTestRequest = {};

  if (!current.connection_env_locked) {
    const currUrl = current.base_url.trim();
    const nextUrl = draft.base_url.trim();
    const nextKey = draft.api_key.trim();
    const urlChanged = nextUrl !== currUrl;

    if (urlChanged && !nextKey) {
      return {
        ok: false,
        error: "修改网关地址时必须重新填写 API Key",
        field: "api_key",
      };
    }
    if (!nextUrl) {
      return {
        ok: false,
        error: "请先填写网关地址 (Base URL)",
        field: "base_url",
      };
    }
    if (!current.key_set && !nextKey) {
      return {
        ok: false,
        error: "请先填写 API Key 再测试连接",
        field: "api_key",
      };
    }

    if (urlChanged || nextKey) {
      payload.base_url = nextUrl;
      if (nextKey) {
        payload.api_key = nextKey;
      }
    }
  }

  const nextFast = draft.model_fast.trim();
  const nextStrong = draft.model_strong.trim();
  if (nextFast) payload.model_fast = nextFast;
  if (nextStrong) payload.model_strong = nextStrong;

  return { ok: true, payload };
}

export const VALID_HOME_EXAMPLE_ICONS = ["wallet", "timer", "vote", "kanban"] as const;
export type ValidHomeExampleIcon = (typeof VALID_HOME_EXAMPLE_ICONS)[number];

const VALID_HOME_EXAMPLE_ICON_SET = new Set<string>(VALID_HOME_EXAMPLE_ICONS);

export const MAX_HOME_EXAMPLES = 8;
export const HOME_EXAMPLE_LIMITS = {
  title: 20,
  subtitle: 40,
  tag: 16,
  prompt: 1000,
} as const;

export function countRunes(str: string): number {
  return Array.from(str).length;
}

export interface HomeExampleItemErrors {
  id?: string;
  title?: string;
  subtitle?: string;
  tag?: string;
  icon?: string;
  prompt?: string;
}

export type ValidateHomeExamplesResult =
  | { ok: true; items: FeaturedExample[] }
  | { ok: false; error: string; itemErrors: Record<number, HomeExampleItemErrors> };

/**
 * Validate and normalize a custom `home_examples` draft list before sending to
 * `PUT /api/admin/showcase/examples`.
 */
export function validateHomeExamplesDraft(
  items: readonly FeaturedExample[]
): ValidateHomeExamplesResult {
  if (!Array.isArray(items) || items.length === 0) {
    return {
      ok: false,
      error: "至少保留 1 个示例，或点击「恢复内置默认」",
      itemErrors: {},
    };
  }
  if (items.length > MAX_HOME_EXAMPLES) {
    return {
      ok: false,
      error: `首页快捷示例最多配置 ${MAX_HOME_EXAMPLES} 个`,
      itemErrors: {},
    };
  }

  const itemErrors: Record<number, HomeExampleItemErrors> = {};
  const normalized: FeaturedExample[] = [];
  const seenIds = new Set<string>();
  let firstError: string | null = null;

  const recordError = (idx: number, field: keyof HomeExampleItemErrors, msg: string) => {
    if (!itemErrors[idx]) itemErrors[idx] = {};
    if (!itemErrors[idx][field]) {
      itemErrors[idx][field] = msg;
    }
    if (!firstError) {
      firstError = `示例 #${idx + 1}：${msg}`;
    }
  };

  for (let i = 0; i < items.length; i++) {
    const raw = items[i];
    const id = typeof raw.id === "string" ? raw.id.trim() : "";
    const title = typeof raw.title === "string" ? raw.title.trim() : "";
    const subtitle = typeof raw.subtitle === "string" ? raw.subtitle.trim() : "";
    const tag = typeof raw.tag === "string" ? raw.tag.trim() : "";
    const prompt = typeof raw.prompt === "string" ? raw.prompt.trim() : "";
    const icon = typeof raw.icon === "string" ? raw.icon.trim() : "";

    if (!id) {
      recordError(i, "id", "示例标识不能为空");
    } else if (seenIds.has(id)) {
      recordError(i, "id", "示例标识不能重复");
    } else {
      seenIds.add(id);
    }

    if (!title) {
      recordError(i, "title", "标题不能为空");
    } else if (countRunes(title) > HOME_EXAMPLE_LIMITS.title) {
      recordError(i, "title", `标题不能超过 ${HOME_EXAMPLE_LIMITS.title} 字`);
    }

    if (countRunes(subtitle) > HOME_EXAMPLE_LIMITS.subtitle) {
      recordError(i, "subtitle", `副标题不能超过 ${HOME_EXAMPLE_LIMITS.subtitle} 字`);
    }

    if (countRunes(tag) > HOME_EXAMPLE_LIMITS.tag) {
      recordError(i, "tag", `标签不能超过 ${HOME_EXAMPLE_LIMITS.tag} 字`);
    }

    if (!VALID_HOME_EXAMPLE_ICON_SET.has(icon)) {
      recordError(i, "icon", "请选择有效的图标");
    }

    if (!prompt) {
      recordError(i, "prompt", "提示词不能为空");
    } else if (countRunes(prompt) > HOME_EXAMPLE_LIMITS.prompt) {
      recordError(i, "prompt", `提示词不能超过 ${HOME_EXAMPLE_LIMITS.prompt} 字`);
    }

    normalized.push({
      id,
      title,
      subtitle,
      tag,
      icon: icon as ValidHomeExampleIcon,
      prompt,
    });
  }

  if (firstError) {
    return {
      ok: false,
      error: firstError,
      itemErrors,
    };
  }

  return { ok: true, items: normalized };
}

export type RankMoveDirection = "up" | "down";

export interface ShowcaseRankUpdate {
  project_id: string;
  rank: number;
}

/**
 * Compute minimal rank updates to move `items[index]` one position `"up"` or `"down"`
 * within an ascending-rank featured showcase list.
 *
 * - When adjacent entries already have strictly ordered distinct ranks, performs a
 *   clean 2-entry rank swap.
 * - When adjacent ranks collide or are out of order (e.g. legacy 0-rank entries),
 *   re-indexes the reordered sequence to clean `1..n` ranks and returns every entry
 *   whose rank changed.
 */
export function computeSwappedRanks<
  T extends Pick<AdminShowcaseItem, "project_id" | "rank">,
>(
  items: readonly T[],
  index: number,
  direction: RankMoveDirection
): ShowcaseRankUpdate[] {
  if (!Number.isInteger(index) || index < 0 || index >= items.length) {
    return [];
  }
  const targetIndex = direction === "up" ? index - 1 : index + 1;
  if (targetIndex < 0 || targetIndex >= items.length) {
    return [];
  }

  const current = items[index];
  const neighbor = items[targetIndex];

  const strictlyOrdered =
    direction === "up" ? neighbor.rank < current.rank : current.rank < neighbor.rank;

  if (strictlyOrdered) {
    return [
      { project_id: current.project_id, rank: neighbor.rank },
      { project_id: neighbor.project_id, rank: current.rank },
    ];
  }

  const reordered = [...items];
  reordered[index] = neighbor;
  reordered[targetIndex] = current;

  const updates: ShowcaseRankUpdate[] = [];
  for (let i = 0; i < reordered.length; i++) {
    const desiredRank = i + 1;
    if (reordered[i].rank !== desiredRank) {
      updates.push({
        project_id: reordered[i].project_id,
        rank: desiredRank,
      });
    }
  }
  return updates;
}
