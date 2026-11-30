import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  api,
  ApiError,
  getEventStreamUrl,
  isAuthInvalidationResponse,
  onAuthInvalidated,
} from "./client";

function jsonResponse(status: number, body: unknown) {
  return {
    ok: status >= 200 && status < 300,
    status,
    text: async () => JSON.stringify(body),
  };
}

describe("auth API client (PRODUCT-SHELL-V2 §1.2)", () => {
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

  it("authMe sends same-origin credentials and keeps the guest X-Owner header", async () => {
    const fn = mockFetch(200, { user: null, guest_project_count: 2 });
    const res = await api.authMe();
    expect(res).toEqual({ user: null, guest_project_count: 2 });
    const { url, init, headers } = lastCall(fn);
    expect(url).toBe("/api/auth/me");
    expect(init.credentials).toBe("same-origin");
    expect(headers.get("X-Owner")).toBe("own_0123456789abcdef0123");
  });

  it("every api request (not just auth) includes credentials: same-origin", async () => {
    const fn = mockFetch(200, { projects: [] });
    await api.listProjects();
    expect(lastCall(fn).init.credentials).toBe("same-origin");
  });

  it("register posts trimmed optional name and claim_guest", async () => {
    const user = { id: "usr_abc", email: "a@b.co", name: "Ann", created_at: "2026-11-29T00:00:00Z" };
    const fn = mockFetch(201, { user, claimed_projects: 3 });
    const res = await api.register({
      email: "a@b.co",
      password: "password1",
      name: "  Ann  ",
      claim_guest: true,
    });
    expect(res.claimed_projects).toBe(3);
    const { url, init, headers } = lastCall(fn);
    expect(url).toBe("/api/auth/register");
    expect(init.method).toBe("POST");
    expect(headers.get("X-Owner")).toMatch(/^own_/);
    expect(JSON.parse(String(init.body))).toEqual({
      email: "a@b.co",
      password: "password1",
      name: "Ann",
      claim_guest: true,
    });

    await api.register({ email: "c@d.co", password: "password2", name: "   " });
    expect(JSON.parse(String(lastCall(fn).init.body))).toEqual({
      email: "c@d.co",
      password: "password2",
    });
  });

  it("login surfaces invalid_credentials as ApiError with code", async () => {
    mockFetch(401, { error: "邮箱或密码不正确", code: "invalid_credentials" });
    const err = await api.login({ email: "x@y.co", password: "nope" }).catch((e) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err.status).toBe(401);
    expect(err.code).toBe("invalid_credentials");
    expect(err.message).toBe("邮箱或密码不正确");
  });

  it("logout and claimGuestProjects POST empty JSON bodies", async () => {
    const fn = mockFetch(200, { ok: true });
    await api.logout();
    expect(lastCall(fn).url).toBe("/api/auth/logout");
    expect(lastCall(fn).init.method).toBe("POST");
    expect(lastCall(fn).init.body).toBe("{}");

    const claimFn = mockFetch(200, { claimed_projects: 4 });
    const res = await api.claimGuestProjects();
    expect(res.claimed_projects).toBe(4);
    expect(lastCall(claimFn).url).toBe("/api/auth/claim");
    expect(lastCall(claimFn).init.credentials).toBe("same-origin");
  });

  it("getPublishedProject encodes the slug and maps 404 to ApiError", async () => {
    const fn = mockFetch(200, { project: { id: "p_1", name: "记账本" } });
    const res = await api.getPublishedProject("ledger app");
    expect(res.project.id).toBe("p_1");
    expect(lastCall(fn).url).toBe("/api/published/ledger%20app");

    mockFetch(404, { error: "not found" });
    const err = await api.getPublishedProject("missing").catch((e) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err.status).toBe(404);
  });
});

describe("session-lost signalling & SSE URL (P0-2 / P1-5)", () => {
  const originalFetch = globalThis.fetch;
  afterEach(() => {
    globalThis.fetch = originalFetch;
  });

  it("classifies 401 and 403 缺少 X-Owner as auth invalidation, ignoring /api/auth/*", () => {
    expect(isAuthInvalidationResponse("/api/projects", 401, "unauthorized")).toBe(true);
    expect(isAuthInvalidationResponse("/api/projects", 403, "缺少 X-Owner")).toBe(true);
    expect(isAuthInvalidationResponse("/api/projects/p_1", 403, "无权访问")).toBe(false);
    expect(isAuthInvalidationResponse("/api/auth/login", 401, "邮箱或密码不正确")).toBe(false);
    expect(isAuthInvalidationResponse("/api/projects", 500, "boom")).toBe(false);
  });

  it("notifies onAuthInvalidated listeners when an owner-scoped request fails", async () => {
    globalThis.fetch = vi
      .fn()
      .mockResolvedValue(jsonResponse(403, { error: "缺少 X-Owner" })) as unknown as typeof fetch;
    const seen: Array<{ status: number; path: string }> = [];
    const off = onAuthInvalidated((info) => seen.push({ status: info.status, path: info.path }));
    await api.listProjects().catch(() => {});
    off();
    await api.listProjects().catch(() => {});
    expect(seen).toEqual([{ status: 403, path: "/api/projects" }]);
  });

  it("does not signal invalidation for a wrong password on login", async () => {
    globalThis.fetch = vi
      .fn()
      .mockResolvedValue(
        jsonResponse(401, { error: "邮箱或密码不正确", code: "invalid_credentials" })
      ) as unknown as typeof fetch;
    const listener = vi.fn();
    const off = onAuthInvalidated(listener);
    await api.login({ email: "a@b.co", password: "wrongpass" }).catch(() => {});
    off();
    expect(listener).not.toHaveBeenCalled();
  });

  it("omits ?owner= from the SSE URL when signed in", () => {
    const guest = getEventStreamUrl("p 1", 7, false);
    expect(guest).toMatch(/^\/api\/projects\/p%201\/events\?after_seq=7&owner=own_/);
    expect(getEventStreamUrl("p 1", 7, true)).toBe("/api/projects/p%201/events?after_seq=7");
  });
});
