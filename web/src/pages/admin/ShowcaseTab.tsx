import { useCallback, useEffect, useMemo, useState } from "react";
import {
  AlertTriangle,
  ArrowDown,
  ArrowUp,
  CheckCircle2,
  DatabaseBackup,
  ExternalLink,
  EyeOff,
  Globe,
  Kanban,
  Loader2,
  Plus,
  RefreshCw,
  RotateCcw,
  Save,
  ShieldOff,
  Sparkles,
  Star,
  Timer,
  Trash2,
  Undo2,
  Vote,
  Wallet,
} from "lucide-react";
import {
  adminApi,
  type AdminShowcaseItem,
  type AdminShowcaseResponse,
  type ShowcaseMode,
} from "../../api/admin";
import { ApiError, isAbortError } from "../../api/client";
import { useToast } from "../../components/Toast";
import { FEATURED_EXAMPLES, type FeaturedExample } from "../../data/examples";
import { AdminErrorBanner, AdminModal, adminInputClass } from "./AdminShared";
import {
  HOME_EXAMPLE_LIMITS,
  MAX_HOME_EXAMPLES,
  VALID_HOME_EXAMPLE_ICONS,
  computeSwappedRanks,
  countRunes,
  formatAdminShortTime,
  validateHomeExamplesDraft,
  type HomeExampleItemErrors,
  type RankMoveDirection,
  type ValidHomeExampleIcon,
} from "./adminUtils";

type ShowcaseFilter = "all" | "featured" | "needs_review" | "default" | "hidden";

const EXAMPLE_ICON_META: Record<
  ValidHomeExampleIcon,
  { label: string; Icon: typeof Wallet }
> = {
  wallet: { label: "记账", Icon: Wallet },
  timer: { label: "计时", Icon: Timer },
  vote: { label: "投票", Icon: Vote },
  kanban: { label: "看板", Icon: Kanban },
};

function cloneExamples(list: readonly FeaturedExample[]): FeaturedExample[] {
  return list.map((item) => ({ ...item }));
}

function generateExampleId(existing: readonly FeaturedExample[]): string {
  const used = new Set(existing.map((e) => e.id));
  for (let i = 1; i <= 99; i++) {
    const candidate = `custom_${i}`;
    if (!used.has(candidate)) return candidate;
  }
  return `custom_${Date.now().toString(36)}`;
}

function formatEngineLabel(engine: string): string {
  const lower = engine.trim().toLowerCase();
  if (lower === "react") return "React";
  if (lower === "vanilla") return "Vanilla";
  return engine.trim() || "Vanilla";
}

function sortShowcaseItems(items: readonly AdminShowcaseItem[]): AdminShowcaseItem[] {
  const stateWeight = (state: AdminShowcaseItem["showcase_state"]) => {
    if (state === "featured") return 0;
    if (state === "default") return 1;
    return 2;
  };
  return [...items].sort((a, b) => {
    const wa = stateWeight(a.showcase_state);
    const wb = stateWeight(b.showcase_state);
    if (wa !== wb) return wa - wb;
    if (a.showcase_state === "featured" && b.showcase_state === "featured") {
      if (a.rank !== b.rank) return a.rank - b.rank;
    }
    if (a.published_at !== b.published_at) {
      return a.published_at < b.published_at ? 1 : -1;
    }
    return a.project_id.localeCompare(b.project_id);
  });
}

function MiniPreviewThumb({ slug, name }: { slug: string; name: string }) {
  const [failed, setFailed] = useState(false);
  const src = slug ? `/app/${encodeURIComponent(slug)}/screenshot` : "";

  useEffect(() => {
    setFailed(false);
  }, [src]);

  return (
    <div className="relative aspect-[16/10] w-24 shrink-0 overflow-hidden rounded-lg border border-white/[0.08] bg-[var(--color-surface-2)] sm:w-28">
      {src && !failed ? (
        <img
          src={src}
          alt={name}
          loading="lazy"
          onError={() => setFailed(true)}
          className="h-full w-full object-cover object-top"
        />
      ) : (
        <div className="flex h-full w-full items-center justify-center text-[var(--color-text-muted)]">
          <Sparkles className="h-4 w-4" aria-hidden="true" />
        </div>
      )}
    </div>
  );
}

export function ShowcaseTab() {
  const { notify } = useToast();
  const [data, setData] = useState<AdminShowcaseResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const [filter, setFilter] = useState<ShowcaseFilter>("all");
  const [savingMode, setSavingMode] = useState(false);
  const [busyProjectId, setBusyProjectId] = useState<string | null>(null);
  const [reordering, setReordering] = useState(false);

  const [takedownTarget, setTakedownTarget] = useState<AdminShowcaseItem | null>(null);
  const [takedownBusy, setTakedownBusy] = useState(false);
  const [takedownError, setTakedownError] = useState<string | null>(null);

  const [resetDataTarget, setResetDataTarget] = useState<AdminShowcaseItem | null>(null);
  const [resetDataBusy, setResetDataBusy] = useState(false);
  const [resetDataError, setResetDataError] = useState<string | null>(null);

  // Home examples editor state
  const [examplesDraft, setExamplesDraft] = useState<FeaturedExample[]>(() =>
    cloneExamples(FEATURED_EXAMPLES)
  );
  const [examplesItemErrors, setExamplesItemErrors] = useState<
    Record<number, HomeExampleItemErrors>
  >({});
  const [examplesFormError, setExamplesFormError] = useState<string | null>(null);
  const [savingExamples, setSavingExamples] = useState(false);
  const [resettingExamples, setResettingExamples] = useState(false);

  const syncFromResponse = useCallback(
    (res: AdminShowcaseResponse, syncExamplesDraft = true) => {
      setData(res);
      if (syncExamplesDraft) {
        setExamplesDraft(
          res.home_examples && res.home_examples.length > 0
            ? cloneExamples(res.home_examples)
            : cloneExamples(FEATURED_EXAMPLES)
        );
        setExamplesItemErrors({});
        setExamplesFormError(null);
      }
    },
    []
  );

  const load = useCallback(
    async (opts?: { signal?: AbortSignal; syncExamples?: boolean }) => {
      const syncExamples = opts?.syncExamples ?? true;
      setLoading(true);
      setError(null);
      try {
        const res = await adminApi.getShowcase({ signal: opts?.signal });
        syncFromResponse(res, syncExamples);
      } catch (err) {
        if (isAbortError(err)) return;
        setError(err instanceof Error ? err.message : "加载展示厅治理数据失败");
      } finally {
        if (!opts?.signal?.aborted) {
          setLoading(false);
        }
      }
    },
    [syncFromResponse]
  );

  useEffect(() => {
    const controller = new AbortController();
    void load({ signal: controller.signal, syncExamples: true });
    return () => controller.abort();
  }, [load]);

  const sortedItems = useMemo(() => sortShowcaseItems(data?.items ?? []), [data?.items]);

  const featuredItems = useMemo(
    () => sortedItems.filter((item) => item.showcase_state === "featured"),
    [sortedItems]
  );

  const featuredIndexMap = useMemo(() => {
    const map = new Map<string, number>();
    featuredItems.forEach((item, idx) => map.set(item.project_id, idx));
    return map;
  }, [featuredItems]);

  const counts = useMemo(() => {
    let featured = 0;
    let needsReview = 0;
    let hidden = 0;
    let def = 0;
    for (const item of sortedItems) {
      if (item.showcase_state === "featured") featured++;
      else if (item.showcase_state === "hidden") hidden++;
      else def++;
      if (item.needs_review) needsReview++;
    }
    return {
      all: sortedItems.length,
      featured,
      needs_review: needsReview,
      default: def,
      hidden,
    };
  }, [sortedItems]);

  const filteredItems = useMemo(() => {
    switch (filter) {
      case "featured":
        return sortedItems.filter((i) => i.showcase_state === "featured");
      case "needs_review":
        return sortedItems.filter((i) => i.needs_review);
      case "hidden":
        return sortedItems.filter((i) => i.showcase_state === "hidden");
      case "default":
        return sortedItems.filter((i) => i.showcase_state === "default");
      default:
        return sortedItems;
    }
  }, [sortedItems, filter]);

  const nextFeaturedRank = useMemo(() => {
    if (featuredItems.length === 0) return 1;
    return Math.max(...featuredItems.map((i) => i.rank), 0) + 1;
  }, [featuredItems]);

  const isCustomExamples = Boolean(data?.home_examples && data.home_examples.length > 0);
  const baselineExamples = useMemo(
    () =>
      data?.home_examples && data.home_examples.length > 0
        ? data.home_examples
        : FEATURED_EXAMPLES,
    [data?.home_examples]
  );

  const examplesDirty = useMemo(
    () => JSON.stringify(examplesDraft) !== JSON.stringify(baselineExamples),
    [examplesDraft, baselineExamples]
  );

  async function handleModeChange(nextMode: ShowcaseMode) {
    if (!data || savingMode || data.showcase_mode === nextMode) return;
    setSavingMode(true);
    try {
      const res = await adminApi.setShowcaseMode(nextMode);
      setData((prev) => (prev ? { ...prev, showcase_mode: res.showcase_mode } : prev));
      notify(
        res.showcase_mode === "curated"
          ? "已切换为精选模式（仅展示精选应用）"
          : "已切换为开放模式（展示全部未隐藏应用）",
        "success"
      );
    } catch (err) {
      notify(err instanceof Error ? err.message : "切换展示厅模式失败", "error");
    } finally {
      setSavingMode(false);
    }
  }

  async function handleFeature(item: AdminShowcaseItem) {
    if (busyProjectId || reordering) return;
    setBusyProjectId(item.project_id);
    try {
      const targetRank =
        item.showcase_state === "featured" && item.rank > 0 ? item.rank : nextFeaturedRank;
      await adminApi.upsertShowcaseEntry(
        item.project_id,
        "featured",
        targetRank,
        item.published_version_n
      );
      notify(
        item.needs_review
          ? `已重新精选「${item.published_name || item.name}」（锁定 v${item.published_version_n}）`
          : `已精选「${item.published_name || item.name}」`,
        "success"
      );
      await load({ syncExamples: false });
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        notify(
          err.message || "该应用已发布新版本，已自动刷新列表，请复核后再精选",
          "error"
        );
        await load({ syncExamples: false });
      } else {
        notify(err instanceof Error ? err.message : "设置精选失败", "error");
      }
    } finally {
      setBusyProjectId(null);
    }
  }

  async function handleRestoreDefault(item: AdminShowcaseItem) {
    if (busyProjectId || reordering) return;
    setBusyProjectId(item.project_id);
    try {
      await adminApi.deleteShowcaseEntry(item.project_id);
      notify(
        item.showcase_state === "featured"
          ? `已取消「${item.published_name || item.name}」的精选状态`
          : `已将「${item.published_name || item.name}」恢复默认展示状态`,
        "success"
      );
      await load({ syncExamples: false });
    } catch (err) {
      notify(err instanceof Error ? err.message : "恢复默认状态失败", "error");
    } finally {
      setBusyProjectId(null);
    }
  }

  async function handleHide(item: AdminShowcaseItem) {
    if (busyProjectId || reordering) return;
    setBusyProjectId(item.project_id);
    try {
      await adminApi.upsertShowcaseEntry(item.project_id, "hidden");
      notify(`已从展示厅隐藏「${item.published_name || item.name}」`, "success");
      await load({ syncExamples: false });
    } catch (err) {
      notify(err instanceof Error ? err.message : "隐藏应用失败", "error");
    } finally {
      setBusyProjectId(null);
    }
  }

  async function handleMoveRank(item: AdminShowcaseItem, direction: RankMoveDirection) {
    if (busyProjectId || reordering) return;
    const idx = featuredIndexMap.get(item.project_id);
    if (idx === undefined) return;
    const updates = computeSwappedRanks(featuredItems, idx, direction);
    if (updates.length === 0) return;

    setReordering(true);
    setBusyProjectId(item.project_id);
    try {
      await adminApi.reorderShowcase(updates);
      await load({ syncExamples: false });
    } catch (err) {
      notify(err instanceof Error ? err.message : "调整精选排序失败", "error");
    } finally {
      setReordering(false);
      setBusyProjectId(null);
    }
  }

  function openResetDataModal(item: AdminShowcaseItem) {
    setResetDataError(null);
    setResetDataTarget(item);
  }

  async function handleConfirmResetData() {
    if (!resetDataTarget || resetDataBusy) return;
    setResetDataBusy(true);
    setResetDataError(null);
    try {
      await adminApi.resetShowcaseData(resetDataTarget.project_id);
      notify(
        `已重置「${resetDataTarget.published_name || resetDataTarget.name}」的线上演示数据`,
        "success"
      );
      setResetDataTarget(null);
    } catch (err) {
      setResetDataError(err instanceof Error ? err.message : "重置演示数据失败");
    } finally {
      setResetDataBusy(false);
    }
  }

  function openTakedownModal(item: AdminShowcaseItem) {
    setTakedownError(null);
    setTakedownTarget(item);
  }

  async function handleConfirmTakedown() {
    if (!takedownTarget || takedownBusy) return;
    setTakedownBusy(true);
    setTakedownError(null);
    try {
      await adminApi.takedownShowcaseProject(takedownTarget.project_id);
      notify(
        `已强制下架「${takedownTarget.published_name || takedownTarget.name}」并标记隐藏`,
        "success"
      );
      setTakedownTarget(null);
      await load({ syncExamples: false });
    } catch (err) {
      setTakedownError(err instanceof Error ? err.message : "强制下架失败");
    } finally {
      setTakedownBusy(false);
    }
  }

  function updateExampleField<K extends keyof FeaturedExample>(
    index: number,
    key: K,
    value: FeaturedExample[K]
  ) {
    setExamplesDraft((prev) =>
      prev.map((item, idx) => (idx === index ? { ...item, [key]: value } : item))
    );
    setExamplesFormError(null);
    setExamplesItemErrors((prev) => {
      if (!prev[index]?.[key]) return prev;
      const next = { ...prev };
      const copy = { ...next[index] };
      delete copy[key];
      if (Object.keys(copy).length === 0) delete next[index];
      else next[index] = copy;
      return next;
    });
  }

  function handleAddExample() {
    if (examplesDraft.length >= MAX_HOME_EXAMPLES) return;
    setExamplesDraft((prev) => [
      ...prev,
      {
        id: generateExampleId(prev),
        title: "",
        subtitle: "",
        tag: "",
        icon: "wallet",
        prompt: "",
      },
    ]);
    setExamplesFormError(null);
  }

  function handleRemoveExample(index: number) {
    setExamplesDraft((prev) => prev.filter((_, idx) => idx !== index));
    setExamplesItemErrors({});
    setExamplesFormError(null);
  }

  function handleMoveExample(index: number, direction: RankMoveDirection) {
    const target = direction === "up" ? index - 1 : index + 1;
    if (target < 0 || target >= examplesDraft.length) return;
    setExamplesDraft((prev) => {
      const next = [...prev];
      const temp = next[index];
      next[index] = next[target];
      next[target] = temp;
      return next;
    });
    setExamplesItemErrors({});
    setExamplesFormError(null);
  }

  async function handleSaveExamples() {
    if (savingExamples || resettingExamples) return;
    const validated = validateHomeExamplesDraft(examplesDraft);
    if (!validated.ok) {
      setExamplesFormError(validated.error);
      setExamplesItemErrors(validated.itemErrors);
      return;
    }

    setSavingExamples(true);
    setExamplesFormError(null);
    setExamplesItemErrors({});
    try {
      const res = await adminApi.setHomeExamples(validated.items);
      const saved = res.home_examples ?? validated.items;
      setData((prev) => (prev ? { ...prev, home_examples: saved } : prev));
      setExamplesDraft(cloneExamples(saved));
      notify("首页快捷示例已保存并立即生效", "success");
    } catch (err) {
      setExamplesFormError(err instanceof Error ? err.message : "保存首页快捷示例失败");
    } finally {
      setSavingExamples(false);
    }
  }

  async function handleRestoreDefaultExamples() {
    if (savingExamples || resettingExamples) return;
    setResettingExamples(true);
    setExamplesFormError(null);
    setExamplesItemErrors({});
    try {
      await adminApi.setHomeExamples(null);
      setData((prev) => (prev ? { ...prev, home_examples: null } : prev));
      setExamplesDraft(cloneExamples(FEATURED_EXAMPLES));
      notify("已恢复首页内置默认示例", "success");
    } catch (err) {
      setExamplesFormError(err instanceof Error ? err.message : "恢复内置默认示例失败");
    } finally {
      setResettingExamples(false);
    }
  }

  if (loading && !data) {
    return (
      <div className="space-y-4">
        <div className="h-[132px] animate-pulse rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)]" />
        <div className="h-[340px] animate-pulse rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)]" />
        <div className="h-[280px] animate-pulse rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)]" />
      </div>
    );
  }

  if (error && !data) {
    return <AdminErrorBanner message={error} onRetry={() => void load({ syncExamples: true })} />;
  }

  return (
    <div className="space-y-6">
      {error && (
        <AdminErrorBanner message={error} onRetry={() => void load({ syncExamples: false })} />
      )}

      {/* Section 1: 展示厅模式切换 */}
      <section className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-2">
            <Globe className="h-4 w-4 text-[var(--color-text-secondary)]" aria-hidden="true" />
            <h2 className="text-[15px] font-medium text-[var(--color-text-primary)]">
              展示厅模式
            </h2>
            <span className="rounded-full border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2 py-0.5 font-mono text-[11px] text-[var(--color-text-secondary)]">
              {data?.showcase_mode === "open" ? "open" : "curated"}
            </span>
          </div>

          <div className="flex items-center gap-2">
            <div
              role="radiogroup"
              aria-label="展示厅模式"
              className="inline-flex rounded-lg border border-[var(--color-border-strong)] bg-[var(--color-surface-2)] p-0.5"
            >
              {(
                [
                  { value: "curated", label: "精选模式 (curated)" },
                  { value: "open", label: "开放模式 (open)" },
                ] as const
              ).map((opt) => {
                const active = data?.showcase_mode === opt.value;
                return (
                  <button
                    key={opt.value}
                    type="button"
                    role="radio"
                    aria-checked={active}
                    disabled={savingMode}
                    onClick={() => void handleModeChange(opt.value)}
                    className={`inline-flex h-8 items-center gap-1.5 rounded-md px-3 text-[12.5px] font-medium transition-colors disabled:opacity-60 ${
                      active
                        ? "bg-[var(--color-surface-0)] text-[var(--color-text-primary)] shadow-sm ring-1 ring-white/[0.12]"
                        : "text-[var(--color-text-muted)] hover:text-[var(--color-text-secondary)]"
                    }`}
                  >
                    {savingMode && !active ? (
                      <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />
                    ) : null}
                    <span>{opt.label}</span>
                  </button>
                );
              })}
            </div>

            <button
              type="button"
              disabled={loading}
              onClick={() => void load({ syncExamples: false })}
              className="btn-ghost h-8 rounded-lg px-2.5 text-[12px]"
            >
              <RefreshCw
                className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`}
                aria-hidden="true"
              />
              刷新
            </button>
          </div>
        </div>

        <p className="mt-2.5 text-[12.5px] text-[var(--color-text-muted)]">
          精选模式仅展示管理员勾选且版本未变更的精选应用，适合公开演示；开放模式展示所有未被隐藏的已发布应用。
        </p>
      </section>

      {/* Section 2: 已发布应用治理列表 */}
      <section className="overflow-hidden rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)]">
        <div className="flex flex-wrap items-center justify-between gap-3 border-b border-[var(--color-border-subtle)] px-5 py-4">
          <div className="flex flex-wrap items-center gap-2.5">
            <Sparkles className="h-4 w-4 text-[var(--color-text-secondary)]" aria-hidden="true" />
            <h2 className="text-[15px] font-medium text-[var(--color-text-primary)]">
              已发布应用治理
            </h2>
            <span className="text-[12px] text-[var(--color-text-muted)] tabular-nums">
              共 {counts.all} 个 · 精选 {counts.featured}
              {counts.needs_review > 0 ? ` · 待复核 ${counts.needs_review}` : ""}
              {counts.hidden > 0 ? ` · 已隐藏 ${counts.hidden}` : ""}
            </span>
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            {(
              [
                { id: "all", label: `全部 (${counts.all})` },
                { id: "featured", label: `精选 (${counts.featured})` },
                { id: "needs_review", label: `待复核 (${counts.needs_review})` },
                { id: "default", label: `默认 (${counts.default})` },
                { id: "hidden", label: `已隐藏 (${counts.hidden})` },
              ] as const
            ).map((chip) => {
              const active = filter === chip.id;
              return (
                <button
                  key={chip.id}
                  type="button"
                  onClick={() => setFilter(chip.id)}
                  className={`h-7 rounded-md px-2.5 text-[12px] font-medium transition-colors ${
                    active
                      ? "border border-[var(--color-border-focus)] bg-[var(--color-surface-3)] text-[var(--color-text-primary)]"
                      : "border border-transparent text-[var(--color-text-muted)] hover:bg-[var(--color-surface-2)] hover:text-[var(--color-text-secondary)]"
                  }`}
                >
                  {chip.label}
                </button>
              );
            })}
          </div>
        </div>

        {filteredItems.length === 0 ? (
          <div className="px-5 py-12 text-center text-[13px] text-[var(--color-text-muted)]">
            {counts.all === 0 ? "暂无已发布的应用" : "当前筛选条件下没有匹配的应用"}
          </div>
        ) : (
          <div className="divide-y divide-[var(--color-border-subtle)]">
            {filteredItems.map((item) => {
              const displayName = item.published_name || item.name || item.slug;
              const isFeatured = item.showcase_state === "featured";
              const isHidden = item.showcase_state === "hidden";
              const featuredIdx = featuredIndexMap.get(item.project_id);
              const isRowBusy = busyProjectId === item.project_id;
              const anyBusy = busyProjectId !== null || reordering;
              const canMoveUp = isFeatured && featuredIdx !== undefined && featuredIdx > 0;
              const canMoveDown =
                isFeatured &&
                featuredIdx !== undefined &&
                featuredIdx < featuredItems.length - 1;

              return (
                <div
                  key={item.project_id}
                  className="flex flex-col gap-3.5 px-5 py-4 transition-colors hover:bg-white/[0.015] lg:flex-row lg:items-center lg:justify-between"
                >
                  {/* Left: Thumbnail + Info */}
                  <div className="flex min-w-0 items-start gap-3.5">
                    <MiniPreviewThumb slug={item.slug} name={displayName} />

                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span
                          className="truncate text-[14px] font-medium text-[var(--color-text-primary)]"
                          title={displayName}
                        >
                          {displayName}
                        </span>

                        {/* State badge */}
                        {isFeatured ? (
                          <span className="inline-flex items-center gap-1 rounded-full border border-[var(--color-accent-border)] bg-[var(--color-accent-soft)] px-2 py-0.5 font-mono text-[11px] font-medium text-[var(--color-accent-text)] tabular-nums">
                            <Star className="h-2.5 w-2.5 fill-current" aria-hidden="true" />
                            精选 #{item.rank}
                          </span>
                        ) : isHidden ? (
                          <span className="inline-flex items-center gap-1 rounded-full border border-white/[0.10] bg-white/[0.04] px-2 py-0.5 text-[11px] font-medium text-[var(--color-text-muted)]">
                            <EyeOff className="h-2.5 w-2.5" aria-hidden="true" />
                            已隐藏
                          </span>
                        ) : (
                          <span className="inline-flex items-center rounded-full border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2 py-0.5 text-[11px] text-[var(--color-text-secondary)]">
                            默认
                          </span>
                        )}

                        {item.needs_review && (
                          <span
                            title={
                              item.pinned_version_n > 0
                                ? `已发布新版本 v${item.published_version_n}（上次精选锁定 v${item.pinned_version_n}）`
                                : "版本已更新，需要重新复核"
                            }
                            className="inline-flex items-center gap-1 rounded-full border border-amber-500/35 bg-amber-500/12 px-2 py-0.5 text-[11px] font-medium text-amber-300"
                          >
                            <AlertTriangle className="h-2.5 w-2.5" aria-hidden="true" />
                            待复核
                          </span>
                        )}

                        {/* Engine badge */}
                        <span className="rounded-md border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-1.5 py-0.5 font-mono text-[10.5px] text-[var(--color-text-secondary)]">
                          {formatEngineLabel(item.engine)}
                        </span>

                        {/* Version badge */}
                        <span className="font-mono text-[11.5px] text-[var(--color-text-muted)] tabular-nums">
                          v{item.published_version_n}
                          {item.needs_review && item.pinned_version_n > 0
                            ? ` (已审 v${item.pinned_version_n})`
                            : ""}
                        </span>
                      </div>

                      <div className="mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-[12px] text-[var(--color-text-muted)]">
                        <a
                          href={`/explore/${encodeURIComponent(item.slug)}`}
                          target="_blank"
                          rel="noreferrer"
                          className="inline-flex items-center gap-1 font-mono text-[var(--color-text-secondary)] hover:text-[var(--color-text-primary)] hover:underline"
                        >
                          <span>/explore/{item.slug}</span>
                          <ExternalLink className="h-3 w-3" aria-hidden="true" />
                        </a>
                        <span className="truncate" title={item.owner_email || item.owner}>
                          {item.owner_email || item.owner}
                        </span>
                        <span className="tabular-nums">
                          发布于 {formatAdminShortTime(item.published_at)}
                        </span>
                      </div>
                    </div>
                  </div>

                  {/* Right: Actions */}
                  <div className="flex flex-wrap items-center gap-1.5 lg:shrink-0 lg:justify-end">
                    {isFeatured && (
                      <div className="inline-flex items-center overflow-hidden rounded-lg border border-[var(--color-border-strong)] bg-[var(--color-surface-2)]">
                        <button
                          type="button"
                          disabled={!canMoveUp || anyBusy}
                          onClick={() => void handleMoveRank(item, "up")}
                          aria-label={`上移 ${displayName} 排序`}
                          title="上移排序"
                          className="inline-flex h-7.5 w-7 items-center justify-center text-[var(--color-text-secondary)] transition-colors hover:bg-white/[0.06] hover:text-[var(--color-text-primary)] disabled:opacity-35"
                        >
                          <ArrowUp className="h-3.5 w-3.5" aria-hidden="true" />
                        </button>
                        <span className="h-4 w-px bg-[var(--color-border-subtle)]" aria-hidden="true" />
                        <button
                          type="button"
                          disabled={!canMoveDown || anyBusy}
                          onClick={() => void handleMoveRank(item, "down")}
                          aria-label={`下移 ${displayName} 排序`}
                          title="下移排序"
                          className="inline-flex h-7.5 w-7 items-center justify-center text-[var(--color-text-secondary)] transition-colors hover:bg-white/[0.06] hover:text-[var(--color-text-primary)] disabled:opacity-35"
                        >
                          <ArrowDown className="h-3.5 w-3.5" aria-hidden="true" />
                        </button>
                      </div>
                    )}

                    {isFeatured && item.needs_review ? (
                      <>
                        <button
                          type="button"
                          disabled={anyBusy}
                          onClick={() => void handleFeature(item)}
                          className="btn-primary h-7.5 rounded-lg px-2.5 text-[12px]"
                        >
                          {isRowBusy ? (
                            <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />
                          ) : (
                            <CheckCircle2 className="h-3.5 w-3.5" aria-hidden="true" />
                          )}
                          重新精选
                        </button>
                        <button
                          type="button"
                          disabled={anyBusy}
                          onClick={() => void handleRestoreDefault(item)}
                          className="btn-secondary h-7.5 rounded-lg px-2.5 text-[12px]"
                        >
                          取消精选
                        </button>
                      </>
                    ) : isFeatured ? (
                      <button
                        type="button"
                        disabled={anyBusy}
                        onClick={() => void handleRestoreDefault(item)}
                        className="btn-secondary h-7.5 rounded-lg px-2.5 text-[12px]"
                      >
                        {isRowBusy ? (
                          <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />
                        ) : (
                          <Undo2 className="h-3.5 w-3.5" aria-hidden="true" />
                        )}
                        取消精选
                      </button>
                    ) : (
                      <button
                        type="button"
                        disabled={anyBusy}
                        onClick={() => void handleFeature(item)}
                        className="btn-primary h-7.5 rounded-lg px-2.5 text-[12px]"
                      >
                        {isRowBusy ? (
                          <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />
                        ) : (
                          <Star className="h-3.5 w-3.5" aria-hidden="true" />
                        )}
                        精选
                      </button>
                    )}

                    {!isHidden ? (
                      <button
                        type="button"
                        disabled={anyBusy}
                        onClick={() => void handleHide(item)}
                        className="btn-secondary h-7.5 rounded-lg px-2.5 text-[12px]"
                      >
                        <EyeOff className="h-3.5 w-3.5" aria-hidden="true" />
                        隐藏
                      </button>
                    ) : (
                      <button
                        type="button"
                        disabled={anyBusy}
                        onClick={() => void handleRestoreDefault(item)}
                        className="btn-secondary h-7.5 rounded-lg px-2.5 text-[12px]"
                      >
                        <Undo2 className="h-3.5 w-3.5" aria-hidden="true" />
                        恢复默认
                      </button>
                    )}

                    <button
                      type="button"
                      disabled={anyBusy}
                      onClick={() => openResetDataModal(item)}
                      title="将线上演示数据库恢复为初始种子数据"
                      className="btn-ghost h-7.5 rounded-lg border border-[var(--color-border-subtle)] px-2.5 text-[12px] text-[var(--color-text-secondary)] hover:border-[var(--color-border-strong)] hover:text-[var(--color-text-primary)]"
                    >
                      <DatabaseBackup className="h-3.5 w-3.5" aria-hidden="true" />
                      重置数据
                    </button>

                    <button
                      type="button"
                      disabled={anyBusy}
                      onClick={() => openTakedownModal(item)}
                      className="inline-flex h-7.5 items-center gap-1 rounded-lg border border-rose-500/30 bg-rose-500/10 px-2.5 text-[12px] font-medium text-rose-300 transition-colors hover:border-rose-500/50 hover:bg-rose-500/15 disabled:opacity-45"
                    >
                      <ShieldOff className="h-3.5 w-3.5" aria-hidden="true" />
                      强制下架
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </section>

      {/* Section 3: 首页快捷示例配置 (home_examples) */}
      <section className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-5">
        <div className="flex flex-wrap items-center justify-between gap-3 border-b border-[var(--color-border-subtle)] pb-4">
          <div className="flex flex-wrap items-center gap-2.5">
            <h2 className="text-[15px] font-medium text-[var(--color-text-primary)]">
              首页快捷示例配置
            </h2>
            {isCustomExamples ? (
              <span className="rounded-full border border-[var(--color-accent-border)] bg-[var(--color-accent-soft)] px-2 py-0.5 text-[11px] font-medium text-[var(--color-accent-text)]">
                已自定义
              </span>
            ) : (
              <span className="rounded-full border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2 py-0.5 text-[11px] font-medium text-[var(--color-text-secondary)]">
                使用内置默认
              </span>
            )}
            <span className="font-mono text-[12px] text-[var(--color-text-muted)] tabular-nums">
              {examplesDraft.length} / {MAX_HOME_EXAMPLES}
            </span>
          </div>

          <button
            type="button"
            disabled={examplesDraft.length >= MAX_HOME_EXAMPLES || savingExamples || resettingExamples}
            onClick={handleAddExample}
            className="btn-secondary h-8 rounded-lg px-3 text-[12.5px]"
          >
            <Plus className="h-3.5 w-3.5" aria-hidden="true" />
            新增示例
          </button>
        </div>

        <p className="mt-3 text-[12.5px] text-[var(--color-text-muted)]">
          配置首页输入框下方的快捷提示词胶囊（最多 {MAX_HOME_EXAMPLES} 个）。留空恢复默认后将使用系统内置示例。
        </p>

        <div className="mt-4 space-y-3">
          {examplesDraft.map((example, idx) => {
            const errs = examplesItemErrors[idx] ?? {};
            const titleLen = countRunes(example.title.trim());
            const tagLen = countRunes(example.tag.trim());
            const subtitleLen = countRunes(example.subtitle.trim());
            const promptLen = countRunes(example.prompt.trim());

            return (
              <div
                key={`${example.id}-${idx}`}
                className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)]/70 p-4"
              >
                <div className="flex flex-wrap items-center justify-between gap-2 pb-3">
                  <div className="flex items-center gap-2">
                    <span className="inline-flex h-5.5 min-w-5.5 items-center justify-center rounded-md border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] px-1.5 font-mono text-[11px] text-[var(--color-text-secondary)] tabular-nums">
                      #{idx + 1}
                    </span>
                    <span className="font-mono text-[11.5px] text-[var(--color-text-muted)]">
                      {example.id}
                    </span>
                  </div>

                  <div className="flex items-center gap-1">
                    <button
                      type="button"
                      disabled={idx === 0 || savingExamples || resettingExamples}
                      onClick={() => handleMoveExample(idx, "up")}
                      aria-label={`上移示例 #${idx + 1}`}
                      className="btn-ghost h-7 w-7 rounded-md disabled:opacity-35"
                    >
                      <ArrowUp className="h-3.5 w-3.5" aria-hidden="true" />
                    </button>
                    <button
                      type="button"
                      disabled={
                        idx === examplesDraft.length - 1 || savingExamples || resettingExamples
                      }
                      onClick={() => handleMoveExample(idx, "down")}
                      aria-label={`下移示例 #${idx + 1}`}
                      className="btn-ghost h-7 w-7 rounded-md disabled:opacity-35"
                    >
                      <ArrowDown className="h-3.5 w-3.5" aria-hidden="true" />
                    </button>
                    <button
                      type="button"
                      disabled={savingExamples || resettingExamples}
                      onClick={() => handleRemoveExample(idx)}
                      aria-label={`删除示例 #${idx + 1}`}
                      className="btn-ghost h-7 rounded-md px-2 text-[12px] text-rose-300 hover:bg-rose-500/10 hover:text-rose-200 disabled:opacity-35"
                    >
                      <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                      删除
                    </button>
                  </div>
                </div>

                <div className="grid grid-cols-1 gap-3 md:grid-cols-12">
                  {/* Title */}
                  <div className="space-y-1 md:col-span-4">
                    <div className="flex items-center justify-between text-[12px]">
                      <label
                        htmlFor={`ex-title-${idx}`}
                        className="font-medium text-[var(--color-text-secondary)]"
                      >
                        标题
                      </label>
                      <span
                        className={`font-mono text-[11px] tabular-nums ${
                          titleLen > HOME_EXAMPLE_LIMITS.title
                            ? "text-rose-300"
                            : "text-[var(--color-text-muted)]"
                        }`}
                      >
                        {titleLen}/{HOME_EXAMPLE_LIMITS.title}
                      </span>
                    </div>
                    <input
                      id={`ex-title-${idx}`}
                      type="text"
                      value={example.title}
                      disabled={savingExamples || resettingExamples}
                      onChange={(e) => updateExampleField(idx, "title", e.target.value)}
                      placeholder="例如：个人记账本"
                      aria-invalid={Boolean(errs.title)}
                      className={`${adminInputClass} ${errs.title ? "border-rose-500/60" : ""}`}
                    />
                    {errs.title && <p className="text-[11.5px] text-rose-300">{errs.title}</p>}
                  </div>

                  {/* Tag */}
                  <div className="space-y-1 md:col-span-3">
                    <div className="flex items-center justify-between text-[12px]">
                      <label
                        htmlFor={`ex-tag-${idx}`}
                        className="font-medium text-[var(--color-text-secondary)]"
                      >
                        标签
                      </label>
                      <span
                        className={`font-mono text-[11px] tabular-nums ${
                          tagLen > HOME_EXAMPLE_LIMITS.tag
                            ? "text-rose-300"
                            : "text-[var(--color-text-muted)]"
                        }`}
                      >
                        {tagLen}/{HOME_EXAMPLE_LIMITS.tag}
                      </span>
                    </div>
                    <input
                      id={`ex-tag-${idx}`}
                      type="text"
                      value={example.tag}
                      disabled={savingExamples || resettingExamples}
                      onChange={(e) => updateExampleField(idx, "tag", e.target.value)}
                      placeholder="例如：日常效率"
                      aria-invalid={Boolean(errs.tag)}
                      className={`${adminInputClass} ${errs.tag ? "border-rose-500/60" : ""}`}
                    />
                    {errs.tag && <p className="text-[11.5px] text-rose-300">{errs.tag}</p>}
                  </div>

                  {/* Icon selector */}
                  <div className="space-y-1 md:col-span-5">
                    <span className="block text-[12px] font-medium text-[var(--color-text-secondary)]">
                      图标
                    </span>
                    <div
                      role="radiogroup"
                      aria-label={`示例 #${idx + 1} 图标`}
                      className="grid grid-cols-4 gap-1.5"
                    >
                      {VALID_HOME_EXAMPLE_ICONS.map((iconKey) => {
                        const { label, Icon } = EXAMPLE_ICON_META[iconKey];
                        const selected = example.icon === iconKey;
                        return (
                          <button
                            key={iconKey}
                            type="button"
                            role="radio"
                            aria-checked={selected}
                            disabled={savingExamples || resettingExamples}
                            onClick={() => updateExampleField(idx, "icon", iconKey)}
                            className={`inline-flex h-9 items-center justify-center gap-1 rounded-lg border text-[12px] font-medium transition-colors disabled:opacity-50 ${
                              selected
                                ? "border-[var(--color-border-focus)] bg-[var(--color-surface-0)] text-[var(--color-text-primary)]"
                                : "border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] text-[var(--color-text-muted)] hover:border-[var(--color-border-strong)] hover:text-[var(--color-text-secondary)]"
                            }`}
                          >
                            <Icon className="h-3.5 w-3.5" aria-hidden="true" />
                            <span>{label}</span>
                          </button>
                        );
                      })}
                    </div>
                    {errs.icon && <p className="text-[11.5px] text-rose-300">{errs.icon}</p>}
                  </div>

                  {/* Subtitle */}
                  <div className="space-y-1 md:col-span-12">
                    <div className="flex items-center justify-between text-[12px]">
                      <label
                        htmlFor={`ex-subtitle-${idx}`}
                        className="font-medium text-[var(--color-text-secondary)]"
                      >
                        副标题
                      </label>
                      <span
                        className={`font-mono text-[11px] tabular-nums ${
                          subtitleLen > HOME_EXAMPLE_LIMITS.subtitle
                            ? "text-rose-300"
                            : "text-[var(--color-text-muted)]"
                        }`}
                      >
                        {subtitleLen}/{HOME_EXAMPLE_LIMITS.subtitle}
                      </span>
                    </div>
                    <input
                      id={`ex-subtitle-${idx}`}
                      type="text"
                      value={example.subtitle}
                      disabled={savingExamples || resettingExamples}
                      onChange={(e) => updateExampleField(idx, "subtitle", e.target.value)}
                      placeholder="简短说明，例如：收支记录 · 分类汇总 · 持久化存储"
                      aria-invalid={Boolean(errs.subtitle)}
                      className={`${adminInputClass} ${errs.subtitle ? "border-rose-500/60" : ""}`}
                    />
                    {errs.subtitle && <p className="text-[11.5px] text-rose-300">{errs.subtitle}</p>}
                  </div>

                  {/* Prompt */}
                  <div className="space-y-1 md:col-span-12">
                    <div className="flex items-center justify-between text-[12px]">
                      <label
                        htmlFor={`ex-prompt-${idx}`}
                        className="font-medium text-[var(--color-text-secondary)]"
                      >
                        提示词（点击胶囊后填入首页输入框）
                      </label>
                      <span
                        className={`font-mono text-[11px] tabular-nums ${
                          promptLen > HOME_EXAMPLE_LIMITS.prompt
                            ? "text-rose-300"
                            : "text-[var(--color-text-muted)]"
                        }`}
                      >
                        {promptLen}/{HOME_EXAMPLE_LIMITS.prompt}
                      </span>
                    </div>
                    <textarea
                      id={`ex-prompt-${idx}`}
                      rows={3}
                      value={example.prompt}
                      disabled={savingExamples || resettingExamples}
                      onChange={(e) => updateExampleField(idx, "prompt", e.target.value)}
                      placeholder="描述希望生成的完整应用功能…"
                      aria-invalid={Boolean(errs.prompt)}
                      className={`w-full resize-y rounded-lg border border-[var(--color-border-strong)] bg-[var(--color-surface-1)] px-3 py-2 text-[13px] leading-relaxed text-[var(--color-text-primary)] placeholder:text-[var(--color-text-muted)] transition-colors focus:outline-none focus-visible:border-[var(--color-border-focus)] disabled:cursor-not-allowed disabled:opacity-50 ${
                        errs.prompt ? "border-rose-500/60" : ""
                      }`}
                    />
                    {errs.prompt && <p className="text-[11.5px] text-rose-300">{errs.prompt}</p>}
                  </div>
                </div>
              </div>
            );
          })}

          {examplesDraft.length === 0 && (
            <div className="rounded-xl border border-dashed border-[var(--color-border-strong)] px-4 py-8 text-center text-[13px] text-[var(--color-text-muted)]">
              当前列表为空。请点击上方「新增示例」，或点击下方「恢复内置默认」。
            </div>
          )}
        </div>

        {examplesFormError && (
          <div
            role="alert"
            className="mt-4 rounded-lg border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-[12.5px] text-rose-200"
          >
            {examplesFormError}
          </div>
        )}

        <div className="mt-5 flex flex-wrap items-center justify-between gap-3 border-t border-[var(--color-border-subtle)] pt-4">
          <span className="text-[12px] text-[var(--color-text-muted)]">
            {examplesDirty
              ? "示例列表有未保存修改"
              : isCustomExamples
                ? "当前使用管理员自定义示例"
                : "当前使用系统内置默认示例"}
          </span>

          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              disabled={savingExamples || resettingExamples || (!isCustomExamples && !examplesDirty)}
              onClick={() => void handleRestoreDefaultExamples()}
              className="btn-secondary h-8.5 rounded-lg px-3.5 text-[12.5px]"
            >
              {resettingExamples ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
              ) : (
                <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />
              )}
              恢复内置默认
            </button>

            <button
              type="button"
              disabled={savingExamples || resettingExamples || examplesDraft.length === 0}
              onClick={() => void handleSaveExamples()}
              className="btn-primary h-8.5 rounded-lg px-4 text-[13px]"
            >
              {savingExamples ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
              ) : (
                <Save className="h-3.5 w-3.5" aria-hidden="true" />
              )}
              保存示例
            </button>
          </div>
        </div>
      </section>

      {/* Confirmation Modal: 重置线上演示数据 */}
      {resetDataTarget && (
        <AdminModal
          title="确认重置线上演示数据？"
          description={`将清空「${resetDataTarget.published_name || resetDataTarget.name}」线上公开版的访客数据，并重新注入初始种子数据。`}
          busy={resetDataBusy}
          onClose={() => setResetDataTarget(null)}
        >
          <div className="space-y-4">
            <div className="rounded-xl border border-amber-500/25 bg-amber-500/8 p-3.5 text-[12.5px] leading-relaxed text-amber-200">
              此操作仅影响线上公开演示库（
              <span className="font-mono text-amber-100">/app/{resetDataTarget.slug}</span>
              ），不会修改作者工作台内的开发数据或代码版本。
            </div>

            {resetDataError && (
              <div
                role="alert"
                className="rounded-lg border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-[12.5px] text-rose-200"
              >
                {resetDataError}
              </div>
            )}

            <div className="flex items-center justify-end gap-2 pt-1">
              <button
                type="button"
                disabled={resetDataBusy}
                onClick={() => setResetDataTarget(null)}
                className="btn-secondary h-8.5 rounded-lg px-3.5 text-[13px]"
              >
                取消
              </button>
              <button
                type="button"
                disabled={resetDataBusy}
                onClick={() => void handleConfirmResetData()}
                className="btn-primary h-8.5 rounded-lg px-4 text-[13px]"
              >
                {resetDataBusy ? (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                ) : (
                  <DatabaseBackup className="h-3.5 w-3.5" aria-hidden="true" />
                )}
                确认重置数据
              </button>
            </div>
          </div>
        </AdminModal>
      )}

      {/* Confirmation Modal: 强制下架 */}
      {takedownTarget && (
        <AdminModal
          title="确认强制下架此应用？"
          description={`应用「${takedownTarget.published_name || takedownTarget.name}」将被立即取消发布并标记为隐藏。`}
          busy={takedownBusy}
          onClose={() => setTakedownTarget(null)}
        >
          <div className="space-y-4">
            <div className="rounded-xl border border-rose-500/25 bg-rose-500/8 p-3.5 text-[12.5px] leading-relaxed text-rose-200">
              下架后，公开访问地址{" "}
              <span className="font-mono text-rose-100">/app/{takedownTarget.slug}</span> 与{" "}
              <span className="font-mono text-rose-100">/explore/{takedownTarget.slug}</span>{" "}
              将立即失效，且不会再出现在展示厅中。作者的原始项目文件仍会保留在其工作台内。
            </div>

            {takedownError && (
              <div
                role="alert"
                className="rounded-lg border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-[12.5px] text-rose-200"
              >
                {takedownError}
              </div>
            )}

            <div className="flex items-center justify-end gap-2 pt-1">
              <button
                type="button"
                disabled={takedownBusy}
                onClick={() => setTakedownTarget(null)}
                className="btn-secondary h-8.5 rounded-lg px-3.5 text-[13px]"
              >
                取消
              </button>
              <button
                type="button"
                disabled={takedownBusy}
                onClick={() => void handleConfirmTakedown()}
                className="inline-flex h-8.5 items-center justify-center gap-1.5 rounded-lg border border-rose-500/40 bg-rose-500/20 px-4 text-[13px] font-medium text-rose-100 transition-colors hover:bg-rose-500/30 disabled:opacity-50"
              >
                {takedownBusy ? (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                ) : (
                  <ShieldOff className="h-3.5 w-3.5" aria-hidden="true" />
                )}
                确认强制下架
              </button>
            </div>
          </div>
        </AdminModal>
      )}
    </div>
  );
}
