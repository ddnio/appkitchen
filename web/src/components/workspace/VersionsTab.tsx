import { useState } from "react";
import {
  Clock,
  Eye,
  FileDiff,
  Globe,
  History,
  Loader2,
  RotateCcw,
  Zap,
} from "lucide-react";
import { api } from "../../api/client";
import type { VersionMeta } from "../../types";
import {
  formatCompileMs,
  formatDurationMs,
  formatRelativeTime,
  routeLabel,
} from "../../utils/format";
import { VerificationBadge } from "../StatusBadge";
import { AuthImage } from "../ui/AuthImage";

interface VersionsTabProps {
  projectId: string;
  versions: VersionMeta[];
  selectedVersionN: number | null;
  publishedVersionN: number;
  isRunning: boolean;
  onSelectVersion: (
    n: number,
    switchTab?: "preview" | "report" | "code",
    options?: { openDiff?: boolean }
  ) => void;
  onRestoreVersion: (n: number) => Promise<void>;
}

export function VersionsTab({
  projectId,
  versions,
  selectedVersionN,
  publishedVersionN,
  isRunning,
  onSelectVersion,
  onRestoreVersion,
}: VersionsTabProps) {
  const [confirmRestoreN, setConfirmRestoreN] = useState<number | null>(null);
  const [restoringN, setRestoringN] = useState<number | null>(null);

  const sortedVersions = [...versions].sort((a, b) => b.n - a.n);
  const latestN = sortedVersions[0]?.n ?? 0;

  async function handleConfirmRestore(n: number) {
    setRestoringN(n);
    try {
      await onRestoreVersion(n);
    } finally {
      setRestoringN(null);
      setConfirmRestoreN(null);
    }
  }

  return (
    <div className="flex h-full flex-col bg-[var(--color-surface-0)] p-2.5">
      <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] shadow-2xl">
        {sortedVersions.length === 0 ? (
          <div className="flex h-full flex-col items-center justify-center px-6 text-center">
            <History className="h-8 w-8 text-[var(--color-text-muted)]" aria-hidden="true" />
            <p className="mt-3 text-sm font-medium text-[var(--color-text-primary)]">暂无版本记录</p>
            <p className="mt-1 text-xs text-[var(--color-text-muted)]">
              每次构建都会生成版本快照，支持随时预览与恢复
            </p>
          </div>
        ) : (
          <>
            <div className="flex shrink-0 items-center justify-between border-b border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] px-4 py-2.5">
              <div>
                <h3 className="text-xs font-semibold text-[var(--color-text-primary)]">
                  版本历史（{sortedVersions.length}）
                </h3>
                <p className="text-[11px] text-[var(--color-text-muted)]">
                  恢复旧版本会生成新版本号，代码回退且应用数据保留
                </p>
              </div>
            </div>

            <div className="flex-1 space-y-2.5 overflow-y-auto p-4">
              {sortedVersions.map((ver) => {
                const isSelected = ver.n === selectedVersionN;
                const isLatest = ver.n === latestN;
                const isPublished = publishedVersionN > 0 && ver.n === publishedVersionN;
                const isConfirming = confirmRestoreN === ver.n;
                const isRestoring = restoringN === ver.n;
                const canDiff = ver.parent_n > 0 || ver.n > 1;
                const compileInfo = formatCompileMs(ver.compile_ms);

                return (
                  <div
                    key={ver.n}
                    className={`overflow-hidden rounded-xl border transition-colors ${
                      isSelected
                        ? "border-[var(--color-card-version-border)] bg-[var(--color-card-version-bg)]"
                        : "border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] hover:border-[var(--color-border-strong)]"
                    }`}
                  >
                    <div className="flex flex-col gap-3 p-3.5 sm:flex-row">
                      {/* Thumbnail */}
                      <button
                        type="button"
                        onClick={() => onSelectVersion(ver.n, "preview")}
                        className="relative h-24 w-full shrink-0 overflow-hidden rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] sm:w-36"
                        title={`预览 v${ver.n}`}
                        aria-label={`预览版本 v${ver.n}`}
                      >
                        {ver.has_screenshot ? (
                          <AuthImage
                            src={api.screenshotUrl(projectId, ver.n)}
                            alt={`v${ver.n} 缩略图`}
                            width={144}
                            height={96}
                            className="h-full w-full object-cover object-top"
                            fallback={
                              <div className="flex h-full w-full items-center justify-center font-mono text-xs text-[var(--color-text-muted)]">
                                v{ver.n}
                              </div>
                            }
                          />
                        ) : (
                          <div className="flex h-full w-full items-center justify-center font-mono text-xs text-[var(--color-text-muted)]">
                            v{ver.n}
                          </div>
                        )}
                      </button>

                      {/* Metadata */}
                      <div className="flex min-w-0 flex-1 flex-col justify-between">
                        <div>
                          <div className="flex flex-wrap items-center gap-1.5">
                            <span className="rounded-md bg-[var(--color-accent-soft)] px-2 py-0.5 font-mono text-xs font-semibold tabular-nums text-[var(--color-accent-text)]">
                              v{ver.n}
                            </span>
                            {isLatest && (
                              <span className="rounded-full bg-white/[0.08] px-2 py-0.5 text-[11px] font-medium text-[var(--color-text-primary)]">
                                最新
                              </span>
                            )}
                            {isSelected && (
                              <span className="rounded-full bg-[var(--color-accent)]/25 px-2 py-0.5 text-[11px] font-medium text-[var(--color-accent-text)]">
                                当前预览
                              </span>
                            )}
                            {isPublished && (
                              <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/15 px-2 py-0.5 text-[11px] font-medium text-emerald-300">
                                <Globe className="h-3 w-3" aria-hidden="true" />
                                线上版
                              </span>
                            )}
                            <span className="rounded-full border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2 py-0.5 text-[11px] text-[var(--color-text-secondary)]">
                              {routeLabel(ver.route)}
                            </span>
                            <VerificationBadge
                              flagged={ver.flagged}
                              unverified={ver.unverified}
                              checksPassed={ver.checks_passed}
                              checksTotal={ver.checks_total}
                              compact
                            />
                          </div>

                          <p className="mt-2 line-clamp-2 text-xs leading-relaxed text-[var(--color-text-secondary)]">
                            {ver.source_message ||
                              (ver.parent_n ? `基于 v${ver.parent_n}` : "初始构建版本")}
                          </p>
                        </div>

                        <div className="mt-3 flex flex-wrap items-center justify-between gap-2">
                          <div className="flex items-center gap-3 text-[11px] text-[var(--color-text-muted)]">
                            <span className="inline-flex items-center gap-1">
                              <Clock className="h-3 w-3" aria-hidden="true" />
                              {formatRelativeTime(ver.created_at)}
                            </span>
                            {ver.ms > 0 && ver.route !== "restore" && (
                              <span className="font-mono tabular-nums" title="自动验收耗时">
                                验收 {formatDurationMs(ver.ms)}
                              </span>
                            )}
                            {compileInfo && (
                              <span
                                className="inline-flex items-center gap-0.5 font-mono tabular-nums text-emerald-400/90"
                                title={compileInfo.detail}
                              >
                                <Zap className="h-3 w-3" aria-hidden="true" />
                                {compileInfo.label}
                              </span>
                            )}
                            {ver.parent_n > 0 && (
                              <span className="font-mono tabular-nums">源自 v{ver.parent_n}</span>
                            )}
                          </div>

                          <div className="flex items-center gap-1.5">
                            {canDiff && (
                              <button
                                type="button"
                                onClick={() => onSelectVersion(ver.n, "code", { openDiff: true })}
                                className="inline-flex items-center gap-1 rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2.5 py-1 text-xs font-medium text-[var(--color-text-secondary)] transition-colors hover:bg-[var(--color-surface-3)] hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
                                title={`对比 v${ver.parent_n || ver.n - 1} → v${ver.n} 的代码变更`}
                              >
                                <FileDiff className="h-3.5 w-3.5" aria-hidden="true" />
                                对比变更
                              </button>
                            )}
                            <button
                              type="button"
                              onClick={() => onSelectVersion(ver.n, "preview")}
                              className="inline-flex items-center gap-1 rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2.5 py-1 text-xs font-medium text-[var(--color-text-primary)] transition-colors hover:bg-[var(--color-surface-3)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
                            >
                              <Eye className="h-3.5 w-3.5" aria-hidden="true" />
                              预览
                            </button>

                            {!isLatest &&
                              (isConfirming ? (
                                <div className="flex items-center gap-1">
                                  <button
                                    type="button"
                                    disabled={isRestoring || isRunning}
                                    onClick={() => void handleConfirmRestore(ver.n)}
                                    className="inline-flex items-center gap-1 rounded-lg bg-[var(--color-accent)] px-2.5 py-1 text-xs font-medium text-white transition-colors hover:bg-[var(--color-accent-hover)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/60 disabled:opacity-50"
                                  >
                                    {isRestoring && (
                                      <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />
                                    )}
                                    确认恢复
                                  </button>
                                  <button
                                    type="button"
                                    onClick={() => setConfirmRestoreN(null)}
                                    className="rounded-lg px-2 py-1 text-xs text-[var(--color-text-secondary)] transition-colors hover:bg-[var(--color-surface-3)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
                                  >
                                    取消
                                  </button>
                                </div>
                              ) : (
                                <button
                                  type="button"
                                  disabled={isRunning}
                                  onClick={() => setConfirmRestoreN(ver.n)}
                                  className="inline-flex items-center gap-1 rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2.5 py-1 text-xs font-medium text-[var(--color-text-primary)] transition-colors hover:border-[var(--color-accent-border)] hover:bg-[var(--color-accent-soft)] hover:text-[var(--color-accent-text)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] disabled:opacity-40"
                                >
                                  <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />
                                  恢复此版本
                                </button>
                              ))}
                          </div>
                        </div>
                      </div>
                    </div>
                  </div>
                );
              })}
            </div>
          </>
        )}
      </div>
    </div>
  );
}
