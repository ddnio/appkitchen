import { Clock, ShieldCheck, Sparkles, Zap } from "lucide-react";
import { ApiError } from "../api/client";
import type { AuthUser, QuotaStatus, SiteInfo } from "../types";

export type QuotaTone = "normal" | "low" | "exhausted" | "unlimited";

export const LOW_QUOTA_THRESHOLD = 15;

export function getQuotaTone(quota: QuotaStatus): QuotaTone {
  if (quota.unlimited) return "unlimited";
  if (quota.remaining <= 0) return "exhausted";
  if (quota.remaining <= LOW_QUOTA_THRESHOLD) return "low";
  return "normal";
}

export function formatQuotaLabel(
  quota: QuotaStatus | null,
  isAdmin = false
): string | null {
  if (!quota) return null;
  if (quota.unlimited) return isAdmin ? "管理员 · 不限额" : "不限额";
  return `今日剩余 ${Math.max(0, quota.remaining)} / ${quota.limit} 积分`;
}

/** Format an RFC3339 reset timestamp into local time (e.g. "明日 08:00" or "今日 08:00"). */
export function formatResetTime(resetsAt: string | undefined, now: Date = new Date()): string {
  if (!resetsAt) return "";
  const d = new Date(resetsAt);
  if (Number.isNaN(d.getTime())) return "";

  const hh = String(d.getHours()).padStart(2, "0");
  const mm = String(d.getMinutes()).padStart(2, "0");
  const hm = `${hh}:${mm}`;

  const sameDay =
    d.getFullYear() === now.getFullYear() &&
    d.getMonth() === now.getMonth() &&
    d.getDate() === now.getDate();
  if (sameDay) return `今日 ${hm}`;

  const tomorrow = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1);
  const isTomorrow =
    d.getFullYear() === tomorrow.getFullYear() &&
    d.getMonth() === tomorrow.getMonth() &&
    d.getDate() === tomorrow.getDate();
  if (isTomorrow) return `明日 ${hm}`;

  return `${d.getMonth() + 1}月${d.getDate()}日 ${hm}`;
}

export interface QuotaGuidance {
  kind: "guest_login_required" | "guest_exhausted" | "user_exhausted";
  message: string;
  actionLabel?: string;
}

export function resolveQuotaGuidance(params: {
  quota: QuotaStatus | null;
  user: AuthUser | null;
  siteInfo: SiteInfo | null;
  now?: Date;
}): QuotaGuidance | null {
  const { quota, user, siteInfo, now } = params;
  const dailyCredits =
    siteInfo && siteInfo.daily_credit_quota > 0 ? siteInfo.daily_credit_quota : 100;
  const loginActionLabel = `登录领取每日 ${dailyCredits} 积分`;

  if (!user && siteInfo && !siteInfo.guest_generation) {
    return {
      kind: "guest_login_required",
      message: "当前站点需登录后使用构建功能",
      actionLabel: loginActionLabel,
    };
  }

  if (quota && !quota.unlimited && quota.remaining <= 0) {
    if (!user) {
      const registrationClosed = siteInfo?.registration_mode === "closed";
      return {
        kind: "guest_exhausted",
        message: registrationClosed
          ? "今日游客试用积分已用完，登录后当前游客项目将自动保存到账号"
          : `注册即得每天 ${dailyCredits} 积分，当前游客项目将自动保存到账号`,
        actionLabel: loginActionLabel,
      };
    }
    const resetLabel = formatResetTime(quota.resets_at, now);
    return {
      kind: "user_exhausted",
      message: resetLabel
        ? `今日积分已用完，将于${resetLabel} 重置`
        : "今日积分已用完，将于次日重置",
    };
  }

  return null;
}

export interface StartRunErrorOutcome {
  kind:
    | "too_many_concurrent_runs"
    | "quota_exceeded"
    | "login_required"
    | "llm_unconfigured"
    | "capacity_exhausted"
    | "conflict"
    | "unknown";
  message: string;
  toastKind: "error" | "info";
  shouldUpdateQuota: boolean;
  quota?: QuotaStatus;
  openAuth: boolean;
  authContextLabel?: string;
}

export function classifyStartRunError(
  err: unknown,
  ctx: { user: AuthUser | null; quota: QuotaStatus | null; siteInfo: SiteInfo | null; now?: Date }
): StartRunErrorOutcome {
  const { user, quota, siteInfo, now } = ctx;
  const dailyCredits =
    siteInfo && siteInfo.daily_credit_quota > 0 ? siteInfo.daily_credit_quota : 100;
  const registrationClosed = siteInfo?.registration_mode === "closed";

  if (err instanceof ApiError) {
    if (err.code === "too_many_concurrent_runs") {
      return {
        kind: "too_many_concurrent_runs",
        message: err.message || "当前同时运行的构建任务过多，请等待现有任务完成后再试",
        toastKind: "error",
        shouldUpdateQuota: false,
        openAuth: false,
      };
    }

    if (err.code === "quota_exceeded" || err.status === 429) {
      if (!user) {
        const inviteCopy = registrationClosed
          ? `今日游客试用积分已用完，登录后可获每天 ${dailyCredits} 积分，当前游客项目将自动保存到账号`
          : `注册即得每天 ${dailyCredits} 积分，当前游客项目将自动保存到账号`;
        return {
          kind: "quota_exceeded",
          message: err.message || inviteCopy,
          toastKind: "error",
          shouldUpdateQuota: true,
          quota: err.quota,
          openAuth: true,
          authContextLabel: inviteCopy,
        };
      }
      const guidance = resolveQuotaGuidance({
        quota: err.quota ?? quota,
        user,
        siteInfo,
        now,
      });
      return {
        kind: "quota_exceeded",
        message: err.message || guidance?.message || "今日积分已用完，请次日再试",
        toastKind: "error",
        shouldUpdateQuota: true,
        quota: err.quota,
        openAuth: false,
      };
    }

    if (err.code === "login_required") {
      return {
        kind: "login_required",
        message: err.message || "请先登录后再开始构建",
        toastKind: "info",
        shouldUpdateQuota: false,
        openAuth: true,
        authContextLabel: "登录后即可继续构建并保存你的项目",
      };
    }

    if (err.code === "llm_unconfigured") {
      return {
        kind: "llm_unconfigured",
        message: "模型服务尚未配置，请联系管理员在管理后台完成配置",
        toastKind: "error",
        shouldUpdateQuota: false,
        openAuth: false,
      };
    }

    if (err.code === "capacity_exhausted" || err.status === 503) {
      return {
        kind: "capacity_exhausted",
        message: err.message || "今日全站构建额度已达上限，将于次日重置，请稍后再试",
        toastKind: "error",
        shouldUpdateQuota: false,
        openAuth: false,
      };
    }

    if (err.status === 409) {
      return {
        kind: "conflict",
        message: err.message || "当前已有构建任务在运行",
        toastKind: "error",
        shouldUpdateQuota: false,
        openAuth: false,
      };
    }
  }

  return {
    kind: "unknown",
    message: err instanceof Error && err.message ? err.message : "启动构建失败",
    toastKind: "error",
    shouldUpdateQuota: false,
    openAuth: false,
  };
}

const PILL_TONE_CLASSES: Record<QuotaTone, string> = {
  normal:
    "border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] text-[var(--color-text-secondary)]",
  low: "border-amber-500/30 bg-amber-500/10 text-amber-300",
  exhausted: "border-rose-500/30 bg-rose-500/10 text-rose-300",
  unlimited:
    "border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] text-[var(--color-text-muted)]",
};

export interface QuotaBadgeProps {
  quota: QuotaStatus | null;
  user: AuthUser | null;
  siteInfo: SiteInfo | null;
  onOpenAuth?: () => void;
  compact?: boolean;
  /** Control which part renders: compact pill only, exhausted guidance only, or both. */
  mode?: "all" | "pill" | "guidance";
  className?: string;
}

export function QuotaBadge({
  quota,
  user,
  siteInfo,
  onOpenAuth,
  compact = false,
  mode = "all",
  className = "",
}: QuotaBadgeProps) {
  const isAdmin = user?.role === "admin";
  const guidance = resolveQuotaGuidance({ quota, user, siteInfo });
  const suppressZeroGuestPill =
    !user && siteInfo !== null && !siteInfo.guest_generation && (!quota || quota.limit <= 0);
  const label = suppressZeroGuestPill ? null : formatQuotaLabel(quota, isAdmin);
  const tone = quota ? getQuotaTone(quota) : null;

  const showPill = (mode === "all" || mode === "pill") && label !== null && tone !== null;
  const showGuidance = (mode === "all" || mode === "guidance") && guidance !== null;

  if (!showPill && !showGuidance) return null;

  const pillNode = showPill ? (
    <span
      title={
        quota && !quota.unlimited && quota.resets_at
          ? `每日额度重置时间：${formatResetTime(quota.resets_at) || quota.resets_at}`
          : undefined
      }
      className={`inline-flex shrink-0 items-center gap-1 rounded-full border font-medium tabular-nums whitespace-nowrap ${
        compact ? "px-2 py-0.5 text-[10.5px]" : "px-2.5 py-0.5 text-[11.5px]"
      } ${PILL_TONE_CLASSES[tone]}`}
    >
      {tone === "unlimited" && isAdmin ? (
        <ShieldCheck className="h-3 w-3 shrink-0" aria-hidden="true" />
      ) : (
        <Zap className="h-3 w-3 shrink-0" aria-hidden="true" />
      )}
      <span>{label}</span>
    </span>
  ) : null;

  const guidanceNode = showGuidance ? (
    <div
      role="status"
      className={`flex flex-wrap items-center justify-between gap-x-3 gap-y-1.5 rounded-xl border bg-[var(--color-surface-1)] ${
        guidance.kind === "user_exhausted" || guidance.kind === "guest_exhausted"
          ? "border-rose-500/25"
          : "border-[var(--color-border-subtle)]"
      } ${compact ? "px-2.5 py-1.5 text-[11.5px]" : "px-3.5 py-2 text-[12.5px]"}`}
    >
      <span className="flex min-w-0 items-center gap-1.5 text-[var(--color-text-secondary)]">
        {guidance.kind === "user_exhausted" ? (
          <Clock className="h-3.5 w-3.5 shrink-0 text-rose-300/80" aria-hidden="true" />
        ) : (
          <Sparkles className="h-3.5 w-3.5 shrink-0 text-[var(--color-text-muted)]" aria-hidden="true" />
        )}
        <span className="min-w-0 leading-snug">{guidance.message}</span>
      </span>
      {guidance.actionLabel && onOpenAuth && (
        <button
          type="button"
          onClick={onOpenAuth}
          className={`shrink-0 rounded-md border border-[var(--color-border-strong)] bg-[var(--color-surface-2)] font-medium text-[var(--color-text-primary)] transition-colors hover:border-[var(--color-border-focus)] hover:bg-[var(--color-surface-3)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/40 ${
            compact ? "px-2 py-0.5 text-[11px]" : "px-2.5 py-1 text-[12px]"
          }`}
        >
          {guidance.actionLabel}
        </button>
      )}
    </div>
  ) : null;

  if (mode === "pill") {
    return className ? <span className={className}>{pillNode}</span> : pillNode;
  }
  if (mode === "guidance") {
    return className ? <div className={className}>{guidanceNode}</div> : guidanceNode;
  }

  return (
    <div className={`flex flex-col gap-2 ${className}`.trim()}>
      {pillNode}
      {guidanceNode}
    </div>
  );
}
