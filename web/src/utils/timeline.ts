import type {
  ActiveRunInfo,
  CollectionSpec,
  CompileMsInfo,
  EngineEvent,
  Feature,
  LoadReport,
  PendingPlan,
  PlanSwatch,
  Question,
  Report,
  RouteDecision,
  Spec,
  StaticIssue,
  Suggestion,
  ThemeSpec,
} from "../types";

export type StageKey = "routing" | "planning" | "coding" | "verify" | "summary";

export interface StageState {
  key: StageKey;
  label: string;
  status: "pending" | "running" | "done" | "error" | "skipped";
  ms: number;
  attempts: number;
  detail?: string;
  startedAt?: string;
}

export interface ToolCallItem {
  id: string;
  tool: string;
  file?: string;
  /** Full accumulated TOOL_CALL_ARGS stream content (untruncated for Follow Code view) */
  argsPreview: string;
  argsLength: number;
  startedAt?: string;
  lastChunkAt?: string;
  ended: boolean;
  ok?: boolean;
  result?: Record<string, unknown>;
  /** True when this failed 0-line / open tool call was superseded by an automatic retry */
  superseded?: boolean;
}

export interface AgentNote {
  type: "info" | "warn" | "error";
  title: string;
  body?: string;
  willRetry?: boolean;
  kind?: "compile_fix";
  round?: number;
}

export interface AgentActivityBlock {
  kind: "agent";
  id: string;
  agent: string;
  model: string;
  promptVersion?: string;
  status: "running" | "done" | "error" | "stopped";
  ms?: number;
  summary?: string;
  routeDecision?: RouteDecision;
  tools: ToolCallItem[];
  notes: AgentNote[];
  startedAt: string;
}

export interface TextMessageBlock {
  kind: "text";
  id: string;
  agent: string;
  text: string;
  streaming: boolean;
  ts: string;
}

export interface SpecDiffBlock {
  kind: "spec_diff";
  id: string;
  agent: string;
  spec: Spec;
  diff: string[];
  ts: string;
}

export interface ClarifyBlock {
  kind: "clarify";
  id: string;
  runId: string;
  questions: Question[];
  expiresInMs: number;
  ts: string;
}

export interface PlanProposalBlock {
  kind: "plan_proposal";
  id: string;
  runId: string;
  spec: Spec;
  plainChecks: string[];
  swatch?: PlanSwatch;
  originalMessage?: string;
  ts: string;
}

export interface VersionResultBlock {
  kind: "version_result";
  id: string;
  version: number;
  flagged: boolean;
  unverified: boolean;
  score: number[];
  report?: Report;
  staticIssues?: StaticIssue[];
  ts: string;
}

export type TimelineBlock =
  | AgentActivityBlock
  | TextMessageBlock
  | SpecDiffBlock
  | ClarifyBlock
  | PlanProposalBlock
  | VersionResultBlock;

export interface TimelineRun {
  runId: string;
  userMessage: string;
  /** True when this run repeats the exact same user prompt as the immediately preceding run (e.g. Retry) */
  isRetryOfPrevious?: boolean;
  source: string;
  route?: string;
  startedAt: string;
  finishedAt?: string;
  status: "running" | "done" | "stopped" | "waiting_user" | "failed";
  error?: { code: string; message: string };
  committedVersion?: number;
  /** Credits settled on RUN_FINISHED (positive integer when reported by backend). */
  costPoints?: number;
  /** Most recent STEP_STARTED step name, used for Follow Agent phase derivation */
  currentStep?: string;
  compileMs?: CompileMsInfo;
  latestSpec?: Spec;
  latestSpecDiff?: string[];
  proposedPlan?: PlanProposalBlock;
  blocks: TimelineBlock[];
  suggestions: Suggestion[];
  stages: StageState[];
}

export type GroupedAgentBlock =
  | AgentActivityBlock
  | TextMessageBlock
  | SpecDiffBlock
  | ClarifyBlock
  | PlanProposalBlock;

export type TimelineGroupItem =
  | {
      kind: "agent_group";
      id: string;
      agent: string;
      /** False if previous emitted agent header already belonged to the same agent */
      showHeader: boolean;
      blocks: GroupedAgentBlock[];
      totalMs: number;
      isLive: boolean;
    }
  | {
      kind: "version_result";
      id: string;
      block: VersionResultBlock;
    };

export type FollowPhase = "spec" | "code" | "verify" | "preview";

export interface StreamCodeState {
  toolCallId: string;
  tool: string;
  file: string;
  content: string;
  chars: number;
  startedAt?: string;
  lastChunkAt?: string;
  ended: boolean;
  charsPerSec: number;
}

export interface LiveFileState {
  path: string;
  content: string;
  status: "writing" | "done";
  chars: number;
  tool: string;
  toolCallId: string;
  startedAt?: string;
  lastChunkAt?: string;
  charsPerSec: number;
}

export interface VerifyCheckLiveItem {
  id: string;
  desc: string;
  status: "pending" | "running" | "pass" | "fail";
  reason?: string;
  failedStep?: number;
}

export interface VerifyLiveState {
  staticCheckStatus: "pending" | "running" | "pass" | "warn";
  staticIssues: StaticIssue[];
  runtimeStatus: "pending" | "running" | "pass" | "fail";
  load?: LoadReport;
  checks: VerifyCheckLiveItem[];
  passedCount: number;
  totalCount: number;
  ms?: number;
  fixBriefs: Array<{ title: string; body?: string }>;
}

export interface FollowAgentState {
  phase: FollowPhase;
  spec: Spec | null;
  specDiff: string[];
  specReady: boolean;
  pendingPlan: PendingPlan | null;
  streamCode: StreamCodeState | null;
  liveFiles: Record<string, LiveFileState>;
  liveFileOrder: string[];
  activeFile: string;
  compileMs?: CompileMsInfo;
  verify: VerifyLiveState;
  committedVersion?: number;
}

const STAGE_DEFS: Array<{ key: StageKey; label: string }> = [
  { key: "routing", label: "理解需求" },
  { key: "planning", label: "方案规划" },
  { key: "coding", label: "编写代码" },
  { key: "verify", label: "运行验收" },
  { key: "summary", label: "整理汇报" },
];

export function createInitialStages(): StageState[] {
  return STAGE_DEFS.map((d) => ({
    key: d.key,
    label: d.label,
    status: "pending",
    ms: 0,
    attempts: 0,
  }));
}

const INNER_COMPILE_FIX_STEPS = new Set([
  "compile_fix",
  "compile_repair",
  "inner_compile",
  "inner_compile_fix",
]);

function isInnerCompileStep(step: string): boolean {
  return INNER_COMPILE_FIX_STEPS.has(step) || step === "compile_check";
}

function mapStepToStage(step: string): StageKey | null {
  switch (step) {
    case "routing":
      return "routing";
    case "planning":
    case "plan_gate":
    case "awaiting_plan":
      return "planning";
    case "coding":
    case "repairing":
    case "compile_check":
    case "compile_fix":
    case "compile_repair":
    case "inner_compile":
    case "inner_compile_fix":
      return "coding";
    case "compile":
    case "build":
    case "bundle":
    case "static_check":
    case "runtime_check":
    case "commit":
      return "verify";
    case "summarizing":
    case "answering":
    case "clarifying":
      return "summary";
    default:
      return null;
  }
}

function stepLabel(step: string): string {
  switch (step) {
    case "routing":
      return "分析需求与路由";
    case "planning":
      return "设计应用规格";
    case "plan_gate":
    case "awaiting_plan":
      return "等待计划确认";
    case "repairing":
      return "分析问题并修复";
    case "coding":
      return "编写应用代码";
    case "compile_check":
      return "编译预检";
    case "compile_fix":
    case "compile_repair":
    case "inner_compile":
    case "inner_compile_fix":
      return "编译预检自动修复";
    case "compile":
    case "build":
    case "bundle":
      return "编译打包";
    case "static_check":
      return "静态检查";
    case "runtime_check":
      return "浏览器验收";
    case "commit":
      return "保存版本快照";
    case "summarizing":
      return "整理交付汇报";
    case "answering":
      return "回复问题";
    case "clarifying":
      return "等待需求确认";
    default:
      return step;
  }
}

export function isCodeWriteTool(tool: string): boolean {
  return (
    tool === "write_file" ||
    tool === "patch_file" ||
    tool === "edit_file" ||
    tool === "create_file" ||
    tool === "update_file"
  );
}

function normalizeTimelinePath(path: string): string {
  return path
    .trim()
    .replace(/\\/g, "/")
    .replace(/^(\.\/)+/, "")
    .replace(/^\/+/, "");
}

function extractCompileMs(obj: Record<string, unknown>): CompileMsInfo | undefined {
  const nested = asRecord(obj.compile_ms);
  const pickNum = (key: string): number | undefined => {
    const direct = obj[key];
    if (typeof direct === "number" && Number.isFinite(direct) && direct >= 0) {
      return direct;
    }
    const inner = nested[key];
    if (typeof inner === "number" && Number.isFinite(inner) && inner >= 0) {
      return inner;
    }
    return undefined;
  };
  const esbuild_ms = pickNum("esbuild_ms");
  const tailwind_ms = pickNum("tailwind_ms");
  const total_ms = pickNum("total_ms");
  if (esbuild_ms === undefined && tailwind_ms === undefined && total_ms === undefined) {
    return undefined;
  }
  return {
    ...(esbuild_ms !== undefined ? { esbuild_ms } : {}),
    ...(tailwind_ms !== undefined ? { tailwind_ms } : {}),
    ...(total_ms !== undefined ? { total_ms } : {}),
  };
}

function asString(v: unknown): string {
  return typeof v === "string" ? v : "";
}

function asNumber(v: unknown): number {
  return typeof v === "number" && Number.isFinite(v) ? v : 0;
}

function asBool(v: unknown): boolean {
  return typeof v === "boolean" ? v : false;
}

function asRecord(v: unknown): Record<string, unknown> {
  return v && typeof v === "object" && !Array.isArray(v)
    ? (v as Record<string, unknown>)
    : {};
}

/**
 * Detect raw or truncated JSON payloads (e.g. leader summarize JSON `{"summary":...,"suggestions":[...`)
 * so they are NEVER leaked into human-facing conversation copy.
 */
export function looksLikeRawJson(text?: string): boolean {
  if (!text) return false;
  const trimmed = text.trim();
  if (!trimmed) return false;
  if (
    trimmed.startsWith("{") ||
    trimmed.startsWith("[") ||
    trimmed.startsWith("```json") ||
    trimmed.startsWith('{"')
  ) {
    return true;
  }
  if (
    /"(summary|suggestions|acceptance_checks|new_testids|route|user_facing)"\s*:/.test(
      trimmed
    )
  ) {
    return true;
  }
  return false;
}

function sanitizeSubagentSummary(raw: string): string | undefined {
  const trimmed = raw.trim();
  if (!trimmed || looksLikeRawJson(trimmed)) {
    return undefined;
  }
  return trimmed;
}

export interface FreshEventEffects {
  nextAppliedSeq: number;
  maxSeq: number;
  freshCount: number;
  latestStarted: ActiveRunInfo | null;
  committedVer: number | null;
  /** Run IDs that received a version_committed event in this fresh batch */
  committedRunIds: string[];
  /** Run IDs that received RUN_FINISHED or RUN_ERROR in this fresh batch */
  terminalRunIds: string[];
  /**
   * Fallback committed version carried by a successful RUN_FINISHED event when no
   * version_committed event was applied for that run (e.g. crash-recovered commit).
   */
  recoveredVersion: number | null;
  sawRunFinishedOrError: boolean;
  /** True when an async concept image finished generating (may settle visual credits). */
  sawConceptImageReady: boolean;
}

function extractRunFinishedVersion(payload: Record<string, unknown> | undefined): number | null {
  if (!payload) return null;
  const raw =
    typeof payload.version === "number" && Number.isFinite(payload.version) && payload.version > 0
      ? payload.version
      : typeof payload.version_n === "number" &&
          Number.isFinite(payload.version_n) &&
          payload.version_n > 0
        ? payload.version_n
        : null;
  return raw;
}

/**
 * Collect every run ID that has received an authoritative terminal event (RUN_FINISHED / RUN_ERROR).
 */
export function collectTerminalRunIds(
  events: EngineEvent[],
  target: Set<string> = new Set<string>()
): Set<string> {
  for (const ev of events) {
    if ((ev.type === "RUN_FINISHED" || ev.type === "RUN_ERROR") && ev.run_id) {
      target.add(ev.run_id);
    }
  }
  return target;
}

/**
 * Collect every run ID that has received a valid `CUSTOM(version_committed)` event.
 */
export function collectCommittedRunIds(
  events: EngineEvent[],
  target: Set<string> = new Set<string>()
): Set<string> {
  for (const ev of events) {
    if (ev.type === "CUSTOM" && ev.payload && ev.payload.name === "version_committed") {
      const val = ev.payload.value as { version?: number } | undefined;
      if (typeof val?.version === "number" && val.version > 0 && ev.run_id) {
        target.add(ev.run_id);
      }
    }
  }
  return target;
}

/**
 * Filter an active run against the authoritative set of terminal run IDs so a stale
 * detail snapshot can never install or reinstate a run that already ended.
 */
export function reconcileActiveRun(
  activeRun: ActiveRunInfo | null,
  terminalRunIds: ReadonlySet<string>
): ActiveRunInfo | null {
  if (!activeRun) return null;
  if (activeRun.run_id && terminalRunIds.has(activeRun.run_id)) {
    return null;
  }
  return activeRun;
}

/**
 * Reconcile a `getProject` detail snapshot's `active_run` against local state and
 * authoritative terminal run IDs.
 */
export function reconcileProjectSnapshotActiveRun(options: {
  currentActiveRun: ActiveRunInfo | null;
  snapshotActiveRun: ActiveRunInfo | null;
  terminalRunIds: ReadonlySet<string>;
  activityRevMatched: boolean;
}): ActiveRunInfo | null {
  const current = reconcileActiveRun(options.currentActiveRun, options.terminalRunIds);
  const candidate = reconcileActiveRun(options.snapshotActiveRun, options.terminalRunIds);
  if (options.activityRevMatched || candidate !== null) {
    return candidate;
  }
  return current;
}

/**
 * Pure sequence-guarded side-effect collector for WorkspacePage.
 * Evaluates run transitions, version commits, and terminal events ONLY for events with
 * `ev.seq > appliedSeq` in ascending sequence order, preventing delayed watchdog polls
 * from replaying already-applied side effects or reverting selectedVersionN.
 */
export function collectFreshEventEffects(
  incoming: EngineEvent[],
  appliedSeq: number,
  previouslyCommittedRunIds?: ReadonlySet<string>
): FreshEventEffects {
  let maxSeq = appliedSeq;
  for (const ev of incoming) {
    if (ev.seq > maxSeq) {
      maxSeq = ev.seq;
    }
  }

  const fresh = incoming
    .filter((ev) => ev.seq > appliedSeq)
    .sort((a, b) => a.seq - b.seq);

  let nextAppliedSeq = appliedSeq;
  let latestStarted: ActiveRunInfo | null = null;
  let committedVer: number | null = null;
  let recoveredVersion: number | null = null;
  let sawRunFinishedOrError = false;
  let sawConceptImageReady = false;
  const committedRuns = new Set<string>(previouslyCommittedRunIds);
  const newlyCommittedRunIds = new Set<string>();
  const terminalRunIds = new Set<string>();

  for (const ev of fresh) {
    if (ev.seq > nextAppliedSeq) {
      nextAppliedSeq = ev.seq;
    }

    if (ev.type === "RUN_STARTED") {
      latestStarted = {
        run_id: ev.run_id,
        status: "running",
        started_at: ev.ts,
      };
      sawRunFinishedOrError = false;
    }

    if (
      ev.type === "CUSTOM" &&
      ev.payload &&
      ev.payload.name === "version_committed"
    ) {
      const val = ev.payload.value as { version?: number } | undefined;
      if (typeof val?.version === "number" && val.version > 0) {
        committedVer = val.version;
        if (ev.run_id) {
          committedRuns.add(ev.run_id);
          newlyCommittedRunIds.add(ev.run_id);
        }
      }
    }

    if (
      ev.type === "CUSTOM" &&
      ev.payload &&
      ev.payload.name === "concept_image_ready"
    ) {
      sawConceptImageReady = true;
    }

    if (ev.type === "RUN_FINISHED" || ev.type === "RUN_ERROR") {
      sawRunFinishedOrError = true;
      latestStarted = null;
      if (ev.run_id) {
        terminalRunIds.add(ev.run_id);
      }
      if (ev.type === "RUN_FINISHED") {
        const status = asString(ev.payload?.status);
        const finVer = extractRunFinishedVersion(ev.payload);
        const alreadyCommitted = Boolean(ev.run_id && committedRuns.has(ev.run_id));
        if (finVer !== null && status !== "failed" && !alreadyCommitted) {
          recoveredVersion = finVer;
        }
      }
    }
  }

  return {
    nextAppliedSeq,
    maxSeq,
    freshCount: fresh.length,
    latestStarted,
    committedVer,
    committedRunIds: Array.from(newlyCommittedRunIds),
    terminalRunIds: Array.from(terminalRunIds),
    recoveredVersion,
    sawRunFinishedOrError,
    sawConceptImageReady,
  };
}

export function mergeEvents(existing: EngineEvent[], incoming: EngineEvent[]): EngineEvent[] {
  if (incoming.length === 0) return existing;
  const bySeq = new Map<number, EngineEvent>();
  for (const ev of existing) {
    bySeq.set(ev.seq, ev);
  }
  let changed = false;
  for (const ev of incoming) {
    if (!bySeq.has(ev.seq)) {
      bySeq.set(ev.seq, ev);
      changed = true;
    }
  }
  if (!changed) return existing;
  return Array.from(bySeq.values()).sort((a, b) => a.seq - b.seq);
}

function isUserStopMessage(msg: string): boolean {
  const lower = msg.trim().toLowerCase();
  return (
    lower.includes("context canceled") ||
    lower.includes("context cancelled") ||
    lower === "stopped" ||
    lower === "已停止"
  );
}

const STREAM_OR_NETWORK_RE =
  /stream|reset|eof|timeout|deadline|http2|http\/2|internal_error|connection|network|rate.?limit|502|503|504|truncat|标签未闭合|未闭合|截断|连接|超时|流中断|续传/i;
const PATCH_MISMATCH_RE =
  /patch|补丁|没有匹配|未命中|mismatch|search|hunk|apply|找不到|无法匹配|parse_error|产物无效/i;

/**
 * Produces an honest, user-facing retry label differentiated by agent and error cause.
 * Never falsely claims "规格自检未通过" for engineer patch mismatches or network stream resets.
 */
export function classifySubagentRetryTitle(
  agent: string,
  message: string,
  kind?: string
): string {
  const normalizedAgent = (agent || "").toLowerCase();
  const normalizedKind = (kind || "").toLowerCase();
  const haystack = `${normalizedKind} ${message}`.trim();

  if (normalizedAgent === "planner") {
    return "规格校验未通过，自动重试";
  }

  if (normalizedAgent === "engineer") {
    if (
      normalizedKind === "compile_error" ||
      normalizedKind === "compile_fix" ||
      normalizedKind === "compile_repair"
    ) {
      return "编译预检自动修复";
    }
    if (
      normalizedKind === "patch_mismatch" ||
      (PATCH_MISMATCH_RE.test(haystack) && !/stream|reset|eof|timeout|http2|http\/2|internal_error|connection|network|truncat|标签未闭合|未闭合|截断/i.test(haystack))
    ) {
      return "局部补丁未命中，自动切换精准重试";
    }
    if (
      normalizedKind === "stream_reset" ||
      normalizedKind === "truncated" ||
      STREAM_OR_NETWORK_RE.test(haystack)
    ) {
      return "连接波动，自动续传重试";
    }
    if (PATCH_MISMATCH_RE.test(haystack)) {
      return "局部补丁未命中，自动切换精准重试";
    }
    return "生成遇到波动，自动切换精准重试";
  }

  if (STREAM_OR_NETWORK_RE.test(haystack)) {
    return "连接波动，自动续传重试";
  }
  return "步骤异常，已自动重试";
}

function isZeroLineTool(tool: ToolCallItem): boolean {
  if (!tool.result) return true;
  if (typeof tool.result.lines === "number") {
    return tool.result.lines <= 0;
  }
  return false;
}

function markSupersededFailedTools(block: AgentActivityBlock | undefined): void {
  if (!block) return;
  for (const tool of block.tools) {
    if (!tool.ended) {
      tool.ended = true;
      tool.ok = false;
      if (isZeroLineTool(tool)) {
        tool.superseded = true;
      }
    } else if (tool.ok === false && isZeroLineTool(tool)) {
      tool.superseded = true;
    }
  }
}

function closeAgentBlock(
  block: AgentActivityBlock | undefined,
  status: "done" | "error" | "stopped" = "done"
): void {
  if (!block) return;
  if (block.status === "running") {
    block.status = status;
  }
  for (const tool of block.tools) {
    if (!tool.ended) {
      tool.ended = true;
    }
  }
}

/**
 * Pure deterministic reducer from EngineEvent[] to TimelineRun[].
 * Produces identical UI state whether replayed from /events/list or streamed live via SSE.
 */
export function buildTimeline(events: EngineEvent[]): TimelineRun[] {
  const runs: TimelineRun[] = [];
  const runMap = new Map<string, TimelineRun>();
  const activeAgentByRun = new Map<string, Map<string, AgentActivityBlock>>();
  const toolsByRun = new Map<string, Map<string, ToolCallItem>>();
  const textByRun = new Map<string, Map<string, TextMessageBlock>>();
  const lastReportByRun = new Map<string, Report>();
  const lastStaticIssuesByRun = new Map<string, StaticIssue[]>();

  const ensureRun = (ev: EngineEvent): TimelineRun => {
    const id = ev.run_id || `run_seq_${ev.seq}`;
    let run = runMap.get(id);
    if (!run) {
      run = {
        runId: id,
        userMessage: "",
        source: "chat",
        startedAt: ev.ts,
        status: "running",
        blocks: [],
        suggestions: [],
        stages: createInitialStages(),
      };
      runMap.set(id, run);
      runs.push(run);
      activeAgentByRun.set(id, new Map());
      toolsByRun.set(id, new Map());
      textByRun.set(id, new Map());
    }
    return run;
  };

  const getOrCreateAgentBlock = (
    run: TimelineRun,
    agent: string,
    ev: EngineEvent,
    forceNew = false
  ): AgentActivityBlock => {
    const map = activeAgentByRun.get(run.runId)!;
    const key = agent || "system";
    const existing = map.get(key);
    if (existing && !forceNew && existing.status === "running") {
      return existing;
    }
    if (existing && existing.status === "running") {
      closeAgentBlock(existing, "done");
    }
    const block: AgentActivityBlock = {
      kind: "agent",
      id: `agent_${ev.seq}_${key}`,
      agent: key,
      model: "",
      status: "running",
      tools: [],
      notes: [],
      startedAt: ev.ts,
    };
    run.blocks.push(block);
    map.set(key, block);
    return block;
  };

  const closeAllRunningVerifierBlocks = (run: TimelineRun) => {
    for (const b of run.blocks) {
      if (b.kind === "agent" && b.agent === "verifier" && b.status === "running") {
        closeAgentBlock(b, "done");
      }
    }
  };

  const upsertCompileFixNote = (
    run: TimelineRun,
    ev: EngineEvent,
    opts: { round?: number; file?: string; body?: string }
  ) => {
    const agentKey = ev.agent || "engineer";
    let block = activeAgentByRun.get(run.runId)!.get(agentKey);
    if (!block) {
      block = getOrCreateAgentBlock(run, agentKey, ev);
    }
    const round = opts.round && opts.round > 0 ? opts.round : undefined;
    const fileLabel = opts.file ? normalizeTimelinePath(opts.file) : "";
    const parts = ["编译预检自动修复"];
    if (round !== undefined) {
      parts[0] = `编译预检自动修复（第 ${round} 轮）`;
    }
    if (fileLabel) {
      parts.push(fileLabel);
    }
    const title = parts.join(" · ");
    const body = opts.body?.trim() || undefined;

    // Deduplicate when both STEP_STARTED(compile_fix) and CUSTOM(compile_fix) fire for the same round
    const existing = block.notes.find(
      (n) =>
        n.kind === "compile_fix" &&
        ((round !== undefined && n.round === round) ||
          (round === undefined && n.round === undefined && !n.body))
    );
    if (existing) {
      if (fileLabel || round !== undefined) {
        existing.title = title;
      }
      if (body && !existing.body) {
        existing.body = body;
      }
      return;
    }

    block.notes.push({
      type: "info",
      kind: "compile_fix",
      round,
      title,
      body,
      willRetry: false,
    });
  };

  for (const ev of events) {
    if (ev.type === "STATE_SNAPSHOT") continue;
    const payload = asRecord(ev.payload);
    const run = ensureRun(ev);
    const agentMap = activeAgentByRun.get(run.runId)!;
    const toolMap = toolsByRun.get(run.runId)!;
    const textMap = textByRun.get(run.runId)!;

    switch (ev.type) {
      case "RUN_STARTED": {
        run.userMessage = asString(payload.user_message);
        run.source = asString(payload.source) || "chat";
        run.startedAt = ev.ts;
        run.status = "running";
        break;
      }

      case "STEP_STARTED": {
        const step = asString(payload.step);
        const attempt = asNumber(payload.attempt);
        if (step) {
          run.currentStep = step;
        }
        if (step === "repairing") {
          closeAllRunningVerifierBlocks(run);
        }
        if (INNER_COMPILE_FIX_STEPS.has(step)) {
          const round = asNumber(payload.round) || (attempt > 0 ? attempt : undefined);
          const file = asString(payload.file) || asString(payload.path);
          const detail = asString(payload.reason) || asString(payload.message) || asString(payload.error);
          upsertCompileFixNote(run, ev, { round, file, body: detail });
        }
        const stageKey = mapStepToStage(step);
        if (stageKey) {
          const st = run.stages.find((s) => s.key === stageKey);
          if (st) {
            st.status = "running";
            st.detail = stepLabel(step);
            st.startedAt = ev.ts;
            if (step === "coding" || step === "repairing") {
              st.attempts = Math.max(st.attempts, attempt + 1);
            }
          }
          // Mark earlier pending stages as skipped (e.g. small_edit skips planning)
          const idx = run.stages.findIndex((s) => s.key === stageKey);
          for (let i = 0; i < idx; i++) {
            if (run.stages[i].status === "pending") {
              run.stages[i].status = "skipped";
            }
          }
        }
        break;
      }

      case "STEP_FINISHED": {
        const step = asString(payload.step);
        const ok = asBool(payload.ok);
        const ms = asNumber(payload.ms);
        const compileMs = extractCompileMs(payload);
        if (compileMs) {
          run.compileMs = compileMs;
        }
        const stageKey = mapStepToStage(step);
        if (stageKey) {
          const st = run.stages.find((s) => s.key === stageKey);
          if (st) {
            st.ms += ms;
            st.startedAt = undefined;
            if (isInnerCompileStep(step) && !ok) {
              // Keep coding stage calm/running while inner compile-fix loop recovers
              st.status = "running";
            } else {
              st.status = ok ? "done" : "error";
            }
          }
        }
        // Close verifier block cleanly once runtime_check finishes (pass or fail)
        // or when static_check fails and transitions into repair.
        if (step === "runtime_check" || (step === "static_check" && !ok)) {
          closeAllRunningVerifierBlocks(run);
        }
        break;
      }

      case "SUBAGENT_STARTED": {
        const block = getOrCreateAgentBlock(run, ev.agent, ev, true);
        block.model = asString(payload.model);
        block.promptVersion = asString(payload.prompt_version);
        break;
      }

      case "SUBAGENT_PROGRESS": {
        const compileMs = extractCompileMs(payload);
        if (compileMs) {
          run.compileMs = compileMs;
        }
        const rawFile = asString(payload.file) || asString(payload.path);
        const delta = asString(payload.delta) || asString(payload.code_delta);
        const snapshot = asString(payload.content);
        const done = asBool(payload.done) || asString(payload.status) === "done";
        if (rawFile || delta || snapshot) {
          const file = normalizeTimelinePath(rawFile || "index.html") || "index.html";
          const tool = asString(payload.tool) || "write_file";
          const toolCallId = asString(payload.tool_call_id) || `progress_${file}`;
          let item = toolMap.get(toolCallId);
          if (!item) {
            // Mark any previous unended synthetic progress tool call for another file as ended
            for (const existing of toolMap.values()) {
              if (!existing.ended && existing.id.startsWith("progress_") && existing.file !== file) {
                existing.ended = true;
              }
            }
            const block = getOrCreateAgentBlock(run, ev.agent || "engineer", ev);
            item = {
              id: toolCallId,
              tool,
              file,
              argsPreview: "",
              argsLength: 0,
              startedAt: ev.ts,
              lastChunkAt: ev.ts,
              ended: false,
            };
            block.tools.push(item);
            toolMap.set(toolCallId, item);
          }
          if (delta) {
            item.argsPreview += delta;
            item.argsLength += delta.length;
          } else if (snapshot) {
            item.argsPreview = snapshot;
            item.argsLength = snapshot.length;
          }
          if (ev.ts) {
            item.lastChunkAt = ev.ts;
          }
          if (done) {
            item.ended = true;
          }
        }
        break;
      }

      case "SUBAGENT_FINISHED": {
        const key = ev.agent || "system";
        const block = agentMap.get(key) ?? getOrCreateAgentBlock(run, key, ev);
        closeAgentBlock(block, "done");
        block.status = "done";
        block.ms = asNumber(payload.ms);
        const cleanSummary = sanitizeSubagentSummary(asString(payload.summary));
        if (cleanSummary) block.summary = cleanSummary;
        break;
      }

      case "SUBAGENT_ERROR": {
        const key = ev.agent || "system";
        const block = agentMap.get(key) ?? getOrCreateAgentBlock(run, key, ev);
        const msg = asString(payload.message);
        const kind =
          asString(payload.kind) || asString(payload.error_kind) || asString(payload.code);
        const willRetry = asBool(payload.will_retry);
        if (!willRetry && isUserStopMessage(msg)) {
          closeAgentBlock(block, "stopped");
          block.status = "stopped";
          break;
        }
        if (willRetry) {
          markSupersededFailedTools(block);
          block.notes.push({
            type: "warn",
            title: classifySubagentRetryTitle(key, msg, kind),
            body: msg,
            willRetry: true,
          });
        } else {
          block.notes.push({
            type: "error",
            title: "执行失败",
            body: msg,
            willRetry: false,
          });
          closeAgentBlock(block, "error");
          block.status = "error";
        }
        break;
      }

      case "TOOL_CALL_START": {
        const toolCallId = asString(payload.tool_call_id) || `tool_${ev.seq}`;
        const tool = asString(payload.tool);
        const rawFile = asString(payload.file) || asString(payload.path);
        const file = rawFile ? normalizeTimelinePath(rawFile) : undefined;
        const block = getOrCreateAgentBlock(run, ev.agent, ev);
        const item: ToolCallItem = {
          id: toolCallId,
          tool,
          file,
          argsPreview: "",
          argsLength: 0,
          startedAt: ev.ts,
          lastChunkAt: ev.ts,
          ended: false,
        };
        block.tools.push(item);
        toolMap.set(toolCallId, item);
        break;
      }

      case "TOOL_CALL_ARGS": {
        const toolCallId = asString(payload.tool_call_id);
        const delta = asString(payload.delta);
        const rawFile = asString(payload.file) || asString(payload.path);
        const item = toolMap.get(toolCallId);
        if (item) {
          if (rawFile && !item.file) {
            item.file = normalizeTimelinePath(rawFile);
          }
          if (delta) {
            item.argsLength += delta.length;
            item.argsPreview += delta;
            if (ev.ts) {
              item.lastChunkAt = ev.ts;
            }
          }
        }
        break;
      }

      case "TOOL_CALL_END": {
        const toolCallId = asString(payload.tool_call_id);
        const item = toolMap.get(toolCallId);
        if (item) {
          item.ended = true;
          if (ev.ts) {
            item.lastChunkAt = ev.ts;
          }
        }
        break;
      }

      case "TOOL_CALL_RESULT": {
        const toolCallId = asString(payload.tool_call_id);
        const ok = asBool(payload.ok);
        const result = asRecord(payload.result);
        const compileMs = extractCompileMs(result);
        if (compileMs) {
          run.compileMs = compileMs;
        }
        const item = toolMap.get(toolCallId);
        if (item) {
          item.ended = true;
          item.ok = ok;
          item.result = result;
          const resFile = asString(result.file) || asString(result.path);
          if (resFile && !item.file) {
            item.file = normalizeTimelinePath(resFile);
          }
          if (item.tool === "run_checks" && result.load) {
            lastReportByRun.set(run.runId, result as unknown as Report);
          }
          if (item.tool === "static_check" && Array.isArray(result.issues)) {
            lastStaticIssuesByRun.set(run.runId, result.issues as StaticIssue[]);
          }
        }
        break;
      }

      case "TEXT_MESSAGE_START": {
        const msgId = asString(payload.message_id) || `msg_${ev.seq}`;
        const block: TextMessageBlock = {
          kind: "text",
          id: msgId,
          agent: ev.agent || "leader",
          text: "",
          streaming: true,
          ts: ev.ts,
        };
        run.blocks.push(block);
        textMap.set(msgId, block);
        break;
      }

      case "TEXT_MESSAGE_CONTENT": {
        const msgId = asString(payload.message_id);
        const delta = asString(payload.delta);
        let block = textMap.get(msgId);
        if (!block) {
          block = {
            kind: "text",
            id: msgId || `msg_${ev.seq}`,
            agent: ev.agent || "leader",
            text: "",
            streaming: true,
            ts: ev.ts,
          };
          run.blocks.push(block);
          textMap.set(block.id, block);
        }
        block.text += delta;
        break;
      }

      case "TEXT_MESSAGE_END": {
        const msgId = asString(payload.message_id);
        const block = textMap.get(msgId);
        if (block) {
          block.streaming = false;
        }
        break;
      }

      case "CUSTOM": {
        const name = asString(payload.name);
        const value = asRecord(payload.value);

        switch (name) {
          case "route_decided": {
            const decision = value as unknown as RouteDecision;
            run.route = decision.route;
            const block = agentMap.get("leader");
            if (block) {
              block.routeDecision = decision;
            }
            break;
          }

          case "spec_updated": {
            const spec = value.spec as Spec | undefined;
            const diff = Array.isArray(value.diff)
              ? value.diff.filter((d): d is string => typeof d === "string")
              : [];
            if (spec) {
              run.latestSpec = spec;
              run.latestSpecDiff = diff;
              run.blocks.push({
                kind: "spec_diff",
                id: `spec_${ev.seq}`,
                agent: ev.agent || "planner",
                spec,
                diff,
                ts: ev.ts,
              });
            }
            break;
          }

          case "clarify_card": {
            const questions = Array.isArray(value.questions)
              ? (value.questions as Question[])
              : [];
            const expiresInMs = asNumber(value.expires_in_ms) || 15000;
            if (questions.length > 0) {
              run.blocks.push({
                kind: "clarify",
                id: `clarify_${ev.seq}`,
                runId: run.runId,
                questions,
                expiresInMs,
                ts: ev.ts,
              });
            }
            break;
          }

          case "plan_proposed": {
            const baseSpec = (value.spec as Spec | undefined) ?? run.latestSpec;
            const rawFeatures = Array.isArray(value.features)
              ? (value.features as Feature[])
              : baseSpec?.features ?? [];
            const rawData = Array.isArray(value.data)
              ? (value.data as CollectionSpec[])
              : baseSpec?.data ?? [];
            const rawTheme =
              value.theme && typeof value.theme === "object" && !Array.isArray(value.theme)
                ? (value.theme as ThemeSpec)
                : baseSpec?.theme;
            const rawSwatchObj = asRecord(value.swatch);
            const swatch: PlanSwatch | undefined =
              typeof rawSwatchObj.primary === "string" && rawSwatchObj.primary.trim()
                ? {
                    primary: rawSwatchObj.primary.trim(),
                    ...(typeof rawSwatchObj.background === "string" &&
                    rawSwatchObj.background.trim()
                      ? { background: rawSwatchObj.background.trim() }
                      : {}),
                  }
                : undefined;
            const archetype = asString(value.archetype) || baseSpec?.ui?.archetype || undefined;
            const tagline = asString(value.tagline) || baseSpec?.ui?.tagline || undefined;
            const spec: Spec = {
              app_name: asString(value.app_name) || baseSpec?.app_name || "",
              summary: asString(value.summary) || baseSpec?.summary || "",
              features: rawFeatures,
              data: rawData,
              testids: baseSpec?.testids ?? {},
              ui: {
                layout: baseSpec?.ui?.layout ?? "",
                style: baseSpec?.ui?.style ?? "",
                ...(archetype ? { archetype } : {}),
                ...(baseSpec?.ui?.icon ? { icon: baseSpec.ui.icon } : {}),
                ...(tagline ? { tagline } : {}),
              },
              ...(rawTheme ? { theme: rawTheme } : {}),
              acceptance_checks: baseSpec?.acceptance_checks ?? [],
              ...(baseSpec?.changelog ? { changelog: baseSpec.changelog } : {}),
            };
            const plainChecks = Array.isArray(value.plain_checks)
              ? value.plain_checks.filter((c): c is string => typeof c === "string" && Boolean(c.trim()))
              : [];
            const proposedRunId = asString(value.run_id) || run.runId;
            const planBlock: PlanProposalBlock = {
              kind: "plan_proposal",
              id: `plan_${ev.seq}`,
              runId: proposedRunId,
              spec,
              plainChecks,
              ...(swatch ? { swatch } : {}),
              originalMessage: asString(value.original_message) || run.userMessage || undefined,
              ts: ev.ts,
            };
            run.latestSpec = spec;
            run.proposedPlan = planBlock;
            run.blocks.push(planBlock);
            break;
          }

          case "patch_fallback": {
            const reason = asString(payload.reason) || asString(value.reason);
            const block = agentMap.get("engineer");
            if (block) {
              markSupersededFailedTools(block);
              block.notes.push({
                type: "warn",
                title: "局部补丁未命中，自动切换精准重试",
                body: reason,
                willRetry: true,
              });
            }
            break;
          }

          case "compile_fix":
          case "compile_repair":
          case "inner_compile_fix": {
            const round =
              asNumber(value.round) ||
              asNumber(value.attempt) ||
              asNumber(payload.round) ||
              asNumber(payload.attempt) ||
              undefined;
            const rawFiles = Array.isArray(value.files)
              ? value.files.filter((f): f is string => typeof f === "string" && Boolean(f.trim()))
              : [];
            const file =
              asString(value.file) ||
              asString(value.path) ||
              rawFiles[0] ||
              asString(payload.file);
            const diagnostics = Array.isArray(value.diagnostics)
              ? value.diagnostics
                  .map((d) => (typeof d === "string" ? d : asString(asRecord(d).message)))
                  .filter(Boolean)
                  .join("\n")
              : "";
            const body =
              asString(value.error) ||
              asString(value.message) ||
              asString(value.reason) ||
              asString(value.detail) ||
              asString(value.text) ||
              diagnostics ||
              asString(payload.reason);
            upsertCompileFixNote(run, ev, { round, file, body });
            break;
          }

          case "fix_brief": {
            const attempt = asNumber(value.attempt);
            const round = Math.max(1, attempt);
            const category = asString(value.category);
            const text = asString(value.text);
            // Attach to existing verifier block (even if already completed) so we never spawn
            // an orphaned running verifier block that stays stuck spinning.
            let block = agentMap.get("verifier");
            if (!block) {
              block = getOrCreateAgentBlock(run, "verifier", ev);
            }
            closeAgentBlock(block, "done");
            block.notes.push({
              type: "info",
              title: `第 ${round} 轮自修诊断 (${category || "runtime"})`,
              body: text,
              willRetry: true,
            });
            break;
          }

          case "code_delta": {
            const rawFile = asString(value.file) || asString(value.path) || asString(payload.file);
            const file = normalizeTimelinePath(rawFile || "index.html") || "index.html";
            const delta = asString(value.delta) || asString(payload.delta);
            const done = asBool(value.done) || asBool(payload.done);
            const tool = asString(value.tool) || "write_file";
            const toolCallId = asString(value.tool_call_id) || `delta_${file}`;
            let item = toolMap.get(toolCallId);
            if (!item) {
              for (const existing of toolMap.values()) {
                if (!existing.ended && existing.id.startsWith("delta_") && existing.file !== file) {
                  existing.ended = true;
                }
              }
              const block = getOrCreateAgentBlock(run, ev.agent || "engineer", ev);
              item = {
                id: toolCallId,
                tool,
                file,
                argsPreview: "",
                argsLength: 0,
                startedAt: ev.ts,
                lastChunkAt: ev.ts,
                ended: false,
              };
              block.tools.push(item);
              toolMap.set(toolCallId, item);
            }
            if (delta) {
              item.argsPreview += delta;
              item.argsLength += delta.length;
              if (ev.ts) {
                item.lastChunkAt = ev.ts;
              }
            }
            if (done) {
              item.ended = true;
            }
            break;
          }

          case "version_committed": {
            closeAllRunningVerifierBlocks(run);
            const version = asNumber(value.version);
            const flagged = asBool(value.flagged);
            const unverified = asBool(value.unverified);
            const score = Array.isArray(value.score)
              ? value.score.filter((n): n is number => typeof n === "number")
              : [];
            const compileMs = extractCompileMs(value);
            if (compileMs) {
              run.compileMs = compileMs;
            }
            run.committedVersion = version;
            run.blocks.push({
              kind: "version_result",
              id: `ver_${ev.seq}_v${version}`,
              version,
              flagged,
              unverified,
              score,
              report: lastReportByRun.get(run.runId),
              staticIssues: lastStaticIssuesByRun.get(run.runId),
              ts: ev.ts,
            });
            break;
          }

          case "suggestions": {
            const items = Array.isArray(value.items) ? (value.items as Suggestion[]) : [];
            run.suggestions = items;
            break;
          }
        }
        break;
      }

      case "RUN_FINISHED": {
        const status = asString(payload.status);
        if (
          status === "stopped" ||
          status === "waiting_user" ||
          status === "done" ||
          status === "failed"
        ) {
          run.status = status;
        } else {
          run.status = "done";
        }
        const ver = extractRunFinishedVersion(payload);
        if (ver !== null) run.committedVersion = ver;
        if (
          typeof payload.cost_points === "number" &&
          Number.isInteger(payload.cost_points) &&
          payload.cost_points > 0
        ) {
          run.costPoints = payload.cost_points;
        }
        run.finishedAt = ev.ts;
        const terminalAgentStatus =
          run.status === "stopped" ? "stopped" : run.status === "failed" ? "error" : "done";
        for (const b of run.blocks) {
          if (b.kind === "agent") {
            closeAgentBlock(b, terminalAgentStatus);
            if (run.status === "stopped" && b.status === "error") {
              const nonStopNotes = b.notes.filter(
                (n) => !(n.type === "error" && !n.willRetry && isUserStopMessage(n.body || n.title))
              );
              if (nonStopNotes.length !== b.notes.length) {
                b.notes = nonStopNotes;
                if (!b.notes.some((n) => n.type === "error" && !n.willRetry)) {
                  b.status = "stopped";
                }
              }
            }
          } else if (b.kind === "text") {
            b.streaming = false;
          }
        }
        for (const s of run.stages) {
          if (s.status === "running") {
            s.status = run.status === "stopped" ? "skipped" : run.status === "failed" ? "error" : "done";
            s.startedAt = undefined;
          }
        }
        break;
      }

      case "RUN_ERROR": {
        const code = asString(payload.code) || "error";
        const message = asString(payload.message) || "构建过程中发生错误";
        const stopped =
          code === "stopped" || code === "canceled" || code === "cancelled" || isUserStopMessage(message);
        run.finishedAt = ev.ts;
        if (stopped) {
          run.status = "stopped";
        } else {
          run.status = "failed";
          run.error = { code, message };
        }
        for (const b of run.blocks) {
          if (b.kind === "agent") {
            closeAgentBlock(b, stopped ? "stopped" : "error");
          } else if (b.kind === "text") {
            b.streaming = false;
          }
        }
        for (const s of run.stages) {
          if (s.status === "running") {
            s.status = stopped ? "skipped" : "error";
            s.startedAt = undefined;
          }
        }
        break;
      }
    }
  }

  // Fold superseded intermediate retry attempts & failed 0-line tool rows cleanly.
  // Treat failed runs as terminal even if run.error is empty, and keep active-run
  // will_retry: false errors intact until a subsequent recovery attempt actually starts.
  for (const run of runs) {
    const runEndedInError = run.status === "failed";
    const runRecovered =
      !runEndedInError &&
      (run.status === "done" || Boolean(run.committedVersion && run.committedVersion > 0));

    for (let i = 0; i < run.blocks.length; i++) {
      const b = run.blocks[i];
      if (b.kind !== "agent") continue;

      const hasLaterSameAgent = run.blocks
        .slice(i + 1)
        .some((other) => other.kind === "agent" && other.agent === b.agent);
      const isIntermediateAttempt = hasLaterSameAgent || runRecovered;

      if (isIntermediateAttempt) {
        let convertedErrorNote = false;
        for (const note of b.notes) {
          if (!note.willRetry && note.type === "error") {
            note.type = "warn";
            note.willRetry = true;
            note.title = classifySubagentRetryTitle(b.agent, note.body || note.title);
            convertedErrorNote = true;
          }
        }
        if (b.status === "error" && (convertedErrorNote || hasLaterSameAgent || runRecovered)) {
          b.status = "done";
        }
      }

      const hasRetrySignal =
        hasLaterSameAgent ||
        b.notes.some((n) => n.willRetry) ||
        b.tools.some((t) => t.ok === true);

      if (hasRetrySignal) {
        for (const tool of b.tools) {
          if (tool.ok === false && isZeroLineTool(tool)) {
            tool.superseded = true;
          }
        }
      }
    }
  }

  // Deduplicate consecutive identical user prompts (e.g. clicking Retry on a failed run)
  for (let i = 1; i < runs.length; i++) {
    const prevMsg = runs[i - 1].userMessage.trim();
    const currMsg = runs[i].userMessage.trim();
    if (currMsg && currMsg === prevMsg) {
      runs[i].isRetryOfPrevious = true;
    }
  }

  return runs;
}

function blockAgent(block: GroupedAgentBlock): string {
  switch (block.kind) {
    case "agent":
      return block.agent || "system";
    case "text":
      return block.agent || "leader";
    case "spec_diff":
      return block.agent || "planner";
    case "clarify":
      return "leader";
    case "plan_proposal":
      return "planner";
  }
}

/**
 * Pure grouping helper for EventTimeline:
 * 1. Removes invisible blocks (empty/raw-JSON text, redundant empty leader summary steps)
 * 2. Merges adjacent blocks from the same agent under ONE `[data-agent-header data-agent="..."]`
 * 3. Guarantees no two consecutive emitted agent headers ever share the same `agent`
 */
export function groupTimelineBlocks(blocks: TimelineBlock[]): TimelineGroupItem[] {
  const hasLeaderText = blocks.some(
    (b) =>
      b.kind === "text" &&
      (b.agent || "leader") === "leader" &&
      Boolean(b.text.trim()) &&
      !looksLikeRawJson(b.text)
  );

  const visibleBlocks = blocks.filter((block) => {
    if (block.kind === "text") {
      return Boolean(block.text.trim()) && !looksLikeRawJson(block.text);
    }
    if (block.kind === "agent") {
      const isRedundantLeaderSummary =
        block.agent === "leader" &&
        !block.routeDecision &&
        block.tools.length === 0 &&
        block.notes.length === 0 &&
        block.status === "done" &&
        hasLeaderText;
      return !isRedundantLeaderSummary;
    }
    return true;
  });

  const groups: TimelineGroupItem[] = [];
  let lastHeaderAgent: string | null = null;

  for (const block of visibleBlocks) {
    if (block.kind === "version_result") {
      groups.push({
        kind: "version_result",
        id: block.id,
        block,
      });
      continue;
    }

    const agent = blockAgent(block);
    const prev = groups.length > 0 ? groups[groups.length - 1] : null;
    const blockMs = block.kind === "agent" && block.ms ? block.ms : 0;
    const blockLive =
      (block.kind === "agent" && block.status === "running") ||
      (block.kind === "text" && block.streaming);

    if (prev && prev.kind === "agent_group" && prev.agent === agent) {
      prev.blocks.push(block);
      prev.totalMs += blockMs;
      if (blockLive) prev.isLive = true;
    } else {
      const showHeader = agent !== lastHeaderAgent;
      if (showHeader) {
        lastHeaderAgent = agent;
      }
      groups.push({
        kind: "agent_group",
        id: `grp_${block.id}`,
        agent,
        showHeader,
        blocks: [block],
        totalMs: blockMs,
        isLive: blockLive,
      });
    }
  }

  return groups;
}

function hasUsableSpec(spec: Spec | null | undefined): spec is Spec {
  if (!spec) return false;
  return Boolean(
    spec.app_name?.trim() ||
      spec.summary?.trim() ||
      (spec.features && spec.features.length > 0) ||
      (spec.acceptance_checks && spec.acceptance_checks.length > 0)
  );
}

/**
 * Derives the live Follow Agent right-canvas state purely from TimelineRun (+ optional fallbackSpec).
 * Phase progression during a build: "spec" -> "code" -> "verify" -> "preview".
 */
export function deriveFollowState(
  run: TimelineRun | null,
  fallbackSpec?: Spec | null,
  nowMs?: number,
  statePendingPlan?: PendingPlan | null
): FollowAgentState {
  const effectivePendingPlan: PendingPlan | null =
    statePendingPlan ??
    (run?.status === "waiting_user" && run.proposedPlan
      ? {
          run_id: run.proposedPlan.runId,
          original_message: run.proposedPlan.originalMessage ?? run.userMessage,
          spec: run.proposedPlan.spec,
          plain_checks: run.proposedPlan.plainChecks,
          ...(run.proposedPlan.swatch ? { swatch: run.proposedPlan.swatch } : {}),
          created_at: run.proposedPlan.ts,
        }
      : null);

  const spec =
    effectivePendingPlan?.spec ??
    run?.latestSpec ??
    (hasUsableSpec(fallbackSpec) ? fallbackSpec : null);
  const specDiff = run?.latestSpecDiff ?? [];
  const specReady = hasUsableSpec(spec);

  // Extract per-file live code state & latest streaming code tool call
  let latestCodeTool: ToolCallItem | null = null;
  const liveFiles: Record<string, LiveFileState> = {};
  const liveFileOrder: string[] = [];
  let activeFile = "";

  const computeToolRate = (t: ToolCallItem): number => {
    const startTs = t.startedAt ? Date.parse(t.startedAt) : NaN;
    const endTs = t.ended
      ? t.lastChunkAt
        ? Date.parse(t.lastChunkAt)
        : NaN
      : nowMs ?? (t.lastChunkAt ? Date.parse(t.lastChunkAt) : Date.now());
    const elapsedSec =
      !Number.isNaN(startTs) && !Number.isNaN(endTs) ? Math.max(0.25, (endTs - startTs) / 1000) : 0;
    return elapsedSec > 0 && t.argsLength > 0 ? Math.round(t.argsLength / elapsedSec) : 0;
  };

  if (run) {
    for (const block of run.blocks) {
      if (block.kind === "agent") {
        for (const t of block.tools) {
          if (isCodeWriteTool(t.tool)) {
            if (t.superseded && t.argsLength === 0) continue;
            latestCodeTool = t;
            const path = normalizeTimelinePath(t.file || "index.html") || "index.html";
            if (!liveFileOrder.includes(path)) {
              liveFileOrder.push(path);
            }
            const isWriting = !t.ended && run.status === "running";
            liveFiles[path] = {
              path,
              content: t.argsPreview,
              status: isWriting ? "writing" : "done",
              chars: t.argsLength,
              tool: t.tool,
              toolCallId: t.id,
              startedAt: t.startedAt,
              lastChunkAt: t.lastChunkAt,
              charsPerSec: computeToolRate(t),
            };
            activeFile = path;
          }
        }
      }
    }
  }

  let streamCode: StreamCodeState | null = null;
  if (latestCodeTool) {
    const file = normalizeTimelinePath(latestCodeTool.file || "index.html") || "index.html";
    streamCode = {
      toolCallId: latestCodeTool.id,
      tool: latestCodeTool.tool,
      file,
      content: latestCodeTool.argsPreview,
      chars: latestCodeTool.argsLength,
      startedAt: latestCodeTool.startedAt,
      lastChunkAt: latestCodeTool.lastChunkAt,
      ended: latestCodeTool.ended,
      charsPerSec: computeToolRate(latestCodeTool),
    };
  }

  // Extract latest verification attempt tools & fix briefs
  let latestStaticTool: ToolCallItem | null = null;
  let latestRuntimeTool: ToolCallItem | null = null;
  const fixBriefs: Array<{ title: string; body?: string }> = [];

  if (run) {
    for (const block of run.blocks) {
      if (block.kind === "agent" && block.agent === "verifier") {
        // Track the latest verifier attempt cleanly
        for (const t of block.tools) {
          if (t.tool === "static_check") {
            latestStaticTool = t;
            // New static check attempt supersedes older runtime_check results
            if (!t.ended || (latestRuntimeTool && latestRuntimeTool.ended)) {
              latestRuntimeTool = null;
            }
          } else if (t.tool === "run_checks") {
            latestRuntimeTool = t;
          }
        }
        for (const note of block.notes) {
          fixBriefs.push({ title: note.title, body: note.body });
        }
      }
    }
  }

  const staticIssues: StaticIssue[] =
    latestStaticTool?.result && Array.isArray(latestStaticTool.result.issues)
      ? (latestStaticTool.result.issues as StaticIssue[])
      : [];

  let staticCheckStatus: VerifyLiveState["staticCheckStatus"] = "pending";
  if (latestStaticTool) {
    if (!latestStaticTool.ended) {
      staticCheckStatus = "running";
    } else if (latestStaticTool.ok === false || staticIssues.length > 0) {
      staticCheckStatus = "warn";
    } else {
      staticCheckStatus = "pass";
    }
  } else if (run?.currentStep === "static_check" && run.status === "running") {
    staticCheckStatus = "running";
  }

  const runtimeReport =
    latestRuntimeTool?.result && latestRuntimeTool.result.load
      ? (latestRuntimeTool.result as unknown as Report)
      : undefined;

  let runtimeStatus: VerifyLiveState["runtimeStatus"] = "pending";
  if (latestRuntimeTool) {
    if (!latestRuntimeTool.ended) {
      runtimeStatus = "running";
    } else if (latestRuntimeTool.ok === false) {
      runtimeStatus = "fail";
    } else {
      runtimeStatus = "pass";
    }
  } else if (run?.currentStep === "runtime_check" && run.status === "running") {
    runtimeStatus = "running";
  }

  const specChecks = spec?.acceptance_checks ?? [];
  const reportChecks = runtimeReport?.checks ?? [];
  const reportById = new Map(reportChecks.map((c) => [c.id, c]));

  const verifyChecks: VerifyCheckLiveItem[] =
    specChecks.length > 0
      ? specChecks.map((sc) => {
          const rep = reportById.get(sc.id);
          if (rep) {
            return {
              id: sc.id,
              desc: sc.desc || sc.id,
              status: rep.pass ? "pass" : "fail",
              reason: rep.reason || undefined,
              failedStep: rep.pass ? undefined : rep.failed_step,
            };
          }
          return {
            id: sc.id,
            desc: sc.desc || sc.id,
            status: runtimeStatus === "running" ? "running" : "pending",
          };
        })
      : reportChecks.map((rep) => ({
          id: rep.id,
          desc: rep.pass ? "检查通过" : rep.reason || rep.id,
          status: rep.pass ? "pass" : "fail",
          reason: rep.reason || undefined,
          failedStep: rep.pass ? undefined : rep.failed_step,
        }));

  const passedCount = verifyChecks.filter((c) => c.status === "pass").length;

  const verify: VerifyLiveState = {
    staticCheckStatus,
    staticIssues,
    runtimeStatus,
    load: runtimeReport?.load,
    checks: verifyChecks,
    passedCount,
    totalCount: verifyChecks.length,
    ms: runtimeReport?.ms,
    fixBriefs,
  };

  // Phase decision
  let phase: FollowPhase = "preview";
  if (effectivePendingPlan && (!run || run.status !== "running")) {
    phase = "spec";
  } else if (!run) {
    phase = "preview";
  } else if (run.committedVersion && run.committedVersion > 0) {
    phase = "preview";
  } else if (run.status === "waiting_user") {
    phase = "spec";
  } else if (run.status !== "running") {
    phase = "preview";
  } else {
    const step = run.currentStep || "";
    if (
      step === "compile" ||
      step === "build" ||
      step === "bundle" ||
      step === "static_check" ||
      step === "runtime_check" ||
      step === "commit" ||
      step === "repairing"
    ) {
      phase = "verify";
    } else if (step === "coding" || isInnerCompileStep(step)) {
      phase = "code";
    } else if (
      step === "planning" ||
      step === "plan_gate" ||
      step === "awaiting_plan" ||
      step === "routing" ||
      step === "clarifying"
    ) {
      phase = "spec";
    } else {
      // Fallback when currentStep wasn't populated (e.g. direct tool/subagent events)
      const lastAgent = [...run.blocks]
        .reverse()
        .find((b): b is AgentActivityBlock => b.kind === "agent");
      if (lastAgent?.agent === "verifier") {
        phase = "verify";
      } else if (lastAgent?.agent === "engineer") {
        phase = "code";
      } else {
        phase = "spec";
      }
    }
  }

  return {
    phase,
    spec,
    specDiff,
    specReady,
    pendingPlan: effectivePendingPlan,
    streamCode,
    liveFiles,
    liveFileOrder,
    activeFile,
    compileMs: run?.compileMs,
    verify,
    committedVersion: run?.committedVersion,
  };
}
