import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  api,
  ApiError,
  DEFAULT_SITE_INFO,
  parseHomeExamples,
  parseQuotaStatus,
} from "../api/client";
import { formatRunCostLabel } from "./workspace/EventTimeline";
import { isAdminUser } from "../pages/HomePage";
import type { AuthUser, EngineEvent, QuotaStatus, SiteInfo } from "../types";
import { authErrorMessage } from "../utils/authForm";
import { buildTimeline, collectFreshEventEffects } from "../utils/timeline";
import {
  classifyStartRunError,
  formatQuotaLabel,
  formatResetTime,
  getQuotaTone,
  resolveQuotaGuidance,
} from "./QuotaBadge";

const regularUser: AuthUser = {
  id: "usr_1",
  email: "user@example.com",
  name: "Alice",
  role: "user",
  created_at: "2026-11-29T00:00:00Z",
};

const adminUser: AuthUser = {
  id: "usr_admin",
  email: "admin@example.com",
  name: "Admin",
  role: "admin",
  created_at: "2026-11-29T00:00:00Z",
};

const openSite: SiteInfo = {
  registration_mode: "open",
  guest_generation: true,
  daily_credit_quota: 100,
  guest_daily_credit_quota: 20,
  home_examples: null,
};

function makeQuota(overrides: Partial<QuotaStatus> = {}): QuotaStatus {
  return {
    limit: 100,
    used: 20,
    remaining: 80,
    unlimited: false,
    unit: "credits",
    resets_at: "2026-11-30T00:00:00Z",
    ...overrides,
  };
}

describe("formatQuotaLabel & getQuotaTone", () => {
  it("formats remaining / limit credits and returns null when quota is absent", () => {
    expect(formatQuotaLabel(null)).toBeNull();
    expect(formatQuotaLabel(makeQuota({ limit: 100, remaining: 80 }))).toBe(
      "今日剩余 80 / 100 积分"
    );
    expect(formatQuotaLabel(makeQuota({ limit: 20, remaining: 0, used: 20 }))).toBe(
      "今日剩余 0 / 20 积分"
    );
    expect(formatQuotaLabel(makeQuota({ limit: 100, remaining: -5, used: 105 }))).toBe(
      "今日剩余 0 / 100 积分"
    );
  });

  it("formats unlimited quota distinctly for admin vs non-admin users", () => {
    const unlimited = makeQuota({ limit: 0, used: 0, remaining: 0, unlimited: true });
    expect(formatQuotaLabel(unlimited, true)).toBe("管理员 · 不限额");
    expect(formatQuotaLabel(unlimited, false)).toBe("不限额");
    expect(formatQuotaLabel(unlimited)).toBe("不限额");
    expect(getQuotaTone(unlimited)).toBe("unlimited");
  });

  it("switches visual tone at <= 15 (low) and === 0 (exhausted)", () => {
    expect(getQuotaTone(makeQuota({ remaining: 16 }))).toBe("normal");
    expect(getQuotaTone(makeQuota({ remaining: 15 }))).toBe("low");
    expect(getQuotaTone(makeQuota({ remaining: 1 }))).toBe("low");
    expect(getQuotaTone(makeQuota({ remaining: 0 }))).toBe("exhausted");
  });
});

describe("formatResetTime", () => {
  it("formats same-day, next-day, and later local timestamps cleanly", () => {
    const now = new Date(2026, 10, 29, 14, 30, 0); // 2026-11-29 14:30 local
    const sameDay = new Date(2026, 10, 29, 23, 5, 0);
    const tomorrow = new Date(2026, 10, 30, 8, 0, 0);
    const later = new Date(2026, 11, 2, 9, 15, 0);

    expect(formatResetTime(sameDay.toISOString(), now)).toBe("今日 23:05");
    expect(formatResetTime(tomorrow.toISOString(), now)).toBe("明日 08:00");
    expect(formatResetTime(later.toISOString(), now)).toBe("12月2日 09:15");
  });

  it("returns empty string on missing or invalid timestamps", () => {
    expect(formatResetTime(undefined)).toBe("");
    expect(formatResetTime("")).toBe("");
    expect(formatResetTime("not-a-timestamp")).toBe("");
  });
});

describe("resolveQuotaGuidance", () => {
  it("returns null for healthy or unlimited quotas", () => {
    expect(
      resolveQuotaGuidance({ quota: makeQuota({ remaining: 50 }), user: regularUser, siteInfo: openSite })
    ).toBeNull();
    expect(
      resolveQuotaGuidance({
        quota: makeQuota({ remaining: 0, unlimited: true }),
        user: adminUser,
        siteInfo: openSite,
      })
    ).toBeNull();
  });

  it("guides exhausted guests to register/log in and claim daily credits", () => {
    const guidance = resolveQuotaGuidance({
      quota: makeQuota({ limit: 20, used: 20, remaining: 0 }),
      user: null,
      siteInfo: openSite,
    });
    expect(guidance).toEqual({
      kind: "guest_exhausted",
      message: "注册即得每天 100 积分，当前游客项目将自动保存到账号",
      actionLabel: "登录领取每日 100 积分",
    });

    const closedGuidance = resolveQuotaGuidance({
      quota: makeQuota({ limit: 20, used: 20, remaining: 0 }),
      user: null,
      siteInfo: { ...openSite, registration_mode: "closed" },
    });
    expect(closedGuidance).toEqual({
      kind: "guest_exhausted",
      message: "今日游客试用积分已用完，登录后当前游客项目将自动保存到账号",
      actionLabel: "登录领取每日 100 积分",
    });
  });

  it("guides guests when guest_generation is disabled on the site", () => {
    const closedGuestSite: SiteInfo = {
      ...openSite,
      guest_generation: false,
      daily_credit_quota: 120,
    };
    const guidance = resolveQuotaGuidance({
      quota: null,
      user: null,
      siteInfo: closedGuestSite,
    });
    expect(guidance).toEqual({
      kind: "guest_login_required",
      message: "当前站点需登录后使用构建功能",
      actionLabel: "登录领取每日 120 积分",
    });
  });

  it("shows calm reset time notice for exhausted signed-in users without a login button", () => {
    const now = new Date(2026, 10, 29, 20, 0, 0);
    const tomorrowMorning = new Date(2026, 10, 30, 8, 0, 0);
    const guidance = resolveQuotaGuidance({
      quota: makeQuota({ remaining: 0, used: 100, resets_at: tomorrowMorning.toISOString() }),
      user: regularUser,
      siteInfo: openSite,
      now,
    });
    expect(guidance).toEqual({
      kind: "user_exhausted",
      message: "今日积分已用完，将于明日 08:00 重置",
    });
    expect(guidance?.actionLabel).toBeUndefined();

    const fallbackGuidance = resolveQuotaGuidance({
      quota: makeQuota({ remaining: 0, used: 100, resets_at: "" }),
      user: regularUser,
      siteInfo: openSite,
      now,
    });
    expect(fallbackGuidance).toEqual({
      kind: "user_exhausted",
      message: "今日积分已用完，将于次日重置",
    });
  });
});

describe("ApiError structured quota/code parsing, siteInfo & role helpers", () => {
  const originalFetch = globalThis.fetch;
  const originalLocalStorageDesc = Object.getOwnPropertyDescriptor(globalThis, "localStorage");

  beforeEach(() => {
    const mem = new Map<string, string>([["appkitchen_owner_id", "own_0123456789abcdef0123"]]);
    Object.defineProperty(globalThis, "localStorage", {
      configurable: true,
      writable: true,
      value: {
        getItem: (k: string) => mem.get(k) ?? null,
        setItem: (k: string, v: string) => void mem.set(k, v),
        removeItem: (k: string) => void mem.delete(k),
        clear: () => mem.clear(),
      },
    });
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
    if (originalLocalStorageDesc) {
      Object.defineProperty(globalThis, "localStorage", originalLocalStorageDesc);
    }
  });

  it("parses code and quota on 429 quota_exceeded from POST /runs", async () => {
    const exhausted = makeQuota({ limit: 100, used: 100, remaining: 0 });
    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: false,
      status: 429,
      text: async () =>
        JSON.stringify({
          code: "quota_exceeded",
          error: "今日积分已用完",
          quota: exhausted,
        }),
    }) as unknown as typeof fetch;

    const err = await api.startRun("p_1", { message: "hello" }).catch((e) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err.status).toBe(429);
    expect(err.code).toBe("quota_exceeded");
    expect(err.message).toBe("今日积分已用完");
    expect(err.quota).toEqual(exhausted);
  });

  it("parses login_required (403), capacity_exhausted (503), and registration_closed (403)", async () => {
    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: false,
      status: 403,
      text: async () => JSON.stringify({ code: "login_required", error: "请先登录" }),
    }) as unknown as typeof fetch;
    const loginErr = await api.startRun("p_1", { message: "hi" }).catch((e) => e);
    expect(loginErr).toMatchObject({ status: 403, code: "login_required", message: "请先登录" });
    expect(loginErr.quota).toBeUndefined();

    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: false,
      status: 503,
      text: async () => JSON.stringify({ code: "capacity_exhausted", error: "系统繁忙" }),
    }) as unknown as typeof fetch;
    const capErr = await api.startRun("p_1", { message: "hi" }).catch((e) => e);
    expect(capErr).toMatchObject({ status: 503, code: "capacity_exhausted" });

    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: false,
      status: 403,
      text: async () =>
        JSON.stringify({ code: "registration_closed", error: "registration closed" }),
    }) as unknown as typeof fetch;
    const regErr = await api
      .register({ email: "a@b.co", password: "password123" })
      .catch((e) => e);
    expect(regErr).toBeInstanceOf(ApiError);
    expect(regErr.code).toBe("registration_closed");
    expect(authErrorMessage(regErr, "register")).toBe(
      "当前站点仅限受邀/管理员开通账号，请直接登录"
    );
  });

  it("fetches GET /api/site and gracefully falls back to defaults when unavailable", async () => {
    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: true,
      status: 200,
      text: async () =>
        JSON.stringify({
          registration_mode: "closed",
          guest_generation: false,
          daily_credit_quota: 200,
          guest_daily_credit_quota: 0,
          home_examples: null,
        }),
    }) as unknown as typeof fetch;
    const info = await api.getSiteInfo();
    expect(info).toEqual({
      registration_mode: "closed",
      guest_generation: false,
      daily_credit_quota: 200,
      guest_daily_credit_quota: 0,
      home_examples: null,
    });

    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: false,
      status: 404,
      text: async () => JSON.stringify({ error: "not found" }),
    }) as unknown as typeof fetch;
    const fallback = await api.getSiteInfo();
    expect(fallback).toEqual(DEFAULT_SITE_INFO);
  });

  it("validates quota payloads safely and checks admin role strictly", () => {
    expect(parseQuotaStatus(null)).toBeUndefined();
    expect(parseQuotaStatus({ foo: "bar" })).toBeUndefined();
    expect(parseQuotaStatus({ limit: 100, used: 30 })).toEqual({
      limit: 100,
      used: 30,
      remaining: 70,
      unlimited: false,
      unit: "credits",
      resets_at: "",
    });

    expect(isAdminUser(adminUser)).toBe(true);
    expect(isAdminUser(regularUser)).toBe(false);
    expect(isAdminUser({ ...regularUser, role: undefined })).toBe(false);
    expect(isAdminUser(null)).toBe(false);
  });
});

describe("classifyStartRunError & RUN_FINISHED cost_points", () => {
  it("handles 429 too_many_concurrent_runs cleanly without updating or zeroing quota", () => {
    const err = new ApiError(429, "已有 2 个构建任务正在运行，请稍候", "too_many_concurrent_runs");
    const outcome = classifyStartRunError(err, {
      user: regularUser,
      quota: makeQuota({ remaining: 60 }),
      siteInfo: openSite,
    });
    expect(outcome).toEqual({
      kind: "too_many_concurrent_runs",
      message: "已有 2 个构建任务正在运行，请稍候",
      toastKind: "error",
      shouldUpdateQuota: false,
      openAuth: false,
    });
  });

  it("handles 429 quota_exceeded with inviting guest copy and 503 capacity_exhausted with site-wide daily cap copy", () => {
    const exhausted = makeQuota({ limit: 20, used: 20, remaining: 0 });
    const guestOutcome = classifyStartRunError(
      new ApiError(429, "", "quota_exceeded", exhausted),
      { user: null, quota: exhausted, siteInfo: openSite }
    );
    expect(guestOutcome).toMatchObject({
      kind: "quota_exceeded",
      message: "注册即得每天 100 积分，当前游客项目将自动保存到账号",
      shouldUpdateQuota: true,
      quota: exhausted,
      openAuth: true,
      authContextLabel: "注册即得每天 100 积分，当前游客项目将自动保存到账号",
    });

    const capOutcome = classifyStartRunError(new ApiError(503, "", "capacity_exhausted"), {
      user: regularUser,
      quota: makeQuota(),
      siteInfo: openSite,
    });
    expect(capOutcome).toEqual({
      kind: "capacity_exhausted",
      message: "今日全站构建额度已达上限，将于次日重置，请稍后再试",
      toastKind: "error",
      shouldUpdateQuota: false,
      openAuth: false,
    });
  });

  it("handles 503 llm_unconfigured with a clear admin configuration message instead of capacity_exhausted", async () => {
    const emptyMsgOutcome = classifyStartRunError(new ApiError(503, "", "llm_unconfigured"), {
      user: regularUser,
      quota: makeQuota(),
      siteInfo: openSite,
    });
    expect(emptyMsgOutcome).toEqual({
      kind: "llm_unconfigured",
      message: "模型服务尚未配置，请联系管理员在管理后台完成配置",
      toastKind: "error",
      shouldUpdateQuota: false,
      openAuth: false,
    });

    const englishMsgOutcome = classifyStartRunError(
      new ApiError(503, "LLM provider is not configured", "llm_unconfigured"),
      { user: null, quota: null, siteInfo: openSite }
    );
    expect(englishMsgOutcome).toEqual({
      kind: "llm_unconfigured",
      message: "模型服务尚未配置，请联系管理员在管理后台完成配置",
      toastKind: "error",
      shouldUpdateQuota: false,
      openAuth: false,
    });

    const originalFetch = globalThis.fetch;
    try {
      globalThis.fetch = vi.fn().mockResolvedValueOnce({
        ok: false,
        status: 503,
        text: async () =>
          JSON.stringify({ code: "llm_unconfigured", error: "model service not configured" }),
      }) as unknown as typeof fetch;
      const err = await api.startRun("p_1", { message: "hi" }).catch((e) => e);
      expect(err).toBeInstanceOf(ApiError);
      expect(err).toMatchObject({ status: 503, code: "llm_unconfigured" });
      expect(
        classifyStartRunError(err, { user: regularUser, quota: makeQuota(), siteInfo: openSite })
      ).toMatchObject({
        kind: "llm_unconfigured",
        message: "模型服务尚未配置，请联系管理员在管理后台完成配置",
      });
    } finally {
      globalThis.fetch = originalFetch;
    }
  });

  it("extracts positive integer cost_points from RUN_FINISHED and formats subtle pill label", () => {
    const events: EngineEvent[] = [
      {
        seq: 1,
        project_id: "p_1",
        run_id: "run_cost",
        ts: "2026-11-29T10:00:00Z",
        type: "RUN_STARTED",
        agent: "",
        payload: { user_message: "做一个记账本" },
      },
      {
        seq: 2,
        project_id: "p_1",
        run_id: "run_cost",
        ts: "2026-11-29T10:00:30Z",
        type: "RUN_FINISHED",
        agent: "",
        payload: { status: "done", version: 1, cost_points: 18 },
      },
    ];
    const [run] = buildTimeline(events);
    expect(run.costPoints).toBe(18);
    expect(formatRunCostLabel(run.costPoints)).toBe("本次消耗 18 积分");

    // Omitted, zero, or non-integer cost_points produce null (zero UI impact)
    expect(formatRunCostLabel(undefined)).toBeNull();
    expect(formatRunCostLabel(0)).toBeNull();
    expect(formatRunCostLabel(-3)).toBeNull();
    expect(formatRunCostLabel(1.5)).toBeNull();
  });

  it("flags sawConceptImageReady on fresh concept_image_ready events for async quota refresh", () => {
    const ev: EngineEvent = {
      seq: 12,
      project_id: "p_1",
      run_id: "run_plan",
      ts: "2026-11-29T10:00:05Z",
      type: "CUSTOM",
      agent: "planner",
      payload: {
        name: "concept_image_ready",
        value: { plan_run_id: "run_plan", concept_id: "c1", image_url: "/api/img/1" },
      },
    };
    const fresh = collectFreshEventEffects([ev], 10);
    expect(fresh.sawConceptImageReady).toBe(true);

    const stale = collectFreshEventEffects([ev], 12);
    expect(stale.sawConceptImageReady).toBe(false);
  });

  it("validates siteInfo.home_examples items strictly and falls back to null when none are valid", async () => {
    const validItem = {
      id: "ex_1",
      title: "记账本",
      subtitle: "简单记账",
      tag: "效率",
      prompt: "做一个记账本",
      icon: "wallet",
    };
    const mixed = [
      null,
      "not-an-object",
      [],
      { ...validItem, id: "  " }, // empty id
      { ...validItem, title: "" }, // empty title
      { ...validItem, prompt: "" }, // empty prompt
      { ...validItem, subtitle: 123 }, // non-string subtitle
      { ...validItem, tag: null }, // non-string tag
      { ...validItem, icon: "bogus" }, // invalid icon enum
      validItem,
    ];
    expect(parseHomeExamples(mixed)).toEqual([validItem]);
    expect(parseHomeExamples([null, { id: "bad", title: "bad" }])).toBeNull();
    expect(parseHomeExamples("not-an-array")).toBeNull();

    const originalFetch = globalThis.fetch;
    try {
      globalThis.fetch = vi.fn().mockResolvedValueOnce({
        ok: true,
        status: 200,
        text: async () =>
          JSON.stringify({
            registration_mode: "open",
            guest_generation: true,
            daily_credit_quota: 100,
            guest_daily_credit_quota: 20,
            home_examples: mixed,
          }),
      }) as unknown as typeof fetch;
      const site = await api.getSiteInfo();
      expect(site.home_examples).toEqual([validItem]);
    } finally {
      globalThis.fetch = originalFetch;
    }
  });
});
