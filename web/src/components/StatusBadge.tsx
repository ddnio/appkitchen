import { AlertTriangle, CheckCircle2, Clock, Globe, HelpCircle } from "lucide-react";

interface VerificationBadgeProps {
  versionCount?: number;
  flagged: boolean;
  unverified: boolean;
  checksPassed?: number;
  checksTotal?: number;
  compact?: boolean;
}

export function VerificationBadge({
  versionCount,
  flagged,
  unverified,
  checksPassed,
  checksTotal,
  compact = false,
}: VerificationBadgeProps) {
  if (versionCount === 0) {
    return (
      <span className="inline-flex items-center gap-1 rounded-full border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2 py-0.5 text-[11px] font-medium text-[var(--color-text-secondary)]">
        <Clock className="h-3 w-3" aria-hidden="true" />
        草稿
      </span>
    );
  }

  if (unverified) {
    return (
      <span className="inline-flex items-center gap-1 rounded-full border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2 py-0.5 text-[11px] font-medium text-[var(--color-text-secondary)]">
        <HelpCircle className="h-3 w-3" aria-hidden="true" />
        待验收
      </span>
    );
  }

  const ratio =
    checksPassed !== undefined && checksTotal !== undefined && checksTotal > 0
      ? ` ${checksPassed}/${checksTotal}`
      : "";

  if (flagged) {
    return (
      <span className="inline-flex items-center gap-1 rounded-full border border-amber-500/30 bg-amber-500/10 px-2 py-0.5 text-[11px] font-medium tabular-nums text-amber-300">
        <AlertTriangle className="h-3 w-3" aria-hidden="true" />
        {compact ? `待修复${ratio}` : `存在问题${ratio}`}
      </span>
    );
  }

  return (
    <span className="inline-flex items-center gap-1 rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-[11px] font-medium tabular-nums text-emerald-300">
      <CheckCircle2 className="h-3 w-3" aria-hidden="true" />
      {compact ? `通过${ratio}` : `验收通过${ratio}`}
    </span>
  );
}

export function PublishedBadge({
  slug,
  versionN,
}: {
  slug: string;
  versionN?: number;
}) {
  if (!slug) return null;
  return (
    <span className="inline-flex items-center gap-1 rounded-full border border-[var(--color-accent-border)] bg-[var(--color-accent-soft)] px-2 py-0.5 text-[11px] font-medium tabular-nums text-[var(--color-accent-text)]">
      <Globe className="h-3 w-3" aria-hidden="true" />
      已发布{versionN ? ` v${versionN}` : ""}
    </span>
  );
}
