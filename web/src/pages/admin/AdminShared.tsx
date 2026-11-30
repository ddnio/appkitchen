import { useEffect, useId, type ReactNode } from "react";
import { AlertCircle, ChevronLeft, ChevronRight, RefreshCw, X } from "lucide-react";
import { computeTotalPages } from "./adminUtils";

export const adminInputClass =
  "h-9 w-full rounded-lg border border-[var(--color-border-strong)] bg-[var(--color-surface-2)] px-3 text-[13px] text-[var(--color-text-primary)] placeholder:text-[var(--color-text-muted)] transition-colors focus:outline-none focus-visible:border-[var(--color-border-focus)] disabled:cursor-not-allowed disabled:opacity-50";

export function AdminErrorBanner({
  message,
  onRetry,
}: {
  message: string;
  onRetry?: () => void;
}) {
  return (
    <div
      role="alert"
      className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-rose-500/30 bg-rose-500/10 px-4 py-3 text-[13px] text-rose-200"
    >
      <div className="flex items-center gap-2.5 min-w-0">
        <AlertCircle className="h-4 w-4 shrink-0 text-rose-400" aria-hidden="true" />
        <span className="break-words">{message}</span>
      </div>
      {onRetry && (
        <button
          type="button"
          onClick={onRetry}
          className="btn-secondary h-7 rounded-md px-2.5 text-[12px]"
        >
          <RefreshCw className="h-3 w-3" aria-hidden="true" />
          重试
        </button>
      )}
    </div>
  );
}

export function AdminPagination({
  page,
  limit,
  total,
  loading,
  onPageChange,
}: {
  page: number;
  limit: number;
  total: number;
  loading?: boolean;
  onPageChange: (nextPage: number) => void;
}) {
  const totalPages = computeTotalPages(total, limit);
  const canPrev = page > 1 && !loading;
  const canNext = page < totalPages && !loading;

  return (
    <div className="flex flex-wrap items-center justify-between gap-3 border-t border-[var(--color-border-subtle)] px-4 py-3 text-[12.5px] text-[var(--color-text-secondary)]">
      <div className="tabular-nums">
        共 <span className="font-medium text-[var(--color-text-primary)]">{total}</span> 条 · 第{" "}
        <span className="font-medium text-[var(--color-text-primary)]">{page}</span> / {totalPages}{" "}
        页
      </div>
      <div className="flex items-center gap-1.5">
        <button
          type="button"
          disabled={!canPrev}
          onClick={() => onPageChange(page - 1)}
          className="btn-secondary h-7.5 rounded-md px-2.5 text-[12px]"
        >
          <ChevronLeft className="h-3.5 w-3.5" aria-hidden="true" />
          上一页
        </button>
        <button
          type="button"
          disabled={!canNext}
          onClick={() => onPageChange(page + 1)}
          className="btn-secondary h-7.5 rounded-md px-2.5 text-[12px]"
        >
          下一页
          <ChevronRight className="h-3.5 w-3.5" aria-hidden="true" />
        </button>
      </div>
    </div>
  );
}

export function AdminModal({
  title,
  description,
  busy = false,
  onClose,
  children,
}: {
  title: string;
  description?: string;
  busy?: boolean;
  onClose: () => void;
  children: ReactNode;
}) {
  const titleId = useId();

  useEffect(() => {
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape" && !busy) {
        onClose();
      }
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [busy, onClose]);

  return (
    <div
      className="fixed inset-0 z-[100] flex items-center justify-center bg-black/65 px-4 py-6 backdrop-blur-[2px]"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget && !busy) onClose();
      }}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        className="animate-preview-fade-in relative w-full max-w-[440px] rounded-2xl border border-[var(--color-border-strong)] bg-[var(--color-surface-1)] p-5 shadow-[0_24px_64px_-16px_rgba(0,0,0,0.65)]"
      >
        <button
          type="button"
          onClick={onClose}
          disabled={busy}
          aria-label="关闭"
          className="btn-ghost absolute top-3.5 right-3.5 h-7 w-7 rounded-md"
        >
          <X className="h-4 w-4" aria-hidden="true" />
        </button>

        <h3
          id={titleId}
          className="pr-8 text-[16px] leading-snug font-medium text-[var(--color-text-primary)]"
        >
          {title}
        </h3>
        {description && (
          <p className="mt-1 text-[13px] text-[var(--color-text-secondary)]">{description}</p>
        )}
        <div className="mt-4">{children}</div>
      </div>
    </div>
  );
}
