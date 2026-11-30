import { useCallback, useEffect, useState } from "react";
import {
  Activity,
  Coins,
  Cpu,
  FolderKanban,
  Gauge,
  Image as ImageIcon,
  RefreshCw,
  Users,
} from "lucide-react";
import { adminApi, type AdminOverview } from "../../api/admin";
import { isAbortError } from "../../api/client";
import { formatNumber } from "../../utils/format";
import { AdminErrorBanner } from "./AdminShared";
import { computeSuccessRate, formatTokens, formatUSD } from "./adminUtils";

export function OverviewTab() {
  const [data, setData] = useState<AdminOverview | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(async (signal?: AbortSignal, silent = false) => {
    if (silent) {
      setRefreshing(true);
    } else {
      setLoading(true);
    }
    setError(null);
    try {
      const res = await adminApi.getOverview({ signal });
      setData(res);
    } catch (err) {
      if (isAbortError(err)) return;
      setError(err instanceof Error ? err.message : "加载概览数据失败");
    } finally {
      if (!signal?.aborted) {
        setLoading(false);
        setRefreshing(false);
      }
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal, false);
    return () => controller.abort();
  }, [load]);

  if (loading && !data) {
    return (
      <div className="space-y-4">
        <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 lg:grid-cols-4">
          {Array.from({ length: 4 }).map((_, i) => (
            <div
              key={i}
              className="h-32 animate-pulse rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-4"
            />
          ))}
        </div>
        <div className="grid grid-cols-1 gap-3.5 lg:grid-cols-2">
          <div className="h-40 animate-pulse rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)]" />
          <div className="h-40 animate-pulse rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)]" />
        </div>
      </div>
    );
  }

  if (error && !data) {
    return <AdminErrorBanner message={error} onRetry={() => void load(undefined, false)} />;
  }

  if (!data) return null;

  const waitingRuns = data.today_waiting_runs ?? 0;
  const terminalRuns = Math.max(0, data.today_runs - waitingRuns);
  const successRate = computeSuccessRate(data.today_done_runs, terminalRuns);
  const totalTokens = data.today_tokens_in + data.today_tokens_out;
  const hasGlobalCap = data.global_daily_cap > 0;
  const capPct = hasGlobalCap
    ? Math.min(100, Math.round((data.global_used_credits / data.global_daily_cap) * 1000) / 10)
    : 0;
  const capRemaining = hasGlobalCap
    ? Math.max(0, data.global_daily_cap - data.global_used_credits)
    : 0;
  const capBarColor =
    capPct >= 95
      ? "bg-rose-400"
      : capPct >= 80
        ? "bg-amber-400"
        : "bg-[var(--color-text-primary)]";

  return (
    <div className="space-y-5">
      {/* Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-[16px] font-medium text-[var(--color-text-primary)]">今日运行概览</h2>
          <p className="mt-0.5 text-[12.5px] text-[var(--color-text-muted)] tabular-nums">
            统计日 {data.day || "—"} · 时区 {data.timezone || "UTC"}
          </p>
        </div>
        <button
          type="button"
          disabled={refreshing}
          onClick={() => void load(undefined, true)}
          className="btn-secondary h-8 rounded-lg px-3 text-[12.5px]"
        >
          <RefreshCw
            className={`h-3.5 w-3.5 ${refreshing ? "animate-spin" : ""}`}
            aria-hidden="true"
          />
          刷新
        </button>
      </div>

      {error && <AdminErrorBanner message={error} onRetry={() => void load(undefined, true)} />}

      {/* 4-Card KPI Grid */}
      <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 lg:grid-cols-4">
        {/* KPI 1: Runs & Success Rate */}
        <div className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-4">
          <div className="flex items-center justify-between text-[12.5px] text-[var(--color-text-secondary)]">
            <span>今日运行与成功率</span>
            <Activity className="h-4 w-4 text-[var(--color-text-muted)]" aria-hidden="true" />
          </div>
          <div className="mt-3 flex items-baseline gap-2.5">
            <span className="text-[28px] leading-none font-semibold tracking-tight text-[var(--color-text-primary)] tabular-nums">
              {formatNumber(data.today_runs)}
            </span>
            {successRate !== null ? (
              <span
                className={`inline-flex items-center rounded-full border px-2 py-0.5 text-[11px] font-medium tabular-nums ${
                  successRate >= 90
                    ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-300"
                    : successRate >= 70
                      ? "border-amber-500/30 bg-amber-500/10 text-amber-300"
                      : "border-rose-500/30 bg-rose-500/10 text-rose-300"
                }`}
              >
                成功率 {successRate}%
              </span>
            ) : (
              <span className="text-[12px] text-[var(--color-text-muted)]">暂无完成样本</span>
            )}
          </div>
          <div className="mt-3 flex flex-wrap items-center gap-x-3 gap-y-1 text-[12px] text-[var(--color-text-muted)] tabular-nums">
            <span className="text-emerald-300/90">完成 {formatNumber(data.today_done_runs)}</span>
            <span className="text-rose-300/90">失败 {formatNumber(data.today_error_runs)}</span>
            <span>停止 {formatNumber(data.today_stopped_runs)}</span>
            {waitingRuns > 0 && (
              <span className="text-amber-300/90">待确认 {formatNumber(waitingRuns)}</span>
            )}
          </div>
        </div>

        {/* KPI 2: Credits & Estimated USD Cost */}
        <div className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-4">
          <div className="flex items-center justify-between text-[12.5px] text-[var(--color-text-secondary)]">
            <span>今日积分与估算成本</span>
            <Coins className="h-4 w-4 text-[var(--color-text-muted)]" aria-hidden="true" />
          </div>
          <div className="mt-3 flex items-baseline gap-2.5">
            <span className="font-mono text-[28px] leading-none font-semibold tracking-tight text-[var(--color-text-primary)] tabular-nums">
              {formatUSD(data.today_cost_usd)}
            </span>
            <span className="text-[12px] text-[var(--color-text-muted)]">USD</span>
          </div>
          <div className="mt-3 text-[12px] text-[var(--color-text-secondary)] tabular-nums">
            今日消耗{" "}
            <span className="font-medium text-[var(--color-text-primary)]">
              {formatNumber(data.today_credits)}
            </span>{" "}
            积分
          </div>
        </div>

        {/* KPI 3: Users & Active Today */}
        <div className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-4">
          <div className="flex items-center justify-between text-[12.5px] text-[var(--color-text-secondary)]">
            <span>用户与今日活跃</span>
            <Users className="h-4 w-4 text-[var(--color-text-muted)]" aria-hidden="true" />
          </div>
          <div className="mt-3 flex items-baseline gap-2">
            <span className="text-[28px] leading-none font-semibold tracking-tight text-[var(--color-text-primary)] tabular-nums">
              {formatNumber(data.active_users_today)}
            </span>
            <span className="text-[12.5px] text-[var(--color-text-muted)]">今日活跃</span>
          </div>
          <div className="mt-3 text-[12px] text-[var(--color-text-secondary)] tabular-nums">
            注册用户总数{" "}
            <span className="font-medium text-[var(--color-text-primary)]">
              {formatNumber(data.total_users)}
            </span>
          </div>
        </div>

        {/* KPI 4: Projects & Published */}
        <div className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-4">
          <div className="flex items-center justify-between text-[12.5px] text-[var(--color-text-secondary)]">
            <span>项目与已发布应用</span>
            <FolderKanban className="h-4 w-4 text-[var(--color-text-muted)]" aria-hidden="true" />
          </div>
          <div className="mt-3 flex items-baseline gap-2">
            <span className="text-[28px] leading-none font-semibold tracking-tight text-[var(--color-text-primary)] tabular-nums">
              {formatNumber(data.total_projects)}
            </span>
            <span className="text-[12.5px] text-[var(--color-text-muted)]">累计项目</span>
          </div>
          <div className="mt-3 text-[12px] text-[var(--color-text-secondary)] tabular-nums">
            已上线发布{" "}
            <span className="font-medium text-[var(--color-accent-text)]">
              {formatNumber(data.published_projects)}
            </span>{" "}
            个
          </div>
        </div>
      </div>

      {/* Token/Image breakdown + Global daily cap progress */}
      <div className="grid grid-cols-1 gap-3.5 lg:grid-cols-2">
        {/* Token & Image Details */}
        <div className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-5">
          <div className="flex items-center justify-between">
            <div className="flex items-center gap-2 text-[14px] font-medium text-[var(--color-text-primary)]">
              <Cpu className="h-4 w-4 text-[var(--color-text-secondary)]" aria-hidden="true" />
              <span>Token 与生图明细</span>
            </div>
            <span className="text-[12px] text-[var(--color-text-muted)] tabular-nums">
              合计 {formatTokens(totalTokens)} tokens
            </span>
          </div>

          <div className="mt-4 grid grid-cols-3 gap-3">
            <div className="rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-3.5 py-3">
              <div className="text-[11.5px] text-[var(--color-text-muted)]">输入 Token</div>
              <div
                className="mt-1.5 font-mono text-[18px] font-medium text-[var(--color-text-primary)] tabular-nums"
                title={formatNumber(data.today_tokens_in)}
              >
                {formatTokens(data.today_tokens_in)}
              </div>
              <div className="mt-0.5 text-[11px] text-[var(--color-text-muted)] tabular-nums">
                {formatNumber(data.today_tokens_in)}
              </div>
            </div>

            <div className="rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-3.5 py-3">
              <div className="text-[11.5px] text-[var(--color-text-muted)]">输出 Token</div>
              <div
                className="mt-1.5 font-mono text-[18px] font-medium text-[var(--color-text-primary)] tabular-nums"
                title={formatNumber(data.today_tokens_out)}
              >
                {formatTokens(data.today_tokens_out)}
              </div>
              <div className="mt-0.5 text-[11px] text-[var(--color-text-muted)] tabular-nums">
                {formatNumber(data.today_tokens_out)}
              </div>
            </div>

            <div className="rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-3.5 py-3">
              <div className="flex items-center gap-1 text-[11.5px] text-[var(--color-text-muted)]">
                <ImageIcon className="h-3 w-3" aria-hidden="true" />
                <span>今日生图</span>
              </div>
              <div className="mt-1.5 font-mono text-[18px] font-medium text-[var(--color-text-primary)] tabular-nums">
                {formatNumber(data.today_images)}
              </div>
              <div className="mt-0.5 text-[11px] text-[var(--color-text-muted)]">张</div>
            </div>
          </div>
        </div>

        {/* Global Daily Cap */}
        <div className="flex flex-col justify-between rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-5">
          <div className="flex items-center justify-between gap-3">
            <div className="flex items-center gap-2 text-[14px] font-medium text-[var(--color-text-primary)]">
              <Gauge className="h-4 w-4 text-[var(--color-text-secondary)]" aria-hidden="true" />
              <span>全站每日积分总闸</span>
            </div>
            {hasGlobalCap ? (
              <span className="font-mono text-[12.5px] font-medium text-[var(--color-text-primary)] tabular-nums">
                {capPct}%
              </span>
            ) : (
              <span className="rounded-full border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2 py-0.5 text-[11px] text-[var(--color-text-secondary)]">
                未设上限
              </span>
            )}
          </div>

          {hasGlobalCap ? (
            <div className="mt-4 space-y-3">
              <div
                role="progressbar"
                aria-valuenow={data.global_used_credits}
                aria-valuemin={0}
                aria-valuemax={data.global_daily_cap}
                aria-label="全站每日积分使用进度"
                className="h-2.5 w-full overflow-hidden rounded-full bg-[var(--color-surface-3)]"
              >
                <div
                  className={`h-full rounded-full transition-[width] duration-300 ${capBarColor}`}
                  style={{ width: `${capPct}%` }}
                />
              </div>

              <div className="flex flex-wrap items-center justify-between gap-2 text-[12.5px] tabular-nums">
                <span className="text-[var(--color-text-secondary)]">
                  已消耗{" "}
                  <span className="font-medium text-[var(--color-text-primary)]">
                    {formatNumber(data.global_used_credits)}
                  </span>{" "}
                  / {formatNumber(data.global_daily_cap)} 积分
                </span>
                <span className="text-[var(--color-text-muted)]">
                  剩余 {formatNumber(capRemaining)} 积分
                </span>
              </div>
            </div>
          ) : (
            <div className="mt-4 rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-3.5 py-3 text-[12.5px] text-[var(--color-text-secondary)] tabular-nums">
              今日全站已消耗{" "}
              <span className="font-medium text-[var(--color-text-primary)]">
                {formatNumber(data.global_used_credits)}
              </span>{" "}
              积分。当前未配置全站每日总闸，可在「站点与模型」页设置全局上限以控制成本。
            </div>
          )}

          <p className="mt-3 text-[11.5px] text-[var(--color-text-muted)]">
            全站总闸在每日零点（{data.timezone || "UTC"}）自动重置。
          </p>
        </div>
      </div>
    </div>
  );
}
