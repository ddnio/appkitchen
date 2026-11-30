import { describe, expect, it } from "vitest";
import type { AdminModelPricing, AdminModelsConfig, AdminSiteSettings } from "../../api/admin";
import type { FeaturedExample } from "../../types";
import {
  buildModelsPatch,
  buildModelsTestPayload,
  buildSettingsPatch,
  canMutateAdminUser,
  computeSuccessRate,
  computeSwappedRanks,
  computeTotalPages,
  formatDetailJson,
  formatTokens,
  formatUSD,
  isModelBaseUrlChanged,
  parseAdminTab,
  parseGrantCredits,
  parsePricingInput,
  parseQuotaInput,
  validateHomeExamplesDraft,
  validateModelPricing,
  type AdminModelsDraft,
} from "./adminUtils";

describe("adminUtils", () => {
  describe("formatUSD", () => {
    it("formats zero and standard dollar amounts to 2 decimals by default", () => {
      expect(formatUSD(0)).toBe("$0.00");
      expect(formatUSD(0.42)).toBe("$0.42");
      expect(formatUSD(12.345)).toBe("$12.35");
      expect(formatUSD(100)).toBe("$100.00");
    });

    it("formats small sub-cent values to 4 decimals by default", () => {
      expect(formatUSD(0.0012)).toBe("$0.0012");
      expect(formatUSD(0.0099)).toBe("$0.0099");
    });

    it("honors explicit digits override for run table rows", () => {
      expect(formatUSD(0, 4)).toBe("$0.0000");
      expect(formatUSD(0.42, 4)).toBe("$0.4200");
      expect(formatUSD(0.00012, 4)).toBe("$0.0001");
    });

    it("handles negative and non-finite inputs safely", () => {
      expect(formatUSD(-0.5)).toBe("-$0.50");
      expect(formatUSD(Number.NaN)).toBe("$0.00");
      expect(formatUSD(Number.POSITIVE_INFINITY, 4)).toBe("$0.0000");
    });
  });

  describe("formatTokens", () => {
    it("formats zero, negative, and non-finite counts as 0", () => {
      expect(formatTokens(0)).toBe("0");
      expect(formatTokens(-10)).toBe("0");
      expect(formatTokens(Number.NaN)).toBe("0");
    });

    it("formats sub-thousand values as plain integers", () => {
      expect(formatTokens(1)).toBe("1");
      expect(formatTokens(842)).toBe("842");
      expect(formatTokens(999)).toBe("999");
    });

    it("formats thousands with K suffix and clean decimals", () => {
      expect(formatTokens(1_000)).toBe("1K");
      expect(formatTokens(1_500)).toBe("1.5K");
      expect(formatTokens(10_000)).toBe("10K");
      expect(formatTokens(42_300)).toBe("42.3K");
      expect(formatTokens(100_000)).toBe("100K");
      expect(formatTokens(125_400)).toBe("125K");
    });

    it("formats millions with M suffix and strips trailing zeros", () => {
      expect(formatTokens(1_000_000)).toBe("1M");
      expect(formatTokens(1_250_000)).toBe("1.25M");
      expect(formatTokens(2_500_000)).toBe("2.5M");
      expect(formatTokens(10_000_000)).toBe("10M");
      expect(formatTokens(120_000_000)).toBe("120M");
    });
  });

  describe("computeSuccessRate", () => {
    it("returns null when total is zero or invalid", () => {
      expect(computeSuccessRate(0, 0)).toBeNull();
      expect(computeSuccessRate(5, 0)).toBeNull();
      expect(computeSuccessRate(5, -2)).toBeNull();
      expect(computeSuccessRate(Number.NaN, 10)).toBeNull();
    });

    it("computes rounded 1-decimal percentage and clamps out-of-range done", () => {
      expect(computeSuccessRate(9, 10)).toBe(90);
      expect(computeSuccessRate(2, 3)).toBe(66.7);
      expect(computeSuccessRate(0, 8)).toBe(0);
      expect(computeSuccessRate(15, 10)).toBe(100);
      expect(computeSuccessRate(-3, 10)).toBe(0);
    });
  });

  describe("canMutateAdminUser", () => {
    const selfAdmin = { id: "usr_admin", role: "admin" as const, status: "active" as const };
    const otherUser = { id: "usr_other", role: "user" as const, status: "active" as const };

    it("forbids self-ban and self-demotion for the signed-in admin", () => {
      expect(canMutateAdminUser(selfAdmin, "usr_admin", "toggle_status")).toBe(false);
      expect(canMutateAdminUser(selfAdmin, "usr_admin", "toggle_role")).toBe(false);
    });

    it("allows quota, grant, and password actions on self", () => {
      expect(canMutateAdminUser(selfAdmin, "usr_admin", "quota")).toBe(true);
      expect(canMutateAdminUser(selfAdmin, "usr_admin", "grant")).toBe(true);
      expect(canMutateAdminUser(selfAdmin, "usr_admin", "reset_password")).toBe(true);
    });

    it("allows all actions on other users", () => {
      expect(canMutateAdminUser(otherUser, "usr_admin", "toggle_status")).toBe(true);
      expect(canMutateAdminUser(otherUser, "usr_admin", "toggle_role")).toBe(true);
      expect(canMutateAdminUser(otherUser, "usr_admin", "quota")).toBe(true);
      expect(canMutateAdminUser(otherUser, "usr_admin", "grant")).toBe(true);
      expect(canMutateAdminUser(otherUser, "usr_admin", "reset_password")).toBe(true);
    });

    it("returns false if currentAdminId is missing", () => {
      expect(canMutateAdminUser(otherUser, null, "toggle_status")).toBe(false);
      expect(canMutateAdminUser(otherUser, undefined, "quota")).toBe(false);
    });
  });

  describe("buildSettingsPatch", () => {
    const base: AdminSiteSettings = {
      daily_credit_quota: 100,
      guest_daily_credit_quota: 20,
      global_daily_credit_cap: 5000,
      guest_global_daily_credit_cap: 500,
      registration_mode: "open",
    };

    const noneLocked: Record<keyof AdminSiteSettings, boolean> = {
      daily_credit_quota: false,
      guest_daily_credit_quota: false,
      global_daily_credit_cap: false,
      guest_global_daily_credit_cap: false,
      registration_mode: false,
    };

    it("returns empty object when nothing changed", () => {
      expect(buildSettingsPatch({ ...base }, base, noneLocked)).toEqual({});
    });

    it("includes only changed unlocked fields and strictly omits env-locked fields", () => {
      const draft: AdminSiteSettings = {
        daily_credit_quota: 250,
        guest_daily_credit_quota: 10,
        global_daily_credit_cap: 5000, // unchanged
        guest_global_daily_credit_cap: 800,
        registration_mode: "closed",
      };
      const locked: Record<keyof AdminSiteSettings, boolean> = {
        daily_credit_quota: true, // locked despite draft diff
        guest_daily_credit_quota: false,
        global_daily_credit_cap: false,
        guest_global_daily_credit_cap: true, // locked despite draft diff
        registration_mode: false,
      };

      expect(buildSettingsPatch(draft, base, locked)).toEqual({
        guest_daily_credit_quota: 10,
        registration_mode: "closed",
      });
    });

    it("omits every field when all settings are env-locked", () => {
      const allLocked: Record<keyof AdminSiteSettings, boolean> = {
        daily_credit_quota: true,
        guest_daily_credit_quota: true,
        global_daily_credit_cap: true,
        guest_global_daily_credit_cap: true,
        registration_mode: true,
      };
      const draft: AdminSiteSettings = {
        daily_credit_quota: 999,
        guest_daily_credit_quota: 99,
        global_daily_credit_cap: 9999,
        guest_global_daily_credit_cap: 999,
        registration_mode: "closed",
      };
      expect(buildSettingsPatch(draft, base, allLocked)).toEqual({});
    });
  });

  describe("input parsers & helpers", () => {
    it("parseQuotaInput accepts blank as null and validates non-negative ints", () => {
      expect(parseQuotaInput("")).toEqual({ ok: true, value: null });
      expect(parseQuotaInput("   ")).toEqual({ ok: true, value: null });
      expect(parseQuotaInput("0")).toEqual({ ok: true, value: 0 });
      expect(parseQuotaInput("250")).toEqual({ ok: true, value: 250 });
      expect(parseQuotaInput("-5").ok).toBe(false);
      expect(parseQuotaInput("12.5").ok).toBe(false);
      expect(parseQuotaInput("abc").ok).toBe(false);
    });

    it("parseGrantCredits validates positive integers", () => {
      expect(parseGrantCredits("50")).toEqual({ ok: true, value: 50 });
      expect(parseGrantCredits("0").ok).toBe(false);
      expect(parseGrantCredits("-10").ok).toBe(false);
      expect(parseGrantCredits("10.5").ok).toBe(false);
    });

    it("formatDetailJson summarizes valid JSON objects and handles empties", () => {
      expect(formatDetailJson("")).toBe("—");
      expect(formatDetailJson("{}")).toBe("—");
      expect(formatDetailJson('{"credits":50,"reason":"demo"}')).toBe("credits: 50 · reason: demo");
      expect(formatDetailJson("plain-text")).toBe("plain-text");
    });

    it("parseAdminTab defaults unknown tabs to overview", () => {
      expect(parseAdminTab(null)).toBe("overview");
      expect(parseAdminTab("unknown")).toBe("overview");
      expect(parseAdminTab("users")).toBe("users");
      expect(parseAdminTab("runs")).toBe("runs");
      expect(parseAdminTab("settings")).toBe("settings");
      expect(parseAdminTab("showcase")).toBe("showcase");
      expect(parseAdminTab("audit")).toBe("audit");
    });

    it("computeTotalPages handles empty and multi-page totals", () => {
      expect(computeTotalPages(0, 20)).toBe(1);
      expect(computeTotalPages(1, 20)).toBe(1);
      expect(computeTotalPages(20, 20)).toBe(1);
      expect(computeTotalPages(21, 20)).toBe(2);
    });
  });

  describe("validateModelPricing & parsePricingInput", () => {
    const validPricing: AdminModelPricing = {
      fast_input_per_1m_usd: 0.15,
      fast_output_per_1m_usd: 0.6,
      strong_input_per_1m_usd: 2.5,
      strong_output_per_1m_usd: 10,
      image_per_unit_usd: 0.04,
    };

    it("accepts valid non-negative finite pricing including zero", () => {
      expect(validateModelPricing(validPricing)).toEqual({ valid: true, errors: {} });
      expect(
        validateModelPricing({
          fast_input_per_1m_usd: 0,
          fast_output_per_1m_usd: 0,
          strong_input_per_1m_usd: 0,
          strong_output_per_1m_usd: 0,
          image_per_unit_usd: 0,
        })
      ).toEqual({ valid: true, errors: {} });
    });

    it("rejects negative, NaN, infinite, and out-of-range rates per field", () => {
      const res = validateModelPricing({
        fast_input_per_1m_usd: -0.1,
        fast_output_per_1m_usd: Number.NaN,
        strong_input_per_1m_usd: Number.POSITIVE_INFINITY,
        strong_output_per_1m_usd: 10_001,
        image_per_unit_usd: 0.04,
      });
      expect(res.valid).toBe(false);
      expect(res.errors.fast_input_per_1m_usd).toBeTruthy();
      expect(res.errors.fast_output_per_1m_usd).toBeTruthy();
      expect(res.errors.strong_input_per_1m_usd).toBeTruthy();
      expect(res.errors.strong_output_per_1m_usd).toBeTruthy();
      expect(res.errors.image_per_unit_usd).toBeUndefined();
    });

    it("parsePricingInput parses valid decimal strings and rejects malformed inputs", () => {
      expect(parsePricingInput("0")).toEqual({ ok: true, value: 0 });
      expect(parsePricingInput(" 0.15 ")).toEqual({ ok: true, value: 0.15 });
      expect(parsePricingInput(".5")).toEqual({ ok: true, value: 0.5 });
      expect(parsePricingInput("10000")).toEqual({ ok: true, value: 10_000 });
      expect(parsePricingInput("").ok).toBe(false);
      expect(parsePricingInput("-1").ok).toBe(false);
      expect(parsePricingInput("abc").ok).toBe(false);
      expect(parsePricingInput("1e5").ok).toBe(false);
      expect(parsePricingInput("10000.01").ok).toBe(false);
    });
  });

  describe("buildModelsPatch & buildModelsTestPayload", () => {
    const baseConfig: AdminModelsConfig = {
      base_url: "https://api.openai.com/v1",
      key_set: true,
      key_last4: "42ef",
      connection_source: "db",
      connection_env_locked: false,
      model_fast: "gpt-4o-mini",
      model_strong: "gpt-4o",
      model_image: "gpt-image-1",
      pricing: {
        fast_input_per_1m_usd: 0.15,
        fast_output_per_1m_usd: 0.6,
        strong_input_per_1m_usd: 2.5,
        strong_output_per_1m_usd: 10,
        image_per_unit_usd: 0.04,
      },
      version: 2,
    };

    function makeDraft(overrides: Partial<AdminModelsDraft> = {}): AdminModelsDraft {
      return {
        base_url: baseConfig.base_url,
        api_key: "",
        model_fast: baseConfig.model_fast,
        model_strong: baseConfig.model_strong,
        model_image: baseConfig.model_image,
        pricing: { ...baseConfig.pricing },
        ...overrides,
      };
    }

    it("returns empty patch with hasChanges=false when nothing changed", () => {
      const res = buildModelsPatch(baseConfig, makeDraft());
      expect(res).toEqual({ ok: true, patch: {}, hasChanges: false });
    });

    it("strictly omits base_url and api_key when connection_env_locked is true", () => {
      const lockedConfig: AdminModelsConfig = {
        ...baseConfig,
        connection_source: "env",
        connection_env_locked: true,
      };
      const draft = makeDraft({
        base_url: "https://evil.example.com/v1",
        api_key: "sk-should-be-ignored",
        model_fast: "gpt-4.1-mini",
        model_image: "off",
        pricing: { ...baseConfig.pricing, image_per_unit_usd: 0 },
      });

      expect(isModelBaseUrlChanged(lockedConfig, draft.base_url)).toBe(false);

      const res = buildModelsPatch(lockedConfig, draft);
      expect(res).toEqual({
        ok: true,
        hasChanges: true,
        patch: {
          model_fast: "gpt-4.1-mini",
          model_image: "off",
          pricing: {
            ...baseConfig.pricing,
            image_per_unit_usd: 0,
          },
        },
      });
      if (res.ok) {
        expect("base_url" in res.patch).toBe(false);
        expect("api_key" in res.patch).toBe(false);
      }

      const testRes = buildModelsTestPayload(lockedConfig, draft);
      expect(testRes).toEqual({
        ok: true,
        payload: {
          model_fast: "gpt-4.1-mini",
          model_strong: "gpt-4o",
        },
      });
    });

    it("requires non-empty api_key whenever unlocked base_url changes", () => {
      const draftWithoutKey = makeDraft({
        base_url: "https://openrouter.ai/api/v1",
        api_key: "   ",
      });
      expect(isModelBaseUrlChanged(baseConfig, draftWithoutKey.base_url)).toBe(true);

      const patchRes = buildModelsPatch(baseConfig, draftWithoutKey);
      expect(patchRes).toEqual({
        ok: false,
        error: "修改网关地址时必须重新填写 API Key",
        field: "api_key",
      });

      const testRes = buildModelsTestPayload(baseConfig, draftWithoutKey);
      expect(testRes).toEqual({
        ok: false,
        error: "修改网关地址时必须重新填写 API Key",
        field: "api_key",
      });

      const draftWithKey = makeDraft({
        base_url: " https://openrouter.ai/api/v1 ",
        api_key: " sk-or-v1-newkey ",
      });
      expect(buildModelsPatch(baseConfig, draftWithKey)).toEqual({
        ok: true,
        hasChanges: true,
        patch: {
          base_url: "https://openrouter.ai/api/v1",
          api_key: "sk-or-v1-newkey",
        },
      });
      expect(buildModelsTestPayload(baseConfig, draftWithKey)).toEqual({
        ok: true,
        payload: {
          base_url: "https://openrouter.ai/api/v1",
          api_key: "sk-or-v1-newkey",
          model_fast: "gpt-4o-mini",
          model_strong: "gpt-4o",
        },
      });
    });

    it("supports rotating api_key without changing base_url and omits unchanged base_url", () => {
      const draft = makeDraft({ api_key: "sk-rotated-key" });
      expect(buildModelsPatch(baseConfig, draft)).toEqual({
        ok: true,
        hasChanges: true,
        patch: {
          api_key: "sk-rotated-key",
        },
      });
    });

    it("rejects empty fast/strong model names and invalid pricing, while allowing model_image='off'", () => {
      expect(buildModelsPatch(baseConfig, makeDraft({ model_fast: "   " }))).toMatchObject({
        ok: false,
        field: "model_fast",
      });
      expect(buildModelsPatch(baseConfig, makeDraft({ model_strong: "" }))).toMatchObject({
        ok: false,
        field: "model_strong",
      });
      expect(
        buildModelsPatch(
          baseConfig,
          makeDraft({ pricing: { ...baseConfig.pricing, strong_output_per_1m_usd: -1 } })
        )
      ).toMatchObject({
        ok: false,
        field: "pricing",
      });

      expect(buildModelsPatch(baseConfig, makeDraft({ model_image: "off" }))).toEqual({
        ok: true,
        hasChanges: true,
        patch: { model_image: "off" },
      });
    });

    it("buildModelsTestPayload omits connection fields when testing saved DB config and guards unconfigured state", () => {
      expect(buildModelsTestPayload(baseConfig, makeDraft())).toEqual({
        ok: true,
        payload: {
          model_fast: "gpt-4o-mini",
          model_strong: "gpt-4o",
        },
      });

      const unconfigured: AdminModelsConfig = {
        ...baseConfig,
        base_url: "",
        key_set: false,
        key_last4: "",
        connection_source: "none",
      };
      expect(
        buildModelsTestPayload(unconfigured, makeDraft({ base_url: "", api_key: "" }))
      ).toMatchObject({ ok: false, field: "base_url" });
      expect(
        buildModelsTestPayload(
          { ...unconfigured, base_url: "https://api.example.com/v1" },
          makeDraft({ base_url: "https://api.example.com/v1", api_key: "" })
        )
      ).toMatchObject({ ok: false, field: "api_key" });
    });
  });

  describe("validateHomeExamplesDraft", () => {
    function makeExample(overrides: Partial<FeaturedExample> = {}): FeaturedExample {
      return {
        id: "ledger",
        title: "个人记账本",
        subtitle: "收支记录 · 分类汇总",
        tag: "日常效率",
        icon: "wallet",
        prompt: "做一个个人记账本应用，支持分类统计与持久化保存。",
        ...overrides,
      };
    }

    it("accepts and trims valid examples up to 8 items", () => {
      const eight = Array.from({ length: 8 }, (_, idx) =>
        makeExample({
          id: ` ex_${idx + 1} `,
          title: ` 示例${idx + 1} `,
          subtitle: idx === 0 ? "" : " 副标题 ",
          tag: idx === 0 ? "" : " 标签 ",
          icon: (["wallet", "timer", "vote", "kanban"] as const)[idx % 4],
          prompt: " 帮我做一个完整可用的应用 ",
        })
      );
      const res = validateHomeExamplesDraft(eight);
      expect(res.ok).toBe(true);
      if (res.ok) {
        expect(res.items).toHaveLength(8);
        expect(res.items[0]).toEqual({
          id: "ex_1",
          title: "示例1",
          subtitle: "",
          tag: "",
          icon: "wallet",
          prompt: "帮我做一个完整可用的应用",
        });
      }
    });

    it("rejects empty lists and lists exceeding 8 items", () => {
      expect(validateHomeExamplesDraft([])).toMatchObject({ ok: false });
      const nine = Array.from({ length: 9 }, (_, i) => makeExample({ id: `ex_${i}` }));
      expect(validateHomeExamplesDraft(nine)).toMatchObject({ ok: false });
    });

    it("enforces field requirements, unique ids, valid icons, and rune limits", () => {
      const res = validateHomeExamplesDraft([
        makeExample({
          id: "dup",
          title: "一".repeat(21),
          subtitle: "二".repeat(41),
          tag: "三".repeat(17),
          icon: "invalid-icon",
          prompt: "四".repeat(1001),
        }),
        makeExample({
          id: "dup",
          title: "   ",
          prompt: "   ",
        }),
      ]);

      expect(res.ok).toBe(false);
      if (!res.ok) {
        expect(res.itemErrors[0]?.title).toBeTruthy();
        expect(res.itemErrors[0]?.subtitle).toBeTruthy();
        expect(res.itemErrors[0]?.tag).toBeTruthy();
        expect(res.itemErrors[0]?.icon).toBeTruthy();
        expect(res.itemErrors[0]?.prompt).toBeTruthy();
        expect(res.itemErrors[1]?.id).toBeTruthy();
        expect(res.itemErrors[1]?.title).toBeTruthy();
        expect(res.itemErrors[1]?.prompt).toBeTruthy();
      }
    });

    it("accepts exact boundary lengths (20/40/16/1000)", () => {
      const res = validateHomeExamplesDraft([
        makeExample({
          title: "字".repeat(20),
          subtitle: "副".repeat(40),
          tag: "标".repeat(16),
          prompt: "提".repeat(1000),
          icon: "kanban",
        }),
      ]);
      expect(res.ok).toBe(true);
    });
  });

  describe("computeSwappedRanks", () => {
    it("swaps adjacent distinct ascending ranks with minimal 2 updates", () => {
      const items = [
        { project_id: "p1", rank: 10 },
        { project_id: "p2", rank: 20 },
        { project_id: "p3", rank: 30 },
      ];

      expect(computeSwappedRanks(items, 1, "up")).toEqual([
        { project_id: "p2", rank: 10 },
        { project_id: "p1", rank: 20 },
      ]);
      expect(computeSwappedRanks(items, 1, "down")).toEqual([
        { project_id: "p2", rank: 30 },
        { project_id: "p3", rank: 20 },
      ]);
    });

    it("returns empty array at list boundaries or invalid indices", () => {
      const items = [
        { project_id: "p1", rank: 1 },
        { project_id: "p2", rank: 2 },
      ];
      expect(computeSwappedRanks(items, 0, "up")).toEqual([]);
      expect(computeSwappedRanks(items, 1, "down")).toEqual([]);
      expect(computeSwappedRanks(items, -1, "down")).toEqual([]);
      expect(computeSwappedRanks(items, 2, "up")).toEqual([]);
      expect(computeSwappedRanks([{ project_id: "solo", rank: 1 }], 0, "up")).toEqual([]);
    });

    it("re-indexes cleanly when adjacent items collide on duplicate or zero ranks", () => {
      const collided = [
        { project_id: "a", rank: 0 },
        { project_id: "b", rank: 0 },
        { project_id: "c", rank: 0 },
      ];
      expect(computeSwappedRanks(collided, 1, "up")).toEqual([
        { project_id: "b", rank: 1 },
        { project_id: "a", rank: 2 },
        { project_id: "c", rank: 3 },
      ]);

      const partialCollision = [
        { project_id: "a", rank: 1 },
        { project_id: "b", rank: 2 },
        { project_id: "c", rank: 2 },
      ];
      expect(computeSwappedRanks(partialCollision, 1, "down")).toEqual([
        { project_id: "b", rank: 3 },
      ]);
    });
  });
});
