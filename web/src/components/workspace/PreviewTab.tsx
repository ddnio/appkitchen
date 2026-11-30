import { useCallback, useEffect, useRef, useState, type RefObject } from "react";
import {
  AlertTriangle,
  Loader2,
  RefreshCw,
  Sparkles,
  Wrench,
  X,
} from "lucide-react";
import { api, getOwnerId, isAbortError } from "../../api/client";
import type {
  AtomsDBRequestMessage,
  ProbeError,
  VersionDocTicketResponse,
} from "../../types";
import { useToast } from "../Toast";

export interface PreviewTargetToken {
  gen: number;
  projectId: string;
  versionN: number | null;
}

export type PreviewLoadOutcome = "loaded" | "revoked" | "ignored";

export interface PreviewBridgeDocResult {
  accepted: boolean;
  revoked: boolean;
  doc: string | null;
  docEpoch: number;
}

/**
 * Builds the React key for the preview <iframe>.
 * Changing projectId, versionN, or renderGen forces React to unmount the old <iframe>
 * (destroying its WindowProxy) and mount a brand-new element.
 */
export function buildPreviewFrameKey(
  projectId: string,
  versionN: number | null,
  gen: number
): string {
  return `${projectId}-${versionN ?? "none"}-${gen}`;
}

interface PreviewRuntimeErrorTarget {
  projectId: string;
  versionN: number | null;
  runId: string | null;
  refreshNonce: number;
  reloadNonce: number;
}

export function shouldClearPreviewRuntimeErrors(
  previous: PreviewRuntimeErrorTarget,
  next: PreviewRuntimeErrorTarget
): boolean {
  return (
    previous.projectId !== next.projectId ||
    previous.versionN !== next.versionN ||
    previous.refreshNonce !== next.refreshNonce ||
    previous.reloadNonce !== next.reloadNonce ||
    // The first run ID may arrive by replay after the current iframe has already reported an error.
    (previous.runId !== null && next.runId !== null && previous.runId !== next.runId)
  );
}

/**
 * Determine whether an atoms-probe runtime error should surface in the preview banner.
 * Suppresses non-fatal warnings while surfacing real runtime/rejection/console.error failures.
 */
export function shouldSurfacePreviewError(err: ProbeError): boolean {
  return Boolean(err && typeof err.kind === "string" && err.kind !== "warning");
}

/**
 * Pure generation & document-bound bridge capability guard for PreviewTab.
 * Ensures project switches, version switches, manual refreshes, mismatched iframe refs,
 * per-document `msg.doc` token rotations, and unexpected second `load` navigations
 * immediately revoke prior atoms-db bridge capabilities so cross-document DB bleed
 * is structurally eliminated.
 */
export class PreviewGenerationGuard {
  private gen = 0;
  private active: PreviewTargetToken = { gen: 0, projectId: "", versionN: null };
  private armedBridgeGen: number | null = null;
  private boundFrame: unknown | null = null;
  private loadCount = 0;
  private navigationRevoked = false;
  private activeDoc: string | null = null;
  private docEpoch = 0;
  private hasSeenUntagged = false;

  /** Start a new target generation and immediately revoke any prior iframe bridge capability. */
  begin(projectId: string, versionN: number | null): PreviewTargetToken {
    this.gen += 1;
    this.active = { gen: this.gen, projectId, versionN };
    this.armedBridgeGen = null;
    this.boundFrame = null;
    this.loadCount = 0;
    this.navigationRevoked = false;
    this.activeDoc = null;
    this.docEpoch = 0;
    this.hasSeenUntagged = false;
    return this.active;
  }

  /**
   * Arm the iframe bridge ONLY if the token is still the active generation & target
   * and has not been revoked by an unexpected navigation. Optionally binds strictly
   * to a specific mounted <iframe> element reference.
   */
  armBridge(token: PreviewTargetToken, frame?: unknown): boolean {
    if (this.navigationRevoked || !this.isCurrent(token)) return false;
    this.armedBridgeGen = token.gen;
    this.boundFrame = frame ?? null;
    return true;
  }

  /**
   * Record an iframe `load` event for the given token and element.
   * The first load completes initial document boot ("loaded"); any subsequent load
   * on the same generation indicates unexpected navigation and revokes the bridge ("revoked").
   */
  recordLoad(token: PreviewTargetToken, frame?: unknown): PreviewLoadOutcome {
    if (!this.isCurrent(token)) return "ignored";
    if (this.boundFrame !== null && frame !== undefined && frame !== this.boundFrame) {
      return "ignored";
    }
    if (this.loadCount > 0) {
      this.revokeBridge(true);
      return "revoked";
    }
    this.loadCount = 1;
    return "loaded";
  }

  /**
   * Observe an incoming `atoms-db` message's per-document `doc` token for the current generation.
   * Strictly locks to the first document observed for an iframe generation (matching `atoms-host.js`):
   * - First non-empty `doc` locks `activeDoc` for this generation.
   * - A mismatched `doc` token from a subsequent navigation does NOT silently rotate — it
   *   immediately revokes the bridge (`accepted: false, revoked: true`) so callers abort in-flight
   *   requests and require an explicit refresh (`renderGen++` / `begin(...)`) to re-arm.
   * - An untagged message after a tagged document was locked is rejected (`accepted: false`).
   */
  observeBridgeDoc(
    token: PreviewTargetToken,
    frame?: unknown,
    doc?: string
  ): PreviewBridgeDocResult {
    if (!this.canHandleBridge(token, frame)) {
      return {
        accepted: false,
        revoked: false,
        doc: this.activeDoc,
        docEpoch: this.docEpoch,
      };
    }

    const nextDoc = typeof doc === "string" && doc.length > 0 ? doc : null;
    if (nextDoc !== null) {
      if (this.activeDoc === null) {
        if (this.hasSeenUntagged) {
          this.revokeBridge(true);
          return {
            accepted: false,
            revoked: true,
            doc: null,
            docEpoch: this.docEpoch,
          };
        }
        this.activeDoc = nextDoc;
        return {
          accepted: true,
          revoked: false,
          doc: this.activeDoc,
          docEpoch: this.docEpoch,
        };
      }
      if (this.activeDoc !== nextDoc) {
        this.revokeBridge(true);
        return {
          accepted: false,
          revoked: true,
          doc: null,
          docEpoch: this.docEpoch,
        };
      }
      return {
        accepted: true,
        revoked: false,
        doc: this.activeDoc,
        docEpoch: this.docEpoch,
      };
    }

    // Untagged message after tagged ones cannot come from the active document.
    if (this.activeDoc !== null) {
      return {
        accepted: false,
        revoked: false,
        doc: this.activeDoc,
        docEpoch: this.docEpoch,
      };
    }

    this.hasSeenUntagged = true;
    return {
      accepted: true,
      revoked: false,
      doc: null,
      docEpoch: this.docEpoch,
    };
  }

  /** Revoke bridge capability immediately (on unexpected navigation, target switch, error, or unmount). */
  revokeBridge(markNavigationRevoked = false): void {
    this.armedBridgeGen = null;
    this.boundFrame = null;
    this.activeDoc = null;
    this.docEpoch = 0;
    this.hasSeenUntagged = false;
    if (markNavigationRevoked) {
      this.navigationRevoked = true;
    }
  }

  /** Invalidate all in-flight operations on unmount. */
  dispose(): void {
    this.gen += 1;
    this.armedBridgeGen = null;
    this.boundFrame = null;
    this.loadCount = 0;
    this.navigationRevoked = false;
    this.activeDoc = null;
    this.docEpoch = 0;
    this.hasSeenUntagged = false;
    this.active = { gen: this.gen, projectId: "", versionN: null };
  }

  current(): PreviewTargetToken {
    return this.active;
  }

  activeDocToken(): string | null {
    return this.activeDoc;
  }

  currentDocEpoch(): number {
    return this.docEpoch;
  }

  isCurrent(token: PreviewTargetToken): boolean {
    return (
      this.active.gen === token.gen &&
      this.active.projectId === token.projectId &&
      this.active.versionN === token.versionN
    );
  }

  canHandleBridge(
    token: PreviewTargetToken,
    frame?: unknown,
    doc?: string | null,
    docEpoch?: number
  ): boolean {
    if (
      this.navigationRevoked ||
      this.armedBridgeGen !== token.gen ||
      !this.isCurrent(token)
    ) {
      return false;
    }
    if (this.boundFrame !== null && frame !== this.boundFrame) {
      return false;
    }
    if (doc !== undefined && doc !== this.activeDoc) {
      return false;
    }
    if (docEpoch !== undefined && docEpoch !== this.docEpoch) {
      return false;
    }
    return true;
  }
}

export interface ActiveFrameState {
  gen: number;
  projectId: string;
  versionN: number;
  docUrl: string;
}

/**
 * Normalize a minted doc-ticket response into a safe iframe `src` containing ONLY
 * `?target=preview&ticket=...` — never `owner=` or Studio credentials.
 */
export function resolvePreviewDocSrc(
  res: VersionDocTicketResponse,
  projectId: string,
  versionN: number
): string {
  const raw =
    typeof res.doc_url === "string" && res.doc_url.trim()
      ? res.doc_url.trim()
      : api.getVersionDocUrl(projectId, versionN, res.ticket);
  const parsed = new URL(raw, "http://127.0.0.1");
  const ticket = parsed.searchParams.get("ticket") || res.ticket;
  if (!ticket) {
    throw new Error("预览凭证无效，请重试");
  }
  const safeParams = new URLSearchParams({
    target: "preview",
    ticket,
  });
  return `${parsed.pathname}?${safeParams.toString()}`;
}

export async function loadPreviewDocFrame(options: {
  guard: PreviewGenerationGuard;
  token: PreviewTargetToken;
  signal: AbortSignal;
  createTicket?: (
    projectId: string,
    versionN: number,
    init?: { signal?: AbortSignal }
  ) => Promise<VersionDocTicketResponse>;
}): Promise<ActiveFrameState | null> {
  const {
    guard,
    token,
    signal,
    createTicket = (id, n, init) => api.createVersionDocTicket(id, n, init),
  } = options;
  if (!token.projectId || !token.versionN || token.versionN < 1) {
    return null;
  }
  const ticketRes = await createTicket(token.projectId, token.versionN, { signal });
  if (signal.aborted || !guard.isCurrent(token)) {
    return null;
  }
  const docUrl = resolvePreviewDocSrc(ticketRes, token.projectId, token.versionN);
  return {
    gen: token.gen,
    projectId: token.projectId,
    versionN: token.versionN,
    docUrl,
  };
}

export interface PreviewIframeProps {
  frame: ActiveFrameState;
  token: PreviewTargetToken;
  iframeRef?: RefObject<HTMLIFrameElement | null>;
  onLoad: (token: PreviewTargetToken, frameEl: HTMLIFrameElement) => void;
  onError: (token: PreviewTargetToken, frameEl: HTMLIFrameElement) => void;
}

export function PreviewIframe({
  frame,
  token,
  iframeRef,
  onLoad,
  onError,
}: PreviewIframeProps) {
  return (
    <iframe
      ref={iframeRef}
      onLoad={(e) => onLoad(token, e.currentTarget)}
      onError={(e) => onError(token, e.currentTarget)}
      title={`AppKitchen 预览 v${frame.versionN}`}
      sandbox="allow-scripts allow-forms allow-popups allow-popups-to-escape-sandbox allow-pointer-lock allow-downloads allow-modals"
      allow="fullscreen; gamepad; autoplay; clipboard-write"
      src={frame.docUrl}
      className="h-full w-full border-0 bg-white"
    />
  );
}

export function buildPreviewLoadFixError(loadError: string): ProbeError {
  return {
    kind: "compile",
    msg: loadError,
    line: 0,
    col: 0,
  };
}

export function canOfferPreviewLoadFix(options: {
  loadError: string | null;
  isRunning: boolean;
  isHistorical?: boolean;
}): boolean {
  return Boolean(options.loadError && !options.isRunning && !options.isHistorical);
}

export function previewEmptyTitle(isRunning: boolean, stopped = false): string {
  if (isRunning) return "正在构建应用预览…";
  return stopped ? "本轮构建已停止" : "等待构建应用";
}

export function previewEmptyHint(isRunning: boolean, stopped = false): string {
  if (isRunning) return "完成后将自动呈现可交互页面";
  return stopped ? "可在左侧补充想法后继续生成" : "在左侧输入想法即可开始";
}

interface PreviewTabProps {
  projectId: string;
  versionN: number | null;
  /** True when viewing a non-latest historical version; hides fix trigger so repairs only target latest. */
  isHistorical?: boolean;
  viewport: "desktop" | "mobile";
  refreshNonce: number;
  isRunning: boolean;
  /** Active run ID, or the latest run ID once it has ended. */
  runId: string | null;
  /** Latest run was stopped by the user before producing a version. */
  stopped?: boolean;
  followActive?: boolean;
  onFixError: (err: ProbeError) => void;
  onDbMutated: () => void;
}

const COLLECTION_RE = /^[a-z][a-z0-9_]{0,31}$/;
const DB_METHODS: Record<AtomsDBRequestMessage["op"], string> = {
  list: "GET",
  get: "GET",
  query: "POST",
  count: "POST",
  add: "POST",
  update: "PATCH",
  remove: "DELETE",
  batch: "POST",
};
const MUTATING_DB_OPS = new Set<AtomsDBRequestMessage["op"]>([
  "add",
  "update",
  "remove",
  "batch",
]);

export interface PreviewBridgeWindowLike {
  postMessage: (message: unknown, targetOrigin: string) => void;
}

export interface PreviewBridgeFrameLike {
  contentWindow: PreviewBridgeWindowLike | null;
}

export interface PreviewBridgeSessionOptions {
  guard: PreviewGenerationGuard;
  token: PreviewTargetToken;
  frame: PreviewBridgeFrameLike;
  isFrameMounted: () => boolean;
  getOwner: () => string;
  onDbMutated: () => void;
  onRuntimeError?: (err: ProbeError) => void;
  onCompileError?: (message: string) => void;
  onBridgeRevoked?: () => void;
  fetchFn?: typeof fetch;
}

export interface PreviewBridgeSession {
  handleMessage: (event: { source: unknown; data: unknown }) => Promise<void> | undefined;
  abort: () => void;
}

/**
 * Document-bound bridge session for a single PreviewTab iframe generation.
 * Enforces strict first-document `msg.doc` token locking on `atoms-db` requests:
 * if a mismatched `msg.doc` token arrives from a navigated successor document, the
 * bridge is immediately revoked, all in-flight fetches from the prior document are
 * aborted via AbortController, and any late replies are dropped — requiring an explicit
 * refresh (`renderGen++`) to re-arm.
 */
export function createPreviewBridgeSession({
  guard,
  token,
  frame,
  isFrameMounted,
  getOwner,
  onDbMutated,
  onRuntimeError,
  onCompileError,
  onBridgeRevoked,
  fetchFn = fetch,
}: PreviewBridgeSessionOptions): PreviewBridgeSession {
  const controller = new AbortController();

  async function handleDBRequest(
    msg: AtomsDBRequestMessage,
    targetWindow: PreviewBridgeWindowLike,
    reqDoc: string | null,
    reqDocEpoch: number,
    reqController: AbortController
  ) {
    if (
      reqController.signal.aborted ||
      !guard.canHandleBridge(token, frame, reqDoc, reqDocEpoch)
    ) {
      return;
    }

    const reply: {
      ch: "atoms-db";
      id: number;
      ok?: boolean;
      data?: unknown;
      error?: string;
      code?: string;
      op_index?: number;
    } = { ch: "atoms-db", id: msg.id };

    try {
      const appId = `dev_${token.projectId}`;
      const reqHeaders: Record<string, string> = {
        "X-Owner": getOwner(),
      };

      const method = Object.prototype.hasOwnProperty.call(DB_METHODS, msg.op)
        ? DB_METHODS[msg.op]
        : undefined;
      const isBatch = msg.op === "batch";
      const isQuery = msg.op === "query" || msg.op === "count";
      const usesID = msg.op === "get" || msg.op === "update" || msg.op === "remove";
      const validColl = typeof msg.coll === "string" && COLLECTION_RE.test(msg.coll);
      const validRid =
        !usesID ||
        (typeof msg.rid === "string" &&
          msg.rid.length > 0 &&
          !/^(?:\.|\.\.)$|[\/\\]/.test(msg.rid));

      if (!method || (isBatch ? !Array.isArray(msg.ops) : !validColl) || !validRid) {
        throw new Error("db: 请求参数不合法");
      }

      let url = `/api/db/${encodeURIComponent(appId)}/${
        isBatch ? "_batch" : encodeURIComponent(msg.coll!)
      }`;
      if (usesID && msg.rid) {
        url += `/${encodeURIComponent(msg.rid)}`;
      }
      if (isQuery) {
        url += "/_query";
      }

      const options: RequestInit = {
        method,
        headers: reqHeaders,
        signal: reqController.signal,
      };

      if (method === "POST" || method === "PATCH") {
        reqHeaders["Content-Type"] = "application/json";
        if (isBatch) {
          options.body = JSON.stringify({ ops: msg.ops });
        } else if (msg.op === "query") {
          const queryPayload: Record<string, unknown> =
            msg.options && typeof msg.options === "object" ? { ...msg.options } : {};
          if (msg.where !== undefined && queryPayload.where === undefined) {
            queryPayload.where = msg.where;
          }
          if (msg.sort !== undefined && queryPayload.sort === undefined) {
            queryPayload.sort = msg.sort;
          }
          if (msg.limit !== undefined && queryPayload.limit === undefined) {
            queryPayload.limit = msg.limit;
          }
          options.body = JSON.stringify(queryPayload);
        } else if (msg.op === "count") {
          const countWhere =
            msg.options &&
            typeof msg.options === "object" &&
            msg.options.where !== undefined
              ? msg.options.where
              : msg.where;
          options.body = JSON.stringify({
            ...(countWhere !== undefined ? { where: countWhere } : {}),
            limit: 0,
          });
        } else {
          options.body = JSON.stringify(msg.data ?? {});
        }
      }

      const response = await fetchFn(url, options);
      if (
        reqController.signal.aborted ||
        !guard.canHandleBridge(token, frame, reqDoc, reqDocEpoch)
      ) {
        return;
      }
      const body = (await response.json().catch(() => ({}))) as {
        items?: unknown;
        item?: unknown;
        total?: unknown;
        results?: unknown;
        error?: string;
        code?: unknown;
        op_index?: unknown;
      };
      if (
        reqController.signal.aborted ||
        !guard.canHandleBridge(token, frame, reqDoc, reqDocEpoch)
      ) {
        return;
      }

      if (msg.op === "get" && response.status === 404) {
        reply.ok = true;
        reply.data = null;
      } else if (!response.ok) {
        reply.ok = false;
        reply.error = body?.error || `db: HTTP ${response.status}`;
        if (typeof body?.code === "string") {
          reply.code = body.code;
        }
        if (typeof body?.op_index === "number" && Number.isInteger(body.op_index)) {
          reply.op_index = body.op_index;
        }
      } else {
        reply.ok = true;
        switch (msg.op) {
          case "batch":
            reply.data = body.results ?? [];
            break;
          case "list":
          case "query":
            reply.data = body.items ?? [];
            break;
          case "count":
            reply.data = body.total ?? 0;
            break;
          case "get":
            reply.data = body.item ?? body;
            break;
          case "remove":
            reply.data = true;
            break;
          default:
            reply.data = body.item;
        }
        if (
          MUTATING_DB_OPS.has(msg.op) &&
          !reqController.signal.aborted &&
          guard.canHandleBridge(token, frame, reqDoc, reqDocEpoch)
        ) {
          onDbMutated();
        }
      }
    } catch (err) {
      if (
        reqController.signal.aborted ||
        isAbortError(err) ||
        !guard.canHandleBridge(token, frame, reqDoc, reqDocEpoch)
      ) {
        return;
      }
      reply.ok = false;
      reply.error = err instanceof Error ? err.message : "数据库请求失败";
    }

    if (
      !reqController.signal.aborted &&
      guard.canHandleBridge(token, frame, reqDoc, reqDocEpoch) &&
      isFrameMounted() &&
      frame.contentWindow &&
      targetWindow === frame.contentWindow
    ) {
      frame.contentWindow.postMessage(reply, "*");
    }
  }

  return {
    handleMessage(event) {
      if (!isFrameMounted()) {
        return;
      }
      const win = frame.contentWindow;
      if (!win || event.source !== win || !event.data || typeof event.data !== "object") {
        return;
      }
      if (!guard.canHandleBridge(token, frame)) {
        return;
      }
      const data = event.data as Record<string, unknown>;

      if (data.ch === "atoms-db" && typeof data.id === "number" && typeof data.op === "string") {
        const msgDoc = typeof data.doc === "string" ? data.doc : undefined;
        const docState = guard.observeBridgeDoc(token, frame, msgDoc);
        if (!docState.accepted) {
          if (docState.revoked) {
            controller.abort();
            onBridgeRevoked?.();
          }
          return;
        }
        return handleDBRequest(
          data as unknown as AtomsDBRequestMessage,
          win,
          docState.doc,
          docState.docEpoch,
          controller
        );
      }

      if (
        data.ch === "atoms-probe" &&
        data.t === "compile_error" &&
        typeof data.msg === "string" &&
        data.msg.trim().length > 0
      ) {
        onCompileError?.(data.msg.trim());
        return;
      }

      if (
        data.ch === "atoms-probe" &&
        data.t === "error" &&
        data.e &&
        typeof data.e === "object"
      ) {
        const err = data.e as ProbeError;
        if (shouldSurfacePreviewError(err)) {
          onRuntimeError?.(err);
        }
      }
    },

    abort() {
      controller.abort();
    },
  };
}

export function PreviewTab({
  projectId,
  versionN,
  isHistorical = false,
  viewport,
  refreshNonce,
  isRunning,
  runId,
  stopped = false,
  followActive = false,
  onFixError,
  onDbMutated,
}: PreviewTabProps) {
  const { notify } = useToast();
  const [activeFrame, setActiveFrame] = useState<ActiveFrameState | null>(null);
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [reloadNonce, setReloadNonce] = useState(0);
  const [runtimeErrors, setRuntimeErrors] = useState<ProbeError[]>([]);
  const [bridgeRevoked, setBridgeRevoked] = useState(false);

  const errorTarget = { projectId, versionN, runId, refreshNonce, reloadNonce };
  const [previousErrorTarget, setPreviousErrorTarget] = useState(errorTarget);
  const clearErrors = shouldClearPreviewRuntimeErrors(previousErrorTarget, errorTarget);
  if (clearErrors || (runId !== null && runId !== previousErrorTarget.runId)) {
    // Clear before rendering so an old message cannot be repaired against the new target.
    const previousRunId = projectId === previousErrorTarget.projectId ? previousErrorTarget.runId : null;
    setPreviousErrorTarget({ ...errorTarget, runId: runId ?? previousRunId });
    if (clearErrors) setRuntimeErrors([]);
  }

  const iframeRef = useRef<HTMLIFrameElement | null>(null);
  const dbAbortRef = useRef<(() => void) | null>(null);
  const guardRef = useRef<PreviewGenerationGuard>(new PreviewGenerationGuard());
  const onDbMutatedRef = useRef(onDbMutated);

  useEffect(() => {
    onDbMutatedRef.current = onDbMutated;
  }, [onDbMutated]);

  const currentFrame =
    activeFrame &&
    activeFrame.projectId === projectId &&
    activeFrame.versionN === versionN
      ? activeFrame
      : null;

  const triggerReload = useCallback(() => {
    setReloadNonce((n) => n + 1);
  }, []);

  // Begin a brand-new iframe generation on project switch, version switch, or manual refresh.
  // Mint a short-lived doc ticket (guarded by AbortController + PreviewGenerationGuard)
  // before mounting the <iframe> so the iframe URL NEVER carries `?owner=`.
  useEffect(() => {
    dbAbortRef.current?.();
    dbAbortRef.current = null;

    const token = guardRef.current.begin(projectId, versionN);
    setBridgeRevoked(false);
    setLoadError(null);
    setActiveFrame(null);

    if (!versionN || versionN < 1 || !projectId) {
      setLoading(false);
      return;
    }

    const controller = new AbortController();
    setLoading(true);

    void loadPreviewDocFrame({
      guard: guardRef.current,
      token,
      signal: controller.signal,
    })
      .then((frame) => {
        if (!frame || controller.signal.aborted || !guardRef.current.isCurrent(token)) {
          return;
        }
        setActiveFrame(frame);
      })
      .catch((err) => {
        if (
          controller.signal.aborted ||
          isAbortError(err) ||
          !guardRef.current.isCurrent(token)
        ) {
          return;
        }
        setLoading(false);
        setLoadError(
          err instanceof Error && err.message
            ? err.message
            : "获取预览凭证失败，请确认版本已生成后重试"
        );
      });

    return () => {
      controller.abort();
      dbAbortRef.current?.();
      dbAbortRef.current = null;
      guardRef.current.revokeBridge(false);
    };
  }, [projectId, versionN, refreshNonce, reloadNonce]);

  useEffect(() => {
    const guard = guardRef.current;
    return () => {
      dbAbortRef.current?.();
      guard.dispose();
    };
  }, []);

  const handleIframeLoad = useCallback(
    (token: PreviewTargetToken, frameEl: HTMLIFrameElement) => {
      const outcome = guardRef.current.recordLoad(token, frameEl);
      if (outcome === "ignored") return;
      setLoading(false);
      if (outcome === "revoked") {
        setBridgeRevoked(true);
        dbAbortRef.current?.();
        dbAbortRef.current = null;
      }
    },
    []
  );

  const handleIframeError = useCallback(
    (token: PreviewTargetToken, frameEl: HTMLIFrameElement) => {
      if (!guardRef.current.isCurrent(token)) return;
      if (iframeRef.current && iframeRef.current !== frameEl) return;
      guardRef.current.revokeBridge(false);
      dbAbortRef.current?.();
      dbAbortRef.current = null;
      setLoading(false);
      setLoadError("预览页面加载失败，请确认版本已生成后重试");
    },
    []
  );

  const frameGen = currentFrame?.gen ?? 0;
  const frameProjectId = currentFrame?.projectId ?? "";
  const frameVersionN = currentFrame?.versionN ?? null;

  // Arm document-bound atoms-db & atoms-probe bridge strictly for the mounted iframe + generation token.
  useEffect(() => {
    dbAbortRef.current?.();
    if (!frameGen || !frameProjectId || !frameVersionN || loadError) {
      dbAbortRef.current = null;
      return;
    }

    const mountedFrame = iframeRef.current;
    if (!mountedFrame) {
      dbAbortRef.current = null;
      return;
    }
    const boundFrame: HTMLIFrameElement = mountedFrame;

    const boundToken: PreviewTargetToken = {
      gen: frameGen,
      projectId: frameProjectId,
      versionN: frameVersionN,
    };
    if (!guardRef.current.armBridge(boundToken, boundFrame)) {
      dbAbortRef.current = null;
      return;
    }

    const session = createPreviewBridgeSession({
      guard: guardRef.current,
      token: boundToken,
      frame: boundFrame,
      isFrameMounted: () => iframeRef.current === boundFrame,
      getOwner: getOwnerId,
      onDbMutated: () => onDbMutatedRef.current(),
      onBridgeRevoked: () => {
        setBridgeRevoked(true);
        if (dbAbortRef.current === abortSession) {
          dbAbortRef.current = null;
        }
      },
      onCompileError: (msg) => {
        setLoading(false);
        setLoadError(`预览编译失败：${msg}`);
      },
      onRuntimeError: (err) => {
        setRuntimeErrors((prev) => {
          const exists = prev.some(
            (item) =>
              item.kind === err.kind &&
              item.msg === err.msg &&
              item.line === err.line &&
              item.col === err.col
          );
          if (exists) return prev;
          return [...prev.slice(-9), err];
        });
      },
    });
    const abortSession = () => session.abort();
    dbAbortRef.current = abortSession;

    function onMessage(event: MessageEvent) {
      void session.handleMessage(event);
    }

    window.addEventListener("message", onMessage);
    return () => {
      window.removeEventListener("message", onMessage);
      session.abort();
      if (dbAbortRef.current === abortSession) {
        dbAbortRef.current = null;
      }
    };
  }, [frameGen, frameProjectId, frameVersionN, loadError]);

  const latestError = runtimeErrors.length > 0 ? runtimeErrors[runtimeErrors.length - 1] : null;

  async function copyRuntimeError(message: string) {
    try {
      await navigator.clipboard.writeText(message);
      notify("报错已复制", "success");
    } catch {
      notify("复制失败，可选中文本手动复制", "error");
    }
  }

  const activeToken: PreviewTargetToken | null = currentFrame
    ? {
        gen: currentFrame.gen,
        projectId: currentFrame.projectId,
        versionN: currentFrame.versionN,
      }
    : null;

  return (
    <div
      data-follow={followActive ? "preview" : undefined}
      className="relative flex h-full flex-col bg-[var(--color-surface-0)] p-2.5"
    >
      {/* Main Framed Canvas */}
      <div className="relative flex min-h-0 flex-1 items-center justify-center overflow-hidden">
        {!versionN ? (
          <div className="flex h-full w-full flex-col items-center justify-center rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] px-6 text-center shadow-2xl">
            <div className="flex h-11 w-11 items-center justify-center rounded-2xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] text-[var(--color-accent-text)]">
              {isRunning ? (
                <Loader2 className="h-5 w-5 animate-spin" aria-hidden="true" />
              ) : (
                <Sparkles className="h-5 w-5" aria-hidden="true" />
              )}
            </div>
            <h3 className="mt-4 text-sm font-medium text-[var(--color-text-primary)]">
              {previewEmptyTitle(isRunning, stopped)}
            </h3>
            <p className="mt-1.5 max-w-xs text-xs leading-relaxed text-[var(--color-text-muted)]">
              {previewEmptyHint(isRunning, stopped)}
            </p>
          </div>
        ) : loadError ? (
          <div className="flex h-full w-full flex-col items-center justify-center rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] px-6 text-center shadow-2xl">
            <AlertTriangle className="h-7 w-7 text-rose-400" aria-hidden="true" />
            <p className="mt-3 text-sm font-medium text-[var(--color-text-primary)]">无法加载预览</p>
            <p className="mt-1 max-w-md break-words text-xs text-rose-300">{loadError}</p>
            <div className="mt-4 flex flex-wrap items-center justify-center gap-2">
              {canOfferPreviewLoadFix({ loadError, isRunning, isHistorical }) && (
                <button
                  type="button"
                  onClick={() => onFixError(buildPreviewLoadFixError(loadError))}
                  className="inline-flex items-center gap-1.5 rounded-lg bg-rose-600 px-3.5 py-1.5 text-xs font-medium text-white transition-colors hover:bg-rose-500 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-rose-300"
                >
                  <Wrench className="h-3.5 w-3.5" aria-hidden="true" />
                  交给 Alex 继续补全
                </button>
              )}
              <button
                type="button"
                onClick={triggerReload}
                className="inline-flex items-center gap-1.5 rounded-lg bg-[var(--color-accent-soft)] px-3 py-1.5 text-xs font-medium text-[var(--color-accent-text)] transition-colors hover:bg-[var(--color-accent)]/30 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
              >
                <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
                重试
              </button>
            </div>
          </div>
        ) : (
          <div
            className={`animate-preview-fade-in relative flex flex-col overflow-hidden bg-white shadow-2xl transition-[width,height,border-radius] duration-200 ${
              viewport === "mobile"
                ? "h-[740px] max-h-full w-[390px] max-w-full rounded-[28px] border-[6px] border-[var(--color-surface-3)] ring-1 ring-white/10"
                : "h-full w-full rounded-xl border border-[var(--color-border-subtle)]"
            }`}
          >
            {loading && (
              <div
                role="status"
                aria-label="正在加载应用预览"
                className="absolute inset-0 z-10 flex flex-col justify-between bg-[var(--color-surface-1)]/95 p-5 backdrop-blur-[2px]"
              >
                <div className="space-y-3">
                  <div className="flex items-center justify-between">
                    <div className="h-5 w-36 animate-pulse rounded-md bg-[var(--color-surface-2)]" />
                    <div className="flex items-center gap-2">
                      <div className="h-5 w-14 animate-pulse rounded-md bg-[var(--color-surface-2)]" />
                      <div className="h-5 w-14 animate-pulse rounded-md bg-[var(--color-surface-2)]" />
                    </div>
                  </div>
                  <div className="h-24 w-full animate-pulse rounded-xl bg-[var(--color-surface-2)]/75" />
                  <div className="grid grid-cols-3 gap-3">
                    <div className="h-20 animate-pulse rounded-xl bg-[var(--color-surface-2)]/65" />
                    <div className="h-20 animate-pulse rounded-xl bg-[var(--color-surface-2)]/65" />
                    <div className="h-20 animate-pulse rounded-xl bg-[var(--color-surface-2)]/65" />
                  </div>
                </div>
                <div className="flex items-center justify-center pb-4">
                  <div className="flex items-center gap-2 rounded-full border border-[var(--color-border-strong)] bg-[var(--color-surface-2)] px-3.5 py-1.5 text-xs font-medium text-[var(--color-text-primary)] shadow-xl">
                    <Loader2 className="h-3.5 w-3.5 animate-spin text-[var(--color-accent-text)]" aria-hidden="true" />
                    正在加载预览…
                  </div>
                </div>
              </div>
            )}

            {bridgeRevoked && (
              <div className="flex shrink-0 items-center justify-between gap-2 border-b border-amber-500/30 bg-amber-950/90 px-3 py-1.5 text-xs text-amber-200">
                <span className="truncate">
                  检测到页面意外跳转，已安全断开数据桥接，请刷新预览恢复。
                </span>
                <button
                  type="button"
                  onClick={triggerReload}
                  className="inline-flex shrink-0 items-center gap-1 rounded-md bg-amber-500/20 px-2 py-0.5 text-[11px] font-medium text-amber-200 transition-colors hover:bg-amber-500/30 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-400"
                >
                  <RefreshCw className="h-3 w-3" aria-hidden="true" />
                  刷新
                </button>
              </div>
            )}

            {currentFrame && activeToken && (
              <PreviewIframe
                key={buildPreviewFrameKey(
                  currentFrame.projectId,
                  currentFrame.versionN,
                  currentFrame.gen
                )}
                frame={currentFrame}
                token={activeToken}
                iframeRef={iframeRef}
                onLoad={handleIframeLoad}
                onError={handleIframeError}
              />
            )}
          </div>
        )}
      </div>

      {/* Runtime Error Bar */}
      {latestError && (
        <div
          className="mt-2 shrink-0 rounded-xl border border-rose-500/30 bg-rose-950/70 px-3.5 py-2.5 shadow-xl"
        >
          <div className="flex flex-wrap items-center justify-between gap-2.5">
            <div className="flex min-w-0 flex-1 items-start gap-2">
              <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-rose-400" aria-hidden="true" />
              <div role="alert" className="min-w-0 flex-1">
                <div className="flex items-center gap-1.5 text-xs font-medium text-rose-200">
                  <span>运行时报错</span>
                  {runtimeErrors.length > 1 && (
                    <span className="rounded-full bg-rose-500/20 px-1.5 py-0.2 text-[10px] tabular-nums text-rose-300">
                      {runtimeErrors.length} 条
                    </span>
                  )}
                  {latestError.line > 0 && (
                    <code className="rounded bg-rose-500/15 px-1 py-0.5 font-mono text-[10px] tabular-nums text-rose-300">
                      L{latestError.line}:{latestError.col}
                    </code>
                  )}
                </div>
                <p className="mt-0.5 truncate font-mono text-xs text-rose-300/90">
                  {latestError.msg}
                </p>
              </div>
            </div>

            <div className="flex shrink-0 items-center gap-1.5">
              {!isHistorical && (
                <div className="flex flex-col items-end gap-0.5">
                  <button
                    type="button"
                    disabled={isRunning}
                    aria-describedby={isRunning ? "preview-fix-hint" : undefined}
                    onClick={() => onFixError(latestError)}
                    className="inline-flex items-center gap-1.5 rounded-lg bg-rose-600 px-3 py-1.5 text-xs font-medium text-white transition-colors hover:bg-rose-500 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-rose-300 disabled:cursor-not-allowed disabled:opacity-45"
                  >
                    <Wrench className="h-3.5 w-3.5" aria-hidden="true" />
                    交给 Alex 修复
                  </button>
                  {isRunning && (
                    <p id="preview-fix-hint" className="text-[11px] text-rose-300/90">
                      构建完成后可修复
                    </p>
                  )}
                </div>
              )}
              <button
                type="button"
                onClick={() => setRuntimeErrors([])}
                className="rounded-lg p-1.5 text-rose-300/70 transition-colors hover:bg-white/10 hover:text-rose-200 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-rose-300"
                title="关闭报错条"
                aria-label="关闭报错条"
              >
                <X className="h-3.5 w-3.5" aria-hidden="true" />
              </button>
            </div>
          </div>
          <details className="group mt-1.5 text-xs text-rose-200">
            <summary className="w-fit cursor-pointer rounded-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-rose-300">
              <span className="group-open:hidden">查看报错全文</span>
              <span className="hidden group-open:inline">收起报错全文</span>
            </summary>
            <pre
              tabIndex={0}
              aria-label="报错全文"
              className="mt-1.5 max-h-[20vh] select-text overflow-auto rounded-md bg-black/25 p-2 font-mono whitespace-pre-wrap [overflow-wrap:anywhere] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-rose-300"
            >
              {latestError.msg}
            </pre>
            <button
              type="button"
              onClick={() => void copyRuntimeError(latestError.msg)}
              className="mt-1 rounded-md px-2 py-1 text-rose-200 hover:bg-white/10 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-rose-300"
            >
              复制报错
            </button>
          </details>
        </div>
      )}
    </div>
  );
}
