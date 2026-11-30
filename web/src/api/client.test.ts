import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { EngineEvent } from "../types";
import { mergeEvents } from "../utils/timeline";
import {
  api,
  ApiError,
  DEFAULT_SSE_MAX_RECONNECT_ATTEMPTS,
  DEFAULT_SSE_PROBE_TIMEOUT_MS,
  resolveExportableHtml,
  resolveExportableHtmlResult,
  subscribeProjectEvents,
  type EventStreamDisconnectedInfo,
  type EventStreamErrorInfo,
} from "./client";

class MockEventSource {
  static CONNECTING = 0;
  static OPEN = 1;
  static CLOSED = 2;
  static instances: MockEventSource[] = [];

  url: string;
  readyState = MockEventSource.CONNECTING;
  closed = false;
  onopen: ((ev: Event) => void) | null = null;
  onerror: ((ev: Event) => void) | null = null;
  onmessage: ((ev: MessageEvent) => void) | null = null;
  private listeners = new Map<string, Set<EventListener>>();

  constructor(url: string) {
    this.url = url;
    MockEventSource.instances.push(this);
  }

  addEventListener(type: string, listener: EventListener) {
    let set = this.listeners.get(type);
    if (!set) {
      set = new Set();
      this.listeners.set(type, set);
    }
    set.add(listener);
  }

  removeEventListener(type: string, listener: EventListener) {
    this.listeners.get(type)?.delete(listener);
  }

  close() {
    this.closed = true;
    this.readyState = MockEventSource.CLOSED;
  }

  emitOpen() {
    this.readyState = MockEventSource.OPEN;
    this.onopen?.(new Event("open"));
  }

  emitEvent(type: string, data: unknown) {
    const ev = { data: typeof data === "string" ? data : JSON.stringify(data) } as MessageEvent;
    const set = this.listeners.get(type);
    if (set) {
      for (const fn of set) {
        fn(ev as unknown as Event);
      }
    }
  }

  emitError(nextReadyState = MockEventSource.CLOSED) {
    this.readyState = nextReadyState;
    this.onerror?.(new Event("error"));
  }
}

function makeEvent(seq: number, type: EngineEvent["type"] = "STEP_STARTED"): EngineEvent {
  return {
    seq,
    project_id: "p_sse",
    run_id: "run_1",
    ts: "2026-11-28T12:00:00Z",
    type,
    agent: "planner",
    payload: { step: "planning", attempt: 0 },
  };
}

function queryParam(url: string, key: string): string | null {
  return new URL(url, "http://127.0.0.1").searchParams.get(key);
}

async function flushMicrotasks(): Promise<void> {
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
}

describe("subscribeProjectEvents (SSE auto-recovery, finite cap & terminal HTTP guard)", () => {
  const originalEventSource = globalThis.EventSource;
  const originalFetch = globalThis.fetch;
  const originalLocalStorageDesc = Object.getOwnPropertyDescriptor(globalThis, "localStorage");

  beforeEach(() => {
    vi.useFakeTimers();
    MockEventSource.instances = [];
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
    globalThis.EventSource = MockEventSource as unknown as typeof EventSource;
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      text: async () => JSON.stringify({ events: [] }),
    }) as unknown as typeof fetch;
  });

  afterEach(() => {
    vi.useRealTimers();
    globalThis.EventSource = originalEventSource;
    globalThis.fetch = originalFetch;
    if (originalLocalStorageDesc) {
      Object.defineProperty(globalThis, "localStorage", originalLocalStorageDesc);
    }
  });

  it("reconnects with preserved after_seq after EventSource error/close and deduplicates replayed events", async () => {
    let latestSeq = 0;
    let store: EngineEvent[] = [];
    const errors: Array<{ attempt: number; afterSeq: number; delayMs: number }> = [];

    const unsubscribe = subscribeProjectEvents("p_sse", 0, {
      getAfterSeq: () => latestSeq,
      onEvent: (ev) => {
        if (ev.seq > latestSeq) latestSeq = ev.seq;
        store = mergeEvents(store, [ev]);
      },
      onError: (info) => {
        errors.push({ attempt: info.attempt, afterSeq: info.afterSeq, delayMs: info.delayMs });
      },
    });

    expect(MockEventSource.instances).toHaveLength(1);
    const first = MockEventSource.instances[0];
    expect(queryParam(first.url, "after_seq")).toBe("0");

    first.emitOpen();
    first.emitEvent("RUN_STARTED", makeEvent(1, "RUN_STARTED"));
    first.emitEvent("STEP_STARTED", makeEvent(25, "STEP_STARTED"));
    expect(latestSeq).toBe(25);
    expect(store.map((e) => e.seq)).toEqual([1, 25]);

    // Stream closes unexpectedly during a quiet planner window
    first.emitError(MockEventSource.CLOSED);
    expect(first.closed).toBe(true);
    await flushMicrotasks();
    expect(errors).toEqual([{ attempt: 1, afterSeq: 25, delayMs: 1000 }]);

    // Reconnects after 1s with after_seq=25
    vi.advanceTimersByTime(999);
    expect(MockEventSource.instances).toHaveLength(1);
    vi.advanceTimersByTime(1);
    expect(MockEventSource.instances).toHaveLength(2);

    const second = MockEventSource.instances[1];
    expect(queryParam(second.url, "after_seq")).toBe("25");

    // Simulate overlapping replay (seq 25) + new events (seq 26)
    second.emitOpen();
    second.emitEvent("STEP_STARTED", makeEvent(25, "STEP_STARTED"));
    second.emitEvent("STEP_FINISHED", makeEvent(26, "STEP_FINISHED"));
    expect(latestSeq).toBe(26);
    expect(store.map((e) => e.seq)).toEqual([1, 25, 26]);

    unsubscribe();
    expect(second.closed).toBe(true);
  });

  it("uses bounded exponential backoff (1s -> 2s -> 4s -> 8s -> 10s) and resets on heartbeat", async () => {
    const delays: number[] = [];
    let heartbeats = 0;

    const unsubscribe = subscribeProjectEvents("p_sse", 10, {
      onEvent: () => {},
      onHeartbeat: () => {
        heartbeats += 1;
      },
      onError: (info) => {
        delays.push(info.delayMs);
      },
    });

    // Consecutive failures without any message/heartbeat
    const expected = [1000, 2000, 4000, 8000, 10000, 10000];
    for (const delay of expected) {
      const es = MockEventSource.instances[MockEventSource.instances.length - 1];
      es.emitError(MockEventSource.CLOSED);
      await flushMicrotasks();
      vi.advanceTimersByTime(delay);
    }
    expect(delays).toEqual(expected);

    // Receiving a heartbeat resets backoff back to 1000ms
    const current = MockEventSource.instances[MockEventSource.instances.length - 1];
    current.emitOpen();
    current.emitEvent("heartbeat", "{}");
    expect(heartbeats).toBe(1);

    current.emitError(MockEventSource.CLOSED);
    await flushMicrotasks();
    expect(delays[delays.length - 1]).toBe(1000);

    // Unsubscribing while a reconnect timer is pending prevents any further connection
    const countBeforeDispose = MockEventSource.instances.length;
    unsubscribe();
    vi.advanceTimersByTime(30_000);
    expect(MockEventSource.instances).toHaveLength(countBeforeDispose);
  });

  it("caps consecutive reconnect attempts at maxAttempts and invokes onDisconnected without looping forever", async () => {
    const errors: EventStreamErrorInfo[] = [];
    const disconnected: EventStreamDisconnectedInfo[] = [];

    const unsubscribe = subscribeProjectEvents("p_cap", 5, {
      onEvent: () => {},
      onError: (info) => errors.push(info),
      onDisconnected: (info) => disconnected.push(info),
    });

    // Default cap is 8 consecutive reconnects
    const expectedDelays = [1000, 2000, 4000, 8000, 10000, 10000, 10000, 10000];
    expect(expectedDelays).toHaveLength(DEFAULT_SSE_MAX_RECONNECT_ATTEMPTS);

    for (const delay of expectedDelays) {
      const es = MockEventSource.instances[MockEventSource.instances.length - 1];
      es.emitError(MockEventSource.CLOSED);
      await flushMicrotasks();
      vi.advanceTimersByTime(delay);
    }

    // 1 initial + 8 reconnects = 9 EventSource instances
    expect(MockEventSource.instances).toHaveLength(DEFAULT_SSE_MAX_RECONNECT_ATTEMPTS + 1);
    expect(disconnected).toHaveLength(0);

    // Next error exceeds maxAttempts -> stops permanently
    const finalEs = MockEventSource.instances[MockEventSource.instances.length - 1];
    finalEs.emitError(MockEventSource.CLOSED);
    await flushMicrotasks();

    const lastError = errors[errors.length - 1];
    expect(lastError).toMatchObject({
      reconnecting: false,
      exhausted: true,
      attempt: DEFAULT_SSE_MAX_RECONNECT_ATTEMPTS,
      delayMs: 0,
    });
    expect(disconnected).toHaveLength(1);
    expect(disconnected[0]).toMatchObject({
      reason: "max_retries",
      attempt: DEFAULT_SSE_MAX_RECONNECT_ATTEMPTS,
      afterSeq: 5,
    });

    // Advancing timers well past backoff creates zero additional connections
    const totalBeforeWait = MockEventSource.instances.length;
    vi.advanceTimersByTime(120_000);
    expect(MockEventSource.instances).toHaveLength(totalBeforeWait);

    unsubscribe();
  });

  it("stops reconnecting immediately on terminal 404 or 403 probe responses", async () => {
    for (const status of [404, 403] as const) {
      MockEventSource.instances = [];
      globalThis.fetch = vi.fn().mockResolvedValue({
        ok: false,
        status,
        text: async () =>
          JSON.stringify({ error: status === 404 ? "项目不存在" : "无权访问该项目" }),
      }) as unknown as typeof fetch;

      const errors: EventStreamErrorInfo[] = [];
      const fatals: EventStreamDisconnectedInfo[] = [];
      const disconnected: EventStreamDisconnectedInfo[] = [];

      const unsubscribe = subscribeProjectEvents(`p_${status}`, 3, {
        onEvent: () => {},
        onError: (info) => errors.push(info),
        onFatalError: (info) => fatals.push(info),
        onDisconnected: (info) => disconnected.push(info),
      });

      expect(MockEventSource.instances).toHaveLength(1);
      MockEventSource.instances[0].emitError(MockEventSource.CLOSED);
      await flushMicrotasks();

      expect(errors).toHaveLength(1);
      expect(errors[0]).toMatchObject({
        reconnecting: false,
        status,
        delayMs: 0,
      });
      expect(fatals).toHaveLength(1);
      expect(fatals[0]).toMatchObject({
        reason: "fatal_http",
        status,
        afterSeq: 3,
      });
      expect(disconnected).toHaveLength(1);
      expect(disconnected[0].status).toBe(status);

      // No reconnect timer is ever scheduled
      vi.advanceTimersByTime(60_000);
      expect(MockEventSource.instances).toHaveLength(1);

      unsubscribe();
    }
  });

  it("checks terminal 401/403/404/410 status immediately without waiting for res.text() or res.json()", async () => {
    for (const status of [401, 403, 404, 410] as const) {
      MockEventSource.instances = [];
      const textSpy = vi.fn(() => new Promise<string>(() => {}));
      const jsonSpy = vi.fn(() => new Promise<unknown>(() => {}));
      globalThis.fetch = vi.fn().mockResolvedValue({
        ok: false,
        status,
        text: textSpy,
        json: jsonSpy,
      }) as unknown as typeof fetch;

      const fatals: EventStreamDisconnectedInfo[] = [];
      const disconnected: EventStreamDisconnectedInfo[] = [];

      const unsubscribe = subscribeProjectEvents(`p_fast_${status}`, 7, {
        onEvent: () => {},
        onFatalError: (info) => fatals.push(info),
        onDisconnected: (info) => disconnected.push(info),
      });

      MockEventSource.instances[0].emitError(MockEventSource.CLOSED);
      await flushMicrotasks();

      expect(textSpy).not.toHaveBeenCalled();
      expect(jsonSpy).not.toHaveBeenCalled();
      expect(fatals).toHaveLength(1);
      expect(fatals[0]).toMatchObject({ reason: "fatal_http", status, afterSeq: 7 });
      expect(disconnected).toHaveLength(1);
      expect(MockEventSource.instances).toHaveLength(1);

      unsubscribe();
    }
  });

  it("times out a hung/pending probe after 5s and still proceeds to reconnect and surface disconnect", async () => {
    const signals: AbortSignal[] = [];
    globalThis.fetch = vi.fn((_input: RequestInfo | URL, init?: RequestInit) => {
      if (init?.signal) {
        signals.push(init.signal);
      }
      // Simulate an unanswered/hung network probe that never resolves
      return new Promise<Response>(() => {});
    }) as unknown as typeof fetch;

    const errors: EventStreamErrorInfo[] = [];
    const disconnected: EventStreamDisconnectedInfo[] = [];

    const unsubscribe = subscribeProjectEvents("p_hung_probe", 12, {
      reconnect: { maxAttempts: 2, initialDelayMs: 1000, maxDelayMs: 2000 },
      onEvent: () => {},
      onError: (info) => errors.push(info),
      onDisconnected: (info) => disconnected.push(info),
    });

    expect(MockEventSource.instances).toHaveLength(1);
    MockEventSource.instances[0].emitError(MockEventSource.CLOSED);

    // Probe stays pending before the 5s timeout elapses
    vi.advanceTimersByTime(DEFAULT_SSE_PROBE_TIMEOUT_MS - 1);
    await flushMicrotasks();
    expect(signals).toHaveLength(1);
    expect(signals[0].aborted).toBe(false);
    expect(errors).toHaveLength(0);
    expect(MockEventSource.instances).toHaveLength(1);

    // At 5s, the probe times out, aborts its signal, and schedules reconnect attempt 1
    vi.advanceTimersByTime(1);
    await flushMicrotasks();
    expect(signals[0].aborted).toBe(true);
    expect(errors).toHaveLength(1);
    expect(errors[0]).toMatchObject({
      reconnecting: true,
      attempt: 1,
      afterSeq: 12,
      delayMs: 1000,
    });

    // After 1s backoff, reconnects cleanly
    vi.advanceTimersByTime(1000);
    expect(MockEventSource.instances).toHaveLength(2);
    expect(queryParam(MockEventSource.instances[1].url, "after_seq")).toBe("12");

    // Second error also hangs probe -> times out after 5s -> schedules attempt 2 (2s backoff)
    MockEventSource.instances[1].emitError(MockEventSource.CLOSED);
    vi.advanceTimersByTime(DEFAULT_SSE_PROBE_TIMEOUT_MS);
    await flushMicrotasks();
    expect(signals).toHaveLength(2);
    expect(signals[1].aborted).toBe(true);
    expect(errors[1]).toMatchObject({
      reconnecting: true,
      attempt: 2,
      delayMs: 2000,
    });

    vi.advanceTimersByTime(2000);
    expect(MockEventSource.instances).toHaveLength(3);

    // Third error reaches maxAttempts (2) -> surfaces disconnect without hanging
    MockEventSource.instances[2].emitError(MockEventSource.CLOSED);
    await flushMicrotasks();
    expect(disconnected).toHaveLength(1);
    expect(disconnected[0]).toMatchObject({
      reason: "max_retries",
      attempt: 2,
      afterSeq: 12,
    });

    unsubscribe();
  });
});

describe("api multi-file & engine compatibility", () => {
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

  it("parses optional files and compile_ms cleanly in api.getVersionCode and stays compatible with single-file responses", async () => {
    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: true,
      status: 200,
      text: async () =>
        JSON.stringify({
          code: "<!doctype html><div>bundled</div>",
          files: { "src/App.tsx": "export default () => <div />;" },
          compile_ms: { esbuild_ms: 95, tailwind_ms: 45 },
        }),
    }) as unknown as typeof fetch;

    const multi = await api.getVersionCode("p_1", 2);
    expect(multi).toEqual({
      code: "<!doctype html><div>bundled</div>",
      files: { "src/App.tsx": "export default () => <div />;" },
      compile_ms: { esbuild_ms: 95, tailwind_ms: 45 },
    });

    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: true,
      status: 200,
      text: async () => JSON.stringify({ code: "<!doctype html><p>vanilla</p>" }),
    }) as unknown as typeof fetch;

    const single = await api.getVersionCode("p_1", 1);
    expect(single).toEqual({ code: "<!doctype html><p>vanilla</p>" });
    expect(single.files).toBeUndefined();
  });

  it("forwards optional engine in api.createProject without breaking legacy calls", async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      text: async () => JSON.stringify({ project: { id: "p_new", name: "App", engine: "react" } }),
    });
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    await api.createProject("看板", "react");
    const [, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(JSON.parse(String(init.body))).toEqual({ name: "看板", engine: "react" });

    await api.createProject("旧版");
    const [, init2] = fetchMock.mock.calls[1] as [string, RequestInit];
    expect(JSON.parse(String(init2.body))).toEqual({ name: "旧版" });
  });

  it("sends PUT /api/db/:app/:coll/:rid in api.replaceDataRecord for full-record replacement", async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      text: async () =>
        JSON.stringify({
          item: { id: "rec_1", name: "美式咖啡", price: 22 },
        }),
    });
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    const res = await api.replaceDataRecord("dev_p1", "products", "rec_1", {
      name: "美式咖啡",
      price: 22,
    });
    expect(res.item).toEqual({ id: "rec_1", name: "美式咖啡", price: 22 });

    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe("/api/db/dev_p1/products/rec_1");
    expect(init.method).toBe("PUT");
    expect(JSON.parse(String(init.body))).toEqual({ name: "美式咖啡", price: 22 });
  });

  it("mints short-lived doc tickets via POST /doc-ticket with X-Owner and never embeds owner in preview doc URLs", async () => {
    const ownerId = "own_0123456789abcdef";
    localStorage.setItem("appkitchen_owner_id", ownerId);

    const fetchMock = vi.fn().mockResolvedValueOnce({
      ok: true,
      status: 200,
      text: async () =>
        JSON.stringify({
          ticket: "tkt_ephemeral_99",
          doc_url: "/api/projects/proj%2Fa%20b/versions/3/doc?target=preview&ticket=tkt_ephemeral_99",
          expires_in: 300,
        }),
    });
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    const controller = new AbortController();
    const res = await api.createVersionDocTicket("proj/a b", 3, { signal: controller.signal });
    expect(res).toEqual({
      ticket: "tkt_ephemeral_99",
      doc_url: "/api/projects/proj%2Fa%20b/versions/3/doc?target=preview&ticket=tkt_ephemeral_99",
      expires_in: 300,
    });

    const [reqUrl, reqInit] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(reqUrl).toBe("/api/projects/proj%2Fa%20b/versions/3/doc-ticket");
    expect(reqInit.method).toBe("POST");
    expect(reqInit.signal).toBe(controller.signal);
    expect(new Headers(reqInit.headers).get("X-Owner")).toBe(ownerId);

    const docUrl = api.getVersionDocUrl("proj/a b", 3, res.ticket);
    expect(docUrl).toBe(
      "/api/projects/proj%2Fa%20b/versions/3/doc?target=preview&ticket=tkt_ephemeral_99"
    );
    expect(docUrl).not.toContain("owner=");
    expect(docUrl).not.toContain(ownerId);

    const parsed = new URL(docUrl, "http://127.0.0.1");
    expect(parsed.pathname).toBe("/api/projects/proj%2Fa%20b/versions/3/doc");
    expect(Array.from(parsed.searchParams.keys())).toEqual(["target", "ticket"]);
    expect(parsed.searchParams.get("target")).toBe("preview");
    expect(parsed.searchParams.get("ticket")).toBe("tkt_ephemeral_99");
    expect(parsed.searchParams.get("owner")).toBeNull();
  });

  it("fetches compiled runnable HTML via api.getVersionDoc with X-Owner header, optional target=export, and parses 422/503 errors", async () => {
    localStorage.setItem("appkitchen_owner_id", "own_fedcba9876543210");
    const compiledHtml = "<!doctype html><html><body><div id=\"root\">compiled</div></body></html>";

    const fetchMock = vi.fn().mockResolvedValueOnce({
      ok: true,
      status: 200,
      text: async () => compiledHtml,
    });
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    const html = await api.getVersionDoc("proj react/1", 4);
    expect(html).toBe(compiledHtml);

    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe("/api/projects/proj%20react%2F1/versions/4/doc?target=preview");
    expect(init.method).toBe("GET");
    const headers = new Headers(init.headers);
    expect(headers.get("X-Owner")).toBe("own_fedcba9876543210");

    // Explicit target=export for standalone offline HTML
    const standaloneHtml = "<!doctype html><html><body>offline standalone</body></html>";
    const exportMock = vi.fn().mockResolvedValueOnce({
      ok: true,
      status: 200,
      text: async () => standaloneHtml,
    });
    globalThis.fetch = exportMock as unknown as typeof fetch;
    const exported = await api.getVersionDoc("proj react/1", 4, { target: "export" });
    expect(exported).toBe(standaloneHtml);
    const [exportUrl, exportInit] = exportMock.mock.calls[0] as [string, RequestInit];
    expect(exportUrl).toBe("/api/projects/proj%20react%2F1/versions/4/doc?target=export");
    expect(new Headers(exportInit.headers).get("X-Owner")).toBe("own_fedcba9876543210");

    // 422 HTML compile error page -> stripped readable ApiError
    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: false,
      status: 422,
      text: async () => "<pre>预览编译失败：Unexpected token</pre>",
    }) as unknown as typeof fetch;
    await expect(api.getVersionDoc("p_err", 2)).rejects.toMatchObject({
      name: "ApiError",
      status: 422,
      message: "预览编译失败：Unexpected token",
    } satisfies Partial<ApiError>);

    // 503 compiler_unavailable JSON
    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: false,
      status: 503,
      text: async () => JSON.stringify({ code: "compiler_unavailable" }),
    }) as unknown as typeof fetch;
    await expect(api.getVersionDoc("p_err", 2)).rejects.toMatchObject({
      name: "ApiError",
      status: 503,
    });
  });

  it("always resolves exportable HTML from /doc?target=export first (React & vanilla) with clean fallback to stored code", async () => {
    localStorage.setItem("appkitchen_owner_id", "own_1122334455667788");
    const standaloneHtml = "<!doctype html><html><body>Standalone Offline App</body></html>";

    // 1. React project -> fetches /doc?target=export directly
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      text: async () => standaloneHtml,
    });
    globalThis.fetch = fetchMock as unknown as typeof fetch;
    const fetchVersionCode = vi.fn().mockResolvedValue({
      code: "",
      files: { "src/App.tsx": "export default function App() { return null; }" },
    });

    const reactHtml = await resolveExportableHtml({
      projectId: "p_react",
      versionN: 3,
      engine: "react",
      cachedCode: "",
      fetchVersionCode,
    });
    expect(reactHtml).toBe(standaloneHtml);
    expect(fetchVersionCode).not.toHaveBeenCalled();
    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [reqUrl, reqInit] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(reqUrl).toBe("/api/projects/p_react/versions/3/doc?target=export");
    expect(new Headers(reqInit.headers).get("X-Owner")).toBe("own_1122334455667788");

    // 2. Vanilla project -> also calls /doc?target=export first so localStorage shim is embedded
    fetchMock.mockClear();
    const vanillaExported = await resolveExportableHtml({
      projectId: "p_vanilla",
      versionN: 1,
      engine: "vanilla",
      cachedCode: "<!doctype html><main>Vanilla Stored</main>",
    });
    expect(vanillaExported).toBe(standaloneHtml);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect((fetchMock.mock.calls[0] as [string])[0]).toBe(
      "/api/projects/p_vanilla/versions/1/doc?target=export"
    );

    // 3. Vanilla fallback when /doc?target=export fails -> falls back to stored source with mode="raw_source"
    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: false,
      status: 500,
      text: async () => JSON.stringify({ error: "export failed" }),
    }) as unknown as typeof fetch;
    const vanillaFallbackResult = await resolveExportableHtmlResult({
      projectId: "p_vanilla",
      versionN: 1,
      engine: "vanilla",
      cachedCode: "<!doctype html><main>Vanilla Fallback</main>",
    });
    expect(vanillaFallbackResult).toEqual({
      html: "<!doctype html><main>Vanilla Fallback</main>",
      mode: "raw_source",
      exportError: "export failed",
    });

    // 4. React project when /doc?target=export fails -> surfaces the export error
    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: false,
      status: 503,
      text: async () => JSON.stringify({ code: "compiler_unavailable" }),
    }) as unknown as typeof fetch;
    await expect(
      resolveExportableHtml({
        projectId: "p_react",
        versionN: 3,
        engine: "react",
        cachedCode: "",
      })
    ).rejects.toMatchObject({
      name: "ApiError",
      status: 503,
    });
  });

  it("clears seed data via DELETE /api/projects/:id/data/seed?env=... and returns deleted count", async () => {
    localStorage.setItem("appkitchen_owner_id", "own_aabbccddeeff0011");
    const fetchMock = vi.fn().mockResolvedValueOnce({
      ok: true,
      status: 200,
      text: async () => JSON.stringify({ deleted: 6 }),
    });
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    const res = await api.clearSeedData("proj/seed 1", "live");
    expect(res).toEqual({ deleted: 6 });

    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe("/api/projects/proj%2Fseed%201/data/seed?env=live");
    expect(init.method).toBe("DELETE");
    expect(new Headers(init.headers).get("X-Owner")).toBe("own_aabbccddeeff0011");
  });

  it("forwards optional include_seed in api.publish and api.publishProject", async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      text: async () =>
        JSON.stringify({
          publish_slug: "coffee-app",
          version_n: 2,
          url: "/app/coffee-app",
        }),
    });
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    await api.publishProject("p_pub", 2, true);
    const [url1, init1] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url1).toBe("/api/projects/p_pub/publish");
    expect(init1.method).toBe("POST");
    expect(JSON.parse(String(init1.body))).toEqual({ version_n: 2, include_seed: true });

    await api.publishProject("p_pub", 2, false);
    const [, init2] = fetchMock.mock.calls[1] as [string, RequestInit];
    expect(JSON.parse(String(init2.body))).toEqual({ version_n: 2, include_seed: false });

    await api.publish("p_pub", 3);
    const [, init3] = fetchMock.mock.calls[2] as [string, RequestInit];
    expect(JSON.parse(String(init3.body))).toEqual({ version_n: 3 });

    await api.publishProject("p_pub", 3, false, "coffee-pos");
    const [, init4] = fetchMock.mock.calls[3] as [string, RequestInit];
    expect(JSON.parse(String(init4.body))).toEqual({
      version_n: 3,
      include_seed: false,
      slug: "coffee-pos",
    });

    // 409 slug_taken preserves error code on ApiError
    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: false,
      status: 409,
      text: async () => JSON.stringify({ code: "slug_taken", error: "slug_taken" }),
    }) as unknown as typeof fetch;
    await expect(api.publishProject("p_pub", 3, false, "taken-slug")).rejects.toMatchObject({
      name: "ApiError",
      status: 409,
      code: "slug_taken",
    } satisfies Partial<ApiError>);
  });

  it("sends plan_gate, auto_plan, and plan_approve payloads (with theme tokens) via api.startRun cleanly", async () => {
    localStorage.setItem("appkitchen_owner_id", "own_1234567890abcdef");
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 202,
      text: async () => JSON.stringify({ run_id: "run_plan_1", status: "running" }),
    });
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    // 1. Auto-plan initial build (auto_plan: true)
    await api.startRun("p_plan", {
      message: "做一个读书笔记应用",
      source: "chat",
      auto_plan: true,
    });
    const [url1, init1] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url1).toBe("/api/projects/p_plan/runs");
    expect(init1.method).toBe("POST");
    expect(JSON.parse(String(init1.body))).toEqual({
      message: "做一个读书笔记应用",
      source: "chat",
      auto_plan: true,
    });

    // 2. Plan approval with plan_run_id, inline feature edits, theme tokens, and engineer note
    await api.startRun("p_plan", {
      source: "plan_approve",
      plan_run_id: "run_plan_1",
      edited_features: [{ id: "F1", title: "录入书籍", desc: "填写书名与作者" }],
      theme_preset: "grove",
      theme_radius: "lg",
      theme_font: "serif-display",
      theme_density: "cozy",
      message: "按钮用圆角",
    });
    const [url2, init2] = fetchMock.mock.calls[1] as [string, RequestInit];
    expect(url2).toBe("/api/projects/p_plan/runs");
    expect(init2.method).toBe("POST");
    expect(JSON.parse(String(init2.body))).toEqual({
      source: "plan_approve",
      plan_run_id: "run_plan_1",
      edited_features: [{ id: "F1", title: "录入书籍", desc: "填写书名与作者" }],
      theme_preset: "grove",
      theme_radius: "lg",
      theme_font: "serif-display",
      theme_density: "cozy",
      message: "按钮用圆角",
    });
  });

  it("builds viewport-aware screenshot URLs without leaking ?owner= query parameters", () => {
    const ownerId = "own_0011223344556677";
    localStorage.setItem("appkitchen_owner_id", ownerId);

    const bareUrl = api.screenshotUrl("proj/1", 2);
    expect(bareUrl).toBe("/api/projects/proj%2F1/versions/2/screenshot");
    expect(bareUrl).not.toContain("owner");
    expect(bareUrl).not.toContain(ownerId);

    const desktopUrl = api.screenshotUrl("proj/1", 2, { viewport: "d1280" });
    const parsedDesktop = new URL(desktopUrl, "http://127.0.0.1");
    expect(parsedDesktop.pathname).toBe("/api/projects/proj%2F1/versions/2/screenshot");
    expect(parsedDesktop.searchParams.get("viewport")).toBe("d1280");
    expect(parsedDesktop.searchParams.get("owner")).toBeNull();
    expect(desktopUrl).not.toContain(ownerId);

    const mobileUrl = api.screenshotUrl("proj/1", 2, { viewport: "m375", cacheBust: 99 });
    const parsedMobile = new URL(mobileUrl, "http://127.0.0.1");
    expect(parsedMobile.pathname).toBe("/api/projects/proj%2F1/versions/2/screenshot");
    expect(parsedMobile.searchParams.get("viewport")).toBe("m375");
    expect(parsedMobile.searchParams.get("owner")).toBeNull();
    expect(parsedMobile.searchParams.get("t")).toBe("99");

    // Legacy cacheBust-only overload still works cleanly without owner=
    const legacyUrl = api.screenshotUrl("proj/1", 2, 12345);
    const parsedLegacy = new URL(legacyUrl, "http://127.0.0.1");
    expect(parsedLegacy.searchParams.get("viewport")).toBeNull();
    expect(parsedLegacy.searchParams.get("owner")).toBeNull();
    expect(parsedLegacy.searchParams.get("t")).toBe("12345");
  });
});
