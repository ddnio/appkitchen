import { Fragment, useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  AlertCircle,
  Check,
  Database,
  Loader2,
  Pencil,
  RefreshCw,
  Table2,
  Trash2,
  X,
} from "lucide-react";
import { api, isAbortError } from "../../api/client";
import type { ProjectDataResponse } from "../../types";
import { useToast } from "../Toast";

interface DataTabProps {
  projectId: string;
  publishSlug: string;
  refreshNonce: number;
  onDbMutated?: () => void;
}

const SYSTEM_KEYS = new Set(["id", "created_at", "updated_at", "_origin"]);
const SYSTEM_TAIL_COLS = new Set(["created_at", "updated_at"]);
const HIDDEN_META_COLS = new Set(["_origin"]);

function formatCellValue(value: unknown): string {
  if (value === null || value === undefined) return "—";
  if (typeof value === "boolean") return value ? "true" : "false";
  if (typeof value === "object") {
    try {
      return JSON.stringify(value);
    } catch {
      return String(value);
    }
  }
  return String(value);
}

export function isSeedRecord(rec: Record<string, unknown> | null | undefined): boolean {
  if (!rec || typeof rec !== "object") return false;
  const origin = rec._origin ?? rec.origin;
  return origin === "seed";
}

export function extractEditableFields(rec: Record<string, unknown>): Record<string, unknown> {
  return Object.fromEntries(
    Object.entries(rec).filter(([k]) => !SYSTEM_KEYS.has(k))
  );
}

export function DataTab({ projectId, publishSlug, refreshNonce, onDbMutated }: DataTabProps) {
  const { notify } = useToast();
  const [env, setEnv] = useState<"dev" | "live">("dev");
  const [data, setData] = useState<ProjectDataResponse | null>(null);
  const [dataTarget, setDataTarget] = useState<{ projectId: string; env: "dev" | "live" } | null>(
    null
  );
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [selectedColl, setSelectedColl] = useState<string>("");
  const [confirmDeleteKey, setConfirmDeleteKey] = useState<string | null>(null);
  const [deletingKey, setDeletingKey] = useState<string | null>(null);
  const [confirmClearEnv, setConfirmClearEnv] = useState<"dev" | "live" | null>(null);
  const [clearingSeed, setClearingSeed] = useState(false);
  const [editingKey, setEditingKey] = useState<string | null>(null);
  const [editDraft, setEditDraft] = useState("");
  const [editError, setEditError] = useState<string | null>(null);
  const [savingKey, setSavingKey] = useState<string | null>(null);

  const loadSeqRef = useRef(0);
  const activeTargetRef = useRef({ projectId, env });
  const loadAbortRef = useRef<AbortController | null>(null);

  const activeData =
    data &&
    dataTarget &&
    dataTarget.projectId === projectId &&
    dataTarget.env === env &&
    data.env === env
      ? data
      : null;

  const envLabel = env === "live" ? "线上库" : "开发库";

  const loadData = useCallback(async () => {
    const reqSeq = ++loadSeqRef.current;
    const reqProjectId = projectId;
    const reqEnv = env;
    activeTargetRef.current = { projectId: reqProjectId, env: reqEnv };

    loadAbortRef.current?.abort();
    const controller = new AbortController();
    loadAbortRef.current = controller;

    setLoading(true);
    setError(null);
    try {
      const res = await api.getData(reqProjectId, reqEnv, { signal: controller.signal });
      if (
        controller.signal.aborted ||
        loadSeqRef.current !== reqSeq ||
        activeTargetRef.current.projectId !== reqProjectId ||
        activeTargetRef.current.env !== reqEnv
      ) {
        return;
      }
      setData(res);
      setDataTarget({ projectId: reqProjectId, env: reqEnv });
      const colls = Object.keys(res.collections ?? {}).sort();
      setSelectedColl((prev) => (prev && colls.includes(prev) ? prev : colls[0] ?? ""));
    } catch (err) {
      if (
        controller.signal.aborted ||
        isAbortError(err) ||
        loadSeqRef.current !== reqSeq ||
        activeTargetRef.current.projectId !== reqProjectId ||
        activeTargetRef.current.env !== reqEnv
      ) {
        return;
      }
      setError(err instanceof Error ? err.message : "加载数据失败");
    } finally {
      if (loadAbortRef.current === controller) {
        loadAbortRef.current = null;
      }
      if (
        !controller.signal.aborted &&
        loadSeqRef.current === reqSeq &&
        activeTargetRef.current.projectId === reqProjectId &&
        activeTargetRef.current.env === reqEnv
      ) {
        setLoading(false);
      }
    }
  }, [projectId, env]);

  // Immediately clear stale rows and reset selection/confirm state on project or env switch.
  useEffect(() => {
    activeTargetRef.current = { projectId, env };
    setData(null);
    setDataTarget(null);
    setSelectedColl("");
    setError(null);
    setConfirmClearEnv(null);
    setConfirmDeleteKey(null);
    setEditingKey(null);
    setEditError(null);
    setEditDraft("");
  }, [projectId, env]);

  useEffect(() => {
    void loadData();
    return () => {
      loadAbortRef.current?.abort();
    };
  }, [loadData, refreshNonce]);

  useEffect(() => {
    setConfirmDeleteKey(null);
    setEditingKey(null);
    setEditError(null);
  }, [env, selectedColl]);

  const collectionNames = useMemo(
    () => Object.keys(activeData?.collections ?? {}).sort(),
    [activeData]
  );

  const totalSeedCount = useMemo(() => {
    if (!activeData?.collections) return 0;
    let count = 0;
    for (const list of Object.values(activeData.collections)) {
      for (const rec of list ?? []) {
        if (isSeedRecord(rec)) count += 1;
      }
    }
    return count;
  }, [activeData]);

  useEffect(() => {
    if (totalSeedCount === 0 && confirmClearEnv !== null) {
      setConfirmClearEnv(null);
    }
  }, [totalSeedCount, confirmClearEnv]);

  const records = useMemo(() => {
    if (!selectedColl || !activeData?.collections) return [];
    return activeData.collections[selectedColl] ?? [];
  }, [activeData, selectedColl]);

  const columns = useMemo(() => {
    const keySet = new Set<string>();
    for (const rec of records) {
      for (const k of Object.keys(rec)) {
        if (!HIDDEN_META_COLS.has(k)) {
          keySet.add(k);
        }
      }
    }

    const hasId = keySet.has("id");
    keySet.delete("id");

    const systemTail: string[] = [];
    for (const tsKey of ["created_at", "updated_at"]) {
      if (keySet.has(tsKey)) {
        systemTail.push(tsKey);
        keySet.delete(tsKey);
      }
    }

    const businessCols = Array.from(keySet).sort();
    return [...businessCols, ...(hasId ? ["id"] : []), ...systemTail];
  }, [records]);

  function openEditRecord(key: string, rec: Record<string, unknown>) {
    setConfirmDeleteKey(null);
    setEditingKey(key);
    setEditError(null);
    setEditDraft(JSON.stringify(extractEditableFields(rec), null, 2));
  }

  function closeEditRecord() {
    setEditingKey(null);
    setEditError(null);
    setEditDraft("");
  }

  async function handleSaveEdit(coll: string, rid: string) {
    if (!activeData?.app_id) return;
    let parsed: unknown;
    try {
      parsed = JSON.parse(editDraft);
    } catch {
      setEditError("请输入合法的 JSON 对象");
      return;
    }
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      setEditError("记录内容必须是一个 JSON 对象");
      return;
    }

    const replacement = extractEditableFields(parsed as Record<string, unknown>);

    const key = `${coll}:${rid}`;
    setSavingKey(key);
    setEditError(null);
    try {
      await api.replaceDataRecord(activeData.app_id, coll, rid, replacement);
      notify("记录已更新", "success");
      setEditingKey(null);
      setEditDraft("");
      await loadData();
      onDbMutated?.();
    } catch (err) {
      const msg = err instanceof Error ? err.message : "保存失败";
      setEditError(msg);
      notify(msg, "error");
    } finally {
      setSavingKey(null);
    }
  }

  async function handleDeleteRecord(coll: string, rid: string) {
    const key = `${coll}:${rid}`;
    setDeletingKey(key);
    try {
      await api.deleteDataRecord(projectId, coll, rid, env);
      notify("记录已删除", "info");
      setConfirmDeleteKey(null);
      if (editingKey === key) {
        closeEditRecord();
      }
      await loadData();
      onDbMutated?.();
    } catch (err) {
      notify(err instanceof Error ? err.message : "删除失败", "error");
    } finally {
      setDeletingKey(null);
    }
  }

  async function handleClearSeedData(targetEnv: "dev" | "live") {
    const targetLabel = targetEnv === "live" ? "线上库" : "开发库";
    setClearingSeed(true);
    try {
      const res = await api.clearSeedData(projectId, targetEnv);
      setConfirmClearEnv(null);
      setConfirmDeleteKey(null);
      closeEditRecord();
      notify(
        res.deleted > 0
          ? `已清空${targetLabel} ${res.deleted} 条演示数据`
          : `${targetLabel}暂无可清空的演示数据`,
        res.deleted > 0 ? "success" : "info"
      );
      await loadData();
      onDbMutated?.();
    } catch (err) {
      notify(err instanceof Error ? err.message : `清空${targetLabel}演示数据失败`, "error");
    } finally {
      setClearingSeed(false);
    }
  }

  return (
    <div className="flex h-full flex-col bg-[var(--color-surface-0)] p-2.5">
      <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] shadow-2xl">
        {/* Top Toolbar */}
        <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] px-3 py-2">
          <div className="flex items-center gap-2">
            <div className="flex items-center gap-0.5 rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-0.5">
              <button
                type="button"
                onClick={() => setEnv("dev")}
                className={`rounded-md px-2.5 py-1 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] ${
                  env === "dev"
                    ? "bg-[var(--color-accent-soft)] text-[var(--color-accent-text)]"
                    : "text-[var(--color-text-secondary)] hover:text-[var(--color-text-primary)]"
                }`}
              >
                开发 (dev)
              </button>
              <button
                type="button"
                onClick={() => setEnv("live")}
                className={`rounded-md px-2.5 py-1 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] ${
                  env === "live"
                    ? "bg-[var(--color-accent-soft)] text-[var(--color-accent-text)]"
                    : "text-[var(--color-text-secondary)] hover:text-[var(--color-text-primary)]"
                }`}
              >
                线上 (live)
              </button>
            </div>

            {activeData?.app_id && (
              <span
                translate="no"
                className="hidden rounded-md border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] px-2 py-1 font-mono text-[11px] text-[var(--color-text-muted)] sm:inline"
              >
                {activeData.app_id}
              </span>
            )}
          </div>

          <div className="flex items-center gap-1.5">
            {totalSeedCount > 0 &&
              (confirmClearEnv === env ? (
                <div className="inline-flex items-center gap-1.5">
                  <button
                    type="button"
                    disabled={clearingSeed}
                    onClick={() => void handleClearSeedData(confirmClearEnv)}
                    className="inline-flex items-center gap-1 rounded-lg bg-rose-600 px-2.5 py-1 text-xs font-medium text-white transition-colors hover:bg-rose-500 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-rose-300 disabled:opacity-50"
                  >
                    {clearingSeed && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}
                    确认清空{envLabel}演示数据
                  </button>
                  <button
                    type="button"
                    disabled={clearingSeed}
                    onClick={() => setConfirmClearEnv(null)}
                    className="rounded-lg px-2 py-1 text-xs text-[var(--color-text-secondary)] transition-colors hover:bg-[var(--color-surface-3)] hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] disabled:opacity-40"
                  >
                    取消
                  </button>
                </div>
              ) : (
                <button
                  type="button"
                  disabled={loading || clearingSeed}
                  onClick={() => setConfirmClearEnv(env)}
                  title={`清除${envLabel}全部 ${totalSeedCount} 条演示数据`}
                  className="inline-flex items-center gap-1 rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2.5 py-1 text-xs font-medium text-[var(--color-text-secondary)] transition-colors hover:bg-[var(--color-surface-3)] hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] disabled:opacity-40"
                >
                  <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                  <span>清空演示数据</span>
                  <span className="rounded-full bg-white/[0.06] px-1.5 py-0.2 font-mono text-[10px] tabular-nums text-[var(--color-text-muted)]">
                    {totalSeedCount}
                  </span>
                </button>
              ))}

            <button
              type="button"
              disabled={loading}
              onClick={() => void loadData()}
              className="inline-flex items-center gap-1 rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2.5 py-1 text-xs font-medium text-[var(--color-text-primary)] transition-colors hover:bg-[var(--color-surface-3)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] disabled:opacity-40"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} aria-hidden="true" />
              刷新
            </button>
          </div>
        </div>

        {/* Split Body */}
        <div className="flex min-h-0 flex-1">
          <aside className="flex w-40 shrink-0 flex-col border-r border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] p-2 sm:w-48">
            <div className="mb-1.5 px-2 text-[11px] font-medium text-[var(--color-text-muted)]">
              数据集合
            </div>
            <div className="flex-1 space-y-0.5 overflow-y-auto">
              {collectionNames.length === 0 ? (
                <p className="px-2 py-2 text-xs text-[var(--color-text-muted)]">暂无集合</p>
              ) : (
                collectionNames.map((coll) => {
                  const count = activeData?.collections[coll]?.length ?? 0;
                  const active = coll === selectedColl;
                  return (
                    <button
                      key={coll}
                      type="button"
                      onClick={() => setSelectedColl(coll)}
                      className={`flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] ${
                        active
                          ? "bg-[var(--color-accent-soft)] font-medium text-[var(--color-accent-text)]"
                          : "text-[var(--color-text-secondary)] hover:bg-[var(--color-surface-2)] hover:text-[var(--color-text-primary)]"
                      }`}
                    >
                      <span className="flex min-w-0 items-center gap-1.5">
                        <Table2 className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                        <span translate="no" className="truncate font-mono">
                          {coll}
                        </span>
                      </span>
                      <span
                        className={`shrink-0 rounded-full px-1.5 py-0.2 font-mono text-[10px] tabular-nums ${
                          active
                            ? "bg-[var(--color-accent)]/25 text-[var(--color-accent-text)]"
                            : "bg-white/[0.06] text-[var(--color-text-muted)]"
                        }`}
                      >
                        {count}
                      </span>
                    </button>
                  );
                })
              )}
            </div>
          </aside>

          <div className="min-w-0 flex-1 overflow-auto bg-[var(--color-surface-1)]">
            {loading && !activeData ? (
              <div className="flex h-full items-center justify-center">
                <div className="flex items-center gap-2 text-xs text-[var(--color-text-secondary)]">
                  <Loader2 className="h-4 w-4 animate-spin text-[var(--color-accent-text)]" aria-hidden="true" />
                  读取数据中…
                </div>
              </div>
            ) : error ? (
              <div className="flex h-full flex-col items-center justify-center px-6 text-center">
                <AlertCircle className="h-7 w-7 text-rose-400" aria-hidden="true" />
                <p className="mt-2 text-sm font-medium text-[var(--color-text-primary)]">{error}</p>
                <button
                  type="button"
                  onClick={() => void loadData()}
                  className="mt-3 rounded-lg bg-[var(--color-accent-soft)] px-3 py-1.5 text-xs font-medium text-[var(--color-accent-text)] transition-colors hover:bg-[var(--color-accent)]/30 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
                >
                  重试
                </button>
              </div>
            ) : env === "live" && !publishSlug ? (
              <div className="flex h-full flex-col items-center justify-center px-6 text-center">
                <Database className="h-8 w-8 text-[var(--color-text-muted)]" aria-hidden="true" />
                <p className="mt-3 text-sm font-medium text-[var(--color-text-primary)]">应用尚未发布</p>
                <p className="mt-1 text-xs text-[var(--color-text-muted)]">
                  发布后线上独立数据库的数据将显示在这里
                </p>
              </div>
            ) : collectionNames.length === 0 ? (
              <div className="flex h-full flex-col items-center justify-center px-6 text-center">
                <Database className="h-8 w-8 text-[var(--color-text-muted)]" aria-hidden="true" />
                <p className="mt-3 text-sm font-medium text-[var(--color-text-primary)]">
                  当前环境暂无数据
                </p>
                <p className="mt-1 max-w-xs text-xs text-[var(--color-text-muted)]">
                  在预览中操作应用产生记录后，刷新即可查看和管理
                </p>
              </div>
            ) : records.length === 0 ? (
              <div className="flex h-full flex-col items-center justify-center px-6 text-center">
                <Table2 className="h-7 w-7 text-[var(--color-text-muted)]" aria-hidden="true" />
                <p className="mt-2 text-xs text-[var(--color-text-secondary)]">
                  <code translate="no" className="font-mono text-[var(--color-text-primary)]">
                    {selectedColl}
                  </code>{" "}
                  暂无记录
                </p>
              </div>
            ) : (
              <table className="w-full border-collapse text-left text-xs">
                <thead className="sticky top-0 z-10 border-b border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] text-[11px] font-medium">
                  <tr>
                    {columns.map((col) => {
                      const isSystem = SYSTEM_TAIL_COLS.has(col) || col === "id";
                      return (
                        <th
                          key={col}
                          translate="no"
                          className={`whitespace-nowrap px-3 py-2.5 font-mono ${
                            isSystem
                              ? "font-normal text-[var(--color-text-muted)]"
                              : "text-[var(--color-text-primary)]"
                          }`}
                        >
                          {col}
                        </th>
                      );
                    })}
                    <th className="w-28 px-3 py-2.5 text-right font-normal text-[var(--color-text-muted)]">
                      操作
                    </th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--color-border-subtle)]">
                  {records.map((rec, idx) => {
                    const hasRecordId = typeof rec.id === "string" && rec.id.length > 0;
                    const rid = hasRecordId ? (rec.id as string) : String(rec.id ?? idx);
                    const key = `${selectedColl}:${rid}`;
                    const isDeleting = deletingKey === key;
                    const isConfirmingDelete = confirmDeleteKey === key;
                    const isEditing = editingKey === key;
                    const isSaving = savingKey === key;
                    const isSeed = isSeedRecord(rec);

                    return (
                      <Fragment key={key}>
                        <tr
                          className={`transition-colors ${
                            isEditing ? "bg-white/[0.04]" : "hover:bg-white/[0.03]"
                          }`}
                        >
                          {columns.map((col, colIdx) => {
                            const val = Object.prototype.hasOwnProperty.call(rec, col)
                              ? rec[col]
                              : undefined;
                            const text = formatCellValue(val);
                            const isSystemTs = SYSTEM_TAIL_COLS.has(col);
                            const isId = col === "id";
                            return (
                              <td
                                key={col}
                                className={`max-w-[240px] truncate px-3 py-2.5 ${
                                  isSystemTs
                                    ? "font-mono text-[11px] tabular-nums text-[var(--color-text-muted)]"
                                    : isId
                                      ? "font-mono text-[11px] text-[var(--color-text-secondary)]"
                                      : "text-[var(--color-text-primary)]"
                                }`}
                                title={text}
                              >
                                {colIdx === 0 && isSeed ? (
                                  <div className="flex min-w-0 items-center gap-1.5">
                                    <span className="truncate">{text}</span>
                                    <span
                                      title="预置演示数据"
                                      className="shrink-0 rounded-full border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-1.5 py-0.2 text-[10px] font-medium text-[var(--color-text-muted)]"
                                    >
                                      演示
                                    </span>
                                  </div>
                                ) : (
                                  text
                                )}
                              </td>
                            );
                          })}
                          <td className="whitespace-nowrap px-3 py-2.5 text-right">
                            {hasRecordId &&
                              (isConfirmingDelete ? (
                                <div className="inline-flex items-center gap-1">
                                  <button
                                    type="button"
                                    disabled={isDeleting}
                                    onClick={() => void handleDeleteRecord(selectedColl, rid)}
                                    className="inline-flex items-center gap-1 rounded-md bg-rose-600 px-2 py-0.5 text-[11px] font-medium text-white transition-colors hover:bg-rose-500 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-rose-300 disabled:opacity-50"
                                  >
                                    {isDeleting && (
                                      <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />
                                    )}
                                    确认删除
                                  </button>
                                  <button
                                    type="button"
                                    disabled={isDeleting}
                                    onClick={() => setConfirmDeleteKey(null)}
                                    className="rounded-md px-1.5 py-0.5 text-[11px] text-[var(--color-text-secondary)] transition-colors hover:bg-[var(--color-surface-3)] hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] disabled:opacity-40"
                                  >
                                    取消
                                  </button>
                                </div>
                              ) : (
                                <div className="inline-flex items-center gap-0.5">
                                  <button
                                    type="button"
                                    disabled={isDeleting || isSaving}
                                    onClick={() =>
                                      isEditing ? closeEditRecord() : openEditRecord(key, rec)
                                    }
                                    className={`inline-flex items-center justify-center rounded-md p-1 transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] disabled:opacity-40 ${
                                      isEditing
                                        ? "bg-[var(--color-surface-3)] text-[var(--color-text-primary)]"
                                        : "text-[var(--color-text-muted)] hover:bg-[var(--color-surface-2)] hover:text-[var(--color-text-primary)]"
                                    }`}
                                    title={isEditing ? "收起编辑" : "编辑记录"}
                                    aria-label={isEditing ? "收起编辑" : "编辑记录"}
                                  >
                                    <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
                                  </button>
                                  <button
                                    type="button"
                                    disabled={isDeleting || isSaving}
                                    onClick={() => {
                                      if (isEditing) closeEditRecord();
                                      setConfirmDeleteKey(key);
                                    }}
                                    className="inline-flex items-center justify-center rounded-md p-1 text-[var(--color-text-muted)] transition-colors hover:bg-rose-500/15 hover:text-rose-400 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-rose-400 disabled:opacity-40"
                                    title="删除记录"
                                    aria-label="删除记录"
                                  >
                                    <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                                  </button>
                                </div>
                              ))}
                          </td>
                        </tr>

                        {isEditing && hasRecordId && (
                          <tr className="bg-[var(--color-surface-0)]">
                            <td colSpan={columns.length + 1} className="px-3 py-3">
                              <div className="space-y-2 rounded-lg border border-[var(--color-border-strong)] bg-[var(--color-surface-1)] p-3">
                                <div className="flex flex-wrap items-center justify-between gap-2">
                                  <div className="flex items-center gap-2 text-[11px]">
                                    <span className="font-medium text-[var(--color-text-primary)]">
                                      编辑记录
                                    </span>
                                    <code
                                      translate="no"
                                      className="rounded bg-[var(--color-surface-2)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--color-text-secondary)]"
                                    >
                                      {rid}
                                    </code>
                                    <span className="text-[var(--color-text-muted)]">
                                      JSON 对象 · ⌘/Ctrl+Enter 保存
                                    </span>
                                  </div>
                                  <div className="flex items-center gap-1.5">
                                    <button
                                      type="button"
                                      disabled={isSaving}
                                      onClick={closeEditRecord}
                                      className="inline-flex items-center gap-1 rounded-md border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2 py-1 text-[11px] font-medium text-[var(--color-text-secondary)] transition-colors hover:bg-[var(--color-surface-3)] hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] disabled:opacity-40"
                                    >
                                      <X className="h-3 w-3" aria-hidden="true" />
                                      取消
                                    </button>
                                    <button
                                      type="button"
                                      disabled={isSaving}
                                      onClick={() => void handleSaveEdit(selectedColl, rid)}
                                      className="inline-flex items-center gap-1 rounded-md bg-[var(--color-text-primary)] px-2.5 py-1 text-[11px] font-medium text-[var(--color-surface-0)] transition-colors hover:bg-neutral-200 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/60 disabled:opacity-50"
                                    >
                                      {isSaving ? (
                                        <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />
                                      ) : (
                                        <Check className="h-3 w-3" aria-hidden="true" />
                                      )}
                                      保存
                                    </button>
                                  </div>
                                </div>

                                <textarea
                                  aria-label={`编辑记录 ${rid} JSON`}
                                  spellCheck={false}
                                  rows={Math.min(12, Math.max(4, editDraft.split("\n").length + 1))}
                                  value={editDraft}
                                  disabled={isSaving}
                                  onChange={(e) => {
                                    setEditDraft(e.target.value);
                                    if (editError) setEditError(null);
                                  }}
                                  onKeyDown={(e) => {
                                    if (e.key === "Escape") {
                                      e.preventDefault();
                                      closeEditRecord();
                                    } else if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
                                      e.preventDefault();
                                      void handleSaveEdit(selectedColl, rid);
                                    }
                                  }}
                                  className="w-full resize-y rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] p-2.5 font-mono text-xs leading-5 text-[var(--color-text-primary)] focus:border-[var(--color-border-focus)] focus:outline-none disabled:opacity-50"
                                />

                                {editError && (
                                  <p role="alert" className="text-[11px] text-rose-400">
                                    {editError}
                                  </p>
                                )}
                              </div>
                            </td>
                          </tr>
                        )}
                      </Fragment>
                    );
                  })}
                </tbody>
              </table>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}
