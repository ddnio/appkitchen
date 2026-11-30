import { useEffect, useMemo, useRef, useState } from "react";
import {
  AlertTriangle,
  ArrowUpRight,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Code2,
  FileDiff,
  HelpCircle,
  Loader2,
  RotateCcw,
  ShieldCheck,
  Sparkles,
  Square,
  Wrench,
  XCircle,
  Zap,
} from "lucide-react";
import type {
  CompileMsInfo,
  PendingClarify,
  PendingPlan,
  Spec,
  Suggestion,
  VersionMeta,
} from "../../types";
import {
  agentMeta,
  archetypeLabel,
  fileActionVerb,
  formatClockTime,
  formatCompileMs,
  formatDurationMs,
  formatNumber,
  resolveThemeSwatchColor,
  routeLabel,
  sourceLabel,
  themePresetLabel,
  toolLabel,
} from "../../utils/format";
import {
  groupTimelineBlocks,
  isCodeWriteTool,
  looksLikeRawJson,
  type AgentActivityBlock,
  type AgentNote,
  type ClarifyBlock,
  type SpecDiffBlock,
  type TextMessageBlock,
  type TimelineGroupItem,
  type TimelineRun,
  type VersionResultBlock,
} from "../../utils/timeline";
import { AgentAvatar } from "../AgentAvatar";
import {
  PlanApprovalCard,
  type PlanApprovalSubmission,
  type PlanDraftState,
} from "./PlanApprovalCard";

export interface RestoreTimelineItem {
  versionN: number;
  fromVersionN: number;
  createdAt: string;
}

export function formatRunCostLabel(costPoints?: number): string | null {
  if (typeof costPoints !== "number" || !Number.isInteger(costPoints) || costPoints <= 0) {
    return null;
  }
  return `本次消耗 ${costPoints} 积分`;
}

interface EventTimelineProps {
  runs: TimelineRun[];
  versions: VersionMeta[];
  restoreItems: RestoreTimelineItem[];
  pendingClarify: PendingClarify | null;
  pendingPlan?: PendingPlan | null;
  planDraft?: PlanDraftState | null;
  approvedPlanSpecs?: Record<string, Spec>;
  currentSpec?: Spec | null;
  onPlanDraftChange?: (next: PlanDraftState) => void;
  onApprovePlan?: (submission: PlanApprovalSubmission) => void;
  approvingPlan?: boolean;
  isRunning: boolean;
  onSelectVersion: (n: number, switchTab?: "preview" | "report") => void;
  onSelectChip: (chip: Suggestion) => void;
  onSubmitClarify: (answers: Record<string, number>) => void;
  onRetryPrompt: (message: string) => void;
  onInspectSpec?: (spec: Spec, diff: string[]) => void;
  onResumeFollow?: () => void;
}

function CollapsibleNoteRow({ note }: { note: AgentNote }) {
  const [open, setOpen] = useState(false);

  if (note.kind === "compile_fix") {
    return (
      <div className="rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)]/80 px-2.5 py-1.5 text-[11px]">
        <button
          type="button"
          onClick={() => note.body && setOpen((p) => !p)}
          aria-expanded={open}
          className="flex w-full items-center justify-between gap-2 text-left text-[var(--color-text-secondary)] transition-colors hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
        >
          <span className="flex min-w-0 items-center gap-1.5">
            <Wrench className="h-3 w-3 shrink-0 text-[var(--color-accent-text)]/80" aria-hidden="true" />
            <span className="truncate">{note.title}</span>
          </span>
          {note.body && (
            <span className="inline-flex shrink-0 items-center gap-0.5 text-[10px] text-[var(--color-text-muted)]">
              {open ? "收起详情" : "展开详情"}
              {open ? (
                <ChevronDown className="h-3 w-3" aria-hidden="true" />
              ) : (
                <ChevronRight className="h-3 w-3" aria-hidden="true" />
              )}
            </span>
          )}
        </button>
        {open && note.body && (
          <pre className="mt-1.5 max-h-32 overflow-auto whitespace-pre-wrap break-words rounded bg-[var(--color-surface-0)] p-2 font-mono text-[10px] leading-relaxed text-[var(--color-text-muted)]">
            {note.body}
          </pre>
        )}
      </div>
    );
  }

  if (note.willRetry) {
    return (
      <div className="rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] px-2.5 py-1.5 text-[11px]">
        <button
          type="button"
          onClick={() => setOpen((p) => !p)}
          aria-expanded={open}
          className="flex w-full items-center justify-between gap-2 text-left text-[var(--color-text-secondary)] transition-colors hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
        >
          <span className="flex min-w-0 items-center gap-1.5">
            <AlertTriangle className="h-3 w-3 shrink-0 text-amber-400/85" aria-hidden="true" />
            <span className="truncate">{note.title}</span>
          </span>
          {note.body && (
            <span className="inline-flex shrink-0 items-center gap-0.5 text-[10px] text-[var(--color-text-muted)]">
              {open ? "收起详情" : "展开详情"}
              {open ? (
                <ChevronDown className="h-3 w-3" aria-hidden="true" />
              ) : (
                <ChevronRight className="h-3 w-3" aria-hidden="true" />
              )}
            </span>
          )}
        </button>
        {open && note.body && (
          <pre className="mt-1.5 max-h-32 overflow-auto whitespace-pre-wrap break-words rounded bg-[var(--color-surface-0)] p-2 font-mono text-[10px] leading-relaxed text-[var(--color-text-secondary)]">
            {note.body}
          </pre>
        )}
      </div>
    );
  }

  return (
    <div
      className={`rounded-lg border px-2.5 py-2 text-[11px] ${
        note.type === "error"
          ? "border-rose-500/30 bg-rose-500/10 text-rose-200"
          : note.type === "warn"
            ? "border-amber-500/25 bg-amber-500/10 text-amber-200"
            : "border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] text-[var(--color-text-primary)]"
      }`}
    >
      <div className="font-medium">{note.title}</div>
      {note.body && (
        <pre className="mt-1 max-h-28 overflow-auto whitespace-pre-wrap break-words font-mono text-[10px] opacity-85">
          {note.body}
        </pre>
      )}
    </div>
  );
}

function CollapsedRetrySummaryRow({
  retryNotes,
  supersededTools,
}: {
  retryNotes: AgentNote[];
  supersededTools: Array<{ id: string; file?: string; tool: string }>;
}) {
  const [open, setOpen] = useState(false);
  const retryCount = Math.max(retryNotes.length, supersededTools.length > 0 ? 1 : 0);
  const latestNote = retryNotes[retryNotes.length - 1];
  const hasDetailBody =
    retryNotes.some((n) => Boolean(n.body?.trim())) || supersededTools.length > 0;

  const summaryLabel =
    retryCount <= 1 && latestNote && supersededTools.length === 0
      ? latestNote.title
      : latestNote
        ? `已自动重试 ${retryCount} 次 · ${latestNote.title}`
        : `已自动重试 ${retryCount} 次`;

  return (
    <div className="rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)]/80 px-2.5 py-1.5 text-[11px]">
      <button
        type="button"
        onClick={() => hasDetailBody && setOpen((p) => !p)}
        aria-expanded={open}
        className="flex w-full items-center justify-between gap-2 text-left text-[var(--color-text-muted)] transition-colors hover:text-[var(--color-text-secondary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
      >
        <span className="flex min-w-0 items-center gap-1.5">
          <RotateCcw className="h-3 w-3 shrink-0 text-[var(--color-text-muted)]" aria-hidden="true" />
          <span className="truncate">{summaryLabel}</span>
        </span>
        {hasDetailBody && (
          <span className="inline-flex shrink-0 items-center gap-0.5 text-[10px] text-[var(--color-text-muted)]">
            {open ? "收起详情" : "展开详情"}
            {open ? (
              <ChevronDown className="h-3 w-3" aria-hidden="true" />
            ) : (
              <ChevronRight className="h-3 w-3" aria-hidden="true" />
            )}
          </span>
        )}
      </button>
      {open && hasDetailBody && (
        <div className="mt-1.5 space-y-1.5 border-t border-[var(--color-border-subtle)] pt-1.5 text-[10.5px] text-[var(--color-text-secondary)]">
          {retryNotes.map((note, idx) => (
            <div key={idx} className="space-y-0.5">
              <div className="font-medium text-[var(--color-text-secondary)]">{note.title}</div>
              {note.body && (
                <pre className="max-h-28 overflow-auto whitespace-pre-wrap break-words rounded bg-[var(--color-surface-0)] p-1.5 font-mono text-[10px] leading-relaxed text-[var(--color-text-muted)]">
                  {note.body}
                </pre>
              )}
            </div>
          ))}
          {supersededTools.length > 0 && (
            <div className="text-[10px] text-[var(--color-text-muted)]">
              已折叠 {supersededTools.length} 条未生效的中间尝试记录
            </div>
          )}
        </div>
      )}
    </div>
  );
}

/**
 * Collapsible steps body for an AgentActivityBlock (rendered INSIDE the grouped agent container,
 * without duplicating the avatar/name header).
 * Product restraint: model name is kept strictly inside expanded details, never on outer role row.
 */
function AgentActivityBody({
  block,
  suppressSummary,
  runFailed,
  onResumeFollow,
}: {
  block: AgentActivityBlock;
  suppressSummary: boolean;
  runFailed: boolean;
  onResumeFollow?: () => void;
}) {
  const [expanded, setExpanded] = useState(false);

  const activeTools = block.tools.filter((t) => !t.superseded);
  const supersededTools = block.tools.filter((t) => t.superseded);
  const effectiveTools = activeTools.length > 0 ? activeTools : block.tools;

  const stepCount =
    (block.routeDecision ? 1 : 0) +
    effectiveTools.length +
    block.notes.length +
    (effectiveTools.length === 0 && !block.routeDecision ? 1 : 0);

  const safeSummary =
    !suppressSummary && block.summary && !looksLikeRawJson(block.summary)
      ? block.summary
      : undefined;

  const hasDetails =
    Boolean(block.routeDecision) ||
    block.tools.length > 0 ||
    block.notes.length > 0 ||
    Boolean(safeSummary) ||
    Boolean(block.model);

  const retryNotes = block.notes.filter(
    (n) => n.willRetry || (!runFailed && n.type === "error")
  );
  const fatalNotes = runFailed
    ? block.notes.filter((n) => !n.willRetry && n.type === "error")
    : [];
  const infoNotes = block.notes.filter((n) => !n.willRetry && n.type !== "error");

  const activeTool = activeTools.find((t) => !t.ended);
  const activeCodeWriteTools = activeTools.filter((t) => isCodeWriteTool(t.tool));
  const supersededCodeWriteTools = supersededTools.filter((t) => isCodeWriteTool(t.tool));
  const showFileRows = block.agent === "engineer" && activeCodeWriteTools.length > 0 && !expanded;
  const showTerminalError = block.status === "error" && runFailed;

  // If this entire block only represents a superseded intermediate retry attempt
  // (no active tools, no route decision, no fatal terminal error, no summary), render a single compact muted line.
  const isPureSupersededRetry =
    !showTerminalError &&
    block.status !== "running" &&
    block.status !== "stopped" &&
    !block.routeDecision &&
    !safeSummary &&
    activeTools.length === 0 &&
    fatalNotes.length === 0 &&
    infoNotes.length === 0 &&
    (retryNotes.length > 0 || supersededCodeWriteTools.length > 0);

  if (isPureSupersededRetry) {
    return (
      <CollapsedRetrySummaryRow
        retryNotes={retryNotes}
        supersededTools={supersededCodeWriteTools}
      />
    );
  }

  return (
    <div className="space-y-1.5">
      <button
        type="button"
        onClick={() => hasDetails && setExpanded((prev) => !prev)}
        aria-expanded={expanded}
        className="group inline-flex items-center gap-1.5 rounded-md py-0.5 text-xs text-[var(--color-text-secondary)] transition-colors hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
      >
        {block.status === "running" ? (
          <Loader2 className="h-3.5 w-3.5 animate-spin text-[var(--color-accent-text)]" aria-hidden="true" />
        ) : showTerminalError ? (
          <XCircle className="h-3.5 w-3.5 text-rose-400" aria-hidden="true" />
        ) : block.status === "stopped" ? (
          <Square className="h-3 w-3 text-[var(--color-text-muted)]" aria-hidden="true" />
        ) : (
          <CheckCircle2
            className="h-3.5 w-3.5 text-[var(--color-text-muted)] group-hover:text-[var(--color-text-secondary)]"
            aria-hidden="true"
          />
        )}
        <span className={block.status === "stopped" ? "text-[var(--color-text-muted)]" : undefined}>
          {block.status === "running"
            ? activeTool
              ? `${toolLabel(activeTool.tool)}${activeTool.file ? ` · ${activeTool.file}` : ""}…`
              : "正在处理…"
            : showTerminalError
              ? "处理遇到问题"
              : block.status === "stopped"
                ? "已停止"
                : activeCodeWriteTools.length > 1
                  ? `已处理 ${activeCodeWriteTools.length} 个文件`
                  : `已处理 ${stepCount} 步`}
        </span>
        {hasDetails &&
          (expanded ? (
            <ChevronDown className="h-3.5 w-3.5 text-[var(--color-text-muted)]" aria-hidden="true" />
          ) : (
            <ChevronRight className="h-3.5 w-3.5 text-[var(--color-text-muted)]" aria-hidden="true" />
          ))}
      </button>

      {/* Clean per-file written/edited rows for Alex (zero raw code walls or superseded 0-line noise) */}
      {showFileRows && (
        <div className="space-y-1">
          {activeCodeWriteTools.map((tool) => {
            const targetFile = tool.file || "index.html";
            const verb = fileActionVerb(tool.tool);
            const resultLines =
              tool.result && typeof tool.result.lines === "number" ? tool.result.lines : null;
            const isWriting = !tool.ended;
            return (
              <button
                key={tool.id}
                type="button"
                onClick={() => onResumeFollow?.()}
                className="flex w-full items-center justify-between gap-2 rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] px-2.5 py-1.5 text-left text-xs transition-colors hover:border-[var(--color-border-strong)] hover:bg-[var(--color-surface-2)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
              >
                <span className="flex min-w-0 items-center gap-1.5 text-[var(--color-text-primary)]">
                  <Code2
                    className={`h-3.5 w-3.5 shrink-0 ${
                      isWriting ? "text-[var(--color-accent-text)]" : "text-[var(--color-text-muted)]"
                    }`}
                    aria-hidden="true"
                  />
                  <span className="truncate">
                    <span className="text-[var(--color-text-secondary)]">{verb} </span>
                    <code translate="no" className="font-mono text-[11px]">
                      {targetFile}
                    </code>
                  </span>
                </span>
                <span className="flex shrink-0 items-center gap-1.5 font-mono text-[10.5px] tabular-nums text-[var(--color-text-secondary)]">
                  {resultLines !== null ? (
                    <span>{resultLines} 行</span>
                  ) : tool.argsLength > 0 ? (
                    <span>{formatNumber(tool.argsLength)} chars</span>
                  ) : null}
                  {isWriting ? (
                    <Loader2 className="h-3 w-3 animate-spin text-[var(--color-accent-text)]" aria-hidden="true" />
                  ) : tool.ok === false ? (
                    <XCircle className="h-3 w-3 text-rose-400" aria-hidden="true" />
                  ) : (
                    <CheckCircle2 className="h-3 w-3 text-emerald-400" aria-hidden="true" />
                  )}
                </span>
              </button>
            );
          })}
        </div>
      )}

      {/* Folded retry notes & superseded failed 0-line attempts as ONE compact muted collapsible line */}
      {!expanded && (retryNotes.length > 0 || supersededCodeWriteTools.length > 0) && (
        <CollapsedRetrySummaryRow
          retryNotes={retryNotes}
          supersededTools={supersededCodeWriteTools}
        />
      )}

      {/* Non-retry info/warn notes */}
      {!expanded && infoNotes.length > 0 && (
        <div className="space-y-1">
          {infoNotes.map((note, idx) => (
            <CollapsibleNoteRow key={`info-${idx}`} note={note} />
          ))}
        </div>
      )}

      {/* Terminal fatal errors ONLY when the entire run ended in RUN_ERROR */}
      {!expanded && fatalNotes.length > 0 && (
        <div className="space-y-1">
          {fatalNotes.map((note, idx) => (
            <CollapsibleNoteRow key={`fatal-${idx}`} note={note} />
          ))}
        </div>
      )}

      {/* Expanded Details (model name is kept ONLY inside here for restraint) */}
      {expanded && hasDetails && (
        <div className="space-y-2 border-l border-[var(--color-border-subtle)] pt-1 pl-3 text-xs">
          {block.model && (
            <div className="flex items-center gap-1.5 text-[11px] text-[var(--color-text-muted)]">
              <span>执行引擎：</span>
              <code
                translate="no"
                className="rounded bg-[var(--color-surface-2)] px-1.5 py-0.2 font-mono text-[10px] text-[var(--color-text-secondary)]"
              >
                {block.model}
              </code>
            </div>
          )}

          {block.routeDecision && (
            <div className="space-y-1 text-[var(--color-text-secondary)]">
              <div className="flex items-center gap-1.5">
                <span className="rounded bg-[var(--color-accent-soft)] px-1.5 py-0.5 text-[10px] font-medium text-[var(--color-accent-text)]">
                  {routeLabel(block.routeDecision.route)}
                </span>
                <span className="text-[var(--color-text-primary)]">{block.routeDecision.reason}</span>
              </div>
              {block.routeDecision.instruction && (
                <p className="leading-relaxed text-[var(--color-text-secondary)]">
                  {block.routeDecision.instruction}
                </p>
              )}
            </div>
          )}

          {block.tools.map((tool) => {
            const lines =
              tool.result && typeof tool.result.lines === "number" ? tool.result.lines : null;
            const issues =
              tool.result && Array.isArray(tool.result.issues) ? tool.result.issues : null;
            const checks =
              tool.result && Array.isArray(tool.result.checks)
                ? (tool.result.checks as Array<{ pass?: boolean }>)
                : null;
            const passedCount = checks ? checks.filter((c) => c.pass).length : null;

            return (
              <div
                key={tool.id}
                className={`rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] px-2.5 py-1.5 ${
                  tool.superseded ? "opacity-60" : ""
                }`}
              >
                <div className="flex items-center justify-between gap-2">
                  <div className="flex min-w-0 items-center gap-1.5">
                    <Wrench className="h-3 w-3 shrink-0 text-[var(--color-text-muted)]" aria-hidden="true" />
                    <span className="font-medium text-[var(--color-text-primary)]">
                      {toolLabel(tool.tool)}
                    </span>
                    {tool.file && (
                      <code
                        translate="no"
                        className="truncate rounded bg-[var(--color-surface-2)] px-1.5 py-0.5 text-[10px] text-[var(--color-text-secondary)]"
                      >
                        {tool.file}
                      </code>
                    )}
                    {tool.superseded && (
                      <span className="shrink-0 rounded bg-white/[0.06] px-1 py-0.2 text-[9.5px] text-[var(--color-text-muted)]">
                        已重试替换
                      </span>
                    )}
                  </div>
                  <div className="flex shrink-0 items-center gap-1.5 text-[11px] tabular-nums">
                    {lines !== null && (
                      <span className="text-[var(--color-text-muted)]">{lines} 行</span>
                    )}
                    {tool.argsLength > 0 && lines === null && (
                      <span className="font-mono text-[10px] text-[var(--color-text-muted)]">
                        {formatNumber(tool.argsLength)} chars
                      </span>
                    )}
                    {issues !== null && (
                      <span
                        className={issues.length === 0 ? "text-emerald-400" : "text-amber-400"}
                      >
                        {issues.length === 0 ? "0 问题" : `${issues.length} 问题`}
                      </span>
                    )}
                    {checks !== null && (
                      <span
                        className={
                          passedCount === checks.length ? "text-emerald-400" : "text-amber-400"
                        }
                      >
                        {passedCount}/{checks.length}
                      </span>
                    )}
                    {!tool.ended ? (
                      <Loader2 className="h-3 w-3 animate-spin text-[var(--color-accent-text)]" aria-hidden="true" />
                    ) : tool.superseded ? (
                      <RotateCcw className="h-3 w-3 text-[var(--color-text-muted)]" aria-hidden="true" />
                    ) : tool.ok === false ? (
                      <XCircle className="h-3 w-3 text-rose-400" aria-hidden="true" />
                    ) : (
                      <CheckCircle2 className="h-3 w-3 text-emerald-400" aria-hidden="true" />
                    )}
                  </div>
                </div>
              </div>
            );
          })}

          {block.notes.map((note, idx) => (
            <CollapsibleNoteRow
              key={idx}
              note={
                !runFailed && note.type === "error" && !note.willRetry
                  ? { ...note, type: "warn", willRetry: true }
                  : note
              }
            />
          ))}

          {safeSummary && (
            <p className="leading-relaxed text-[var(--color-text-secondary)]">{safeSummary}</p>
          )}
        </div>
      )}
    </div>
  );
}

function TextMessageBody({ block }: { block: TextMessageBlock }) {
  if (!block.text.trim() || looksLikeRawJson(block.text)) {
    return null;
  }
  return (
    <div className="text-[13.5px] leading-[1.7] text-[var(--color-text-primary)]/95">
      <p className="whitespace-pre-wrap break-words">{block.text}</p>
    </div>
  );
}

function SpecDiffCard({
  block,
  onInspectSpec,
}: {
  block: SpecDiffBlock;
  onInspectSpec?: (spec: Spec, diff: string[]) => void;
}) {
  const [expanded, setExpanded] = useState(false);
  const featureCount = block.spec.features?.length ?? 0;
  const dataCount = block.spec.data?.length ?? 0;
  const themePreset = block.spec.theme?.preset?.trim() || "";
  const themeLabelText = themePresetLabel(themePreset) || block.spec.theme?.accent?.trim() || "";
  const swatchColor = resolveThemeSwatchColor(block.spec.theme);
  const archetype = block.spec.ui?.archetype?.trim() || "";
  const archetypeText = archetypeLabel(archetype);
  const showDesignChips = Boolean(themeLabelText || swatchColor || archetypeText);

  return (
    <div className="overflow-hidden rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)]">
      <div className="flex items-center justify-between gap-2 px-3 py-2">
        <button
          type="button"
          onClick={() => {
            if (onInspectSpec) {
              onInspectSpec(block.spec, block.diff);
            } else {
              setExpanded((p) => !p);
            }
          }}
          className="flex min-w-0 flex-1 items-center gap-2 text-left transition-colors hover:opacity-90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
        >
          <FileDiff className="h-3.5 w-3.5 shrink-0 text-[var(--color-accent-text)]" aria-hidden="true" />
          <div className="min-w-0">
            <div className="truncate text-xs font-medium text-[var(--color-text-primary)]">
              方案规格 · {block.spec.app_name || "应用设计"}
            </div>
            <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-[11px] tabular-nums text-[var(--color-text-muted)]">
              <span>
                {featureCount} 项功能 · {dataCount} 个数据表
              </span>
              {showDesignChips && (
                <>
                  {(themeLabelText || swatchColor) && (
                    <span
                      title={
                        block.spec.theme?.accent
                          ? `主题：${themeLabelText || "自定义"} (${block.spec.theme.accent})`
                          : `主题：${themeLabelText}`
                      }
                      className="inline-flex items-center gap-1 rounded-full border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-1.5 py-0.2 text-[10px] text-[var(--color-text-secondary)]"
                    >
                      <span
                        className="h-2 w-2 shrink-0 rounded-full ring-1 ring-white/20"
                        style={{ backgroundColor: swatchColor ?? "#71717a" }}
                        aria-hidden="true"
                      />
                      <span>{themeLabelText}</span>
                    </span>
                  )}
                  {archetypeText && (
                    <span className="inline-flex items-center rounded-full border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-1.5 py-0.2 text-[10px] text-[var(--color-text-secondary)]">
                      {archetypeText}
                    </span>
                  )}
                </>
              )}
            </div>
          </div>
        </button>

        <div className="flex shrink-0 items-center gap-1">
          {onInspectSpec && (
            <button
              type="button"
              onClick={() => onInspectSpec(block.spec, block.diff)}
              className="rounded-md bg-[var(--color-surface-2)] px-2 py-0.5 text-[11px] font-medium text-[var(--color-text-secondary)] transition-colors hover:bg-[var(--color-surface-3)] hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
            >
              查看全文
            </button>
          )}
          <button
            type="button"
            onClick={() => setExpanded((p) => !p)}
            aria-label={expanded ? "收起规格摘要" : "展开规格摘要"}
            aria-expanded={expanded}
            className="rounded p-1 text-[var(--color-text-muted)] transition-colors hover:bg-[var(--color-surface-2)] hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
          >
            {expanded ? (
              <ChevronDown className="h-3.5 w-3.5" aria-hidden="true" />
            ) : (
              <ChevronRight className="h-3.5 w-3.5" aria-hidden="true" />
            )}
          </button>
        </div>
      </div>

      {expanded && (
        <div className="space-y-2 border-t border-[var(--color-border-subtle)] px-3 py-2.5 text-xs">
          {block.spec.summary && (
            <p className="leading-relaxed text-[var(--color-text-secondary)]">
              {block.spec.summary}
            </p>
          )}
          {block.diff.length > 0 && (
            <div className="space-y-1 rounded-lg bg-[var(--color-surface-0)] p-2 font-mono text-[11px]">
              {block.diff.map((line, idx) => {
                const isAdd = line.startsWith("+");
                const isDel = line.startsWith("-");
                const isMod = line.startsWith("~");
                return (
                  <div
                    key={idx}
                    className={`rounded px-1.5 py-0.5 ${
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
          )}
        </div>
      )}
    </div>
  );
}

function ClarifyQuestionCard({
  block,
  isActive,
  disabled,
  onSubmit,
}: {
  block: ClarifyBlock;
  isActive: boolean;
  disabled: boolean;
  onSubmit: (answers: Record<string, number>) => void;
}) {
  const [selected, setSelected] = useState<Record<string, number>>(() => {
    const init: Record<string, number> = {};
    for (const q of block.questions) {
      init[q.id] = q.default ?? 0;
    }
    return init;
  });

  return (
    <div className="rounded-xl border border-[var(--color-border-strong)] bg-[var(--color-surface-1)] p-3.5">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 text-xs font-medium text-[var(--color-text-primary)]">
          <HelpCircle className="h-3.5 w-3.5 text-[var(--color-accent-text)]" aria-hidden="true" />
          <span>问题确认</span>
        </div>
        {!isActive && (
          <span className="rounded-full bg-emerald-500/15 px-2 py-0.5 text-[10px] font-medium text-emerald-300">
            已确认
          </span>
        )}
      </div>

      <div className="mt-3 space-y-3">
        {block.questions.map((q) => (
          <div key={q.id} className="space-y-1.5">
            <div className="text-xs text-[var(--color-text-primary)]">{q.text}</div>
            <div className="flex flex-wrap gap-1.5">
              {q.options.map((opt, idx) => {
                const chosen = (selected[q.id] ?? q.default ?? 0) === idx;
                return (
                  <button
                    key={idx}
                    type="button"
                    disabled={!isActive || disabled}
                    aria-pressed={chosen}
                    onClick={() => setSelected((prev) => ({ ...prev, [q.id]: idx }))}
                    className={`rounded-lg border px-2.5 py-1 text-xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] ${
                      chosen
                        ? "border-[var(--color-accent-border)] bg-[var(--color-accent-soft)] font-medium text-[var(--color-accent-text)]"
                        : "border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] text-[var(--color-text-secondary)] hover:border-[var(--color-border-strong)] hover:text-[var(--color-text-primary)]"
                    } disabled:cursor-default disabled:opacity-70`}
                  >
                    {opt}
                  </button>
                );
              })}
            </div>
          </div>
        ))}
      </div>

      {isActive && (
        <div className="mt-3.5 flex items-center justify-between border-t border-[var(--color-border-subtle)] pt-2.5">
          <span className="text-[11px] text-[var(--color-text-muted)]">也可直接在下方补充说明</span>
          <button
            type="button"
            disabled={disabled}
            onClick={() => onSubmit(selected)}
            className="inline-flex items-center gap-1.5 rounded-lg bg-[var(--color-accent)] px-3 py-1.5 text-xs font-medium text-white transition-colors hover:bg-[var(--color-accent-hover)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/60 disabled:opacity-50"
          >
            批准并构建
          </button>
        </div>
      )}
    </div>
  );
}

/**
 * Atoms-style Version N card (`--color-card-version-bg` + `--color-card-version-border`).
 */
function VersionResultCard({
  block,
  versionMeta,
  compileMs,
  onSelectVersion,
}: {
  block: VersionResultBlock;
  versionMeta?: VersionMeta;
  compileMs?: CompileMsInfo;
  onSelectVersion: (n: number, switchTab?: "preview" | "report") => void;
}) {
  const checksTotal = versionMeta?.checks_total ?? block.report?.checks?.length ?? 0;
  const checksPassed =
    versionMeta?.checks_passed ??
    (block.report?.checks?.filter((c) => c.pass).length ?? 0);
  const compileInfo = formatCompileMs(versionMeta?.compile_ms ?? compileMs);

  const subtitle =
    versionMeta?.source_message ||
    (versionMeta?.route ? routeLabel(versionMeta.route) : "应用构建完成");

  return (
    <div className="pl-8">
      <div className="group flex items-start justify-between gap-2 rounded-xl border border-[var(--color-card-version-border)] bg-[var(--color-card-version-bg)] px-3.5 py-2.5 transition-colors hover:border-[var(--color-accent)]/75 hover:bg-[var(--color-card-version-hover)]">
        <button
          type="button"
          onClick={() => onSelectVersion(block.version, "preview")}
          className="min-w-0 flex-1 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
        >
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-[13px] font-semibold text-[var(--color-text-primary)]">
              版本 {block.version}
            </span>
            {!block.unverified && checksTotal > 0 && (
              <span
                className={`inline-flex items-center gap-1 rounded-full px-1.5 py-0.2 font-mono text-[10px] font-medium tabular-nums ${
                  block.flagged
                    ? "bg-amber-500/15 text-amber-300"
                    : "bg-emerald-500/15 text-emerald-300"
                }`}
              >
                {block.flagged ? (
                  <AlertTriangle className="h-2.5 w-2.5" aria-hidden="true" />
                ) : (
                  <CheckCircle2 className="h-2.5 w-2.5" aria-hidden="true" />
                )}
                {checksPassed}/{checksTotal}
              </span>
            )}
            {compileInfo && (
              <span
                title={compileInfo.detail}
                className="inline-flex items-center gap-0.5 rounded-full bg-white/[0.06] px-1.5 py-0.2 font-mono text-[10px] tabular-nums text-[var(--color-text-secondary)]"
              >
                <Zap className="h-2.5 w-2.5 text-emerald-400" aria-hidden="true" />
                {compileInfo.label}
              </span>
            )}
          </div>
          <p className="mt-1 truncate text-xs text-[var(--color-text-secondary)]">{subtitle}</p>
        </button>

        <div className="flex shrink-0 items-center gap-1">
          <button
            type="button"
            onClick={() => onSelectVersion(block.version, "report")}
            className="rounded-md p-1 text-[var(--color-text-secondary)] transition-colors hover:bg-white/10 hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
            title="查看验收报告"
            aria-label={`查看版本 ${block.version} 验收报告`}
          >
            <ShieldCheck className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
          <button
            type="button"
            onClick={() => onSelectVersion(block.version, "preview")}
            className="rounded-md p-1 text-[var(--color-accent-text)] transition-transform group-hover:translate-x-0.5 group-hover:-translate-y-0.5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
            title={`切换到版本 ${block.version} 预览`}
            aria-label={`预览版本 ${block.version}`}
          >
            <ArrowUpRight className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
        </div>
      </div>
    </div>
  );
}

function RestoreNoticeCard({
  item,
  onSelectVersion,
}: {
  item: RestoreTimelineItem;
  onSelectVersion: (n: number, switchTab?: "preview" | "report") => void;
}) {
  return (
    <button
      type="button"
      onClick={() => onSelectVersion(item.versionN, "preview")}
      className="group block w-full rounded-xl border border-[var(--color-card-version-border)] bg-[var(--color-card-version-bg)] px-3.5 py-2.5 text-left transition-colors hover:border-[var(--color-accent)]/75 hover:bg-[var(--color-card-version-hover)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-2">
          <span className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-[var(--color-accent-soft)] text-[var(--color-accent-text)]">
            <RotateCcw className="h-3 w-3" aria-hidden="true" />
          </span>
          <span className="truncate text-xs font-medium text-[var(--color-text-primary)]">
            已恢复 v{item.fromVersionN} → 生成 v{item.versionN}
          </span>
        </div>
        <span className="shrink-0 font-mono text-[10px] tabular-nums text-[var(--color-text-muted)]">
          {formatClockTime(item.createdAt)}
        </span>
      </div>
      <p className="mt-1 pl-7 text-[11px] text-[var(--color-text-secondary)]">
        代码已回退，应用数据保留 · 点击预览 v{item.versionN}
      </p>
    </button>
  );
}

function AgentGroupView({
  group,
  hasLeaderText,
  pendingClarify,
  pendingPlan,
  suppressSpecDiff = false,
  planDraft,
  approvedPlanSpec,
  onPlanDraftChange,
  onApprovePlan,
  approvingPlan,
  isLatestRun,
  isRunning,
  runFailed,
  onSubmitClarify,
  onInspectSpec,
  onResumeFollow,
}: {
  group: Extract<TimelineGroupItem, { kind: "agent_group" }>;
  hasLeaderText: boolean;
  pendingClarify: PendingClarify | null;
  pendingPlan?: PendingPlan | null;
  suppressSpecDiff?: boolean;
  planDraft?: PlanDraftState | null;
  approvedPlanSpec?: Spec | null;
  onPlanDraftChange?: (next: PlanDraftState) => void;
  onApprovePlan?: (submission: PlanApprovalSubmission) => void;
  approvingPlan?: boolean;
  isLatestRun: boolean;
  isRunning: boolean;
  runFailed: boolean;
  onSubmitClarify: (answers: Record<string, number>) => void;
  onInspectSpec?: (spec: Spec, diff: string[]) => void;
  onResumeFollow?: () => void;
}) {
  const meta = agentMeta(group.agent);

  return (
    <div className="space-y-1.5">
      {group.showHeader && (
        <div
          data-agent-header=""
          data-agent={group.agent}
          className="flex items-center gap-2"
        >
          <AgentAvatar agent={group.agent} size="md" />
          <span className="text-[13px] font-medium text-[var(--color-text-primary)]">
            {meta.name}
          </span>
          <span className="text-[11px] text-[var(--color-text-muted)]">{meta.role}</span>
          {group.isLive && (
            <Loader2
              className="h-3 w-3 animate-spin text-[var(--color-accent-text)]"
              aria-hidden="true"
            />
          )}
          {group.totalMs > 0 && !group.isLive && (
            <span className="ml-auto font-mono text-[10px] tabular-nums text-[var(--color-text-muted)]">
              {formatDurationMs(group.totalMs)}
            </span>
          )}
        </div>
      )}

      <div className="space-y-2.5 pl-8">
        {group.blocks.map((block) => {
          switch (block.kind) {
            case "agent":
              return (
                <AgentActivityBody
                  key={block.id}
                  block={block}
                  suppressSummary={block.agent === "leader" && hasLeaderText}
                  runFailed={runFailed}
                  onResumeFollow={onResumeFollow}
                />
              );

            case "text":
              return <TextMessageBody key={block.id} block={block} />;

            case "spec_diff":
              if (suppressSpecDiff) {
                return null;
              }
              return (
                <SpecDiffCard
                  key={block.id}
                  block={block}
                  onInspectSpec={onInspectSpec}
                />
              );

            case "clarify": {
              const isActiveClarify =
                Boolean(pendingClarify) &&
                (pendingClarify?.run_id === block.runId || isLatestRun);
              return (
                <ClarifyQuestionCard
                  key={block.id}
                  block={block}
                  isActive={isActiveClarify}
                  disabled={isRunning}
                  onSubmit={onSubmitClarify}
                />
              );
            }

            case "plan_proposal": {
              const isActivePlan =
                Boolean(pendingPlan) &&
                !isRunning &&
                (pendingPlan?.run_id === block.runId || isLatestRun);
              const resolvedSpec = isActivePlan
                ? pendingPlan?.spec ?? block.spec
                : approvedPlanSpec ?? block.spec;
              const resolvedChecks =
                isActivePlan && pendingPlan?.plain_checks?.length
                  ? pendingPlan.plain_checks
                  : block.plainChecks;
              return (
                <PlanApprovalCard
                  key={block.id}
                  runId={block.runId}
                  spec={resolvedSpec}
                  plainChecks={resolvedChecks}
                  swatch={isActivePlan ? block.swatch ?? pendingPlan?.swatch : undefined}
                  concepts={isActivePlan ? pendingPlan?.concepts : undefined}
                  conceptsStatus={isActivePlan ? pendingPlan?.concepts_status : undefined}
                  isActive={isActivePlan}
                  disabled={isRunning}
                  submitting={approvingPlan}
                  variant="timeline"
                  draft={isActivePlan ? planDraft : null}
                  onDraftChange={isActivePlan ? onPlanDraftChange : undefined}
                  onApprove={(sub) => onApprovePlan?.(sub)}
                  onFocusPlan={onResumeFollow}
                />
              );
            }
          }
        })}
      </div>
    </div>
  );
}

type ChronologicalEntry =
  | { kind: "run"; ts: number; run: TimelineRun; runIndex: number }
  | { kind: "restore"; ts: number; item: RestoreTimelineItem };

export function EventTimeline({
  runs,
  versions,
  restoreItems,
  pendingClarify,
  pendingPlan = null,
  planDraft = null,
  approvedPlanSpecs,
  currentSpec = null,
  onPlanDraftChange,
  onApprovePlan,
  approvingPlan = false,
  isRunning,
  onSelectVersion,
  onSelectChip,
  onSubmitClarify,
  onRetryPrompt,
  onInspectSpec,
  onResumeFollow,
}: EventTimelineProps) {
  const bottomRef = useRef<HTMLDivElement | null>(null);
  const versionMap = useMemo(() => new Map(versions.map((v) => [v.n, v])), [versions]);

  const allRestores = useMemo(() => {
    const byVer = new Map<number, RestoreTimelineItem>();
    for (const v of versions) {
      if (v.route === "restore" && v.parent_n > 0) {
        byVer.set(v.n, {
          versionN: v.n,
          fromVersionN: v.parent_n,
          createdAt: v.created_at,
        });
      }
    }
    for (const item of restoreItems) {
      if (!byVer.has(item.versionN)) {
        byVer.set(item.versionN, item);
      }
    }
    return Array.from(byVer.values()).sort((a, b) => a.versionN - b.versionN);
  }, [versions, restoreItems]);

  const entries = useMemo<ChronologicalEntry[]>(() => {
    const list: ChronologicalEntry[] = runs.map((run, idx) => ({
      kind: "run",
      ts: new Date(run.startedAt).getTime() || idx,
      run,
      runIndex: idx,
    }));
    for (const item of allRestores) {
      list.push({
        kind: "restore",
        ts: new Date(item.createdAt).getTime() || Date.now(),
        item,
      });
    }
    return list.sort((a, b) => a.ts - b.ts);
  }, [runs, allRestores]);

  const lastBlockCount = runs.length > 0 ? runs[runs.length - 1].blocks.length : 0;

  useEffect(() => {
    bottomRef.current?.scrollIntoView({ behavior: "smooth", block: "end" });
  }, [entries.length, lastBlockCount, isRunning]);

  const hasClarifyCardForPending =
    pendingClarify &&
    runs.some((r) =>
      r.blocks.some((b) => b.kind === "clarify" && b.runId === pendingClarify.run_id)
    );

  const hasPlanCardForPending =
    pendingPlan &&
    runs.some((r) =>
      r.blocks.some(
        (b) =>
          b.kind === "plan_proposal" &&
          (b.runId === pendingPlan.run_id ||
            (runs.length > 0 && r.runId === runs[runs.length - 1].runId))
      )
    );

  if (entries.length === 0 && !pendingClarify && !pendingPlan) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center px-6 py-12 text-center">
        <div className="flex h-10 w-10 items-center justify-center rounded-2xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] text-[var(--color-accent-text)]">
          <Sparkles className="h-4.5 w-4.5" aria-hidden="true" />
        </div>
        <p className="mt-3 text-sm font-medium text-[var(--color-text-primary)]">
          {versions.length > 0 ? "随时继续对话调整应用" : "描述想法，开始构建"}
        </p>
        <p className="mt-1 max-w-[240px] text-xs leading-relaxed text-[var(--color-text-muted)]">
          支持新增功能、修改界面样式与数据结构，每次变更自动保存版本
        </p>
      </div>
    );
  }

  return (
    <div className="flex-1 space-y-6 overflow-y-auto px-3.5 py-4">
      {entries.map((entry) => {
        if (entry.kind === "restore") {
          return (
            <RestoreNoticeCard
              key={`restore-v${entry.item.versionN}`}
              item={entry.item}
              onSelectVersion={onSelectVersion}
            />
          );
        }

        const { run, runIndex } = entry;
        const isLatestRun = runIndex === runs.length - 1;
        const srcBadge = sourceLabel(run.source);
        const costLabel = run.status !== "running" ? formatRunCostLabel(run.costPoints) : null;
        const hasLeaderText = run.blocks.some(
          (b) => b.kind === "text" && b.text.trim() && !looksLikeRawJson(b.text)
        );
        const groupedItems = groupTimelineBlocks(run.blocks);

        // Resolve approved spec for frozen「已批准」plan cards (in-session edit snapshot -> next plan_approve run -> currentSpec)
        let resolvedApprovedPlanSpec: Spec | null = approvedPlanSpecs?.[run.runId] ?? null;
        if (!resolvedApprovedPlanSpec && run.proposedPlan) {
          const nextRun = runs[runIndex + 1];
          if (nextRun && nextRun.source === "plan_approve") {
            if (nextRun.latestSpec) {
              resolvedApprovedPlanSpec = nextRun.latestSpec;
            } else if (
              currentSpec &&
              !runs.slice(runIndex + 1).some((r) => Boolean(r.proposedPlan))
            ) {
              resolvedApprovedPlanSpec = currentSpec;
            }
          }
        }

        return (
          <div key={run.runId} className="space-y-4">
            {/* User Message Card (compact retry marker when consecutive identical prompt) */}
            {run.userMessage &&
              (run.isRetryOfPrevious ? (
                <div className="flex items-center gap-2 text-[11px] text-[var(--color-text-muted)]">
                  <span className="h-px flex-1 bg-[var(--color-border-subtle)]" aria-hidden="true" />
                  <span className="inline-flex items-center gap-1 rounded-full border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] px-2.5 py-0.5">
                    <RotateCcw className="h-2.5 w-2.5" aria-hidden="true" />
                    重新执行上一条需求
                  </span>
                  <span className="h-px flex-1 bg-[var(--color-border-subtle)]" aria-hidden="true" />
                </div>
              ) : (
                <div className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-3.5 py-2.5 text-[13px] leading-relaxed text-[var(--color-text-primary)]">
                  {srcBadge && (
                    <span className="mb-1 inline-block rounded bg-[var(--color-accent-soft)] px-1.5 py-0.5 text-[10px] font-medium text-[var(--color-accent-text)]">
                      {srcBadge}
                    </span>
                  )}
                  <p className="whitespace-pre-wrap break-words">{run.userMessage}</p>
                </div>
              ))}

            {/* Merged Bubbleless Team Stream */}
            <div className="space-y-4">
              {groupedItems.map((item) => {
                if (item.kind === "version_result") {
                  return (
                    <VersionResultCard
                      key={item.id}
                      block={item.block}
                      versionMeta={versionMap.get(item.block.version)}
                      compileMs={run.compileMs}
                      onSelectVersion={onSelectVersion}
                    />
                  );
                }

                const suppressSpecDiff =
                  Boolean(pendingPlan) &&
                  !isRunning &&
                  (pendingPlan?.run_id === run.runId || isLatestRun);

                return (
                  <AgentGroupView
                    key={item.id}
                    group={item}
                    hasLeaderText={hasLeaderText}
                    pendingClarify={pendingClarify}
                    pendingPlan={pendingPlan}
                    suppressSpecDiff={suppressSpecDiff}
                    planDraft={planDraft}
                    approvedPlanSpec={resolvedApprovedPlanSpec}
                    onPlanDraftChange={onPlanDraftChange}
                    onApprovePlan={onApprovePlan}
                    approvingPlan={approvingPlan}
                    isLatestRun={isLatestRun}
                    isRunning={isRunning}
                    runFailed={run.status === "failed"}
                    onSubmitClarify={onSubmitClarify}
                    onInspectSpec={onInspectSpec}
                    onResumeFollow={onResumeFollow}
                  />
                );
              })}
            </div>

            {/* Run Error Banner */}
            {run.error && (
              <div
                role="alert"
                className="rounded-xl border border-rose-500/30 bg-rose-500/10 p-3 text-xs text-rose-200"
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-1.5 font-medium">
                    <XCircle className="h-3.5 w-3.5 text-rose-400" aria-hidden="true" />
                    构建中断
                  </span>
                  {run.userMessage && !isRunning && (
                    <button
                      type="button"
                      onClick={() => onRetryPrompt(run.userMessage)}
                      className="inline-flex items-center gap-1 rounded-md bg-rose-600 px-2 py-1 text-[11px] font-medium text-white transition-colors hover:bg-rose-500 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-rose-300"
                    >
                      <RotateCcw className="h-3 w-3" aria-hidden="true" />
                      重试
                    </button>
                  )}
                </div>
                <p className="mt-1 leading-relaxed text-rose-200/90">{run.error.message}</p>
              </div>
            )}

            {/* Stopped Notice & Settled Run Cost Pill */}
            {(run.status === "stopped" || costLabel) && (
              <div className="flex flex-wrap items-center gap-2 pl-8">
                {run.status === "stopped" && (
                  <span className="text-xs text-[var(--color-text-muted)]">本轮构建已停止</span>
                )}
                {costLabel && (
                  <span className="inline-flex items-center gap-1 rounded-full border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] px-2 py-0.5 font-mono text-[10.5px] tabular-nums text-[var(--color-text-muted)]">
                    <Zap className="h-2.5 w-2.5 shrink-0" aria-hidden="true" />
                    <span>{costLabel}</span>
                  </span>
                )}
              </div>
            )}

            {/* 3 Lightweight Suggestion Pills */}
            {run.suggestions.length > 0 && (
              <div className="flex flex-wrap gap-1.5 pt-0.5 pl-8">
                {run.suggestions.slice(0, 3).map((chip, idx) => (
                  <button
                    key={idx}
                    type="button"
                    disabled={isRunning}
                    onClick={() => onSelectChip(chip)}
                    title={chip.instruction}
                    className="inline-flex items-center gap-1.5 rounded-full border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-3 py-1.5 text-xs text-[var(--color-text-primary)] transition-colors hover:border-[var(--color-border-strong)] hover:bg-[var(--color-surface-3)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] disabled:cursor-not-allowed disabled:opacity-40"
                  >
                    <Sparkles className="h-3 w-3 shrink-0 text-[var(--color-accent-text)]" aria-hidden="true" />
                    <span>{chip.label}</span>
                  </button>
                ))}
              </div>
            )}
          </div>
        );
      })}

      {/* Fallback Clarify Card from ProjectState if not present in events */}
      {pendingClarify && !hasClarifyCardForPending && (
        <div className="pl-8">
          <ClarifyQuestionCard
            block={{
              kind: "clarify",
              id: `pending_${pendingClarify.run_id}`,
              runId: pendingClarify.run_id,
              questions: pendingClarify.questions,
              expiresInMs: 15000,
              ts: pendingClarify.created_at,
            }}
            isActive
            disabled={isRunning}
            onSubmit={onSubmitClarify}
          />
        </div>
      )}

      {/* Fallback Plan Gate Approval Card from ProjectState if not present in events */}
      {pendingPlan && !hasPlanCardForPending && !isRunning && (
        <div className="pl-8">
          <PlanApprovalCard
            runId={pendingPlan.run_id}
            spec={pendingPlan.spec}
            plainChecks={pendingPlan.plain_checks ?? []}
            swatch={pendingPlan.swatch}
            concepts={pendingPlan.concepts}
            conceptsStatus={pendingPlan.concepts_status}
            isActive
            disabled={isRunning}
            submitting={approvingPlan}
            variant="timeline"
            draft={planDraft}
            onDraftChange={onPlanDraftChange}
            onApprove={(sub) => onApprovePlan?.(sub)}
            onFocusPlan={onResumeFollow}
          />
        </div>
      )}

      <div ref={bottomRef} />
    </div>
  );
}
