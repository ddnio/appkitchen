import { useEffect, useState } from "react";
import { Loader2, X } from "lucide-react";
import type { StageState, TimelineRun } from "../../utils/timeline";
import { createInitialStages } from "../../utils/timeline";
import { formatDurationMs, formatTimerSeconds } from "../../utils/format";
import { Tooltip } from "../ui/Tooltip";

interface StageProgressBarProps {
  latestRun: TimelineRun | null;
  isRunning: boolean;
  activeStartedAt?: string;
  stopping: boolean;
  onStop: () => void;
  onResumeFollow?: () => void;
}

export function StageProgressBar({
  latestRun,
  isRunning,
  activeStartedAt,
  stopping,
  onStop,
  onResumeFollow,
}: StageProgressBarProps) {
  const [nowMs, setNowMs] = useState(() => Date.now());

  useEffect(() => {
    if (!isRunning) return;
    setNowMs(Date.now());
    const timer = window.setInterval(() => setNowMs(Date.now()), 250);
    return () => window.clearInterval(timer);
  }, [isRunning]);

  if (!isRunning) {
    return null;
  }

  const stages: StageState[] = latestRun ? latestRun.stages : createInitialStages();
  const startIso = activeStartedAt || latestRun?.startedAt;

  let elapsedSec = 0;
  if (startIso) {
    const startMs = new Date(startIso).getTime();
    if (!Number.isNaN(startMs)) {
      elapsedSec = Math.max(0, (nowMs - startMs) / 1000);
    }
  }

  const runningStage = stages.find((s) => s.status === "running");
  const doneCount = stages.filter((s) => s.status === "done" || s.status === "skipped").length;
  const totalCount = stages.length;

  let stageElapsedMs = 0;
  if (runningStage?.startedAt) {
    const stMs = new Date(runningStage.startedAt).getTime();
    if (!Number.isNaN(stMs)) {
      stageElapsedMs = Math.max(0, nowMs - stMs);
    }
  }

  return (
    <div
      aria-live="polite"
      className="shrink-0 border-b border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] px-3.5 py-2.5"
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-2">
          <Loader2
            className="h-3.5 w-3.5 shrink-0 animate-spin text-[var(--color-accent-text)]"
            aria-hidden="true"
          />
          <span className="text-xs font-medium text-[var(--color-text-primary)]">
            {stopping ? "正在停止…" : "持续构建"}
          </span>
          {runningStage && (
            <span className="truncate text-[11px] tabular-nums text-[var(--color-text-secondary)]">
              · {runningStage.detail || runningStage.label}
              {stageElapsedMs >= 1000 ? ` (${formatDurationMs(stageElapsedMs)})` : ""}
            </span>
          )}
        </div>

        <div className="flex shrink-0 items-center gap-2">
          <span className="font-mono text-[11px] tabular-nums text-[var(--color-text-secondary)]">
            {formatTimerSeconds(elapsedSec)}
          </span>
          <span className="font-mono text-[10px] tabular-nums text-[var(--color-text-muted)]">
            {Math.min(doneCount + 1, totalCount)}/{totalCount}
          </span>
          <Tooltip content={stopping ? "正在停止…" : "停止当前构建"} side="bottom">
            <button
              type="button"
              disabled={stopping}
              onClick={onStop}
              className="inline-flex h-5 w-5 items-center justify-center rounded-md text-[var(--color-text-secondary)] transition-colors hover:bg-rose-500/15 hover:text-rose-300 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-rose-400 disabled:opacity-40"
              aria-label="停止构建"
            >
              {stopping ? (
                <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />
              ) : (
                <X className="h-3.5 w-3.5" aria-hidden="true" />
              )}
            </button>
          </Tooltip>
        </div>
      </div>

      {/* Clickable Segmented Stage Track */}
      <div className="mt-2 grid grid-cols-5 gap-1">
        {stages.map((st) => {
          const isStageRunning = st.status === "running";
          const isDone = st.status === "done" || st.status === "skipped";
          const isError = st.status === "error";
          return (
            <Tooltip
              key={st.key}
              content={`${st.label}${st.ms > 0 ? ` · ${formatDurationMs(st.ms)}` : ""}`}
              side="bottom"
            >
              <button
                type="button"
                onClick={() => onResumeFollow?.()}
                aria-label={`构建阶段：${st.label}`}
                className="group relative h-1.5 w-full overflow-hidden rounded-full bg-white/[0.08] focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-[var(--color-accent)]"
              >
                {isDone && <span className="block h-full w-full rounded-full bg-[var(--color-accent)]" />}
                {isError && <span className="block h-full w-full rounded-full bg-rose-500/80" />}
                {isStageRunning && (
                  <>
                    <span className="block h-full w-2/3 rounded-full bg-[var(--color-accent)]/70" />
                    <span className="animate-progress-indeterminate absolute inset-y-0 left-0 w-1/2 rounded-full bg-gradient-to-r from-transparent via-[var(--color-accent-text)] to-transparent" />
                  </>
                )}
              </button>
            </Tooltip>
          );
        })}
      </div>
    </div>
  );
}
