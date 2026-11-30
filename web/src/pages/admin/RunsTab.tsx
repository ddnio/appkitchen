import { useCallback, useEffect, useState, type FormEvent } from "react";
import { Filter, RefreshCw, RotateCcw } from "lucide-react";
import { adminApi, type AdminRunRow } from "../../api/admin";
import { isAbortError } from "../../api/client";
import { formatDurationMs, formatNumber, routeLabel } from "../../utils/format";
import { AdminErrorBanner, AdminPagination, adminInputClass } from "./AdminShared";
import { formatAdminDateTime, formatAdminShortTime, formatTokens, formatUSD } from "./adminUtils";

const PAGE_LIMIT = 30;

interface RunsFilters {
  subject: string;
  day: string;
  outcome: string;
}

const EMPTY_FILTERS: RunsFilters = {
  subject: "",
  day: "",
  outcome: "",
};

function billingStatusBadge(status: AdminRunRow["status"]) {
  switch (status) {
    case "charged":
      return (
        <span className="inline-flex items-center rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-[10.5px] font-medium text-emerald-300">
          已扣费
        </span>
      );
    case "refunded":
      return (
        <span className="inline-flex items-center rounded-full border border-amber-500/30 bg-amber-500/10 px-2 py-0.5 text-[10.5px] font-medium text-amber-300">
          已退还
        </span>
      );
    default:
      return (
        <span className="inline-flex items-center rounded-full border border-[var(--color-border-strong)] bg-[var(--color-surface-2)] px-2 py-0.5 text-[10.5px] text-[var(--color-text-secondary)]">
          预占中
        </span>
      );
  }
}

function outcomeBadge(outcome: string) {
  const normalized = outcome.trim().toLowerCase();
  if (!normalized) {
    return (
      <span className="text-[11px] text-[var(--color-text-muted)]">—</span>
    );
  }
  if (normalized === "done" || normalized === "ok" || normalized === "success") {
    return (
      <span className="inline-flex items-center rounded-full border border-emerald-500/25 bg-emerald-500/10 px-2 py-0.5 font-mono text-[10.5px] text-emerald-300">
        {outcome}
      </span>
    );
  }
  if (normalized === "error" || normalized === "failed") {
    return (
      <span className="inline-flex items-center rounded-full border border-rose-500/30 bg-rose-500/10 px-2 py-0.5 font-mono text-[10.5px] text-rose-300">
        {outcome}
      </span>
    );
  }
  if (normalized === "stopped" || normalized === "canceled" || normalized === "cancelled") {
    return (
      <span className="inline-flex items-center rounded-full border border-amber-500/30 bg-amber-500/10 px-2 py-0.5 font-mono text-[10.5px] text-amber-300">
        {outcome}
      </span>
    );
  }
  return (
    <span className="inline-flex items-center rounded-full border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2 py-0.5 font-mono text-[10.5px] text-[var(--color-text-secondary)]">
      {outcome}
    </span>
  );
}

export function RunsTab() {
  const [draft, setDraft] = useState<RunsFilters>(EMPTY_FILTERS);
  const [applied, setApplied] = useState<RunsFilters>(EMPTY_FILTERS);
  const [page, setPage] = useState(1);

  const [items, setItems] = useState<AdminRunRow[]>([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(
    async (filters: RunsFilters, targetPage: number, signal?: AbortSignal) => {
      setLoading(true);
      setError(null);
      try {
        const res = await adminApi.listRuns(
          {
            subject: filters.subject,
            day: filters.day,
            outcome: filters.outcome,
            page: targetPage,
            limit: PAGE_LIMIT,
          },
          { signal }
        );
        setItems(res.items ?? []);
        setTotal(res.total ?? 0);
      } catch (err) {
        if (isAbortError(err)) return;
        setError(err instanceof Error ? err.message : "加载运行记录失败");
      } finally {
        if (!signal?.aborted) {
          setLoading(false);
        }
      }
    },
    []
  );

  useEffect(() => {
    const controller = new AbortController();
    void load(applied, page, controller.signal);
    return () => controller.abort();
  }, [load, applied, page]);

  function handleSubmit(e: FormEvent) {
    e.preventDefault();
    setPage(1);
    setApplied({
      subject: draft.subject.trim(),
      day: draft.day.trim(),
      outcome: draft.outcome.trim(),
    });
  }

  function handleReset() {
    setDraft(EMPTY_FILTERS);
    setApplied(EMPTY_FILTERS);
    setPage(1);
  }

  const hasFilters = Boolean(applied.subject || applied.day || applied.outcome);

  return (
    <div className="space-y-4">
      {/* Filter Bar */}
      <form
        onSubmit={handleSubmit}
        className="flex flex-wrap items-end justify-between gap-3 rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-3.5"
      >
        <div className="flex flex-wrap items-end gap-2.5">
          <div className="w-56">
            <label
              htmlFor="runs-filter-subject"
              className="mb-1 block text-[11.5px] text-[var(--color-text-muted)]"
            >
              主体（subject / 用户）
            </label>
            <input
              id="runs-filter-subject"
              type="text"
              placeholder="usr_... / guest:..."
              value={draft.subject}
              onChange={(e) => setDraft((prev) => ({ ...prev, subject: e.target.value }))}
              className={adminInputClass}
            />
          </div>

          <div className="w-40">
            <label
              htmlFor="runs-filter-day"
              className="mb-1 block text-[11.5px] text-[var(--color-text-muted)]"
            >
              统计日期
            </label>
            <input
              id="runs-filter-day"
              type="date"
              value={draft.day}
              onChange={(e) => setDraft((prev) => ({ ...prev, day: e.target.value }))}
              className={adminInputClass}
            />
          </div>

          <div className="w-36">
            <label
              htmlFor="runs-filter-outcome"
              className="mb-1 block text-[11.5px] text-[var(--color-text-muted)]"
            >
              结果（outcome）
            </label>
            <select
              id="runs-filter-outcome"
              value={draft.outcome}
              onChange={(e) => setDraft((prev) => ({ ...prev, outcome: e.target.value }))}
              className={adminInputClass}
            >
              <option value="">全部结果</option>
              <option value="done">done（完成）</option>
              <option value="waiting_user">waiting_user（待确认）</option>
              <option value="error">error（失败）</option>
              <option value="stopped">stopped（已停止）</option>
              <option value="clarify">clarify（澄清）</option>
              <option value="plan">plan（方案）</option>
            </select>
          </div>

          <button type="submit" className="btn-primary h-9 rounded-lg px-3.5 text-[12.5px]">
            <Filter className="h-3.5 w-3.5" aria-hidden="true" />
            筛选
          </button>

          {(hasFilters || draft.subject || draft.day || draft.outcome) && (
            <button
              type="button"
              onClick={handleReset}
              className="btn-ghost h-9 rounded-lg px-2.5 text-[12.5px]"
            >
              <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />
              重置
            </button>
          )}
        </div>

        <button
          type="button"
          disabled={loading}
          onClick={() => void load(applied, page)}
          className="btn-secondary h-9 rounded-lg px-3 text-[12.5px]"
        >
          <RefreshCw
            className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`}
            aria-hidden="true"
          />
          刷新
        </button>
      </form>

      {error && <AdminErrorBanner message={error} onRetry={() => void load(applied, page)} />}

      {/* Runs Table */}
      <div className="overflow-hidden rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)]">
        <div className="overflow-x-auto">
          <table className="w-full min-w-[1060px] border-collapse text-left text-[12.5px]">
            <thead>
              <tr className="border-b border-[var(--color-border-subtle)] bg-[var(--color-surface-sidebar)]/60 text-[11.5px] font-medium text-[var(--color-text-muted)]">
                <th className="px-3.5 py-2.5">时间</th>
                <th className="px-3.5 py-2.5">主体 / 邮箱</th>
                <th className="px-3.5 py-2.5">类型</th>
                <th className="px-3.5 py-2.5">模型</th>
                <th className="px-3.5 py-2.5 text-right">Token（入 / 出）</th>
                <th className="px-3.5 py-2.5 text-right">生图</th>
                <th className="px-3.5 py-2.5 text-right">USD</th>
                <th className="px-3.5 py-2.5 text-right">积分</th>
                <th className="px-3.5 py-2.5 text-right">耗时</th>
                <th className="px-3.5 py-2.5">状态 / 结果</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--color-border-subtle)]">
              {loading && items.length === 0 ? (
                Array.from({ length: 6 }).map((_, idx) => (
                  <tr key={idx}>
                    <td colSpan={10} className="px-4 py-3">
                      <div className="h-5 w-full animate-pulse rounded bg-[var(--color-surface-2)]" />
                    </td>
                  </tr>
                ))
              ) : items.length === 0 ? (
                <tr>
                  <td
                    colSpan={10}
                    className="px-4 py-12 text-center text-[13px] text-[var(--color-text-muted)]"
                  >
                    {hasFilters ? "当前筛选条件下没有运行记录" : "暂无运行记录"}
                  </td>
                </tr>
              ) : (
                items.map((row) => (
                  <tr
                    key={row.run_id}
                    className="transition-colors hover:bg-[var(--color-surface-2)]/60"
                  >
                    {/* Time */}
                    <td
                      className="px-3.5 py-2.5 align-middle font-mono text-[12px] text-[var(--color-text-secondary)] tabular-nums whitespace-nowrap"
                      title={`创建：${formatAdminDateTime(row.created_at)}\n结算：${formatAdminDateTime(row.settled_at)}\nRun ID：${row.run_id}`}
                    >
                      <div>{formatAdminShortTime(row.created_at)}</div>
                      <div className="text-[11px] text-[var(--color-text-muted)]">{row.day}</div>
                    </td>

                    {/* Subject / Email */}
                    <td className="max-w-[200px] px-3.5 py-2.5 align-middle">
                      <div
                        className="truncate font-mono text-[12px] text-[var(--color-text-primary)]"
                        title={row.user_email || row.subject}
                      >
                        {row.user_email || row.subject}
                      </div>
                      <div
                        className="truncate font-mono text-[11px] text-[var(--color-text-muted)]"
                        title={`主体：${row.subject}${row.project_id ? ` · 项目：${row.project_id}` : ""}`}
                      >
                        {row.user_email ? row.subject : row.project_id || "—"}
                      </div>
                    </td>

                    {/* Kind */}
                    <td className="px-3.5 py-2.5 align-middle whitespace-nowrap">
                      <span className="inline-flex items-center rounded-md border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2 py-0.5 text-[11.5px] text-[var(--color-text-secondary)]">
                        {routeLabel(row.kind)}
                      </span>
                    </td>

                    {/* Model */}
                    <td
                      className="max-w-[160px] truncate px-3.5 py-2.5 align-middle font-mono text-[11.5px] text-[var(--color-text-secondary)]"
                      title={row.model || "—"}
                    >
                      {row.model || "—"}
                    </td>

                    {/* Tokens (in / out) */}
                    <td
                      className="px-3.5 py-2.5 text-right align-middle font-mono text-[12px] text-[var(--color-text-primary)] tabular-nums whitespace-nowrap"
                      title={`输入 ${formatNumber(row.tokens_in)} / 输出 ${formatNumber(row.tokens_out)}`}
                    >
                      <span>{formatTokens(row.tokens_in)}</span>
                      <span className="mx-1 text-[var(--color-text-muted)]">/</span>
                      <span>{formatTokens(row.tokens_out)}</span>
                    </td>

                    {/* Images */}
                    <td className="px-3.5 py-2.5 text-right align-middle font-mono text-[12px] text-[var(--color-text-secondary)] tabular-nums">
                      {row.image_count > 0 ? row.image_count : "—"}
                    </td>

                    {/* USD */}
                    <td className="px-3.5 py-2.5 text-right align-middle font-mono text-[12px] text-[var(--color-text-primary)] tabular-nums whitespace-nowrap">
                      {formatUSD(row.cost_usd, 4)}
                    </td>

                    {/* Credits */}
                    <td className="px-3.5 py-2.5 text-right align-middle font-mono text-[12px] text-[var(--color-text-secondary)] tabular-nums">
                      {formatNumber(row.cost)}
                    </td>

                    {/* Duration */}
                    <td className="px-3.5 py-2.5 text-right align-middle font-mono text-[12px] text-[var(--color-text-secondary)] tabular-nums whitespace-nowrap">
                      {row.duration_ms > 0 ? formatDurationMs(row.duration_ms) : "—"}
                    </td>

                    {/* Status / Outcome */}
                    <td className="px-3.5 py-2.5 align-middle whitespace-nowrap">
                      <div className="flex items-center gap-1.5">
                        {billingStatusBadge(row.status)}
                        {outcomeBadge(row.outcome)}
                      </div>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>

        <AdminPagination
          page={page}
          limit={PAGE_LIMIT}
          total={total}
          loading={loading}
          onPageChange={setPage}
        />
      </div>
    </div>
  );
}
