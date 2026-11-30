import { useEffect, useRef, useState } from "react";
import {
  AlertTriangle,
  ArrowDown,
  Check,
  CheckCircle2,
  Clock,
  Code2,
  Database,
  FileCode2,
  FileText,
  Layers,
  Layout,
  ListChecks,
  Loader2,
  ShieldCheck,
  Sparkles,
  Wrench,
  XCircle,
  Zap,
} from "lucide-react";
import type { PendingPlan } from "../../types";
import type { FollowAgentState, FollowPhase } from "../../utils/timeline";
import {
  archetypeLabel,
  formatCollectionFields,
  formatCompileMs,
  formatDurationMs,
  formatNumber,
  resolveThemeSwatchColor,
  themePresetLabel,
  toolLabel,
} from "../../utils/format";
import { detectLangFromFile, highlightCodeToHtml } from "../../utils/highlighter";
import { AgentAvatar } from "../AgentAvatar";
import {
  PlanApprovalCard,
  type PlanApprovalSubmission,
  type PlanDraftState,
} from "./PlanApprovalCard";

interface FollowAgentCanvasProps {
  followState: FollowAgentState;
  isRunning: boolean;
  onExitInspect?: () => void;
  inspectMode?: boolean;
  pendingPlan?: PendingPlan | null;
  planDraft?: PlanDraftState | null;
  onPlanDraftChange?: (next: PlanDraftState) => void;
  onApprovePlan?: (submission: PlanApprovalSubmission) => void;
  approvingPlan?: boolean;
}

const FOLLOW_STEPS: Array<{ key: FollowPhase; label: string }> = [
  { key: "spec", label: "规划" },
  { key: "code", label: "编码" },
  { key: "verify", label: "验收" },
  { key: "preview", label: "预览" },
];

function PhaseRibbon({ current }: { current: FollowPhase }) {
  const currentIdx = FOLLOW_STEPS.findIndex((s) => s.key === current);
  return (
    <div
      className="hidden items-center gap-1 rounded-full border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] px-2 py-0.5 text-[11px] sm:flex"
      aria-label="构建阶段进度"
    >
      {FOLLOW_STEPS.map((step, idx) => {
        const done = idx < currentIdx;
        const active = idx === currentIdx;
        return (
          <div key={step.key} className="flex items-center gap-1">
            {idx > 0 && (
              <span
                className={`h-px w-3 ${
                  done ? "bg-[var(--color-accent)]" : "bg-[var(--color-border-subtle)]"
                }`}
                aria-hidden="true"
              />
            )}
            <span
              className={`rounded-full px-1.5 py-0.5 font-medium ${
                active
                  ? "bg-[var(--color-accent-soft)] text-[var(--color-accent-text)]"
                  : done
                    ? "text-[var(--color-text-primary)]"
                    : "text-[var(--color-text-muted)]"
              }`}
            >
              {step.label}
            </span>
          </div>
        );
      })}
    </div>
  );
}

function renderCollectionFields(fields: unknown): string {
  return formatCollectionFields(fields) || "—";
}

function SpecSkeleton() {
  return (
    <div className="mx-auto w-full max-w-3xl space-y-6 py-2" aria-busy="true" aria-label="正在生成方案规格书">
      <div className="space-y-3">
        <div className="flex items-center gap-2 text-xs text-[var(--color-accent-text)]">
          <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
          <span>规划师正在梳理功能结构、数据集合与验收标准…</span>
        </div>
        <div className="h-7 w-56 animate-pulse rounded-lg bg-[var(--color-surface-2)]" />
        <div className="space-y-2 pt-1">
          <div className="h-3.5 w-full animate-pulse rounded bg-[var(--color-surface-2)]/80" />
          <div className="h-3.5 w-4/5 animate-pulse rounded bg-[var(--color-surface-2)]/65" />
        </div>
      </div>

      <div className="space-y-2.5">
        <div className="h-4 w-24 animate-pulse rounded bg-[var(--color-surface-2)]" />
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          {[1, 2, 3, 4].map((i) => (
            <div
              key={i}
              className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-3.5"
            >
              <div className="h-4 w-28 animate-pulse rounded bg-[var(--color-surface-2)]" />
              <div className="mt-2 h-3 w-full animate-pulse rounded bg-[var(--color-surface-2)]/70" />
              <div className="mt-1.5 h-3 w-2/3 animate-pulse rounded bg-[var(--color-surface-2)]/50" />
            </div>
          ))}
        </div>
      </div>

      <div className="space-y-2.5">
        <div className="h-4 w-24 animate-pulse rounded bg-[var(--color-surface-2)]" />
        <div className="overflow-hidden rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)]">
          {[1, 2].map((i) => (
            <div
              key={i}
              className="flex items-center gap-4 border-b border-[var(--color-border-subtle)] px-4 py-3 last:border-b-0"
            >
              <div className="h-3.5 w-24 animate-pulse rounded bg-[var(--color-surface-2)]" />
              <div className="h-3.5 flex-1 animate-pulse rounded bg-[var(--color-surface-2)]/60" />
            </div>
          ))}
        </div>
      </div>

      <div className="space-y-2">
        <div className="h-4 w-28 animate-pulse rounded bg-[var(--color-surface-2)]" />
        {[1, 2, 3].map((i) => (
          <div
            key={i}
            className="h-9 w-full animate-pulse rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)]"
          />
        ))}
      </div>
    </div>
  );
}

function FollowSpecView({
  followState,
  isRunning,
  inspectMode,
  onExitInspect,
  pendingPlan,
  planDraft,
  onPlanDraftChange,
  onApprovePlan,
  approvingPlan,
}: {
  followState: FollowAgentState;
  isRunning: boolean;
  inspectMode?: boolean;
  onExitInspect?: () => void;
  pendingPlan?: PendingPlan | null;
  planDraft?: PlanDraftState | null;
  onPlanDraftChange?: (next: PlanDraftState) => void;
  onApprovePlan?: (submission: PlanApprovalSubmission) => void;
  approvingPlan?: boolean;
}) {
  const { spec, specDiff, specReady } = followState;
  const activePlan = !inspectMode ? pendingPlan ?? followState.pendingPlan : null;
  const showingPlanGate = Boolean(activePlan && !isRunning);

  return (
    <div
      data-follow="spec"
      className="flex h-full flex-col bg-[var(--color-surface-0)] p-2.5"
    >
      <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] shadow-2xl">
        {/* Document Header Bar */}
        <div className="flex shrink-0 items-center justify-between gap-2 border-b border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] px-4 py-2.5">
          <div className="flex min-w-0 items-center gap-2.5">
            <AgentAvatar agent="planner" size="sm" />
            <div className="min-w-0">
              <div className="flex items-center gap-2">
                <span className="truncate text-xs font-semibold text-[var(--color-text-primary)]">
                  {showingPlanGate ? "构建计划确认" : "方案规格书"}
                </span>
                {showingPlanGate ? (
                  <span className="inline-flex items-center gap-1 rounded-full border border-[var(--color-accent-border)] bg-[var(--color-accent-soft)] px-2 py-0.5 text-[10px] font-medium text-[var(--color-accent-text)]">
                    等待你的批准
                  </span>
                ) : specReady ? (
                  <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/15 px-2 py-0.5 text-[10px] font-medium text-emerald-300">
                    <CheckCircle2 className="h-2.5 w-2.5" aria-hidden="true" />
                    已生成
                  </span>
                ) : (
                  <span className="inline-flex items-center gap-1 rounded-full bg-[var(--color-accent-soft)] px-2 py-0.5 text-[10px] font-medium text-[var(--color-accent-text)]">
                    <Loader2 className="h-2.5 w-2.5 animate-spin" aria-hidden="true" />
                    规划中…
                  </span>
                )}
              </div>
            </div>
          </div>

          <div className="flex shrink-0 items-center gap-2">
            {(isRunning || showingPlanGate) && !inspectMode && <PhaseRibbon current="spec" />}
            {inspectMode && onExitInspect && (
              <button
                type="button"
                onClick={onExitInspect}
                className="rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2.5 py-1 text-xs font-medium text-[var(--color-text-primary)] transition-colors hover:bg-[var(--color-surface-3)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
              >
                返回面板
              </button>
            )}
          </div>
        </div>

        {/* Document Scroll Area */}
        <div
          className={
            showingPlanGate && activePlan
              ? "flex-1 overflow-y-auto"
              : "flex-1 overflow-y-auto px-6 py-6 sm:px-8"
          }
        >
          {showingPlanGate && activePlan ? (
            <PlanApprovalCard
              runId={activePlan.run_id}
              spec={activePlan.spec}
              plainChecks={activePlan.plain_checks ?? []}
              swatch={activePlan.swatch}
              concepts={activePlan.concepts}
              conceptsStatus={activePlan.concepts_status}
              isActive
              disabled={isRunning}
              submitting={approvingPlan}
              variant="canvas"
              draft={planDraft}
              onDraftChange={onPlanDraftChange}
              onApprove={(sub) => onApprovePlan?.(sub)}
            />
          ) : !specReady || !spec ? (
            <SpecSkeleton />
          ) : (
            <article className="mx-auto w-full max-w-3xl space-y-6">
              {/* Title & Overview */}
              <header className="space-y-2 border-b border-[var(--color-border-subtle)] pb-5">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="inline-flex items-center gap-1.5 text-[11px] font-medium text-[var(--color-accent-text)]">
                    <FileText className="h-3.5 w-3.5" aria-hidden="true" />
                    <span>Application Specification</span>
                  </div>
                  {(spec.theme?.preset ||
                    resolveThemeSwatchColor(spec.theme) ||
                    spec.ui?.archetype) && (
                    <div className="flex flex-wrap items-center gap-1.5">
                      {(spec.theme?.preset || resolveThemeSwatchColor(spec.theme)) && (
                        <span
                          translate="no"
                          title={
                            [
                              spec.theme?.preset && `preset: ${spec.theme.preset}`,
                              spec.theme?.accent && `accent: ${spec.theme.accent}`,
                              spec.theme?.font && `font: ${spec.theme.font}`,
                              spec.theme?.radius && `radius: ${spec.theme.radius}`,
                              spec.theme?.density && `density: ${spec.theme.density}`,
                            ]
                              .filter(Boolean)
                              .join(" · ") || undefined
                          }
                          className="inline-flex items-center gap-1.5 rounded-full border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2 py-0.5 text-[10.5px] text-[var(--color-text-secondary)]"
                        >
                          <span
                            className="h-2.5 w-2.5 shrink-0 rounded-full ring-1 ring-white/20"
                            style={{
                              backgroundColor: resolveThemeSwatchColor(spec.theme) ?? "#71717a",
                            }}
                            aria-hidden="true"
                          />
                          <span>
                            {themePresetLabel(spec.theme?.preset) || spec.theme?.accent?.trim()}
                          </span>
                        </span>
                      )}
                      {spec.ui?.archetype?.trim() && (
                        <span className="inline-flex items-center rounded-full border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2 py-0.5 text-[10.5px] text-[var(--color-text-secondary)]">
                          {archetypeLabel(spec.ui.archetype)}
                        </span>
                      )}
                    </div>
                  )}
                </div>
                <h2 className="text-xl font-semibold tracking-tight text-balance text-[var(--color-text-primary)]">
                  {spec.app_name || "应用方案规格"}
                </h2>
                {spec.ui?.tagline?.trim() && (
                  <p className="text-xs font-medium text-[var(--color-text-muted)]">
                    {spec.ui.tagline.trim()}
                  </p>
                )}
                {spec.summary && (
                  <p className="text-[13.5px] leading-relaxed text-[var(--color-text-secondary)]">
                    {spec.summary}
                  </p>
                )}
              </header>

              {/* Features Grid */}
              {spec.features && spec.features.length > 0 && (
                <section className="space-y-3">
                  <div className="flex items-center justify-between">
                    <h3 className="inline-flex items-center gap-1.5 text-xs font-semibold tracking-wide text-[var(--color-text-primary)]">
                      <Layers className="h-3.5 w-3.5 text-[var(--color-accent-text)]" aria-hidden="true" />
                      功能清单
                    </h3>
                    <span className="font-mono text-[11px] tabular-nums text-[var(--color-text-muted)]">
                      {spec.features.length} 项
                    </span>
                  </div>
                  <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                    {spec.features.map((feat, idx) => (
                      <div
                        key={feat.id || idx}
                        className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)]/60 p-3.5"
                      >
                        <div className="flex items-center gap-2">
                          <code
                            translate="no"
                            className="rounded bg-[var(--color-surface-0)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--color-accent-text)]"
                          >
                            {feat.id || `F${idx + 1}`}
                          </code>
                          <span className="truncate text-[13px] font-medium text-[var(--color-text-primary)]">
                            {feat.title}
                          </span>
                        </div>
                        {feat.desc && (
                          <p className="mt-1.5 text-xs leading-relaxed text-[var(--color-text-secondary)]">
                            {feat.desc}
                          </p>
                        )}
                      </div>
                    ))}
                  </div>
                </section>
              )}

              {/* Data Collections Table */}
              {spec.data && spec.data.length > 0 && (
                <section className="space-y-3">
                  <div className="flex items-center justify-between">
                    <h3 className="inline-flex items-center gap-1.5 text-xs font-semibold tracking-wide text-[var(--color-text-primary)]">
                      <Database className="h-3.5 w-3.5 text-emerald-400" aria-hidden="true" />
                      数据集合
                    </h3>
                    <span className="font-mono text-[11px] tabular-nums text-[var(--color-text-muted)]">
                      {spec.data.length} 个表
                    </span>
                  </div>
                  <div className="overflow-hidden rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)]">
                    <table className="w-full border-collapse text-left text-xs">
                      <thead>
                        <tr className="border-b border-[var(--color-border-subtle)] bg-[var(--color-surface-2)]/60 text-[11px] text-[var(--color-text-secondary)]">
                          <th className="w-40 px-3.5 py-2 font-medium">集合名</th>
                          <th className="px-3.5 py-2 font-medium">字段结构</th>
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-[var(--color-border-subtle)]">
                        {spec.data.map((coll, idx) => (
                          <tr key={coll.collection || idx}>
                            <td className="px-3.5 py-2.5 align-top">
                              <code
                                translate="no"
                                className="rounded bg-[var(--color-surface-2)] px-1.5 py-0.5 font-mono text-[11px] text-[var(--color-text-primary)]"
                              >
                                {coll.collection}
                              </code>
                            </td>
                            <td className="px-3.5 py-2.5 text-xs leading-relaxed text-[var(--color-text-secondary)]">
                              {renderCollectionFields(coll.fields)}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </section>
              )}

              {/* UI Architecture */}
              {spec.ui && (spec.ui.layout || spec.ui.style) && (
                <section className="space-y-3">
                  <h3 className="inline-flex items-center gap-1.5 text-xs font-semibold tracking-wide text-[var(--color-text-primary)]">
                    <Layout className="h-3.5 w-3.5 text-sky-400" aria-hidden="true" />
                    界面与交互规范
                  </h3>
                  <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                    {spec.ui.layout && (
                      <div className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] p-3.5">
                        <div className="text-[11px] font-medium text-[var(--color-text-muted)]">
                          布局结构
                        </div>
                        <p className="mt-1 text-xs leading-relaxed text-[var(--color-text-secondary)]">
                          {spec.ui.layout}
                        </p>
                      </div>
                    )}
                    {spec.ui.style && (
                      <div className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] p-3.5">
                        <div className="text-[11px] font-medium text-[var(--color-text-muted)]">
                          视觉风格
                        </div>
                        <p className="mt-1 text-xs leading-relaxed text-[var(--color-text-secondary)]">
                          {spec.ui.style}
                        </p>
                      </div>
                    )}
                  </div>
                </section>
              )}

              {/* Acceptance Checks */}
              {spec.acceptance_checks && spec.acceptance_checks.length > 0 && (
                <section className="space-y-3">
                  <div className="flex items-center justify-between">
                    <h3 className="inline-flex items-center gap-1.5 text-xs font-semibold tracking-wide text-[var(--color-text-primary)]">
                      <ListChecks className="h-3.5 w-3.5 text-amber-400" aria-hidden="true" />
                      自动验收检查列表
                    </h3>
                    <span className="font-mono text-[11px] tabular-nums text-[var(--color-text-muted)]">
                      {spec.acceptance_checks.length} 条检查
                    </span>
                  </div>
                  <div className="space-y-1.5">
                    {spec.acceptance_checks.map((chk, idx) => (
                      <div
                        key={chk.id || idx}
                        className="flex items-center justify-between gap-3 rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] px-3.5 py-2.5"
                      >
                        <div className="flex min-w-0 items-center gap-2.5">
                          <span className="font-mono text-[11px] tabular-nums text-[var(--color-text-muted)]">
                            {String(idx + 1).padStart(2, "0")}
                          </span>
                          <code
                            translate="no"
                            className="shrink-0 rounded bg-[var(--color-surface-2)] px-1.5 py-0.5 font-mono text-[11px] text-[var(--color-text-primary)]"
                          >
                            {chk.id}
                          </code>
                          <span className="truncate text-xs text-[var(--color-text-secondary)]">
                            {chk.desc || "交互与状态持久化断言"}
                          </span>
                        </div>
                        <span className="shrink-0 font-mono text-[10px] tabular-nums text-[var(--color-text-muted)]">
                          {chk.steps?.length ?? 0} 步
                        </span>
                      </div>
                    ))}
                  </div>
                </section>
              )}

              {/* Spec Diff */}
              {specDiff.length > 0 && (
                <section className="space-y-2">
                  <h3 className="text-xs font-semibold text-[var(--color-text-primary)]">
                    本次规格变更
                  </h3>
                  <div className="space-y-1 rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] p-3 font-mono text-[11px]">
                    {specDiff.map((line, idx) => {
                      const isAdd = line.startsWith("+");
                      const isDel = line.startsWith("-");
                      const isMod = line.startsWith("~");
                      return (
                        <div
                          key={idx}
                          className={`rounded px-2 py-0.5 ${
                            isAdd
                              ? "bg-emerald-500/10 text-emerald-300"
                              : isDel
                                ? "bg-rose-500/10 text-rose-300"
                                : isMod
                                  ? "bg-amber-500/10 text-amber-300"
                                  : "text-[var(--color-text-secondary)]"
                          }`}
                        >
                          {line}
                        </div>
                      );
                    })}
                  </div>
                </section>
              )}
            </article>
          )}
        </div>
      </div>
    </div>
  );
}

function FollowCodeView({
  followState,
  isRunning,
}: {
  followState: FollowAgentState;
  isRunning: boolean;
}) {
  const { liveFiles, liveFileOrder, activeFile, streamCode } = followState;
  const [pinnedFile, setPinnedFile] = useState<string | null>(null);

  // Reset manual tab pin when a fresh run clears live files or pinned file disappears
  useEffect(() => {
    if (liveFileOrder.length === 0) {
      setPinnedFile(null);
      return;
    }
    if (pinnedFile && !liveFiles[pinnedFile]) {
      setPinnedFile(null);
    }
  }, [liveFileOrder.length, liveFiles, pinnedFile]);

  const displayedPath =
    (pinnedFile && liveFiles[pinnedFile] ? pinnedFile : activeFile) ||
    streamCode?.file ||
    "index.html";
  const displayedLiveFile = liveFiles[displayedPath] ?? null;

  const rawContent = displayedLiveFile?.content ?? streamCode?.content ?? "";
  // Normalize CRLF and strip leading blank newline(s) emitted at the start of LLM code streams
  const content = rawContent.replace(/\r\n?/g, "\n").replace(/^\n+/, "");
  const file = displayedPath;
  const lang = detectLangFromFile(file);
  const isFileEnded = displayedLiveFile
    ? displayedLiveFile.status === "done"
    : Boolean(streamCode?.ended);
  const displayedTool = displayedLiveFile?.tool ?? streamCode?.tool ?? "";
  const displayedChars = displayedLiveFile?.chars ?? streamCode?.chars ?? 0;
  const displayedRate = displayedLiveFile?.charsPerSec ?? streamCode?.charsPerSec ?? 0;

  const showMultiFileTabs =
    liveFileOrder.length > 1 || (liveFileOrder.length === 1 && liveFileOrder[0] !== "index.html");

  // While streaming, only highlight up to the last newline so a line is never split mid-line
  // between Shiki HTML and the plain tail; once ended, highlight the entire document.
  const completeEnd = isFileEnded ? content.length : content.lastIndexOf("\n");
  const highlightTarget = completeEnd > 0 ? content.slice(0, completeEnd) : "";

  const [highlighted, setHighlighted] = useState<{ file: string; text: string; html: string }>({
    file: "",
    text: "",
    html: "",
  });
  const [autoScroll, setAutoScroll] = useState(true);
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const timerRef = useRef<number | null>(null);

  // Throttled lazy Shiki highlight so streaming stays responsive & always produces `.shiki`
  useEffect(() => {
    if (!highlightTarget) {
      setHighlighted({ file, text: "", html: "" });
      return;
    }

    let cancelled = false;
    const delay = isFileEnded ? 0 : 120;

    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
    }

    timerRef.current = window.setTimeout(() => {
      void highlightCodeToHtml(highlightTarget, lang)
        .then((html) => {
          if (!cancelled) {
            setHighlighted({ file, text: highlightTarget, html });
          }
        })
        .catch(() => {
          // Keep plain fallback cleanly if highlighter fails
        });
    }, delay);

    return () => {
      cancelled = true;
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current);
        timerRef.current = null;
      }
    };
  }, [file, highlightTarget, lang, isFileEnded]);

  // Auto-scroll to bottom as new code arrives (only when watching the live writing file)
  useEffect(() => {
    if (!autoScroll || isFileEnded) return;
    const el = scrollRef.current;
    if (!el) return;
    el.scrollTop = el.scrollHeight;
  }, [content.length, highlighted.html, autoScroll, isFileEnded, file]);

  function handleScroll() {
    const el = scrollRef.current;
    if (!el) return;
    const distanceFromBottom = el.scrollHeight - el.scrollTop - el.clientHeight;
    if (distanceFromBottom > 56 && autoScroll) {
      setAutoScroll(false);
    } else if (distanceFromBottom <= 24 && !autoScroll) {
      setAutoScroll(true);
    }
  }

  const lineCount = content ? content.split("\n").length : 0;
  const hasPrefixMatch =
    highlighted.file === file &&
    Boolean(highlighted.html) &&
    Boolean(highlighted.text) &&
    content.startsWith(highlighted.text) &&
    (content.length === highlighted.text.length || content[highlighted.text.length] === "\n");

  const highlightedLineCount = hasPrefixMatch ? highlighted.text.split("\n").length : 0;
  const rawTail = hasPrefixMatch ? content.slice(highlighted.text.length) : "";
  const tailLines =
    hasPrefixMatch && rawTail.length > 0
      ? (rawTail.startsWith("\n") ? rawTail.slice(1) : rawTail).split("\n")
      : [];
  const fallbackLines = !hasPrefixMatch && content ? content.split("\n") : [];

  return (
    <div
      data-follow="code"
      className="flex h-full flex-col bg-[var(--color-surface-0)] p-2.5"
    >
      <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-code-bg)] shadow-2xl">
        {/* Streaming Code Top Bar */}
        <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] px-4 py-2">
          <div className="flex min-w-0 items-center gap-2.5">
            <AgentAvatar agent="engineer" size="sm" />
            <div className="flex min-w-0 items-center gap-2">
              <FileCode2 className="h-3.5 w-3.5 shrink-0 text-[var(--color-accent-text)]" aria-hidden="true" />
              <code
                translate="no"
                className="truncate font-mono text-xs font-medium text-[var(--color-text-primary)]"
              >
                {file}
              </code>
              {displayedTool && (
                <span className="rounded bg-[var(--color-surface-2)] px-1.5 py-0.5 text-[10px] text-[var(--color-text-secondary)]">
                  {toolLabel(displayedTool)}
                </span>
              )}
              {!isFileEnded && (displayedLiveFile || streamCode) && (
                <span className="inline-flex items-center gap-1 rounded-full bg-[var(--color-accent-soft)] px-2 py-0.5 text-[10px] font-medium text-[var(--color-accent-text)]">
                  <Loader2 className="h-2.5 w-2.5 animate-spin" aria-hidden="true" />
                  实时写入中…
                </span>
              )}
            </div>
          </div>

          <div className="flex shrink-0 items-center gap-2.5">
            {(displayedLiveFile || streamCode) && (
              <div className="flex items-center gap-2 font-mono text-[11px] tabular-nums text-[var(--color-text-secondary)]">
                <span>{formatNumber(displayedChars)} chars</span>
                <span className="text-[var(--color-text-muted)]">·</span>
                <span>{lineCount} 行</span>
                {displayedRate > 0 && (
                  <>
                    <span className="text-[var(--color-text-muted)]">·</span>
                    <span className="text-emerald-400">
                      {formatNumber(displayedRate)} chars/s
                    </span>
                  </>
                )}
              </div>
            )}

            {isRunning && <PhaseRibbon current="code" />}
          </div>
        </div>

        {/* Multi-file Live Tabs / Pills Strip */}
        {showMultiFileTabs && (
          <div
            role="tablist"
            aria-label="实时生成文件列表"
            className="flex shrink-0 items-center gap-1.5 overflow-x-auto border-b border-[var(--color-border-subtle)] bg-[var(--color-surface-1)]/80 px-3 py-1.5"
          >
            {liveFileOrder.map((path) => {
              const item = liveFiles[path];
              if (!item) return null;
              const isSelected = path === displayedPath;
              const isWriting = item.status === "writing";
              return (
                <button
                  key={path}
                  type="button"
                  role="tab"
                  aria-selected={isSelected}
                  onClick={() => {
                    // Clicking the currently writing file returns to auto-follow mode
                    if (path === activeFile) {
                      setPinnedFile(null);
                      setAutoScroll(true);
                    } else {
                      setPinnedFile(path);
                      setAutoScroll(false);
                    }
                  }}
                  title={`${path} (${formatNumber(item.chars)} chars)`}
                  className={`inline-flex shrink-0 items-center gap-1.5 rounded-full border px-2.5 py-0.5 font-mono text-[11px] transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] ${
                    isSelected
                      ? "border-[var(--color-accent-border)] bg-[var(--color-accent-soft)] text-[var(--color-accent-text)]"
                      : "border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] text-[var(--color-text-secondary)] hover:border-[var(--color-border-strong)] hover:text-[var(--color-text-primary)]"
                  }`}
                >
                  <span translate="no">{path}</span>
                  {isWriting ? (
                    <span className="inline-flex items-center gap-1 font-sans text-[10px] text-[var(--color-accent-text)]">
                      <span
                        className="h-1.5 w-1.5 animate-pulse rounded-full bg-[var(--color-accent)]"
                        aria-hidden="true"
                      />
                      实时写入中…
                    </span>
                  ) : (
                    <Check className="h-3 w-3 text-emerald-400" aria-hidden="true" />
                  )}
                </button>
              );
            })}
          </div>
        )}

        {/* Full-Height Highlighted Stream Body */}
        <div className="relative min-h-0 flex-1">
          <div
            ref={scrollRef}
            onScroll={handleScroll}
            data-stream-code=""
            data-file={file}
            data-chars={displayedChars}
            className={`shiki-code-host h-full overflow-auto bg-[var(--color-code-bg)] ${
              tailLines.length > 0 ? "shiki-stream-open" : ""
            }`}
          >
            {!content ? (
              <div className="flex h-full flex-col items-center justify-center px-6 text-center">
                <div className="flex h-10 w-10 items-center justify-center rounded-2xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] text-[var(--color-accent-text)]">
                  <Code2 className="h-5 w-5" aria-hidden="true" />
                </div>
                <p className="mt-3 text-sm font-medium text-[var(--color-text-primary)]">
                  Alex 正在构思并准备写入 {file}…
                </p>
                <p className="mt-1 text-xs text-[var(--color-text-muted)]">
                  代码流开始后将在此实时高亮展示
                </p>
              </div>
            ) : hasPrefixMatch ? (
              <div className="min-w-fit">
                <div dangerouslySetInnerHTML={{ __html: highlighted.html }} />
                {tailLines.length > 0 && (
                  <div className="pb-3 font-mono text-[var(--color-text-secondary)]">
                    {tailLines.map((line, idx) => (
                      <div key={idx} className="shiki-tail-line">
                        <span className="shiki-tail-gutter" aria-hidden="true">
                          {highlightedLineCount + idx + 1}
                        </span>
                        <span>{line || " "}</span>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            ) : (
              <div className="min-w-fit py-3 font-mono text-[var(--color-text-primary)]">
                {fallbackLines.map((line, idx) => (
                  <div key={idx} className="shiki-tail-line">
                    <span className="shiki-tail-gutter" aria-hidden="true">
                      {idx + 1}
                    </span>
                    <span>{line || " "}</span>
                  </div>
                ))}
              </div>
            )}
          </div>

          {!autoScroll && content && !isFileEnded && (
            <button
              type="button"
              onClick={() => {
                setAutoScroll(true);
                const el = scrollRef.current;
                if (el) el.scrollTop = el.scrollHeight;
              }}
              className="absolute right-4 bottom-4 inline-flex items-center gap-1.5 rounded-full border border-[var(--color-border-strong)] bg-[var(--color-surface-2)]/95 px-3 py-1.5 text-xs font-medium text-[var(--color-text-primary)] shadow-xl backdrop-blur-xs transition-colors hover:bg-[var(--color-surface-3)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
            >
              <ArrowDown className="h-3.5 w-3.5" aria-hidden="true" />
              回到最新代码
            </button>
          )}
        </div>
      </div>
    </div>
  );
}

function FollowVerifyView({
  followState,
  isRunning,
}: {
  followState: FollowAgentState;
  isRunning: boolean;
}) {
  const { verify, compileMs } = followState;
  const compileInfo = formatCompileMs(compileMs);

  return (
    <div
      data-follow="verify"
      className="flex h-full flex-col bg-[var(--color-surface-0)] p-2.5"
    >
      <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] shadow-2xl">
        {/* Top Bar */}
        <div className="flex shrink-0 items-center justify-between gap-2 border-b border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] px-4 py-2.5">
          <div className="flex min-w-0 items-center gap-2.5">
            <AgentAvatar agent="verifier" size="sm" />
            <div className="flex items-center gap-2">
              <span className="text-xs font-semibold text-[var(--color-text-primary)]">
                自动验收进度
              </span>
              {verify.totalCount > 0 && (
                <span className="rounded-full bg-[var(--color-surface-2)] px-2 py-0.5 font-mono text-[11px] tabular-nums text-[var(--color-text-secondary)]">
                  {verify.passedCount}/{verify.totalCount}
                </span>
              )}
              {compileInfo && (
                <span
                  title={compileInfo.detail}
                  className="inline-flex items-center gap-1 rounded-full border border-emerald-500/20 bg-emerald-500/10 px-2 py-0.5 font-mono text-[10px] tabular-nums text-emerald-300"
                >
                  <Zap className="h-2.5 w-2.5" aria-hidden="true" />
                  {compileInfo.label}
                </span>
              )}
            </div>
          </div>
          {isRunning && <PhaseRibbon current="verify" />}
        </div>

        {/* Body */}
        <div className="flex-1 overflow-y-auto px-6 py-6 sm:px-8">
          <div className="mx-auto w-full max-w-3xl space-y-5">
            {/* 1. Static esbuild check card */}
            <div className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] p-4">
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2.5">
                  {verify.staticCheckStatus === "running" ? (
                    <Loader2 className="h-4 w-4 animate-spin text-[var(--color-accent-text)]" aria-hidden="true" />
                  ) : verify.staticCheckStatus === "pass" ? (
                    <CheckCircle2 className="h-4 w-4 text-emerald-400" aria-hidden="true" />
                  ) : verify.staticCheckStatus === "warn" ? (
                    <AlertTriangle className="h-4 w-4 text-amber-400" aria-hidden="true" />
                  ) : (
                    <Clock className="h-4 w-4 text-[var(--color-text-muted)]" aria-hidden="true" />
                  )}
                  <div>
                    <h3 className="text-xs font-semibold text-[var(--color-text-primary)]">
                      静态语法与标记检查 (esbuild)
                    </h3>
                    <p className="text-[11px] text-[var(--color-text-muted)]">
                      检查脚本语法、DOM 挂载与必需的 testid 标记
                    </p>
                  </div>
                </div>

                <span
                  className={`rounded-full px-2.5 py-0.5 text-[11px] font-medium ${
                    verify.staticCheckStatus === "pass"
                      ? "bg-emerald-500/15 text-emerald-300"
                      : verify.staticCheckStatus === "warn"
                        ? "bg-amber-500/15 text-amber-300"
                        : verify.staticCheckStatus === "running"
                          ? "bg-[var(--color-accent-soft)] text-[var(--color-accent-text)]"
                          : "bg-[var(--color-surface-2)] text-[var(--color-text-muted)]"
                  }`}
                >
                  {verify.staticCheckStatus === "pass"
                    ? "通过 · 0 问题"
                    : verify.staticCheckStatus === "warn"
                      ? `发现 ${verify.staticIssues.length} 个问题`
                      : verify.staticCheckStatus === "running"
                        ? "检查中…"
                        : "等待执行"}
                </span>
              </div>

              {verify.staticIssues.length > 0 && (
                <div className="mt-3 space-y-1.5 border-t border-[var(--color-border-subtle)] pt-3">
                  {verify.staticIssues.map((issue, idx) => (
                    <div
                      key={idx}
                      className="flex items-start justify-between gap-2 rounded-lg bg-amber-500/10 px-3 py-2 text-xs text-amber-200"
                    >
                      <div className="min-w-0">
                        <code
                          translate="no"
                          className="mr-1.5 rounded bg-amber-500/20 px-1.5 py-0.5 font-mono text-[10px] text-amber-100"
                        >
                          {issue.rule}
                        </code>
                        <span>{issue.message}</span>
                      </div>
                      {issue.line > 0 && (
                        <span className="shrink-0 font-mono text-[11px] tabular-nums text-amber-300">
                          L{issue.line}:{issue.col}
                        </span>
                      )}
                    </div>
                  ))}
                </div>
              )}
            </div>

            {/* 2. Headless Chrome Acceptance Checks Table */}
            <div className="overflow-hidden rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)]">
              <div className="flex items-center justify-between gap-2 border-b border-[var(--color-border-subtle)] px-4 py-3">
                <div className="flex items-center gap-2">
                  <ShieldCheck className="h-4 w-4 text-emerald-400" aria-hidden="true" />
                  <h3 className="text-xs font-semibold text-[var(--color-text-primary)]">
                    无头 Chrome 端到端验收
                  </h3>
                </div>
                <div className="flex items-center gap-2 text-[11px]">
                  {verify.ms !== undefined && verify.ms > 0 && (
                    <span className="font-mono tabular-nums text-[var(--color-text-muted)]">
                      {formatDurationMs(verify.ms)}
                    </span>
                  )}
                  <span
                    className={`rounded-full px-2 py-0.5 text-[10px] font-medium ${
                      verify.runtimeStatus === "pass"
                        ? "bg-emerald-500/15 text-emerald-300"
                        : verify.runtimeStatus === "fail"
                          ? "bg-rose-500/15 text-rose-300"
                          : verify.runtimeStatus === "running"
                            ? "bg-[var(--color-accent-soft)] text-[var(--color-accent-text)]"
                            : "bg-[var(--color-surface-2)] text-[var(--color-text-muted)]"
                    }`}
                  >
                    {verify.runtimeStatus === "pass"
                      ? "全部通过"
                      : verify.runtimeStatus === "fail"
                        ? "存在未通过项"
                        : verify.runtimeStatus === "running"
                          ? "浏览器执行中…"
                          : "等待静态检查"}
                  </span>
                </div>
              </div>

              {verify.checks.length === 0 ? (
                <div className="flex items-center gap-2 px-4 py-6 text-xs text-[var(--color-text-muted)]">
                  {verify.runtimeStatus === "running" ? (
                    <>
                      <Loader2 className="h-3.5 w-3.5 animate-spin text-[var(--color-accent-text)]" aria-hidden="true" />
                      <span>正在启动无头浏览器执行交互与持久化验证…</span>
                    </>
                  ) : (
                    <>
                      <Sparkles className="h-3.5 w-3.5" aria-hidden="true" />
                      <span>准备执行首屏渲染与交互验收</span>
                    </>
                  )}
                </div>
              ) : (
                <div className="divide-y divide-[var(--color-border-subtle)]">
                  {verify.checks.map((chk) => (
                    <div key={chk.id} className="px-4 py-3">
                      <div className="flex items-center justify-between gap-3">
                        <div className="flex min-w-0 items-center gap-2.5">
                          {chk.status === "pass" ? (
                            <CheckCircle2 className="h-4 w-4 shrink-0 text-emerald-400" aria-hidden="true" />
                          ) : chk.status === "fail" ? (
                            <XCircle className="h-4 w-4 shrink-0 text-rose-400" aria-hidden="true" />
                          ) : chk.status === "running" ? (
                            <Loader2 className="h-4 w-4 shrink-0 animate-spin text-[var(--color-accent-text)]" aria-hidden="true" />
                          ) : (
                            <Clock className="h-4 w-4 shrink-0 text-[var(--color-text-muted)]" aria-hidden="true" />
                          )}
                          <code
                            translate="no"
                            className="shrink-0 rounded bg-[var(--color-surface-2)] px-1.5 py-0.5 font-mono text-[11px] text-[var(--color-text-primary)]"
                          >
                            {chk.id}
                          </code>
                          <span className="truncate text-xs text-[var(--color-text-secondary)]">
                            {chk.desc}
                          </span>
                        </div>

                        <span
                          className={`shrink-0 rounded-full px-2 py-0.5 font-mono text-[10px] font-medium ${
                            chk.status === "pass"
                              ? "bg-emerald-500/15 text-emerald-300"
                              : chk.status === "fail"
                                ? "bg-rose-500/15 text-rose-300"
                                : chk.status === "running"
                                  ? "bg-[var(--color-accent-soft)] text-[var(--color-accent-text)]"
                                  : "bg-[var(--color-surface-2)] text-[var(--color-text-muted)]"
                          }`}
                        >
                          {chk.status === "pass"
                            ? "✓ 通过"
                            : chk.status === "fail"
                              ? `✗ 失败${chk.failedStep !== undefined ? ` #${chk.failedStep + 1}` : ""}`
                              : chk.status === "running"
                                ? "进行中…"
                                : "等待中"}
                        </span>
                      </div>
                      {chk.status === "fail" && chk.reason && (
                        <p className="mt-1.5 pl-6.5 text-xs text-rose-300">{chk.reason}</p>
                      )}
                    </div>
                  ))}
                </div>
              )}
            </div>

            {/* 3. Load Diagnostics (when returned) */}
            {verify.load && (
              <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-4">
                <div className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] p-3">
                  <div className="text-[11px] text-[var(--color-text-muted)]">首屏渲染</div>
                  <div
                    className={`mt-1 text-xs font-semibold ${
                      verify.load.blank ? "text-rose-400" : "text-emerald-400"
                    }`}
                  >
                    {verify.load.blank ? "白屏异常" : "正常渲染"}
                  </div>
                </div>
                <div className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] p-3">
                  <div className="text-[11px] text-[var(--color-text-muted)]">可见字符</div>
                  <div className="mt-1 font-mono text-xs font-semibold tabular-nums text-[var(--color-text-primary)]">
                    {formatNumber(verify.load.visible_chars)}
                  </div>
                </div>
                <div className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] p-3">
                  <div className="text-[11px] text-[var(--color-text-muted)]">运行时错误</div>
                  <div
                    className={`mt-1 font-mono text-xs font-semibold tabular-nums ${
                      verify.load.error_count > 0 ? "text-rose-400" : "text-emerald-400"
                    }`}
                  >
                    {verify.load.error_count}
                  </div>
                </div>
                <div className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] p-3">
                  <div className="text-[11px] text-[var(--color-text-muted)]">缺失标记</div>
                  <div
                    className={`mt-1 font-mono text-xs font-semibold tabular-nums ${
                      (verify.load.missing_testids?.length ?? 0) > 0
                        ? "text-amber-400"
                        : "text-emerald-400"
                    }`}
                  >
                    {verify.load.missing_testids?.length ?? 0}
                  </div>
                </div>
              </div>
            )}

            {/* 4. Repair Briefs if entering self-repair loop */}
            {verify.fixBriefs.length > 0 && (
              <div className="rounded-xl border border-amber-500/25 bg-amber-500/8 p-4">
                <div className="flex items-center gap-2 text-xs font-semibold text-amber-200">
                  <Wrench className="h-3.5 w-3.5 text-amber-400" aria-hidden="true" />
                  <span>{verify.fixBriefs[verify.fixBriefs.length - 1].title}</span>
                </div>
                {verify.fixBriefs[verify.fixBriefs.length - 1].body && (
                  <pre className="mt-2 max-h-36 overflow-auto whitespace-pre-wrap break-words rounded-lg bg-[var(--color-surface-0)] p-2.5 font-mono text-[11px] leading-relaxed text-[var(--color-text-secondary)]">
                    {verify.fixBriefs[verify.fixBriefs.length - 1].body}
                  </pre>
                )}
              </div>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}

export function FollowAgentCanvas({
  followState,
  isRunning,
  inspectMode = false,
  onExitInspect,
  pendingPlan = null,
  planDraft = null,
  onPlanDraftChange,
  onApprovePlan,
  approvingPlan = false,
}: FollowAgentCanvasProps) {
  if (inspectMode || followState.phase === "spec") {
    return (
      <FollowSpecView
        followState={followState}
        isRunning={isRunning}
        inspectMode={inspectMode}
        onExitInspect={onExitInspect}
        pendingPlan={pendingPlan}
        planDraft={planDraft}
        onPlanDraftChange={onPlanDraftChange}
        onApprovePlan={onApprovePlan}
        approvingPlan={approvingPlan}
      />
    );
  }

  if (followState.phase === "code") {
    return <FollowCodeView followState={followState} isRunning={isRunning} />;
  }

  return <FollowVerifyView followState={followState} isRunning={isRunning} />;
}
