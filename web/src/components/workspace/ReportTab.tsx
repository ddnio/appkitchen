import { useEffect, useState } from "react";
import {
  AlertTriangle,
  BoxSelect,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Clock,
  Columns2,
  HelpCircle,
  Image as ImageIcon,
  Loader2,
  Maximize2,
  Monitor,
  ScanEye,
  ShieldCheck,
  Smartphone,
  X,
  XCircle,
} from "lucide-react";
import { api } from "../../api/client";
import type { LintIssue, LintRect, ScreenshotViewport, Version } from "../../types";
import { formatDurationMs, formatNumber } from "../../utils/format";
import { AuthImage } from "../ui/AuthImage";

interface ReportTabProps {
  projectId: string;
  version: Version | null;
  loading: boolean;
}

type ViewportDisplayMode = "d1280" | "m375" | "split";

const VIEWPORT_META: Record<
  ScreenshotViewport,
  { label: string; shortLabel: string; width: number; height: number }
> = {
  d1280: { label: "桌面端 1280×800", shortLabel: "桌面 1280", width: 1280, height: 800 },
  m375: { label: "移动端 375×812", shortLabel: "移动 375", width: 375, height: 812 },
};

export interface ClippedOverlayBox {
  leftPct: number;
  topPct: number;
  widthPct: number;
  heightPct: number;
}

/**
 * Intersect a lint bounding rect with the visible viewport `[0..vw, 0..vh]`.
 * Returns `null` when the rect lies completely outside the visible viewport so offscreen
 * elements are never falsely clamped onto an edge.
 */
export function clipLintRectToViewport(
  rect: LintRect,
  vw: number,
  vh: number
): ClippedOverlayBox | null {
  if (
    !Number.isFinite(rect.x) ||
    !Number.isFinite(rect.y) ||
    !Number.isFinite(rect.w) ||
    !Number.isFinite(rect.h) ||
    vw <= 0 ||
    vh <= 0 ||
    rect.w <= 0 ||
    rect.h <= 0
  ) {
    return null;
  }
  const x1 = Math.max(0, Math.min(vw, rect.x));
  const y1 = Math.max(0, Math.min(vh, rect.y));
  const x2 = Math.max(0, Math.min(vw, rect.x + rect.w));
  const y2 = Math.max(0, Math.min(vh, rect.y + rect.h));
  const clippedW = x2 - x1;
  const clippedH = y2 - y1;
  if (clippedW <= 0 || clippedH <= 0) {
    return null;
  }
  const leftPct = (x1 / vw) * 100;
  const topPct = (y1 / vh) * 100;
  const widthPct = Math.min(100 - leftPct, Math.max(0.5, (clippedW / vw) * 100));
  const heightPct = Math.min(100 - topPct, Math.max(0.5, (clippedH / vh) * 100));
  return { leftPct, topPct, widthPct, heightPct };
}

function LintRectOverlay({
  issues,
  cssWidth,
  cssHeight,
  activeIssueKey,
  onHoverIssue,
}: {
  issues: Array<{ key: string; issue: LintIssue }>;
  cssWidth: number;
  cssHeight: number;
  activeIssueKey: string | null;
  onHoverIssue?: (key: string | null) => void;
}) {
  const boxes = issues
    .map(({ key, issue }) => {
      if (!issue.rect) return null;
      const clipped = clipLintRectToViewport(issue.rect, cssWidth, cssHeight);
      if (!clipped) return null;
      return { key, issue, clipped };
    })
    .filter(
      (item): item is { key: string; issue: LintIssue; clipped: ClippedOverlayBox } =>
        item !== null
    );

  if (boxes.length === 0) return null;

  return (
    <div className="pointer-events-none absolute inset-0" aria-hidden="true">
      {boxes.map(({ key, issue, clipped }) => {
        const isError = issue.severity === "error";
        const isHighlighted = activeIssueKey === key;

        return (
          <div
            key={key}
            onMouseEnter={() => onHoverIssue?.(key)}
            onMouseLeave={() => onHoverIssue?.(null)}
            style={{
              left: `${clipped.leftPct}%`,
              top: `${clipped.topPct}%`,
              width: `${clipped.widthPct}%`,
              height: `${clipped.heightPct}%`,
            }}
            title={`${issue.rule} (${issue.severity}): ${issue.message}`}
            className={`pointer-events-auto absolute rounded-[2px] border transition-opacity ${
              isError
                ? isHighlighted
                  ? "border-rose-400 bg-rose-500/25 ring-2 ring-rose-400/60"
                  : "border-rose-400/85 bg-rose-500/12"
                : isHighlighted
                  ? "border-amber-300 bg-amber-400/25 ring-2 ring-amber-300/60"
                  : "border-amber-400/80 bg-amber-400/12"
            }`}
          >
            <span
              className={`absolute left-0 rounded px-1 py-0.2 font-mono text-[9px] font-semibold leading-tight text-white shadow ${
                clipped.topPct < 3 ? "top-0.5" : "-top-4"
              } ${isError ? "bg-rose-600/95" : "bg-amber-600/95"}`}
            >
              {issue.rule}
            </span>
          </div>
        );
      })}
    </div>
  );
}

function ScreenshotViewportFrame({
  projectId,
  versionN,
  viewport,
  available,
  issues,
  showOverlay,
  activeIssueKey,
  onHoverIssue,
  onOpenLightbox,
  compact = false,
}: {
  projectId: string;
  versionN: number;
  viewport: ScreenshotViewport;
  available: boolean;
  issues: Array<{ key: string; issue: LintIssue }>;
  showOverlay: boolean;
  activeIssueKey: string | null;
  onHoverIssue: (key: string | null) => void;
  onOpenLightbox: (viewport: ScreenshotViewport) => void;
  compact?: boolean;
}) {
  const [imgFailed, setImgFailed] = useState(false);
  const [naturalSize, setNaturalSize] = useState<{ w: number; h: number } | null>(null);

  useEffect(() => {
    setImgFailed(false);
    setNaturalSize(null);
  }, [projectId, versionN, viewport]);

  const meta = VIEWPORT_META[viewport];
  const src = api.screenshotUrl(projectId, versionN, { viewport });
  const overlayIssues = issues.filter((item) => Boolean(item.issue.rect));

  const cssWidth = meta.width;
  const cssHeight =
    naturalSize && naturalSize.w > 0
      ? (naturalSize.h / naturalSize.w) * cssWidth
      : meta.height;

  const isMissing = !available || imgFailed;
  const isMobile = viewport === "m375";

  return (
    <div className="flex flex-col rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-3">
      <div className="mb-2.5 flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 text-[11.5px] font-medium text-[var(--color-text-primary)]">
          {isMobile ? (
            <Smartphone className="h-3.5 w-3.5 text-[var(--color-text-secondary)]" aria-hidden="true" />
          ) : (
            <Monitor className="h-3.5 w-3.5 text-[var(--color-text-secondary)]" aria-hidden="true" />
          )}
          <span>{meta.label}</span>
          {issues.length > 0 && (
            <span className="rounded-full bg-white/[0.06] px-1.5 py-0.2 font-mono text-[10px] tabular-nums text-[var(--color-text-secondary)]">
              {issues.length}
            </span>
          )}
        </div>

        {!isMissing && (
          <button
            type="button"
            onClick={() => onOpenLightbox(viewport)}
            className="inline-flex items-center gap-1 rounded-md border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2 py-0.5 text-[10.5px] font-medium text-[var(--color-text-secondary)] transition-colors hover:bg-[var(--color-surface-3)] hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
          >
            <Maximize2 className="h-2.5 w-2.5" aria-hidden="true" />
            放大
          </button>
        )}
      </div>

      {isMissing ? (
        <div
          className={`flex flex-col items-center justify-center rounded-lg border border-dashed border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] text-center text-xs text-[var(--color-text-muted)] ${
            compact ? "py-8" : "py-10"
          }`}
        >
          <ImageIcon className="h-5 w-5 opacity-50" aria-hidden="true" />
          <p className="mt-2">暂无{meta.shortLabel}截图</p>
        </div>
      ) : (
        <div
          className={`flex justify-center overflow-hidden rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] ${
            isMobile ? "py-2" : ""
          }`}
        >
          <div
            className={`relative inline-block overflow-hidden ${
              isMobile ? (compact ? "w-full max-w-[210px]" : "w-full max-w-[260px]") : "w-full"
            }`}
          >
            <button
              type="button"
              onClick={() => onOpenLightbox(viewport)}
              aria-label={`放大查看 v${versionN} ${meta.label} 截图`}
              className="block w-full focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
            >
              <AuthImage
                src={src}
                alt={`v${versionN} ${meta.label} 验收截图`}
                width={meta.width}
                height={meta.height}
                className="block h-auto w-full object-contain"
                onLoad={(e) => {
                  const img = e.currentTarget;
                  if (img.naturalWidth > 0 && img.naturalHeight > 0) {
                    setNaturalSize({ w: img.naturalWidth, h: img.naturalHeight });
                  }
                }}
                onError={() => setImgFailed(true)}
              />
            </button>

            {/* Bounding-box overlays clipped strictly to visible viewport [0..vw, 0..vh] */}
            {showOverlay && overlayIssues.length > 0 && (
              <LintRectOverlay
                issues={overlayIssues}
                cssWidth={cssWidth}
                cssHeight={cssHeight}
                activeIssueKey={activeIssueKey}
                onHoverIssue={onHoverIssue}
              />
            )}
          </div>
        </div>
      )}
    </div>
  );
}

export function ReportTab({ projectId, version, loading }: ReportTabProps) {
  const [viewportMode, setViewportMode] = useState<ViewportDisplayMode>("d1280");
  const [showOverlay, setShowOverlay] = useState(true);
  const [activeLintKey, setActiveLintKey] = useState<string | null>(null);
  const [lightboxViewport, setLightboxViewport] = useState<ScreenshotViewport | null>(null);
  const [lightboxNaturalSize, setLightboxNaturalSize] = useState<{ w: number; h: number } | null>(
    null
  );
  const [expandedChecks, setExpandedChecks] = useState<Record<string, boolean>>({});

  useEffect(() => {
    setLightboxNaturalSize(null);
  }, [lightboxViewport, projectId, version?.n]);

  useEffect(() => {
    setLightboxViewport(null);
    setActiveLintKey(null);
    setViewportMode("d1280");
    setShowOverlay(true);
  }, [projectId, version?.n]);

  useEffect(() => {
    if (!lightboxViewport) return;
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") {
        setLightboxViewport(null);
      }
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [lightboxViewport]);

  function toggleCheck(id: string) {
    setExpandedChecks((prev) => ({ ...prev, [id]: !prev[id] }));
  }

  return (
    <div className="flex h-full flex-col bg-[var(--color-surface-0)] p-2.5">
      <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] shadow-2xl">
        {loading && !version ? (
          <div className="flex h-full items-center justify-center">
            <div className="flex items-center gap-2 text-xs text-[var(--color-text-secondary)]">
              <Loader2 className="h-4 w-4 animate-spin text-[var(--color-accent-text)]" aria-hidden="true" />
              加载验收报告中…
            </div>
          </div>
        ) : !version ? (
          <div className="flex h-full flex-col items-center justify-center px-6 text-center">
            <ShieldCheck className="h-8 w-8 text-[var(--color-text-muted)]" aria-hidden="true" />
            <p className="mt-3 text-sm font-medium text-[var(--color-text-primary)]">暂无验收报告</p>
            <p className="mt-1 text-xs text-[var(--color-text-muted)]">
              构建完成后将自动执行端到端验收并生成报告
            </p>
          </div>
        ) : (
          (() => {
            const { report, spec } = version;
            const checks = report?.checks ?? [];
            const passedCount = checks.filter((c) => c.pass).length;
            const totalCount = checks.length || spec?.acceptance_checks?.length || 0;
            const specCheckMap = new Map(
              (spec?.acceptance_checks ?? []).map((item) => [item.id, item])
            );
            const staticIssues = report?.issues ?? [];
            const lintIssues = report?.lint ?? [];
            const keyedLint = lintIssues.map((issue, idx) => ({
              key: `${issue.viewport}-${issue.rule}-${idx}`,
              issue,
            }));
            const errorLint = keyedLint.filter((item) => item.issue.severity === "error");
            const warnLint = keyedLint.filter((item) => item.issue.severity !== "error");
            const hasAnyRect = keyedLint.some((item) => Boolean(item.issue.rect));
            const desktopLint = keyedLint.filter((item) => item.issue.viewport === "d1280");
            const mobileLint = keyedLint.filter((item) => item.issue.viewport === "m375");

            const screenshotsList = version.screenshots;
            const desktopAvailable =
              screenshotsList === undefined ? true : screenshotsList.includes("d1280");
            const mobileAvailable =
              screenshotsList === undefined ? true : screenshotsList.includes("m375");

            const load = report?.load;

            function focusLintIssue(key: string, vp: ScreenshotViewport) {
              setActiveLintKey((prev) => (prev === key ? null : key));
              if (viewportMode !== "split" && viewportMode !== vp) {
                setViewportMode(vp);
              }
              if (!showOverlay) {
                setShowOverlay(true);
              }
            }

            return (
              <div className="flex-1 overflow-y-auto p-4">
                <div className="mx-auto w-full max-w-3xl space-y-4">
                  {/* Verdict Banner */}
                  <div
                    className={`flex flex-wrap items-center justify-between gap-3 rounded-xl border p-4 ${
                      version.unverified
                        ? "border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] text-[var(--color-text-primary)]"
                        : version.flagged
                          ? "border-amber-500/30 bg-amber-500/10 text-amber-100"
                          : "border-emerald-500/30 bg-emerald-500/10 text-emerald-100"
                    }`}
                  >
                    <div className="flex items-center gap-3">
                      {version.unverified ? (
                        <HelpCircle className="h-6 w-6 shrink-0 text-[var(--color-text-secondary)]" aria-hidden="true" />
                      ) : version.flagged ? (
                        <AlertTriangle className="h-6 w-6 shrink-0 text-amber-400" aria-hidden="true" />
                      ) : (
                        <CheckCircle2 className="h-6 w-6 shrink-0 text-emerald-400" aria-hidden="true" />
                      )}
                      <div>
                        <div className="flex items-center gap-2">
                          <span className="rounded bg-[var(--color-accent-soft)] px-1.5 py-0.5 font-mono text-xs font-semibold text-[var(--color-accent-text)]">
                            v{version.n}
                          </span>
                          <h3 className="text-sm font-semibold">
                            {version.unverified
                              ? "尚未执行自动验收"
                              : version.flagged
                                ? "验收存在待修复项"
                                : "浏览器验收全部通过"}
                          </h3>
                        </div>
                        <p className="mt-0.5 text-xs opacity-75">
                          {version.unverified
                            ? load?.harness_error || "继续修改或重新构建后将自动运行验收"
                            : `共运行 ${totalCount} 项交互与持久化检查，通过 ${passedCount} 项`}
                        </p>
                      </div>
                    </div>

                    {!version.unverified && (
                      <div className="flex items-center gap-2.5 text-xs">
                        <div className="rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)]/70 px-3 py-1.5 text-center">
                          <div className="text-[10px] text-[var(--color-text-secondary)]">通过</div>
                          <div className="font-mono font-semibold tabular-nums text-[var(--color-text-primary)]">
                            {passedCount}/{totalCount}
                          </div>
                        </div>
                        <div className="rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)]/70 px-3 py-1.5 text-center">
                          <div className="text-[10px] text-[var(--color-text-secondary)]">耗时</div>
                          <div className="font-mono font-semibold tabular-nums text-[var(--color-text-primary)]">
                            {formatDurationMs(report?.ms ?? 0) || "—"}
                          </div>
                        </div>
                      </div>
                    )}
                  </div>

                  {/* Load Diagnostics */}
                  {load && !version.unverified && (
                    <div className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] p-4">
                      <h4 className="text-xs font-semibold text-[var(--color-text-primary)]">
                        首屏加载诊断
                      </h4>
                      <div className="mt-3 grid grid-cols-2 gap-2.5 sm:grid-cols-4">
                        <div className="rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-2.5">
                          <div className="text-[11px] text-[var(--color-text-muted)]">首屏渲染</div>
                          <div
                            className={`mt-1 text-xs font-semibold ${
                              load.blank ? "text-rose-400" : "text-emerald-400"
                            }`}
                          >
                            {load.blank ? "白屏异常" : "正常渲染"}
                          </div>
                        </div>
                        <div className="rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-2.5">
                          <div className="text-[11px] text-[var(--color-text-muted)]">可见字符</div>
                          <div className="mt-1 font-mono text-xs font-semibold tabular-nums text-[var(--color-text-primary)]">
                            {formatNumber(load.visible_chars)}
                          </div>
                        </div>
                        <div className="rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-2.5">
                          <div className="text-[11px] text-[var(--color-text-muted)]">运行时错误</div>
                          <div
                            className={`mt-1 font-mono text-xs font-semibold tabular-nums ${
                              load.error_count > 0 ? "text-rose-400" : "text-emerald-400"
                            }`}
                          >
                            {load.error_count}
                          </div>
                        </div>
                        <div className="rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-2.5">
                          <div className="text-[11px] text-[var(--color-text-muted)]">缺失标记</div>
                          <div
                            className={`mt-1 font-mono text-xs font-semibold tabular-nums ${
                              (load.missing_testids?.length ?? 0) > 0
                                ? "text-amber-400"
                                : "text-emerald-400"
                            }`}
                          >
                            {load.missing_testids?.length ?? 0}
                          </div>
                        </div>
                      </div>

                      {load.first_error && (
                        <div className="mt-3 rounded-lg border border-rose-500/30 bg-rose-500/10 p-2.5 font-mono text-xs text-rose-200">
                          首个错误 ({load.first_error.kind} @L{load.first_error.line}:
                          {load.first_error.col})：{load.first_error.msg}
                        </div>
                      )}

                      {load.missing_testids && load.missing_testids.length > 0 && (
                        <div className="mt-3 flex flex-wrap items-center gap-1.5 text-xs">
                          <span className="text-amber-300">缺失 testid：</span>
                          {load.missing_testids.map((id) => (
                            <code
                              key={id}
                              translate="no"
                              className="rounded bg-amber-500/15 px-1.5 py-0.5 font-mono text-[11px] text-amber-200"
                            >
                              {id}
                            </code>
                          ))}
                        </div>
                      )}

                      {load.harness_error && (
                        <div className="mt-3 rounded-lg border border-rose-500/30 bg-rose-500/10 p-2.5 text-xs text-rose-200">
                          验证器异常：{load.harness_error}
                        </div>
                      )}
                    </div>
                  )}

                  {/* First-Screen Visual & Layout Lint + Dual Viewport Screenshots */}
                  <section
                    aria-label="首屏视觉与布局体检"
                    className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] p-4"
                  >
                    <div className="flex flex-wrap items-center justify-between gap-2.5">
                      <div className="flex flex-wrap items-center gap-2">
                        <h4 className="inline-flex items-center gap-1.5 text-xs font-semibold text-[var(--color-text-primary)]">
                          <ScanEye className="h-4 w-4 text-[var(--color-accent-text)]" aria-hidden="true" />
                          <span>首屏视觉与布局体检</span>
                        </h4>

                        {errorLint.length === 0 ? (
                          <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/15 px-2 py-0.5 text-[10.5px] font-medium text-emerald-300">
                            <CheckCircle2 className="h-3 w-3" aria-hidden="true" />
                            0 项视觉错误
                          </span>
                        ) : (
                          <span className="inline-flex items-center gap-1 rounded-full bg-rose-500/15 px-2 py-0.5 text-[10.5px] font-medium text-rose-300">
                            <XCircle className="h-3 w-3" aria-hidden="true" />
                            {errorLint.length} 项视觉错误
                          </span>
                        )}

                        {warnLint.length > 0 && (
                          <span className="inline-flex items-center gap-1 rounded-full bg-amber-500/15 px-2 py-0.5 text-[10.5px] font-medium text-amber-300">
                            <AlertTriangle className="h-3 w-3" aria-hidden="true" />
                            {warnLint.length} 条建议
                          </span>
                        )}
                      </div>

                      <div className="flex flex-wrap items-center gap-2">
                        {hasAnyRect && (
                          <button
                            type="button"
                            aria-pressed={showOverlay}
                            onClick={() => setShowOverlay((prev) => !prev)}
                            className={`inline-flex items-center gap-1 rounded-lg border px-2 py-1 text-[11px] font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] ${
                              showOverlay
                                ? "border-[var(--color-accent-border)] bg-[var(--color-accent-soft)] text-[var(--color-accent-text)]"
                                : "border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] text-[var(--color-text-secondary)] hover:text-[var(--color-text-primary)]"
                            }`}
                          >
                            <BoxSelect className="h-3 w-3" aria-hidden="true" />
                            标注框
                          </button>
                        )}

                        <div
                          role="tablist"
                          aria-label="切换体检截图视口"
                          className="inline-flex items-center rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-0.5 text-[11px]"
                        >
                          <button
                            type="button"
                            role="tab"
                            aria-selected={viewportMode === "d1280"}
                            onClick={() => setViewportMode("d1280")}
                            className={`inline-flex items-center gap-1 rounded-md px-2 py-1 font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] ${
                              viewportMode === "d1280"
                                ? "bg-[var(--color-surface-3)] text-[var(--color-text-primary)]"
                                : "text-[var(--color-text-muted)] hover:text-[var(--color-text-secondary)]"
                            }`}
                          >
                            <Monitor className="h-3 w-3" aria-hidden="true" />
                            <span>1280×800</span>
                          </button>
                          <button
                            type="button"
                            role="tab"
                            aria-selected={viewportMode === "m375"}
                            onClick={() => setViewportMode("m375")}
                            className={`inline-flex items-center gap-1 rounded-md px-2 py-1 font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] ${
                              viewportMode === "m375"
                                ? "bg-[var(--color-surface-3)] text-[var(--color-text-primary)]"
                                : "text-[var(--color-text-muted)] hover:text-[var(--color-text-secondary)]"
                            }`}
                          >
                            <Smartphone className="h-3 w-3" aria-hidden="true" />
                            <span>375×812</span>
                          </button>
                          <button
                            type="button"
                            role="tab"
                            aria-selected={viewportMode === "split"}
                            onClick={() => setViewportMode("split")}
                            className={`inline-flex items-center gap-1 rounded-md px-2 py-1 font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] ${
                              viewportMode === "split"
                                ? "bg-[var(--color-surface-3)] text-[var(--color-text-primary)]"
                                : "text-[var(--color-text-muted)] hover:text-[var(--color-text-secondary)]"
                            }`}
                          >
                            <Columns2 className="h-3 w-3" aria-hidden="true" />
                            <span>双端</span>
                          </button>
                        </div>
                      </div>
                    </div>

                    {/* Dual / Single Viewport Screenshot Preview */}
                    <div className="mt-3">
                      {viewportMode === "split" ? (
                        <div className="grid grid-cols-1 gap-3 md:grid-cols-[minmax(0,1.65fr)_minmax(0,1fr)]">
                          <ScreenshotViewportFrame
                            projectId={projectId}
                            versionN={version.n}
                            viewport="d1280"
                            available={desktopAvailable}
                            issues={desktopLint}
                            showOverlay={showOverlay}
                            activeIssueKey={activeLintKey}
                            onHoverIssue={setActiveLintKey}
                            onOpenLightbox={setLightboxViewport}
                            compact
                          />
                          <ScreenshotViewportFrame
                            projectId={projectId}
                            versionN={version.n}
                            viewport="m375"
                            available={mobileAvailable}
                            issues={mobileLint}
                            showOverlay={showOverlay}
                            activeIssueKey={activeLintKey}
                            onHoverIssue={setActiveLintKey}
                            onOpenLightbox={setLightboxViewport}
                            compact
                          />
                        </div>
                      ) : (
                        <ScreenshotViewportFrame
                          projectId={projectId}
                          versionN={version.n}
                          viewport={viewportMode}
                          available={viewportMode === "d1280" ? desktopAvailable : mobileAvailable}
                          issues={viewportMode === "d1280" ? desktopLint : mobileLint}
                          showOverlay={showOverlay}
                          activeIssueKey={activeLintKey}
                          onHoverIssue={setActiveLintKey}
                          onOpenLightbox={setLightboxViewport}
                        />
                      )}
                    </div>

                    {/* Structured Layout Lint Results */}
                    <div className="mt-3">
                      {keyedLint.length === 0 ? (
                        <div className="flex items-center gap-2 rounded-lg border border-emerald-500/20 bg-emerald-500/8 px-3 py-2 text-xs text-emerald-200/90">
                          <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-emerald-400" aria-hidden="true" />
                          <span>桌面端（1280×800）与移动端（375×812）首屏未检出布局溢出、重叠或对比度异常</span>
                        </div>
                      ) : (
                        <div className="space-y-3">
                          {errorLint.length > 0 && (
                            <div className="space-y-1.5">
                              <div className="flex items-center gap-1.5 text-[11px] font-semibold text-rose-300">
                                <XCircle className="h-3.5 w-3.5" aria-hidden="true" />
                                <span>视觉错误（{errorLint.length}）</span>
                              </div>
                              <div className="space-y-1.5">
                                {errorLint.map(({ key, issue }) => {
                                  const isSelected = activeLintKey === key;
                                  const vpLabel = VIEWPORT_META[issue.viewport]?.shortLabel ?? issue.viewport;
                                  return (
                                    <button
                                      key={key}
                                      type="button"
                                      onMouseEnter={() => setActiveLintKey(key)}
                                      onMouseLeave={() => setActiveLintKey((prev) => (prev === key ? null : prev))}
                                      onClick={() => focusLintIssue(key, issue.viewport)}
                                      className={`flex w-full flex-wrap items-start justify-between gap-2 rounded-lg border px-3 py-2 text-left text-xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-rose-400 ${
                                        isSelected
                                          ? "border-rose-400/60 bg-rose-500/18 text-rose-100"
                                          : "border-rose-500/25 bg-rose-500/10 text-rose-100/95 hover:bg-rose-500/15"
                                      }`}
                                    >
                                      <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
                                        <span className="rounded bg-rose-500/25 px-1.5 py-0.2 font-mono text-[10.5px] font-semibold text-rose-200">
                                          {issue.rule}
                                        </span>
                                        <span className="rounded bg-white/[0.07] px-1.5 py-0.2 text-[10px] font-medium text-rose-200/90">
                                          {vpLabel}
                                        </span>
                                        <span className="leading-relaxed">{issue.message}</span>
                                        {issue.selector && (
                                          <code
                                            translate="no"
                                            className="rounded bg-[var(--color-surface-0)]/80 px-1.5 py-0.2 font-mono text-[10px] text-rose-200/80"
                                          >
                                            {issue.selector}
                                          </code>
                                        )}
                                      </div>
                                      {issue.rect && (
                                        <span className="shrink-0 font-mono text-[10px] tabular-nums text-rose-300/85">
                                          {Math.round(issue.rect.x)},{Math.round(issue.rect.y)} ·{" "}
                                          {Math.round(issue.rect.w)}×{Math.round(issue.rect.h)}
                                        </span>
                                      )}
                                    </button>
                                  );
                                })}
                              </div>
                            </div>
                          )}

                          {warnLint.length > 0 && (
                            <div className="space-y-1.5">
                              <div className="flex items-center gap-1.5 text-[11px] font-semibold text-amber-300">
                                <AlertTriangle className="h-3.5 w-3.5" aria-hidden="true" />
                                <span>视觉建议（{warnLint.length}）</span>
                              </div>
                              <div className="space-y-1.5">
                                {warnLint.map(({ key, issue }) => {
                                  const isSelected = activeLintKey === key;
                                  const vpLabel = VIEWPORT_META[issue.viewport]?.shortLabel ?? issue.viewport;
                                  return (
                                    <button
                                      key={key}
                                      type="button"
                                      onMouseEnter={() => setActiveLintKey(key)}
                                      onMouseLeave={() => setActiveLintKey((prev) => (prev === key ? null : prev))}
                                      onClick={() => focusLintIssue(key, issue.viewport)}
                                      className={`flex w-full flex-wrap items-start justify-between gap-2 rounded-lg border px-3 py-2 text-left text-xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-400 ${
                                        isSelected
                                          ? "border-amber-400/60 bg-amber-500/18 text-amber-100"
                                          : "border-amber-500/25 bg-amber-500/10 text-amber-100/95 hover:bg-amber-500/15"
                                      }`}
                                    >
                                      <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
                                        <span className="rounded bg-amber-500/25 px-1.5 py-0.2 font-mono text-[10.5px] font-semibold text-amber-200">
                                          {issue.rule}
                                        </span>
                                        <span className="rounded bg-white/[0.07] px-1.5 py-0.2 text-[10px] font-medium text-amber-200/90">
                                          {vpLabel}
                                        </span>
                                        <span className="leading-relaxed">{issue.message}</span>
                                        {issue.selector && (
                                          <code
                                            translate="no"
                                            className="rounded bg-[var(--color-surface-0)]/80 px-1.5 py-0.2 font-mono text-[10px] text-amber-200/80"
                                          >
                                            {issue.selector}
                                          </code>
                                        )}
                                      </div>
                                      {issue.rect && (
                                        <span className="shrink-0 font-mono text-[10px] tabular-nums text-amber-300/85">
                                          {Math.round(issue.rect.x)},{Math.round(issue.rect.y)} ·{" "}
                                          {Math.round(issue.rect.w)}×{Math.round(issue.rect.h)}
                                        </span>
                                      )}
                                    </button>
                                  );
                                })}
                              </div>
                            </div>
                          )}
                        </div>
                      )}
                    </div>
                  </section>

                  {/* Static Issues */}
                  {staticIssues.length > 0 && (
                    <div className="rounded-xl border border-amber-500/25 bg-[var(--color-surface-0)] p-4">
                      <h4 className="text-xs font-semibold text-amber-300">
                        静态检查问题（{staticIssues.length}）
                      </h4>
                      <div className="mt-2.5 space-y-1.5">
                        {staticIssues.map((issue, idx) => (
                          <div
                            key={idx}
                            className="flex items-start justify-between gap-2 rounded-lg bg-amber-500/10 px-3 py-2 text-xs text-amber-100"
                          >
                            <div>
                              <code
                                translate="no"
                                className="mr-1.5 rounded bg-amber-500/20 px-1.5 py-0.5 font-mono text-[11px] text-amber-200"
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
                    </div>
                  )}

                  {/* Per-Check Results */}
                  <div className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] p-4">
                    <div className="flex items-center justify-between">
                      <h4 className="text-xs font-semibold text-[var(--color-text-primary)]">
                        检查项明细（{checks.length}）
                      </h4>
                      {report?.ms > 0 && (
                        <span className="inline-flex items-center gap-1 font-mono text-[11px] tabular-nums text-[var(--color-text-muted)]">
                          <Clock className="h-3 w-3" aria-hidden="true" />
                          {formatDurationMs(report.ms)}
                        </span>
                      )}
                    </div>

                    {checks.length === 0 ? (
                      <p className="mt-3 text-xs text-[var(--color-text-muted)]">暂无检查记录</p>
                    ) : (
                      <div className="mt-3 space-y-2">
                        {checks.map((chk) => {
                          const specCheck = specCheckMap.get(chk.id);
                          const isOpen = Boolean(expandedChecks[chk.id]) || !chk.pass;

                          return (
                            <div
                              key={chk.id}
                              className={`overflow-hidden rounded-xl border ${
                                chk.pass
                                  ? "border-[var(--color-border-subtle)] bg-[var(--color-surface-1)]"
                                  : "border-rose-500/30 bg-rose-500/8"
                              }`}
                            >
                              <button
                                type="button"
                                onClick={() => toggleCheck(chk.id)}
                                aria-expanded={isOpen}
                                className="flex w-full items-center justify-between gap-2 px-3 py-2.5 text-left transition-colors hover:bg-white/[0.03] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-[var(--color-accent)]"
                              >
                                <div className="flex min-w-0 items-center gap-2">
                                  {chk.pass ? (
                                    <CheckCircle2 className="h-4 w-4 shrink-0 text-emerald-400" aria-hidden="true" />
                                  ) : (
                                    <XCircle className="h-4 w-4 shrink-0 text-rose-400" aria-hidden="true" />
                                  )}
                                  <code
                                    translate="no"
                                    className="shrink-0 rounded bg-[var(--color-surface-2)] px-1.5 py-0.5 font-mono text-[11px] text-[var(--color-text-primary)]"
                                  >
                                    {chk.id}
                                  </code>
                                  <span className="truncate text-xs font-medium text-[var(--color-text-primary)]">
                                    {specCheck?.desc || (chk.pass ? "检查通过" : chk.reason)}
                                  </span>
                                </div>

                                <div className="flex shrink-0 items-center gap-2">
                                  <span
                                    className={`rounded-full px-2 py-0.5 text-[10px] font-semibold ${
                                      chk.pass
                                        ? "bg-emerald-500/15 text-emerald-300"
                                        : "bg-rose-500/20 text-rose-300"
                                    }`}
                                  >
                                    {chk.pass ? "PASS" : `FAIL #${chk.failed_step + 1}`}
                                  </span>
                                  {isOpen ? (
                                    <ChevronDown className="h-3.5 w-3.5 text-[var(--color-text-muted)]" aria-hidden="true" />
                                  ) : (
                                    <ChevronRight className="h-3.5 w-3.5 text-[var(--color-text-muted)]" aria-hidden="true" />
                                  )}
                                </div>
                              </button>

                              {isOpen && (
                                <div className="space-y-2 border-t border-[var(--color-border-subtle)] px-3 py-2.5 text-xs">
                                  {!chk.pass && (
                                    <div className="rounded-lg border border-rose-500/25 bg-rose-500/10 p-2.5 text-rose-200">
                                      <div className="font-medium">
                                        失败原因（第 {chk.failed_step + 1} 步）：
                                        {chk.reason || "断言未通过"}
                                      </div>
                                      {chk.error && (
                                        <div className="mt-1 font-mono text-[11px] text-rose-300">
                                          {chk.error.kind} @L{chk.error.line}:{chk.error.col} —{" "}
                                          {chk.error.msg}
                                        </div>
                                      )}
                                      {chk.excerpt && (
                                        <div className="mt-1.5 rounded bg-[var(--color-surface-0)] p-2 font-mono text-[11px] text-[var(--color-text-secondary)]">
                                          页面摘要：{chk.excerpt}
                                        </div>
                                      )}
                                    </div>
                                  )}

                                  {specCheck?.steps && specCheck.steps.length > 0 && (
                                    <div className="space-y-1">
                                      <div className="text-[11px] font-medium text-[var(--color-text-muted)]">
                                        执行步骤（{specCheck.steps.length}）
                                      </div>
                                      <ol className="space-y-1 font-mono text-[11px] text-[var(--color-text-secondary)]">
                                        {specCheck.steps.map((step, sIdx) => {
                                          const failedHere =
                                            !chk.pass && chk.failed_step === sIdx;
                                          return (
                                            <li
                                              key={sIdx}
                                              className={`rounded px-2 py-1 ${
                                                failedHere
                                                  ? "bg-rose-500/20 font-semibold text-rose-200"
                                                  : "bg-[var(--color-surface-2)]/70"
                                              }`}
                                            >
                                              {sIdx + 1}. {JSON.stringify(step)}
                                            </li>
                                          );
                                        })}
                                      </ol>
                                    </div>
                                  )}
                                </div>
                              )}
                            </div>
                          );
                        })}
                      </div>
                    )}
                  </div>
                </div>

                {/* Lightbox Modal for Active Viewport Screenshot (reuses LintRectOverlay) */}
                {lightboxViewport && (() => {
                  const lbMeta = VIEWPORT_META[lightboxViewport];
                  const lbIssues = (lightboxViewport === "d1280" ? desktopLint : mobileLint).filter(
                    (item) => Boolean(item.issue.rect)
                  );
                  const lbCssWidth = lbMeta.width;
                  const lbCssHeight =
                    lightboxNaturalSize && lightboxNaturalSize.w > 0
                      ? (lightboxNaturalSize.h / lightboxNaturalSize.w) * lbCssWidth
                      : lbMeta.height;

                  return (
                    <div
                      role="dialog"
                      aria-modal="true"
                      aria-label={`${lbMeta.label} 验收截图大图`}
                      className="fixed inset-0 z-50 flex items-center justify-center overscroll-contain bg-black/85 p-4 backdrop-blur-xs"
                      onClick={() => setLightboxViewport(null)}
                    >
                      <div
                        className="fixed top-4 right-4 z-10 flex items-center gap-2"
                        onClick={(e) => e.stopPropagation()}
                      >
                        {lbIssues.length > 0 && (
                          <button
                            type="button"
                            aria-pressed={showOverlay}
                            onClick={() => setShowOverlay((prev) => !prev)}
                            className={`inline-flex items-center gap-1 rounded-full px-3 py-1 text-xs font-medium backdrop-blur-xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white ${
                              showOverlay
                                ? "bg-[var(--color-accent)] text-white"
                                : "bg-white/15 text-white/80 hover:bg-white/25"
                            }`}
                          >
                            <BoxSelect className="h-3.5 w-3.5" aria-hidden="true" />
                            标注框
                          </button>
                        )}
                        <span className="rounded-full bg-white/15 px-3 py-1 text-xs font-medium text-white backdrop-blur-xs">
                          {lbMeta.label}
                        </span>
                        <button
                          type="button"
                          onClick={() => setLightboxViewport(null)}
                          className="rounded-full bg-white/15 p-2 text-white transition-colors hover:bg-white/25 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white"
                          aria-label="关闭大图"
                        >
                          <X className="h-5 w-5" aria-hidden="true" />
                        </button>
                      </div>
                      <div
                        className="relative inline-block overflow-hidden rounded-xl bg-white shadow-2xl"
                        onClick={(e) => e.stopPropagation()}
                      >
                        <AuthImage
                          src={api.screenshotUrl(projectId, version.n, {
                            viewport: lightboxViewport,
                          })}
                          alt={`v${version.n} ${lbMeta.label} 验收截图大图`}
                          width={lbMeta.width}
                          height={lbMeta.height}
                          className="block max-h-[92vh] max-w-[94vw] object-contain"
                          onLoad={(e) => {
                            const img = e.currentTarget;
                            if (img.naturalWidth > 0 && img.naturalHeight > 0) {
                              setLightboxNaturalSize({
                                w: img.naturalWidth,
                                h: img.naturalHeight,
                              });
                            }
                          }}
                        />
                        {showOverlay && lbIssues.length > 0 && (
                          <LintRectOverlay
                            issues={lbIssues}
                            cssWidth={lbCssWidth}
                            cssHeight={lbCssHeight}
                            activeIssueKey={activeLintKey}
                            onHoverIssue={setActiveLintKey}
                          />
                        )}
                      </div>
                    </div>
                  );
                })()}
              </div>
            );
          })()
        )}
      </div>
    </div>
  );
}
