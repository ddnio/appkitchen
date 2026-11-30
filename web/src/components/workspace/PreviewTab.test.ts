import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  buildPreviewFrameKey,
  buildPreviewLoadFixError,
  canOfferPreviewLoadFix,
  createPreviewBridgeSession,
  loadPreviewDocFrame,
  PreviewGenerationGuard,
  PreviewIframe,
  resolvePreviewDocSrc,
  shouldClearPreviewRuntimeErrors,
  shouldSurfacePreviewError,
} from "./PreviewTab";

describe("PreviewGenerationGuard (generation tokens, iframe ref binding & bridge revocation)", () => {
  it("revokes prior project bridge immediately on project switch and rejects late responses", () => {
    const guard = new PreviewGenerationGuard();

    const tokenA = guard.begin("proj_a", 1);
    expect(tokenA).toEqual({ gen: 1, projectId: "proj_a", versionN: 1 });
    expect(guard.canHandleBridge(tokenA)).toBe(false);

    // Bridge is armed only once mounted iframe matches the active token
    expect(guard.armBridge(tokenA)).toBe(true);
    expect(guard.canHandleBridge(tokenA)).toBe(true);

    // User rapidly switches to proj_b v1 before an in-flight atoms-db call from proj_a settles
    const tokenB = guard.begin("proj_b", 1);
    expect(tokenB.gen).toBeGreaterThan(tokenA.gen);

    // proj_a bridge is immediately revoked — late atoms-db messages cannot hit dev_proj_b
    expect(guard.isCurrent(tokenA)).toBe(false);
    expect(guard.canHandleBridge(tokenA)).toBe(false);
    expect(guard.armBridge(tokenA)).toBe(false);

    // proj_b bridge stays disarmed until proj_b's own iframe arms it
    expect(guard.isCurrent(tokenB)).toBe(true);
    expect(guard.canHandleBridge(tokenB)).toBe(false);
    expect(guard.armBridge(tokenB)).toBe(true);
    expect(guard.canHandleBridge(tokenB)).toBe(true);
  });

  it("revokes bridge on version switch, unexpected iframe navigation, and unmount dispose", () => {
    const guard = new PreviewGenerationGuard();

    const v1 = guard.begin("proj_x", 1);
    expect(guard.armBridge(v1)).toBe(true);
    expect(guard.canHandleBridge(v1)).toBe(true);

    // Unexpected navigation revokes bridge immediately
    guard.revokeBridge(true);
    expect(guard.canHandleBridge(v1)).toBe(false);

    // Switching to v2 clears navigation-revoked flag for the new generation
    const v2 = guard.begin("proj_x", 2);
    expect(guard.isCurrent(v1)).toBe(false);
    expect(guard.armBridge(v2)).toBe(true);
    expect(guard.canHandleBridge(v2)).toBe(true);

    // Unmount dispose invalidates everything
    guard.dispose();
    expect(guard.isCurrent(v2)).toBe(false);
    expect(guard.canHandleBridge(v2)).toBe(false);
  });

  it("enforces distinct React iframe keys and document-bound revocation on project switch, version switch, and unexpected reload", () => {
    const guard = new PreviewGenerationGuard();
    const frameA1 = { id: "iframe-a-v1" };
    const frameA2 = { id: "iframe-a-v2" };
    const frameB1 = { id: "iframe-b-v1" };

    // 1. Mount proj_a v1 -> distinct key + armed strictly for frameA1
    const tokA1 = guard.begin("proj_a", 1);
    const keyA1 = buildPreviewFrameKey(tokA1.projectId, tokA1.versionN, tokA1.gen);
    expect(keyA1).toBe("proj_a-1-1");
    expect(guard.armBridge(tokA1, frameA1)).toBe(true);
    expect(guard.canHandleBridge(tokA1, frameA1)).toBe(true);
    // Mismatched iframe ref is rejected even with the active generation token
    expect(guard.canHandleBridge(tokA1, frameB1)).toBe(false);
    expect(guard.canHandleBridge(tokA1)).toBe(false);

    // First onLoad completes initial document load without revoking bridge
    expect(guard.recordLoad(tokA1, frameA1)).toBe("loaded");
    expect(guard.canHandleBridge(tokA1, frameA1)).toBe(true);

    // Unexpected second onLoad (e.g. navigation or script reload) revokes bridge permanently for this generation
    expect(guard.recordLoad(tokA1, frameA1)).toBe("revoked");
    expect(guard.canHandleBridge(tokA1, frameA1)).toBe(false);
    // Re-arming the same revoked generation must fail
    expect(guard.armBridge(tokA1, frameA1)).toBe(false);

    // 2. Version switch to proj_a v2 -> brand-new key & generation
    const tokA2 = guard.begin("proj_a", 2);
    const keyA2 = buildPreviewFrameKey(tokA2.projectId, tokA2.versionN, tokA2.gen);
    expect(keyA2).toBe("proj_a-2-2");
    expect(keyA2).not.toBe(keyA1);
    expect(guard.armBridge(tokA2, frameA2)).toBe(true);
    expect(guard.canHandleBridge(tokA2, frameA2)).toBe(true);
    expect(guard.canHandleBridge(tokA1, frameA1)).toBe(false);
    // Late load event from old frameA1 is ignored
    expect(guard.recordLoad(tokA1, frameA1)).toBe("ignored");
    expect(guard.canHandleBridge(tokA2, frameA2)).toBe(true);

    // 3. Project switch to proj_b v1 -> brand-new key & generation; proj_a v2 immediately revoked
    const tokB1 = guard.begin("proj_b", 1);
    const keyB1 = buildPreviewFrameKey(tokB1.projectId, tokB1.versionN, tokB1.gen);
    expect(keyB1).toBe("proj_b-1-3");
    expect(keyB1).not.toBe(keyA2);
    expect(guard.canHandleBridge(tokA2, frameA2)).toBe(false);
    expect(guard.armBridge(tokB1, frameB1)).toBe(true);
    expect(guard.canHandleBridge(tokB1, frameB1)).toBe(true);
    expect(guard.canHandleBridge(tokB1, frameA2)).toBe(false);

    // 4. Manual refresh on same project/version -> new gen -> new key
    const tokB1Refresh = guard.begin("proj_b", 1);
    const keyB1Refresh = buildPreviewFrameKey(
      tokB1Refresh.projectId,
      tokB1Refresh.versionN,
      tokB1Refresh.gen
    );
    expect(keyB1Refresh).toBe("proj_b-1-4");
    expect(keyB1Refresh).not.toBe(keyB1);
    expect(guard.canHandleBridge(tokB1, frameB1)).toBe(false);
  });

  it("locks msg.doc token to the first document per generation, rejects mismatched tokens without rotating, and requires refresh to re-arm", () => {
    const guard = new PreviewGenerationGuard();
    const frame = { id: "iframe-doc" };

    const tok1 = guard.begin("proj_doc", 1);
    expect(guard.armBridge(tok1, frame)).toBe(true);
    expect(guard.activeDocToken()).toBeNull();
    expect(guard.currentDocEpoch()).toBe(0);

    // First tagged message locks doc_a for this generation
    const first = guard.observeBridgeDoc(tok1, frame, "doc_a");
    expect(first).toEqual({ accepted: true, revoked: false, doc: "doc_a", docEpoch: 0 });
    expect(guard.activeDocToken()).toBe("doc_a");
    expect(guard.canHandleBridge(tok1, frame, "doc_a", 0)).toBe(true);

    // Subsequent message from the same doc stays accepted
    expect(guard.observeBridgeDoc(tok1, frame, "doc_a")).toEqual({
      accepted: true,
      revoked: false,
      doc: "doc_a",
      docEpoch: 0,
    });

    // Untagged message after tagged messages cannot come from the active document
    expect(guard.observeBridgeDoc(tok1, frame, undefined)).toEqual({
      accepted: false,
      revoked: false,
      doc: "doc_a",
      docEpoch: 0,
    });
    expect(guard.observeBridgeDoc(tok1, frame, "")).toEqual({
      accepted: false,
      revoked: false,
      doc: "doc_a",
      docEpoch: 0,
    });
    // Locked doc_a remains valid after rejecting stray untagged message
    expect(guard.canHandleBridge(tok1, frame, "doc_a", 0)).toBe(true);

    // Mismatched doc token from a subsequent navigation is rejected and revokes the generation
    const mismatched = guard.observeBridgeDoc(tok1, frame, "doc_b");
    expect(mismatched).toEqual({ accepted: false, revoked: true, doc: null, docEpoch: 0 });
    expect(guard.activeDocToken()).toBeNull();
    expect(guard.canHandleBridge(tok1, frame, "doc_a", 0)).toBe(false);
    expect(guard.canHandleBridge(tok1, frame, "doc_b", 0)).toBe(false);
    // Cannot silently re-arm the revoked generation; must explicitly refresh (begin -> gen++)
    expect(guard.armBridge(tok1, frame)).toBe(false);

    // Explicit refresh starts a new generation (gen++) and allows arming a fresh document
    const tok2 = guard.begin("proj_doc", 1);
    expect(tok2.gen).toBeGreaterThan(tok1.gen);
    expect(guard.activeDocToken()).toBeNull();
    expect(guard.currentDocEpoch()).toBe(0);
    expect(guard.armBridge(tok2, frame)).toBe(true);
    expect(guard.observeBridgeDoc(tok2, frame, "doc_c")).toEqual({
      accepted: true,
      revoked: false,
      doc: "doc_c",
      docEpoch: 0,
    });
  });
});

describe("createPreviewBridgeSession (strict msg.doc lock & late-reply isolation)", () => {
  it("rejects mismatched msg.doc without rotating, aborts prior in-flight fetches, drops late replies, and requires refresh to re-arm", async () => {
    const guard = new PreviewGenerationGuard();
    const posted: Array<{ message: unknown; targetOrigin: string }> = [];
    const contentWindow = {
      postMessage: (message: unknown, targetOrigin: string) => {
        posted.push({ message, targetOrigin });
      },
    };
    const frame = { contentWindow };
    const token = guard.begin("proj_live", 2);
    expect(guard.armBridge(token, frame)).toBe(true);

    const onDbMutated = vi.fn();
    const onBridgeRevoked = vi.fn();
    const capturedSignals: AbortSignal[] = [];
    const pendingResolvers: Array<(res: Response) => void> = [];

    const fetchFn = vi.fn((_input: RequestInfo | URL, init?: RequestInit) => {
      if (init?.signal) {
        capturedSignals.push(init.signal);
      }
      return new Promise<Response>((resolve) => {
        pendingResolvers.push(resolve);
      });
    }) as unknown as typeof fetch;

    const session = createPreviewBridgeSession({
      guard,
      token,
      frame,
      isFrameMounted: () => true,
      getOwner: () => "own_0123456789abcdef",
      onDbMutated,
      onBridgeRevoked,
      fetchFn,
    });

    // 1. Two concurrent requests from doc_1 stay in-flight
    const req1 = session.handleMessage({
      source: contentWindow,
      data: { ch: "atoms-db", id: 1, doc: "doc_1", op: "list", coll: "todos" },
    });
    const req2 = session.handleMessage({
      source: contentWindow,
      data: {
        ch: "atoms-db",
        id: 2,
        doc: "doc_1",
        op: "add",
        coll: "todos",
        data: { title: "stale write" },
      },
    });
    expect(capturedSignals).toHaveLength(2);
    expect(capturedSignals[0].aborted).toBe(false);
    expect(capturedSignals[1].aborted).toBe(false);

    // 2. Untagged message while doc_1 is locked is ignored (no fetch started, no revocation)
    await session.handleMessage({
      source: contentWindow,
      data: { ch: "atoms-db", id: 99, op: "list", coll: "todos" },
    });
    expect(capturedSignals).toHaveLength(2);
    expect(onBridgeRevoked).not.toHaveBeenCalled();

    // 3. Same iframe navigates and emits a mismatched doc_2 token -> REJECTED & REVOKED (no fetch!)
    await session.handleMessage({
      source: contentWindow,
      data: { ch: "atoms-db", id: 3, doc: "doc_2", op: "list", coll: "todos" },
    });

    // No fetch started for doc_2; all in-flight fetches from doc_1 are immediately aborted
    expect(capturedSignals).toHaveLength(2);
    expect(capturedSignals[0].aborted).toBe(true);
    expect(capturedSignals[1].aborted).toBe(true);
    expect(onBridgeRevoked).toHaveBeenCalledTimes(1);

    // 4. Even if a follow-up message spoofs doc_1 after revocation, it is rejected
    await session.handleMessage({
      source: contentWindow,
      data: { ch: "atoms-db", id: 4, doc: "doc_1", op: "list", coll: "todos" },
    });
    expect(capturedSignals).toHaveLength(2);

    // 5. Even if the stale doc_1 fetches resolve late, their replies & mutations are dropped
    pendingResolvers[0]({
      ok: true,
      status: 200,
      json: async () => ({ items: [{ id: "old_1" }] }),
    } as Response);
    pendingResolvers[1]({
      ok: true,
      status: 200,
      json: async () => ({ item: { id: "old_2" } }),
    } as Response);
    await Promise.all([req1, req2]);
    expect(posted).toHaveLength(0);
    expect(onDbMutated).not.toHaveBeenCalled();

    // 6. Explicit refresh (renderGen++ -> guard.begin) creates a new generation that can re-arm
    const refreshedToken = guard.begin("proj_live", 2);
    expect(refreshedToken.gen).toBe(token.gen + 1);
    expect(guard.armBridge(refreshedToken, frame)).toBe(true);
    const refreshedSession = createPreviewBridgeSession({
      guard,
      token: refreshedToken,
      frame,
      isFrameMounted: () => true,
      getOwner: () => "own_0123456789abcdef",
      onDbMutated,
      fetchFn,
    });
    const reqFresh = refreshedSession.handleMessage({
      source: contentWindow,
      data: { ch: "atoms-db", id: 10, doc: "doc_3", op: "list", coll: "todos" },
    });
    expect(capturedSignals).toHaveLength(3);
    expect(capturedSignals[2].aborted).toBe(false);
    pendingResolvers[2]({
      ok: true,
      status: 200,
      json: async () => ({ items: [{ id: "fresh_1" }] }),
    } as Response);
    await reqFresh;
    expect(posted).toEqual([
      {
        message: { ch: "atoms-db", id: 10, ok: true, data: [{ id: "fresh_1" }] },
        targetOrigin: "*",
      },
    ]);

    refreshedSession.abort();
    expect(capturedSignals[2].aborted).toBe(true);
  });
});

describe("Preview iframe doc-ticket security (never leaks owner= in iframe src)", () => {
  const originalFetch = globalThis.fetch;
  const originalLocalStorageDesc = Object.getOwnPropertyDescriptor(globalThis, "localStorage");

  beforeEach(() => {
    const mem = new Map<string, string>();
    Object.defineProperty(globalThis, "localStorage", {
      configurable: true,
      writable: true,
      value: {
        getItem: (k: string) => mem.get(k) ?? null,
        setItem: (k: string, v: string) => {
          mem.set(k, v);
        },
        removeItem: (k: string) => {
          mem.delete(k);
        },
        clear: () => {
          mem.clear();
        },
      },
    });
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
    if (originalLocalStorageDesc) {
      Object.defineProperty(globalThis, "localStorage", originalLocalStorageDesc);
    }
  });

  it("mounts preview <iframe> strictly with ?target=preview&ticket=... and NEVER owner= or owner ID", async () => {
    const secretOwner = "own_deadbeefcafebabe01";
    localStorage.setItem("appkitchen_owner_id", secretOwner);

    const fetchMock = vi.fn().mockResolvedValueOnce({
      ok: true,
      status: 200,
      text: async () =>
        JSON.stringify({
          ticket: "tkt_shortlived_abc123",
          doc_url: "/api/projects/p_sec/versions/4/doc?target=preview&ticket=tkt_shortlived_abc123",
          expires_in: 300,
        }),
    });
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    const guard = new PreviewGenerationGuard();
    const token = guard.begin("p_sec", 4);
    const controller = new AbortController();

    const frame = await loadPreviewDocFrame({
      guard,
      token,
      signal: controller.signal,
    });
    expect(frame).not.toBeNull();

    // Verify POST /doc-ticket used X-Owner header (never query param)
    const [reqUrl, reqInit] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(reqUrl).toBe("/api/projects/p_sec/versions/4/doc-ticket");
    expect(reqInit.method).toBe("POST");
    expect(new Headers(reqInit.headers).get("X-Owner")).toBe(secretOwner);

    // Render the actual PreviewIframe element and inspect its `src` attribute
    const html = renderToStaticMarkup(
      createElement(PreviewIframe, {
        frame: frame!,
        token,
        onLoad: () => {},
        onError: () => {},
      })
    );
    const match = html.match(/src="([^"]+)"/);
    expect(match).not.toBeNull();
    const iframeSrc = match![1].replace(/&amp;/g, "&");

    expect(iframeSrc).toBe(
      "/api/projects/p_sec/versions/4/doc?target=preview&ticket=tkt_shortlived_abc123"
    );
    expect(iframeSrc).not.toContain("owner=");
    expect(iframeSrc).not.toContain(secretOwner);

    const parsed = new URL(iframeSrc, "http://127.0.0.1");
    expect(Array.from(parsed.searchParams.keys())).toEqual(["target", "ticket"]);
    expect(parsed.searchParams.get("target")).toBe("preview");
    expect(parsed.searchParams.get("ticket")).toBe("tkt_shortlived_abc123");
    expect(parsed.searchParams.get("owner")).toBeNull();

    // Defensive check: even if a misconfigured doc_url included owner=, resolvePreviewDocSrc strips it
    const sanitized = resolvePreviewDocSrc(
      {
        ticket: "tkt_clean",
        doc_url: `/api/projects/p_sec/versions/4/doc?target=preview&owner=${secretOwner}&ticket=tkt_clean`,
        expires_in: 300,
      },
      "p_sec",
      4
    );
    expect(sanitized).toBe("/api/projects/p_sec/versions/4/doc?target=preview&ticket=tkt_clean");
    expect(sanitized).not.toContain("owner=");
    expect(sanitized).not.toContain(secretOwner);
  });

  it("drops ticket results when generation advances or AbortController aborts in-flight", async () => {
    const guard = new PreviewGenerationGuard();
    const tokenA = guard.begin("p_a", 1);
    const controller = new AbortController();

    let resolveTicket!: (v: { ticket: string; doc_url: string; expires_in: number }) => void;
    const createTicket = vi.fn(
      () =>
        new Promise<{ ticket: string; doc_url: string; expires_in: number }>((resolve) => {
          resolveTicket = resolve;
        })
    );

    const pending = loadPreviewDocFrame({
      guard,
      token: tokenA,
      signal: controller.signal,
      createTicket,
    });

    // Advance generation before ticket minting resolves
    guard.begin("p_b", 1);
    resolveTicket({
      ticket: "tkt_stale",
      doc_url: "/api/projects/p_a/versions/1/doc?target=preview&ticket=tkt_stale",
      expires_in: 300,
    });

    expect(await pending).toBeNull();
  });
});

describe("shouldSurfacePreviewError (runtime error banner filtering)", () => {
  it("surfaces real console.error, error, and rejection failures while suppressing warnings", () => {
    expect(
      shouldSurfacePreviewError({ kind: "console", msg: "Failed to save item", line: 0, col: 0 })
    ).toBe(true);
    expect(
      shouldSurfacePreviewError({ kind: "error", msg: "ReferenceError: x is not defined", line: 12, col: 4 })
    ).toBe(true);
    expect(
      shouldSurfacePreviewError({ kind: "rejection", msg: "Unhandled rejection", line: 0, col: 0 })
    ).toBe(true);
    expect(
      shouldSurfacePreviewError({ kind: "unhandledrejection", msg: "Network error", line: 0, col: 0 })
    ).toBe(true);
    expect(
      shouldSurfacePreviewError({ kind: "warning", msg: "React deprecation warning", line: 0, col: 0 })
    ).toBe(false);
  });

  it("keeps EvalError visible", () => {
    expect(
      shouldSurfacePreviewError({ kind: "error", msg: "EvalError: evaluation failed", line: 2, col: 4 })
    ).toBe(true);
  });
});

describe("preview runtime error scope", () => {
  const original = { projectId: "p_a", versionN: 1, runId: "run_a", refreshNonce: 0, reloadNonce: 0 };

  it("keeps current preview errors when initial replay first establishes a run ID", () => {
    expect(shouldClearPreviewRuntimeErrors({ ...original, runId: null }, original)).toBe(false);
  });

  it("clears errors when a different run starts, even if the version is unchanged", () => {
    expect(shouldClearPreviewRuntimeErrors(original, { ...original, runId: "run_b" })).toBe(true);
  });

  it("keeps errors when the same run finishes without replacing the preview", () => {
    expect(shouldClearPreviewRuntimeErrors(original, { ...original })).toBe(false);
    expect(shouldClearPreviewRuntimeErrors(original, { ...original, runId: null })).toBe(false);
  });

  it("clears errors when the project, version, or preview reload changes", () => {
    expect(shouldClearPreviewRuntimeErrors(original, { ...original, projectId: "p_b" })).toBe(true);
    expect(shouldClearPreviewRuntimeErrors(original, { ...original, versionN: 2 })).toBe(true);
    expect(shouldClearPreviewRuntimeErrors(original, { ...original, refreshNonce: 1 })).toBe(true);
    expect(shouldClearPreviewRuntimeErrors(original, { ...original, reloadNonce: 1 })).toBe(true);
  });
});

describe("createPreviewBridgeSession (full 3.1 DB API contract parity with atoms-host.js)", () => {
  function setupBridge(fetchFn: typeof fetch) {
    const guard = new PreviewGenerationGuard();
    const posted: Array<{ message: Record<string, unknown>; targetOrigin: string }> = [];
    const contentWindow = {
      postMessage: (message: unknown, targetOrigin: string) => {
        posted.push({ message: message as Record<string, unknown>, targetOrigin });
      },
    };
    const frame = { contentWindow };
    const token = guard.begin("proj_31", 1);
    expect(guard.armBridge(token, frame)).toBe(true);
    const onDbMutated = vi.fn();
    const session = createPreviewBridgeSession({
      guard,
      token,
      frame,
      isFrameMounted: () => true,
      getOwner: () => "own_contract_0123456789",
      onDbMutated,
      fetchFn,
    });
    return { session, contentWindow, posted, onDbMutated };
  }

  it("supports list, get (200 & 404->null), query, count, add, update, remove, and batch (including 409 condition_failed with code + op_index)", async () => {
    const calls: Array<{ url: string; method: string; owner: string | null; body: unknown }> = [];
    const responses: Array<{ status: number; ok: boolean; body: unknown }> = [
      // 1. list
      { status: 200, ok: true, body: { items: [{ id: "t1", title: "Buy milk" }] } },
      // 2. get (200)
      { status: 200, ok: true, body: { item: { id: "t1", title: "Buy milk" } } },
      // 3. get (404 -> ok:true, data:null)
      { status: 404, ok: false, body: { error: "not found" } },
      // 4. query (via bridge.js options envelope)
      { status: 200, ok: true, body: { items: [{ id: "t1", done: false }], total: 1 } },
      // 5. query (via top-level where/sort/limit)
      { status: 200, ok: true, body: { items: [{ id: "t2", done: true }], total: 1 } },
      // 6. count
      { status: 200, ok: true, body: { items: [], total: 7 } },
      // 7. add
      { status: 201, ok: true, body: { item: { id: "t3", title: "Ship Gate 3" } } },
      // 8. update
      { status: 200, ok: true, body: { item: { id: "t3", done: true } } },
      // 9. remove
      { status: 200, ok: true, body: { ok: true } },
      // 10. batch (200)
      { status: 200, ok: true, body: { results: [{ id: "o1" }, { id: "p1", stock: 3 }] } },
      // 11. batch (409 condition_failed)
      {
        status: 409,
        ok: false,
        body: { error: "库存不足", code: "condition_failed", op_index: 1 },
      },
    ];

    const fetchFn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const next = responses.shift()!;
      const headers = new Headers(init?.headers);
      calls.push({
        url: String(input),
        method: init?.method || "GET",
        owner: headers.get("X-Owner"),
        body: init?.body ? JSON.parse(String(init.body)) : undefined,
      });
      return {
        ok: next.ok,
        status: next.status,
        json: async () => next.body,
      } as Response;
    }) as unknown as typeof fetch;

    const { session, contentWindow, posted, onDbMutated } = setupBridge(fetchFn);
    const send = (id: number, payload: Record<string, unknown>) =>
      session.handleMessage({
        source: contentWindow,
        data: { ch: "atoms-db", id, doc: "doc_contract", ...payload },
      });

    // 1. list
    await send(1, { op: "list", coll: "todos" });
    expect(calls[0]).toEqual({
      url: "/api/db/dev_proj_31/todos",
      method: "GET",
      owner: "own_contract_0123456789",
      body: undefined,
    });
    expect(posted[0].message).toEqual({
      ch: "atoms-db",
      id: 1,
      ok: true,
      data: [{ id: "t1", title: "Buy milk" }],
    });

    // 2. get (200)
    await send(2, { op: "get", coll: "todos", rid: "t1" });
    expect(calls[1]).toEqual({
      url: "/api/db/dev_proj_31/todos/t1",
      method: "GET",
      owner: "own_contract_0123456789",
      body: undefined,
    });
    expect(posted[1].message).toEqual({
      ch: "atoms-db",
      id: 2,
      ok: true,
      data: { id: "t1", title: "Buy milk" },
    });

    // 3. get (404 -> ok:true, data:null)
    await send(3, { op: "get", coll: "todos", rid: "missing_id" });
    expect(calls[2].url).toBe("/api/db/dev_proj_31/todos/missing_id");
    expect(posted[2].message).toEqual({
      ch: "atoms-db",
      id: 3,
      ok: true,
      data: null,
    });

    // 4. query (bridge.js options form)
    await send(4, {
      op: "query",
      coll: "todos",
      options: { where: { done: false }, sort: "-created_at", limit: 20 },
    });
    expect(calls[3]).toEqual({
      url: "/api/db/dev_proj_31/todos/_query",
      method: "POST",
      owner: "own_contract_0123456789",
      body: { where: { done: false }, sort: "-created_at", limit: 20 },
    });
    expect(posted[3].message).toEqual({
      ch: "atoms-db",
      id: 4,
      ok: true,
      data: [{ id: "t1", done: false }],
    });

    // 5. query (top-level where/sort/limit form)
    await send(5, {
      op: "query",
      coll: "todos",
      where: { done: true },
      sort: "title",
      limit: 5,
    });
    expect(calls[4]).toEqual({
      url: "/api/db/dev_proj_31/todos/_query",
      method: "POST",
      owner: "own_contract_0123456789",
      body: { where: { done: true }, sort: "title", limit: 5 },
    });
    expect(posted[4].message).toEqual({
      ch: "atoms-db",
      id: 5,
      ok: true,
      data: [{ id: "t2", done: true }],
    });

    // 6. count
    await send(6, {
      op: "count",
      coll: "todos",
      options: { where: { done: false }, limit: 0 },
    });
    expect(calls[5]).toEqual({
      url: "/api/db/dev_proj_31/todos/_query",
      method: "POST",
      owner: "own_contract_0123456789",
      body: { where: { done: false }, limit: 0 },
    });
    expect(posted[5].message).toEqual({
      ch: "atoms-db",
      id: 6,
      ok: true,
      data: 7,
    });

    // Read operations (list/get/query/count) must NEVER trigger onDbMutated
    expect(onDbMutated).toHaveBeenCalledTimes(0);

    // 7. add
    await send(7, { op: "add", coll: "todos", data: { title: "Ship Gate 3" } });
    expect(calls[6]).toEqual({
      url: "/api/db/dev_proj_31/todos",
      method: "POST",
      owner: "own_contract_0123456789",
      body: { title: "Ship Gate 3" },
    });
    expect(posted[6].message).toEqual({
      ch: "atoms-db",
      id: 7,
      ok: true,
      data: { id: "t3", title: "Ship Gate 3" },
    });
    expect(onDbMutated).toHaveBeenCalledTimes(1);

    // 8. update
    await send(8, { op: "update", coll: "todos", rid: "t3", data: { done: true } });
    expect(calls[7]).toEqual({
      url: "/api/db/dev_proj_31/todos/t3",
      method: "PATCH",
      owner: "own_contract_0123456789",
      body: { done: true },
    });
    expect(posted[7].message).toEqual({
      ch: "atoms-db",
      id: 8,
      ok: true,
      data: { id: "t3", done: true },
    });
    expect(onDbMutated).toHaveBeenCalledTimes(2);

    // 9. remove
    await send(9, { op: "remove", coll: "todos", rid: "t3" });
    expect(calls[8]).toEqual({
      url: "/api/db/dev_proj_31/todos/t3",
      method: "DELETE",
      owner: "own_contract_0123456789",
      body: undefined,
    });
    expect(posted[8].message).toEqual({
      ch: "atoms-db",
      id: 9,
      ok: true,
      data: true,
    });
    expect(onDbMutated).toHaveBeenCalledTimes(3);

    // 10. batch (200)
    const batchOps = [
      { op: "add", collection: "orders", ref: "ord", data: { total: 36 } },
      { op: "update", collection: "products", id: "p1", inc: { stock: -1 }, if: { stock: { gte: 1 } } },
    ];
    await send(10, { op: "batch", ops: batchOps });
    expect(calls[9]).toEqual({
      url: "/api/db/dev_proj_31/_batch",
      method: "POST",
      owner: "own_contract_0123456789",
      body: { ops: batchOps },
    });
    expect(posted[9].message).toEqual({
      ch: "atoms-db",
      id: 10,
      ok: true,
      data: [{ id: "o1" }, { id: "p1", stock: 3 }],
    });
    expect(onDbMutated).toHaveBeenCalledTimes(4);

    // 11. batch (409 condition_failed -> preserves code and op_index, does NOT mutate)
    await send(11, { op: "batch", ops: batchOps });
    expect(posted[10].message).toEqual({
      ch: "atoms-db",
      id: 11,
      ok: false,
      error: "库存不足",
      code: "condition_failed",
      op_index: 1,
    });
    expect(onDbMutated).toHaveBeenCalledTimes(4);
  });
});

describe("PreviewTab compile-error recovery and sandbox permissions", () => {
  it("builds a targeted compile ProbeError for loadError recovery", () => {
    expect(buildPreviewLoadFixError("预览编译失败：缺少入口文件 src/App.tsx")).toEqual({
      kind: "compile",
      msg: "预览编译失败：缺少入口文件 src/App.tsx",
      line: 0,
      col: 0,
    });
  });

  it("only offers compile-error recovery on latest version when idle", () => {
    expect(canOfferPreviewLoadFix({ loadError: "预览编译失败", isRunning: false, isHistorical: false })).toBe(true);
    expect(canOfferPreviewLoadFix({ loadError: "预览编译失败", isRunning: false, isHistorical: true })).toBe(false);
    expect(canOfferPreviewLoadFix({ loadError: "预览编译失败", isRunning: true, isHistorical: false })).toBe(false);
    expect(canOfferPreviewLoadFix({ loadError: null, isRunning: false, isHistorical: false })).toBe(false);
  });

  it("enables pointer-lock, downloads, modals and media allowlist without allow-same-origin", () => {
    const html = renderToStaticMarkup(
      createElement(PreviewIframe, {
        frame: {
          gen: 1,
          projectId: "proj_3d",
          versionN: 1,
          docUrl: "/api/projects/proj_3d/versions/1/doc?target=preview&ticket=tok",
        },
        token: { gen: 1, projectId: "proj_3d", versionN: 1 },
        onLoad: vi.fn(),
        onError: vi.fn(),
      })
    );
    expect(html).toContain("allow-pointer-lock");
    expect(html).toContain("allow-downloads");
    expect(html).toContain("allow-modals");
    expect(html).toContain('allow="fullscreen; gamepad; autoplay; clipboard-write"');
    expect(html).not.toContain("allow-same-origin");
  });
});
