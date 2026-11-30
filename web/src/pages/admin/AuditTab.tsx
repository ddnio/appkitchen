import { useCallback, useEffect, useState } from "react";
import { RefreshCw } from "lucide-react";
import { adminApi, type AdminAuditRow } from "../../api/admin";
import { isAbortError } from "../../api/client";
import { formatNumber } from "../../utils/format";
import { AdminErrorBanner, AdminPagination } from "./AdminShared";
import { formatAdminDateTime, formatDetailJson } from "./adminUtils";

const PAGE_LIMIT = 30;

export function AuditTab() {
  const [page, setPage] = useState(1);
  const [items, setItems] = useState<AdminAuditRow[]>([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(async (targetPage: number, signal?: AbortSignal) => {
    setLoading(true);
    setError(null);
    try {
      const res = await adminApi.listAudit({ page: targetPage, limit: PAGE_LIMIT }, { signal });
      setItems(res.items ?? []);
      setTotal(res.total ?? 0);
    } catch (err) {
      if (isAbortError(err)) return;
      setError(err instanceof Error ? err.message : "加载审计日志失败");
    } finally {
      if (!signal?.aborted) {
        setLoading(false);
      }
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void load(page, controller.signal);
    return () => controller.abort();
  }, [load, page]);

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-[16px] font-medium text-[var(--color-text-primary)]">管理员审计日志</h2>
          <p className="mt-0.5 text-[12.5px] text-[var(--color-text-muted)] tabular-nums">
            共 {formatNumber(total)} 条只读记录，涵盖用户管理、积分调整、密码重置与站点配置变更
          </p>
        </div>
        <button
          type="button"
          disabled={loading}
          onClick={() => void load(page)}
          className="btn-secondary h-8 rounded-lg px-3 text-[12.5px]"
        >
          <RefreshCw
            className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`}
            aria-hidden="true"
          />
          刷新
        </button>
      </div>

      {error && <AdminErrorBanner message={error} onRetry={() => void load(page)} />}

      <div className="overflow-hidden rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)]">
        <div className="overflow-x-auto">
          <table className="w-full min-w-[900px] border-collapse text-left text-[12.5px]">
            <thead>
              <tr className="border-b border-[var(--color-border-subtle)] bg-[var(--color-surface-sidebar)]/60 text-[11.5px] font-medium text-[var(--color-text-muted)]">
                <th className="px-4 py-2.5">时间</th>
                <th className="px-4 py-2.5">操作人</th>
                <th className="px-4 py-2.5">动作</th>
                <th className="px-4 py-2.5">目标</th>
                <th className="px-4 py-2.5">详情</th>
                <th className="px-4 py-2.5 text-right">IP 哈希</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--color-border-subtle)]">
              {loading && items.length === 0 ? (
                Array.from({ length: 6 }).map((_, idx) => (
                  <tr key={idx}>
                    <td colSpan={6} className="px-4 py-3">
                      <div className="h-5 w-full animate-pulse rounded bg-[var(--color-surface-2)]" />
                    </td>
                  </tr>
                ))
              ) : items.length === 0 ? (
                <tr>
                  <td
                    colSpan={6}
                    className="px-4 py-12 text-center text-[13px] text-[var(--color-text-muted)]"
                  >
                    暂无审计日志记录
                  </td>
                </tr>
              ) : (
                items.map((row) => {
                  const detailSummary = formatDetailJson(row.detail_json);
                  return (
                    <tr
                      key={row.id}
                      className="transition-colors hover:bg-[var(--color-surface-2)]/60"
                    >
                      <td className="px-4 py-2.5 align-middle font-mono text-[12px] text-[var(--color-text-secondary)] tabular-nums whitespace-nowrap">
                        {formatAdminDateTime(row.created_at)}
                      </td>

                      <td className="max-w-[200px] px-4 py-2.5 align-middle">
                        <div
                          className="truncate font-mono text-[12px] text-[var(--color-text-primary)]"
                          title={row.actor_email || row.actor_id}
                        >
                          {row.actor_email || row.actor_id}
                        </div>
                        {row.actor_email && row.actor_id && (
                          <div className="truncate font-mono text-[11px] text-[var(--color-text-muted)]">
                            {row.actor_id}
                          </div>
                        )}
                      </td>

                      <td className="px-4 py-2.5 align-middle whitespace-nowrap">
                        <span className="inline-flex items-center rounded-md border border-[var(--color-border-strong)] bg-[var(--color-surface-2)] px-2 py-0.5 font-mono text-[11.5px] text-[var(--color-text-primary)]">
                          {row.action}
                        </span>
                      </td>

                      <td
                        className="max-w-[180px] truncate px-4 py-2.5 align-middle font-mono text-[12px] text-[var(--color-text-secondary)]"
                        title={row.target || "—"}
                      >
                        {row.target || "—"}
                      </td>

                      <td
                        className="max-w-[340px] truncate px-4 py-2.5 align-middle font-mono text-[11.5px] text-[var(--color-text-secondary)]"
                        title={row.detail_json || ""}
                      >
                        {detailSummary}
                      </td>

                      <td
                        className="px-4 py-2.5 text-right align-middle font-mono text-[11.5px] text-[var(--color-text-muted)] whitespace-nowrap"
                        title={row.ip_hash || "—"}
                      >
                        {row.ip_hash ? row.ip_hash.slice(0, 12) : "—"}
                      </td>
                    </tr>
                  );
                })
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
