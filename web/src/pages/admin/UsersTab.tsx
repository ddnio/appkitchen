import { useCallback, useEffect, useState, type FormEvent } from "react";
import {
  AlertTriangle,
  Ban,
  Check,
  Copy,
  KeyRound,
  Loader2,
  PlusCircle,
  RefreshCw,
  Search,
  Shield,
  ShieldOff,
  SlidersHorizontal,
  UserCheck,
  X,
} from "lucide-react";
import { adminApi, type AdminUserRow } from "../../api/admin";
import { isAbortError } from "../../api/client";
import { useToast } from "../../components/Toast";
import { formatNumber, formatRelativeTime } from "../../utils/format";
import {
  AdminErrorBanner,
  AdminModal,
  AdminPagination,
  adminInputClass,
} from "./AdminShared";
import {
  canMutateAdminUser,
  formatAdminDateTime,
  parseGrantCredits,
  parseQuotaInput,
} from "./adminUtils";

const PAGE_LIMIT = 20;

type UserModalState =
  | { kind: "quota"; user: AdminUserRow }
  | { kind: "grant"; user: AdminUserRow }
  | { kind: "reset_password"; user: AdminUserRow; tempPassword?: string }
  | { kind: "toggle_status"; user: AdminUserRow }
  | { kind: "toggle_role"; user: AdminUserRow };

export function UsersTab({ currentAdminId }: { currentAdminId: string }) {
  const { notify } = useToast();
  const [searchDraft, setSearchDraft] = useState("");
  const [query, setQuery] = useState("");
  const [page, setPage] = useState(1);

  const [items, setItems] = useState<AdminUserRow[]>([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const [modal, setModal] = useState<UserModalState | null>(null);
  const [quotaInput, setQuotaInput] = useState("");
  const [grantCreditsInput, setGrantCreditsInput] = useState("50");
  const [grantReasonInput, setGrantReasonInput] = useState("");
  const [modalError, setModalError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [copiedPassword, setCopiedPassword] = useState(false);

  const load = useCallback(
    async (targetQuery: string, targetPage: number, signal?: AbortSignal) => {
      setLoading(true);
      setError(null);
      try {
        const res = await adminApi.listUsers(
          { q: targetQuery, page: targetPage, limit: PAGE_LIMIT },
          { signal }
        );
        setItems(res.items ?? []);
        setTotal(res.total ?? 0);
      } catch (err) {
        if (isAbortError(err)) return;
        setError(err instanceof Error ? err.message : "加载用户列表失败");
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
    void load(query, page, controller.signal);
    return () => controller.abort();
  }, [load, query, page]);

  function handleSearchSubmit(e: FormEvent) {
    e.preventDefault();
    setPage(1);
    setQuery(searchDraft.trim());
  }

  function handleClearSearch() {
    setSearchDraft("");
    setPage(1);
    setQuery("");
  }

  function openQuotaModal(user: AdminUserRow) {
    setQuotaInput(user.daily_quota === null ? "" : String(user.daily_quota));
    setModalError(null);
    setModal({ kind: "quota", user });
  }

  function openGrantModal(user: AdminUserRow) {
    setGrantCreditsInput("50");
    setGrantReasonInput("");
    setModalError(null);
    setModal({ kind: "grant", user });
  }

  function openResetPasswordModal(user: AdminUserRow) {
    setModalError(null);
    setCopiedPassword(false);
    setModal({ kind: "reset_password", user });
  }

  function openStatusModal(user: AdminUserRow) {
    if (!canMutateAdminUser(user, currentAdminId, "toggle_status")) return;
    setModalError(null);
    setModal({ kind: "toggle_status", user });
  }

  function openRoleModal(user: AdminUserRow) {
    if (!canMutateAdminUser(user, currentAdminId, "toggle_role")) return;
    setModalError(null);
    setModal({ kind: "toggle_role", user });
  }

  async function handleQuotaSubmit(e: FormEvent) {
    e.preventDefault();
    if (!modal || modal.kind !== "quota" || submitting) return;
    const parsed = parseQuotaInput(quotaInput);
    if (!parsed.ok) {
      setModalError(parsed.error);
      return;
    }
    setSubmitting(true);
    setModalError(null);
    try {
      await adminApi.updateUser(modal.user.id, { daily_quota: parsed.value });
      notify(
        parsed.value === null
          ? `已恢复 ${modal.user.email} 为全站默认额度`
          : `已将 ${modal.user.email} 的每日额度设为 ${parsed.value} 积分`,
        "success"
      );
      setModal(null);
      void load(query, page);
    } catch (err) {
      setModalError(err instanceof Error ? err.message : "修改额度失败");
    } finally {
      setSubmitting(false);
    }
  }

  async function handleGrantSubmit(e: FormEvent) {
    e.preventDefault();
    if (!modal || modal.kind !== "grant" || submitting) return;
    const parsed = parseGrantCredits(grantCreditsInput);
    if (!parsed.ok) {
      setModalError(parsed.error);
      return;
    }
    setSubmitting(true);
    setModalError(null);
    try {
      await adminApi.grantCredits(modal.user.id, {
        credits: parsed.value,
        reason: grantReasonInput.trim() || undefined,
      });
      notify(`已为 ${modal.user.email} 临时赠送 +${parsed.value} 积分`, "success");
      setModal(null);
      void load(query, page);
    } catch (err) {
      setModalError(err instanceof Error ? err.message : "赠送积分失败");
    } finally {
      setSubmitting(false);
    }
  }

  async function handleConfirmResetPassword() {
    if (!modal || modal.kind !== "reset_password" || submitting) return;
    setSubmitting(true);
    setModalError(null);
    try {
      const res = await adminApi.resetPassword(modal.user.id);
      setModal({ kind: "reset_password", user: modal.user, tempPassword: res.temp_password });
      notify(`已为 ${modal.user.email} 生成一次性临时密码`, "success");
    } catch (err) {
      setModalError(err instanceof Error ? err.message : "重置密码失败");
    } finally {
      setSubmitting(false);
    }
  }

  async function handleCopyTempPassword(password: string) {
    try {
      await navigator.clipboard.writeText(password);
      setCopiedPassword(true);
      notify("临时密码已复制到剪贴板", "success");
      window.setTimeout(() => setCopiedPassword(false), 2000);
    } catch {
      notify("复制失败，请手动选中复制", "error");
    }
  }

  async function handleConfirmToggleStatus() {
    if (!modal || modal.kind !== "toggle_status" || submitting) return;
    const nextStatus = modal.user.status === "disabled" ? "active" : "disabled";
    setSubmitting(true);
    setModalError(null);
    try {
      await adminApi.updateUser(modal.user.id, { status: nextStatus });
      notify(
        nextStatus === "disabled"
          ? `已封禁账号 ${modal.user.email}`
          : `已解封账号 ${modal.user.email}`,
        "success"
      );
      setModal(null);
      void load(query, page);
    } catch (err) {
      setModalError(err instanceof Error ? err.message : "更新账号状态失败");
    } finally {
      setSubmitting(false);
    }
  }

  async function handleConfirmToggleRole() {
    if (!modal || modal.kind !== "toggle_role" || submitting) return;
    const nextRole = modal.user.role === "admin" ? "user" : "admin";
    setSubmitting(true);
    setModalError(null);
    try {
      await adminApi.updateUser(modal.user.id, { role: nextRole });
      notify(
        nextRole === "admin"
          ? `已将 ${modal.user.email} 设为管理员`
          : `已取消 ${modal.user.email} 的管理员权限`,
        "success"
      );
      setModal(null);
      void load(query, page);
    } catch (err) {
      setModalError(err instanceof Error ? err.message : "更新用户角色失败");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div className="space-y-4">
      {/* Search & Controls */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <form onSubmit={handleSearchSubmit} className="flex w-full max-w-md items-center gap-2">
          <div className="relative flex-1">
            <Search
              className="pointer-events-none absolute top-1/2 left-3 h-3.5 w-3.5 -translate-y-1/2 text-[var(--color-text-muted)]"
              aria-hidden="true"
            />
            <input
              type="text"
              value={searchDraft}
              onChange={(e) => setSearchDraft(e.target.value)}
              placeholder="搜索邮箱或昵称…"
              aria-label="搜索用户"
              className={`${adminInputClass} pr-8 pl-8.5`}
            />
            {searchDraft && (
              <button
                type="button"
                onClick={handleClearSearch}
                aria-label="清空搜索"
                className="absolute top-1/2 right-2 -translate-y-1/2 rounded p-0.5 text-[var(--color-text-muted)] hover:text-[var(--color-text-primary)]"
              >
                <X className="h-3.5 w-3.5" aria-hidden="true" />
              </button>
            )}
          </div>
          <button type="submit" className="btn-secondary h-9 rounded-lg px-3.5 text-[13px]">
            搜索
          </button>
        </form>

        <div className="flex items-center gap-2.5">
          <span className="text-[12.5px] text-[var(--color-text-muted)] tabular-nums">
            共 {formatNumber(total)} 位用户
          </span>
          <button
            type="button"
            disabled={loading}
            onClick={() => void load(query, page)}
            className="btn-secondary h-8 rounded-lg px-3 text-[12.5px]"
          >
            <RefreshCw
              className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`}
              aria-hidden="true"
            />
            刷新
          </button>
        </div>
      </div>

      {error && <AdminErrorBanner message={error} onRetry={() => void load(query, page)} />}

      {/* Users Table */}
      <div className="overflow-hidden rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)]">
        <div className="overflow-x-auto">
          <table className="w-full min-w-[920px] border-collapse text-left text-[13px]">
            <thead>
              <tr className="border-b border-[var(--color-border-subtle)] bg-[var(--color-surface-sidebar)]/60 text-[11.5px] font-medium text-[var(--color-text-muted)]">
                <th className="px-4 py-2.5">邮箱 / 昵称</th>
                <th className="px-4 py-2.5">角色 / 状态</th>
                <th className="px-4 py-2.5">今日已用 / 每日上限</th>
                <th className="px-4 py-2.5">项目 / 已发布</th>
                <th className="px-4 py-2.5">最近登录</th>
                <th className="px-4 py-2.5 text-right">操作</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--color-border-subtle)]">
              {loading && items.length === 0 ? (
                Array.from({ length: 5 }).map((_, idx) => (
                  <tr key={idx}>
                    <td colSpan={6} className="px-4 py-3.5">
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
                    {query ? `未找到匹配「${query}」的用户` : "暂无用户记录"}
                  </td>
                </tr>
              ) : (
                items.map((row) => {
                  const isSelf = row.id === currentAdminId;
                  const canToggleStatus = canMutateAdminUser(row, currentAdminId, "toggle_status");
                  const canToggleRole = canMutateAdminUser(row, currentAdminId, "toggle_role");
                  const usagePct =
                    row.effective_daily_quota > 0
                      ? Math.min(100, Math.round((row.today_used_credits / row.effective_daily_quota) * 100))
                      : 0;

                  return (
                    <tr
                      key={row.id}
                      className="transition-colors hover:bg-[var(--color-surface-2)]/60"
                    >
                      {/* Email / Name */}
                      <td className="px-4 py-3 align-middle">
                        <div className="flex items-center gap-2">
                          <span className="font-mono text-[12.5px] font-medium text-[var(--color-text-primary)]">
                            {row.email}
                          </span>
                          {isSelf && (
                            <span className="shrink-0 whitespace-nowrap rounded border border-[var(--color-border-strong)] bg-[var(--color-surface-2)] px-1.5 py-0.5 text-[10.5px] text-[var(--color-text-secondary)]">
                              当前
                            </span>
                          )}
                        </div>
                        <div className="mt-0.5 flex items-center gap-2 text-[12px] text-[var(--color-text-muted)]">
                          <span>{row.name || "未设昵称"}</span>
                          <span className="font-mono text-[11px] opacity-70">{row.id}</span>
                        </div>
                      </td>

                      {/* Role / Status */}
                      <td className="px-4 py-3 align-middle">
                        <div className="flex flex-wrap items-center gap-1.5">
                          {row.role === "admin" ? (
                            <span className="inline-flex items-center gap-1 rounded-full border border-[var(--color-accent-border)] bg-[var(--color-accent-soft)] px-2 py-0.5 text-[11px] font-medium text-[var(--color-accent-text)]">
                              <Shield className="h-3 w-3" aria-hidden="true" />
                              管理员
                            </span>
                          ) : (
                            <span className="inline-flex items-center rounded-full border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2 py-0.5 text-[11px] text-[var(--color-text-secondary)]">
                              普通用户
                            </span>
                          )}

                          {row.status === "disabled" ? (
                            <span className="inline-flex items-center rounded-full border border-rose-500/30 bg-rose-500/10 px-2 py-0.5 text-[11px] font-medium text-rose-300">
                              已封禁
                            </span>
                          ) : (
                            <span className="inline-flex items-center rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-[11px] font-medium text-emerald-300">
                              正常
                            </span>
                          )}
                        </div>
                      </td>

                      {/* Quota */}
                      <td className="px-4 py-3 align-middle">
                        {row.role === "admin" || row.effective_daily_quota <= 0 ? (
                          <div className="flex items-center gap-1.5 whitespace-nowrap tabular-nums">
                            <span className="text-[12.5px] text-[var(--color-text-secondary)]">
                              已用{" "}
                              <span className="font-medium text-[var(--color-text-primary)]">
                                {formatNumber(row.today_used_credits)}
                              </span>
                            </span>
                            <span className="rounded-full border border-[var(--color-border-strong)] bg-[var(--color-surface-2)] px-1.5 py-0.5 text-[10.5px] text-[var(--color-text-secondary)]">
                              不限额
                            </span>
                          </div>
                        ) : (
                          <>
                            <div className="flex items-baseline gap-1.5 tabular-nums">
                              <span className="font-medium text-[var(--color-text-primary)]">
                                {formatNumber(row.today_used_credits)}
                              </span>
                              <span className="text-[var(--color-text-muted)]">/</span>
                              <span className="text-[var(--color-text-secondary)]">
                                {formatNumber(row.effective_daily_quota)}
                              </span>
                              {row.daily_quota !== null && (
                                <span className="rounded bg-[var(--color-surface-3)] px-1.5 py-0.5 text-[10.5px] text-[var(--color-text-secondary)]">
                                  自定义
                                </span>
                              )}
                            </div>
                            <div className="mt-1.5 h-1 w-28 overflow-hidden rounded-full bg-[var(--color-surface-3)]">
                              <div
                                className={`h-full rounded-full ${
                                  usagePct >= 95
                                    ? "bg-rose-400"
                                    : usagePct >= 80
                                      ? "bg-amber-400"
                                      : "bg-[var(--color-text-secondary)]"
                                }`}
                                style={{ width: `${usagePct}%` }}
                              />
                            </div>
                          </>
                        )}
                      </td>

                      {/* Projects / Published */}
                      <td className="px-4 py-3 align-middle tabular-nums">
                        <span className="text-[var(--color-text-primary)]">
                          {formatNumber(row.project_count)}
                        </span>
                        <span className="mx-1 text-[var(--color-text-muted)]">/</span>
                        <span className="text-[var(--color-text-secondary)]">
                          {formatNumber(row.published_count)}
                        </span>
                      </td>

                      {/* Last Login */}
                      <td
                        className="px-4 py-3 align-middle text-[12.5px] text-[var(--color-text-secondary)] tabular-nums"
                        title={
                          row.last_login_at
                            ? `最近登录：${formatAdminDateTime(row.last_login_at)}\n注册时间：${formatAdminDateTime(row.created_at)}`
                            : `注册时间：${formatAdminDateTime(row.created_at)}`
                        }
                      >
                        {row.last_login_at ? formatRelativeTime(row.last_login_at) : "从未登录"}
                      </td>

                      {/* Actions */}
                      <td className="px-4 py-3 align-middle">
                        <div className="flex flex-wrap items-center justify-end gap-1.5">
                          <button
                            type="button"
                            onClick={() => openQuotaModal(row)}
                            className="btn-secondary h-7 rounded-md px-2 text-[11.5px]"
                          >
                            <SlidersHorizontal className="h-3 w-3" aria-hidden="true" />
                            调额
                          </button>
                          <button
                            type="button"
                            onClick={() => openGrantModal(row)}
                            className="btn-secondary h-7 rounded-md px-2 text-[11.5px]"
                          >
                            <PlusCircle className="h-3 w-3" aria-hidden="true" />
                            加积分
                          </button>
                          <button
                            type="button"
                            onClick={() => openResetPasswordModal(row)}
                            className="btn-secondary h-7 rounded-md px-2 text-[11.5px]"
                          >
                            <KeyRound className="h-3 w-3" aria-hidden="true" />
                            重置密码
                          </button>
                          <button
                            type="button"
                            disabled={!canToggleStatus}
                            title={
                              !canToggleStatus
                                ? "不可对自己执行封禁操作"
                                : row.status === "disabled"
                                  ? "解除账号封禁"
                                  : "封禁此账号"
                            }
                            onClick={() => openStatusModal(row)}
                            className={`h-7 rounded-md px-2 text-[11.5px] ${
                              row.status === "disabled"
                                ? "btn-secondary text-emerald-300"
                                : "btn-secondary text-rose-300 hover:border-rose-500/40"
                            }`}
                          >
                            {row.status === "disabled" ? (
                              <>
                                <UserCheck className="h-3 w-3" aria-hidden="true" />
                                解封
                              </>
                            ) : (
                              <>
                                <Ban className="h-3 w-3" aria-hidden="true" />
                                封禁
                              </>
                            )}
                          </button>
                          <button
                            type="button"
                            disabled={!canToggleRole}
                            title={
                              !canToggleRole
                                ? "不可取消自己的管理员权限"
                                : row.role === "admin"
                                  ? "降级为普通用户"
                                  : "提升为管理员"
                            }
                            onClick={() => openRoleModal(row)}
                            className="btn-ghost h-7 rounded-md border border-[var(--color-border-subtle)] px-2 text-[11.5px]"
                          >
                            {row.role === "admin" ? (
                              <>
                                <ShieldOff className="h-3 w-3" aria-hidden="true" />
                                取消管理员
                              </>
                            ) : (
                              <>
                                <Shield className="h-3 w-3" aria-hidden="true" />
                                设为管理员
                              </>
                            )}
                          </button>
                        </div>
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

      {/* Modal: Adjust Daily Quota */}
      {modal?.kind === "quota" && (
        <AdminModal
          title="调整个人每日额度"
          description={`${modal.user.email}（当前生效上限：${modal.user.effective_daily_quota} 积分）`}
          busy={submitting}
          onClose={() => setModal(null)}
        >
          <form onSubmit={(e) => void handleQuotaSubmit(e)} className="space-y-4">
            <div>
              <label
                htmlFor="admin-quota-input"
                className="mb-1.5 block text-[12.5px] font-medium text-[var(--color-text-primary)]"
              >
                个人每日积分上限
              </label>
              <input
                id="admin-quota-input"
                type="number"
                min={0}
                step={1}
                placeholder="留空恢复全站默认额度"
                value={quotaInput}
                disabled={submitting}
                onChange={(e) => setQuotaInput(e.target.value)}
                className={adminInputClass}
                autoFocus
              />
              <p className="mt-1.5 text-[12px] text-[var(--color-text-muted)]">
                填写非负整数以覆盖全站默认；清空保存即可恢复跟随全站默认配置。
              </p>
            </div>

            {modalError && (
              <p role="alert" className="text-[12.5px] text-rose-300">
                {modalError}
              </p>
            )}

            <div className="flex items-center justify-end gap-2 pt-1">
              <button
                type="button"
                disabled={submitting}
                onClick={() => setModal(null)}
                className="btn-secondary h-8.5 rounded-lg px-3.5 text-[13px]"
              >
                取消
              </button>
              <button
                type="submit"
                disabled={submitting}
                className="btn-primary h-8.5 rounded-lg px-4 text-[13px]"
              >
                {submitting && <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />}
                保存额度
              </button>
            </div>
          </form>
        </AdminModal>
      )}

      {/* Modal: Grant Temporary Bonus Credits */}
      {modal?.kind === "grant" && (
        <AdminModal
          title="临时赠送今日积分"
          description={`为 ${modal.user.email} 增加今日可用积分`}
          busy={submitting}
          onClose={() => setModal(null)}
        >
          <form onSubmit={(e) => void handleGrantSubmit(e)} className="space-y-3.5">
            <div>
              <label
                htmlFor="admin-grant-credits"
                className="mb-1.5 block text-[12.5px] font-medium text-[var(--color-text-primary)]"
              >
                赠送积分数量
              </label>
              <input
                id="admin-grant-credits"
                type="number"
                min={1}
                max={10000}
                step={1}
                value={grantCreditsInput}
                disabled={submitting}
                onChange={(e) => setGrantCreditsInput(e.target.value)}
                className={adminInputClass}
                autoFocus
              />
            </div>

            <div>
              <label
                htmlFor="admin-grant-reason"
                className="mb-1.5 block text-[12.5px] font-medium text-[var(--color-text-primary)]"
              >
                备注原因 <span className="font-normal text-[var(--color-text-muted)]">（选填）</span>
              </label>
              <input
                id="admin-grant-reason"
                type="text"
                maxLength={120}
                placeholder="例如：演示补偿、内测体验加量"
                value={grantReasonInput}
                disabled={submitting}
                onChange={(e) => setGrantReasonInput(e.target.value)}
                className={adminInputClass}
              />
            </div>

            {modalError && (
              <p role="alert" className="text-[12.5px] text-rose-300">
                {modalError}
              </p>
            )}

            <div className="flex items-center justify-end gap-2 pt-1">
              <button
                type="button"
                disabled={submitting}
                onClick={() => setModal(null)}
                className="btn-secondary h-8.5 rounded-lg px-3.5 text-[13px]"
              >
                取消
              </button>
              <button
                type="submit"
                disabled={submitting}
                className="btn-primary h-8.5 rounded-lg px-4 text-[13px]"
              >
                {submitting && <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />}
                确认赠送
              </button>
            </div>
          </form>
        </AdminModal>
      )}

      {/* Modal: Reset Password (2-step confirm -> reveal one-time password) */}
      {modal?.kind === "reset_password" && (
        <AdminModal
          title={modal.tempPassword ? "一次性临时密码已生成" : "确认重置用户密码"}
          description={modal.user.email}
          busy={submitting}
          onClose={() => setModal(null)}
        >
          {modal.tempPassword ? (
            <div className="space-y-4">
              <div className="rounded-xl border border-amber-500/30 bg-amber-500/10 px-3.5 py-2.5 text-[12.5px] text-amber-200">
                该临时密码仅展示这一次，关闭弹窗后无法再次查看，请立即复制并通过安全渠道发送给用户。
              </div>

              <div className="flex items-center justify-between gap-2 rounded-xl border border-[var(--color-border-strong)] bg-[var(--color-surface-sidebar)] px-3.5 py-3">
                <code className="min-w-0 flex-1 select-all break-all font-mono text-[15px] font-semibold tracking-wider text-[var(--color-text-primary)]">
                  {modal.tempPassword}
                </code>
                <button
                  type="button"
                  onClick={() => void handleCopyTempPassword(modal.tempPassword!)}
                  className="btn-primary h-8 shrink-0 rounded-lg px-3 text-[12.5px]"
                >
                  {copiedPassword ? (
                    <>
                      <Check className="h-3.5 w-3.5" aria-hidden="true" />
                      已复制
                    </>
                  ) : (
                    <>
                      <Copy className="h-3.5 w-3.5" aria-hidden="true" />
                      一键复制
                    </>
                  )}
                </button>
              </div>

              <div className="flex justify-end">
                <button
                  type="button"
                  onClick={() => setModal(null)}
                  className="btn-secondary h-8.5 rounded-lg px-4 text-[13px]"
                >
                  我已保存，关闭
                </button>
              </div>
            </div>
          ) : (
            <div className="space-y-4">
              <div className="flex items-start gap-2.5 rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-3.5 py-3 text-[13px] text-[var(--color-text-secondary)]">
                <AlertTriangle
                  className="mt-0.5 h-4 w-4 shrink-0 text-amber-400"
                  aria-hidden="true"
                />
                <span>
                  重置后将立即失效该用户的原密码，并生成一个随机临时密码，同时记录到管理员审计日志。
                </span>
              </div>

              {modalError && (
                <p role="alert" className="text-[12.5px] text-rose-300">
                  {modalError}
                </p>
              )}

              <div className="flex items-center justify-end gap-2">
                <button
                  type="button"
                  disabled={submitting}
                  onClick={() => setModal(null)}
                  className="btn-secondary h-8.5 rounded-lg px-3.5 text-[13px]"
                >
                  取消
                </button>
                <button
                  type="button"
                  disabled={submitting}
                  onClick={() => void handleConfirmResetPassword()}
                  className="btn-primary h-8.5 rounded-lg px-4 text-[13px]"
                >
                  {submitting && (
                    <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                  )}
                  确认重置密码
                </button>
              </div>
            </div>
          )}
        </AdminModal>
      )}

      {/* Modal: Confirm Status Toggle */}
      {modal?.kind === "toggle_status" && (
        <AdminModal
          title={modal.user.status === "disabled" ? "确认解封用户" : "确认封禁用户"}
          description={modal.user.email}
          busy={submitting}
          onClose={() => setModal(null)}
        >
          <div className="space-y-4">
            <p className="text-[13px] leading-relaxed text-[var(--color-text-secondary)]">
              {modal.user.status === "disabled"
                ? "解封后该用户可恢复正常登录与项目生成。"
                : "封禁后该用户将被立即禁止登录与调用接口，已有会话也将失效。"}
            </p>
            {modalError && (
              <p role="alert" className="text-[12.5px] text-rose-300">
                {modalError}
              </p>
            )}
            <div className="flex items-center justify-end gap-2">
              <button
                type="button"
                disabled={submitting}
                onClick={() => setModal(null)}
                className="btn-secondary h-8.5 rounded-lg px-3.5 text-[13px]"
              >
                取消
              </button>
              <button
                type="button"
                disabled={submitting}
                onClick={() => void handleConfirmToggleStatus()}
                className="btn-primary h-8.5 rounded-lg px-4 text-[13px]"
              >
                {submitting && <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />}
                {modal.user.status === "disabled" ? "确认解封" : "确认封禁"}
              </button>
            </div>
          </div>
        </AdminModal>
      )}

      {/* Modal: Confirm Role Toggle */}
      {modal?.kind === "toggle_role" && (
        <AdminModal
          title={modal.user.role === "admin" ? "确认取消管理员权限" : "确认设为管理员"}
          description={modal.user.email}
          busy={submitting}
          onClose={() => setModal(null)}
        >
          <div className="space-y-4">
            <p className="text-[13px] leading-relaxed text-[var(--color-text-secondary)]">
              {modal.user.role === "admin"
                ? "取消后该用户将无法访问 /admin 管理后台及管理接口。"
                : "设为管理员后，该用户将拥有查看全站用量、管理用户与修改站点配置的完整权限。"}
            </p>
            {modalError && (
              <p role="alert" className="text-[12.5px] text-rose-300">
                {modalError}
              </p>
            )}
            <div className="flex items-center justify-end gap-2">
              <button
                type="button"
                disabled={submitting}
                onClick={() => setModal(null)}
                className="btn-secondary h-8.5 rounded-lg px-3.5 text-[13px]"
              >
                取消
              </button>
              <button
                type="button"
                disabled={submitting}
                onClick={() => void handleConfirmToggleRole()}
                className="btn-primary h-8.5 rounded-lg px-4 text-[13px]"
              >
                {submitting && <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />}
                {modal.user.role === "admin" ? "确认降级" : "确认授权"}
              </button>
            </div>
          </div>
        </AdminModal>
      )}
    </div>
  );
}
