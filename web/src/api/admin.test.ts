import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { adminApi } from "./admin";
import { ApiError } from "./client";

function jsonResponse(status: number, body: unknown) {
  return {
    ok: status >= 200 && status < 300,
    status,
    text: async () => JSON.stringify(body),
  };
}

describe("adminApi (cookie-only, never sends X-Owner)", () => {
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

  function mockFetch(status: number, body: unknown) {
    const fn = vi.fn().mockResolvedValue(jsonResponse(status, body));
    globalThis.fetch = fn as unknown as typeof fetch;
    return fn;
  }

  function lastCall(fn: ReturnType<typeof vi.fn>) {
    const [url, init] = fn.mock.calls[fn.mock.calls.length - 1] as [string, RequestInit];
    return { url, init, headers: new Headers(init.headers) };
  }

  it("getOverview uses credentials: include and omits X-Owner", async () => {
    const fn = mockFetch(200, { day: "2026-11-30", today_runs: 12 });
    const res = await adminApi.getOverview();
    expect(res.today_runs).toBe(12);
    const { url, init, headers } = lastCall(fn);
    expect(url).toBe("/api/admin/overview");
    expect(init.method).toBe("GET");
    expect(init.credentials).toBe("include");
    expect(headers.get("X-Owner")).toBeNull();
  });

  it("listUsers encodes query parameters, normalizes users/items, and never sends X-Owner", async () => {
    const fn = mockFetch(200, { users: [{ id: "usr_1" }], total: 1, page: 2, limit: 20 });
    const res = await adminApi.listUsers({ q: " alice@example.com ", page: 2, limit: 20 });
    const { url, init, headers } = lastCall(fn);
    expect(url).toBe("/api/admin/users?q=alice%40example.com&page=2&limit=20");
    expect(init.credentials).toBe("include");
    expect(headers.get("X-Owner")).toBeNull();
    expect(res.items).toHaveLength(1);
    expect(res.total).toBe(1);
  });

  it("updateUser sends PATCH with JSON Content-Type and supports null daily_quota", async () => {
    const fn = mockFetch(200, { user: { id: "usr_1", email: "a@b.co", name: "A", created_at: "" } });
    await adminApi.updateUser("usr_1", { daily_quota: null, status: "disabled" });
    const { url, init, headers } = lastCall(fn);
    expect(url).toBe("/api/admin/users/usr_1");
    expect(init.method).toBe("PATCH");
    expect(init.credentials).toBe("include");
    expect(headers.get("Content-Type")).toBe("application/json");
    expect(headers.get("X-Owner")).toBeNull();
    expect(JSON.parse(String(init.body))).toEqual({ daily_quota: null, status: "disabled" });
  });

  it("grantCredits and resetPassword post JSON bodies with credentials: include", async () => {
    const fn = mockFetch(200, { ok: true });
    await adminApi.grantCredits("usr_2", { credits: 50, reason: "  bonus  " });
    let call = lastCall(fn);
    expect(call.url).toBe("/api/admin/users/usr_2/grant");
    expect(call.init.method).toBe("POST");
    expect(call.init.credentials).toBe("include");
    expect(call.headers.get("Content-Type")).toBe("application/json");
    expect(call.headers.get("X-Owner")).toBeNull();
    expect(JSON.parse(String(call.init.body))).toEqual({ credits: 50, reason: "bonus" });

    const fn2 = mockFetch(200, { temp_password: "tmp_secret_password" });
    const res = await adminApi.resetPassword("usr_2");
    expect(res.temp_password).toBe("tmp_secret_password");
    call = lastCall(fn2);
    expect(call.url).toBe("/api/admin/users/usr_2/reset-password");
    expect(call.init.method).toBe("POST");
    expect(call.init.body).toBe("{}");
    expect(call.headers.get("Content-Type")).toBe("application/json");
    expect(call.headers.get("X-Owner")).toBeNull();
  });

  it("listRuns and listAudit build clean pagination queries and normalize named array keys", async () => {
    const fn = mockFetch(200, { runs: [{ run_id: "r1" }], total: 1, page: 1, limit: 30 });
    const runsRes = await adminApi.listRuns({ subject: "usr_1", day: "2026-11-30", outcome: "error" });
    expect(lastCall(fn).url).toBe(
      "/api/admin/runs?subject=usr_1&day=2026-11-30&outcome=error&page=1&limit=30"
    );
    expect(runsRes.items).toHaveLength(1);

    const fn2 = mockFetch(200, { audit: [{ id: 7 }], total: 1, page: 3, limit: 30 });
    const auditRes = await adminApi.listAudit({ page: 3, limit: 30 });
    expect(lastCall(fn2).url).toBe("/api/admin/audit?page=3&limit=30");
    expect(auditRes.items).toHaveLength(1);
  });

  it("getSettings normalizes both flat and nested settings payloads", async () => {
    mockFetch(200, {
      daily_credit_quota: 120,
      guest_daily_credit_quota: 15,
      global_daily_credit_cap: 5000,
      guest_global_daily_credit_cap: 500,
      registration_mode: "closed",
      env_locked: { daily_credit_quota: true },
      models_readonly: {
        base_url: "https://api.example.com",
        key_set: true,
        key_last4: "9abc",
        model_fast: "gpt-fast",
        model_strong: "gpt-strong",
        model_image: "img-1",
      },
    });
    const flatRes = await adminApi.getSettings();
    expect(flatRes.settings.daily_credit_quota).toBe(120);
    expect(flatRes.settings.registration_mode).toBe("closed");
    expect(flatRes.env_locked.daily_credit_quota).toBe(true);
    expect(flatRes.env_locked.registration_mode).toBe(false);
    expect(flatRes.models_readonly.key_last4).toBe("9abc");

    mockFetch(200, {
      settings: {
        daily_credit_quota: 80,
        guest_daily_credit_quota: 10,
        global_daily_credit_cap: 0,
        guest_global_daily_credit_cap: 0,
        registration_mode: "open",
      },
      env_locked: { registration_mode: true },
      models_readonly: { base_url: "", key_set: false, key_last4: "", model_fast: "", model_strong: "", model_image: "" },
    });
    const nestedRes = await adminApi.getSettings();
    expect(nestedRes.settings.daily_credit_quota).toBe(80);
    expect(nestedRes.env_locked.registration_mode).toBe(true);
  });

  it("getModels, updateModels, and testModelsConnection use cookie-only auth without X-Owner", async () => {
    const sampleModels = {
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
      version: 3,
      allow_private_base_url: false,
      allow_insecure_base_url: true,
    };

    const getFn = mockFetch(200, sampleModels);
    const loaded = await adminApi.getModels();
    expect(loaded).toEqual(sampleModels);
    let call = lastCall(getFn);
    expect(call.url).toBe("/api/admin/models");
    expect(call.init.method).toBe("GET");
    expect(call.init.credentials).toBe("include");
    expect(call.headers.get("X-Owner")).toBeNull();

    const patchFn = mockFetch(200, {
      ...sampleModels,
      model_fast: "gpt-4.1-mini",
      key_last4: "99aa",
      version: 4,
    });
    const updated = await adminApi.updateModels({
      api_key: "sk-new-secret-99aa",
      model_fast: "gpt-4.1-mini",
    });
    expect(updated.model_fast).toBe("gpt-4.1-mini");
    expect(updated.key_last4).toBe("99aa");
    expect(updated.version).toBe(4);
    call = lastCall(patchFn);
    expect(call.url).toBe("/api/admin/models");
    expect(call.init.method).toBe("PATCH");
    expect(call.init.credentials).toBe("include");
    expect(call.headers.get("Content-Type")).toBe("application/json");
    expect(call.headers.get("X-Owner")).toBeNull();
    expect(JSON.parse(String(call.init.body))).toEqual({
      api_key: "sk-new-secret-99aa",
      model_fast: "gpt-4.1-mini",
    });

    const testFn = mockFetch(200, {
      ok: true,
      http_status: 200,
      latency_ms: 182,
      model_found: true,
    });
    const testRes = await adminApi.testModelsConnection({
      base_url: "https://api.openai.com/v1",
      model_fast: "gpt-4.1-mini",
      model_strong: "gpt-4o",
    });
    expect(testRes).toEqual({
      ok: true,
      http_status: 200,
      latency_ms: 182,
      model_found: true,
    });
    call = lastCall(testFn);
    expect(call.url).toBe("/api/admin/models/test");
    expect(call.init.method).toBe("POST");
    expect(call.init.credentials).toBe("include");
    expect(call.headers.get("Content-Type")).toBe("application/json");
    expect(call.headers.get("X-Owner")).toBeNull();
    expect(JSON.parse(String(call.init.body))).toEqual({
      base_url: "https://api.openai.com/v1",
      model_fast: "gpt-4.1-mini",
      model_strong: "gpt-4o",
    });

    mockFetch(200, {
      ok: false,
      http_status: 401,
      latency_ms: 95,
      model_found: false,
      error: "invalid api key",
    });
    const failRes = await adminApi.testModelsConnection({});
    expect(failRes).toEqual({
      ok: false,
      http_status: 401,
      latency_ms: 95,
      model_found: false,
      error: "invalid api key",
    });
  });

  it("showcase governance endpoints use cookie-only auth without X-Owner", async () => {
    const sampleShowcase = {
      showcase_mode: "curated",
      items: [
        {
          project_id: "prj_1",
          slug: "coffee-pos",
          name: "Coffee POS",
          published_name: "咖啡收银系统",
          owner: "usr_1",
          owner_email: "maker@example.com",
          engine: "react",
          published_version_n: 3,
          published_at: "2026-11-30T01:00:00Z",
          showcase_state: "featured",
          rank: 1,
          pinned_version_n: 2,
          needs_review: true,
        },
      ],
      home_examples: [
        {
          id: "ex_1",
          title: "记账本",
          subtitle: "收支统计",
          tag: "效率",
          icon: "wallet",
          prompt: "做一个记账本",
        },
      ],
    };

    const getFn = mockFetch(200, sampleShowcase);
    const loaded = await adminApi.getShowcase();
    expect(loaded.showcase_mode).toBe("curated");
    expect(loaded.items).toHaveLength(1);
    expect(loaded.items[0].needs_review).toBe(true);
    expect(loaded.home_examples).toHaveLength(1);
    let call = lastCall(getFn);
    expect(call.url).toBe("/api/admin/showcase");
    expect(call.init.method).toBe("GET");
    expect(call.init.credentials).toBe("include");
    expect(call.headers.get("X-Owner")).toBeNull();

    const modeFn = mockFetch(200, { showcase_mode: "open" });
    const modeRes = await adminApi.setShowcaseMode("open");
    expect(modeRes).toEqual({ showcase_mode: "open" });
    call = lastCall(modeFn);
    expect(call.url).toBe("/api/admin/showcase/mode");
    expect(call.init.method).toBe("PUT");
    expect(call.init.credentials).toBe("include");
    expect(call.headers.get("Content-Type")).toBe("application/json");
    expect(call.headers.get("X-Owner")).toBeNull();
    expect(JSON.parse(String(call.init.body))).toEqual({ showcase_mode: "open" });

    const upsertFn = mockFetch(200, { ok: true });
    await adminApi.upsertShowcaseEntry("prj_1", "featured", 2, 3);
    call = lastCall(upsertFn);
    expect(call.url).toBe("/api/admin/showcase/prj_1");
    expect(call.init.method).toBe("PUT");
    expect(call.init.credentials).toBe("include");
    expect(call.headers.get("Content-Type")).toBe("application/json");
    expect(call.headers.get("X-Owner")).toBeNull();
    expect(JSON.parse(String(call.init.body))).toEqual({
      state: "featured",
      rank: 2,
      expected_version: 3,
    });

    const reorderFn = mockFetch(200, { ok: true });
    await adminApi.reorderShowcase([
      { project_id: "prj_2", rank: 1 },
      { project_id: "prj_1", rank: 2 },
    ]);
    call = lastCall(reorderFn);
    expect(call.url).toBe("/api/admin/showcase/reorder");
    expect(call.init.method).toBe("PUT");
    expect(call.init.credentials).toBe("include");
    expect(call.headers.get("Content-Type")).toBe("application/json");
    expect(call.headers.get("X-Owner")).toBeNull();
    expect(JSON.parse(String(call.init.body))).toEqual({
      items: [
        { project_id: "prj_2", rank: 1 },
        { project_id: "prj_1", rank: 2 },
      ],
    });

    const hideFn = mockFetch(200, { ok: true });
    await adminApi.upsertShowcaseEntry("prj_2", "hidden");
    call = lastCall(hideFn);
    expect(call.url).toBe("/api/admin/showcase/prj_2");
    expect(call.init.method).toBe("PUT");
    expect(JSON.parse(String(call.init.body))).toEqual({ state: "hidden" });

    const delFn = mockFetch(200, { ok: true });
    await adminApi.deleteShowcaseEntry("prj_1");
    call = lastCall(delFn);
    expect(call.url).toBe("/api/admin/showcase/prj_1");
    expect(call.init.method).toBe("DELETE");
    expect(call.init.credentials).toBe("include");
    expect(call.headers.get("X-Owner")).toBeNull();

    const takedownFn = mockFetch(200, { ok: true });
    await adminApi.takedownShowcaseProject("prj_1");
    call = lastCall(takedownFn);
    expect(call.url).toBe("/api/admin/showcase/prj_1/takedown");
    expect(call.init.method).toBe("POST");
    expect(call.init.body).toBe("{}");
    expect(call.headers.get("Content-Type")).toBe("application/json");
    expect(call.headers.get("X-Owner")).toBeNull();

    const resetFn = mockFetch(200, { ok: true });
    await adminApi.resetShowcaseData("prj_1");
    call = lastCall(resetFn);
    expect(call.url).toBe("/api/admin/showcase/prj_1/reset-data");
    expect(call.init.method).toBe("POST");
    expect(call.init.body).toBe("{}");
    expect(call.headers.get("Content-Type")).toBe("application/json");
    expect(call.headers.get("X-Owner")).toBeNull();

    const examplesFn = mockFetch(200, { home_examples: sampleShowcase.home_examples });
    const examplesRes = await adminApi.setHomeExamples(sampleShowcase.home_examples);
    expect(examplesRes.home_examples).toEqual(sampleShowcase.home_examples);
    call = lastCall(examplesFn);
    expect(call.url).toBe("/api/admin/showcase/examples");
    expect(call.init.method).toBe("PUT");
    expect(call.init.credentials).toBe("include");
    expect(call.headers.get("Content-Type")).toBe("application/json");
    expect(call.headers.get("X-Owner")).toBeNull();
    expect(JSON.parse(String(call.init.body))).toEqual({
      home_examples: sampleShowcase.home_examples,
    });

    const resetExamplesFn = mockFetch(200, { home_examples: null });
    const resetExamplesRes = await adminApi.setHomeExamples(null);
    expect(resetExamplesRes.home_examples).toBeNull();
    call = lastCall(resetExamplesFn);
    expect(call.url).toBe("/api/admin/showcase/examples");
    expect(call.init.method).toBe("PUT");
    expect(JSON.parse(String(call.init.body))).toEqual({ home_examples: null });
  });

  it("throws ApiError with status, message, and code on non-2xx responses", async () => {
    mockFetch(403, { error: "仅管理员可访问", code: "forbidden" });
    const err = await adminApi.getSettings().catch((e) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).status).toBe(403);
    expect((err as ApiError).message).toBe("仅管理员可访问");
    expect((err as ApiError).code).toBe("forbidden");
  });
});
