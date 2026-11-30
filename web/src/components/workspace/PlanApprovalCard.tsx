import { useEffect, useMemo, useRef, useState } from "react";
import {
  ArrowRight,
  Check,
  CheckCircle2,
  ClipboardCheck,
  Database,
  Layers,
  Loader2,
  Pencil,
  Play,
  RotateCcw,
  ShieldCheck,
} from "lucide-react";
import type { Feature, PlanConcept, PlanConceptsStatus, PlanSwatch, Spec } from "../../types";
import {
  formatCollectionFields,
  isCatalogThemePreset,
  resolveThemeSwatchColor,
  THEME_PRESET_CATALOG,
} from "../../utils/format";
import {
  DesignConceptCards,
  normalizeConceptDensity,
  normalizeConceptFont,
  normalizeConceptRadius,
} from "./DesignConceptCards";

export const SKIP_AUTO_PLAN_STORAGE_KEY = "appkitchen_skip_auto_plan";

function readSkipAutoPlanPreference(): boolean {
  try {
    return localStorage.getItem(SKIP_AUTO_PLAN_STORAGE_KEY) === "1";
  } catch {
    return false;
  }
}

export interface PlanApprovalSubmission {
  plan_run_id: string;
  edited_features?: Feature[];
  theme_preset?: string;
  theme_radius?: string;
  theme_font?: string;
  theme_density?: string;
  concept_id?: string;
  message?: string;
}

export interface PlanDraftState {
  runId: string;
  features: Feature[];
  themePreset: string;
  themeRadius?: string;
  themeFont?: string;
  themeDensity?: string;
  themeTouched: boolean;
  /** Explicitly picked concept id; `""` means "use the default" (c1 once concepts arrive). */
  conceptId: string;
  /** True once the user picked a custom palette preset, which deselects every concept. */
  customPalette: boolean;
  note: string;
}

export interface PlanApprovalCardProps {
  runId: string;
  spec: Spec;
  plainChecks: string[];
  swatch?: PlanSwatch;
  concepts?: PlanConcept[];
  conceptsStatus?: PlanConceptsStatus;
  isActive: boolean;
  disabled?: boolean;
  submitting?: boolean;
  variant?: "timeline" | "canvas";
  draft?: PlanDraftState | null;
  onDraftChange?: (next: PlanDraftState) => void;
  onApprove: (submission: PlanApprovalSubmission) => void;
  onFocusPlan?: () => void;
}

export function createInitialPlanDraft(runId: string, spec: Spec): PlanDraftState {
  const initialPreset = spec.theme?.preset?.trim().toLowerCase() ?? "";
  return {
    runId,
    features: (spec.features ?? []).map((f) => ({
      id: f.id,
      title: f.title,
      desc: f.desc ?? "",
    })),
    themePreset: isCatalogThemePreset(initialPreset) ? initialPreset : "",
    ...(spec.theme?.radius?.trim()
      ? { themeRadius: normalizeConceptRadius(spec.theme.radius) }
      : {}),
    ...(spec.theme?.font?.trim()
      ? { themeFont: normalizeConceptFont(spec.theme.font) }
      : {}),
    ...(spec.theme?.density?.trim()
      ? { themeDensity: normalizeConceptDensity(spec.theme.density) }
      : {}),
    themeTouched: false,
    conceptId: "",
    customPalette: false,
    note: "",
  };
}

/**
 * Effective concept the approval will apply: none for a custom palette, the explicit pick
 * when it still exists, otherwise the default `c1` (or first concept) once concepts arrive.
 */
export function resolveSelectedConceptId(
  draft: Pick<PlanDraftState, "conceptId" | "customPalette">,
  concepts?: PlanConcept[]
): string {
  if (draft.customPalette || !concepts || concepts.length === 0) return "";
  if (draft.conceptId && concepts.some((c) => c.id === draft.conceptId)) return draft.conceptId;
  return concepts.find((c) => c.id === "c1")?.id ?? concepts[0].id;
}

/** One quiet line telling the user exactly what「批准并开始构建」will do right now. */
export function describeApprovalOutcome(
  draft: PlanDraftState,
  concepts?: PlanConcept[],
  conceptsStatus?: PlanConceptsStatus
): string {
  if (draft.customPalette) {
    const label = THEME_PRESET_CATALOG.find((p) => p.name === draft.themePreset)?.label;
    return `已选自定义配色：${label || draft.themePreset}`;
  }
  const selectedId = resolveSelectedConceptId(draft, concepts);
  const selected = concepts?.find((c) => c.id === selectedId);
  if (selected) {
    if (selected.id !== "c1") return `已选风格：${selected.name}`;
    const anyPending = (concepts ?? []).some((c) => c.image_status === "pending");
    return anyPending
      ? "默认按主推方案开始，未完成的参考图会自动取消"
      : `默认按主推方案「${selected.name}」开始`;
  }
  return conceptsStatus === "pending"
    ? "风格参考仍在构思，现在批准将按规划的默认风格开始"
    : "将按规划的默认风格开始";
}

/**
 * Compute whether a single drafted feature differs from its original spec feature.
 * Treats clearing a non-empty description as a deliberate change, while keeping an
 * empty title (which falls back to orig.title) from creating a no-op edit on its own.
 */
export function isFeatureDraftModified(draftFeature: Feature, origFeature?: Feature): boolean {
  if (!origFeature) return false;
  const origTitle = origFeature.title.trim();
  const nextTitle = draftFeature.title.trim();
  const origDesc = (origFeature.desc ?? "").trim();
  const nextDesc = (draftFeature.desc ?? "").trim();
  const titleChanged = nextTitle.length > 0 && nextTitle !== origTitle;
  const descChanged = nextDesc !== origDesc;
  return titleChanged || descChanged;
}

/**
 * Build the `plan_approve` submission payload cleanly:
 * - Always carries `plan_run_id`
 * - Distinguishes an explicitly cleared description (`desc: ""`) from an untouched description (omits `desc`)
 */
export function buildPlanApprovalSubmission(
  runId: string,
  spec: Spec,
  draft: PlanDraftState,
  concepts?: PlanConcept[]
): PlanApprovalSubmission {
  const originalFeaturesMap = new Map((spec.features ?? []).map((f) => [f.id, f]));
  const initialPreset = (() => {
    const p = spec.theme?.preset?.trim().toLowerCase() ?? "";
    return isCatalogThemePreset(p) ? p : "";
  })();

  const editedFeatures: Feature[] = [];
  for (const f of draft.features) {
    const orig = originalFeaturesMap.get(f.id);
    if (!orig || !f.id) continue;
    const origTitle = orig.title.trim();
    const nextTitle = f.title.trim();
    const origDesc = (orig.desc ?? "").trim();
    const nextDesc = (f.desc ?? "").trim();
    const titleChanged = nextTitle.length > 0 && nextTitle !== origTitle;
    const descChanged = nextDesc !== origDesc;
    if (titleChanged || descChanged) {
      const edit: Feature = {
        id: f.id,
        title: nextTitle || origTitle,
      };
      if (descChanged) {
        edit.desc = nextDesc;
      }
      editedFeatures.push(edit);
    }
  }

  const submission: PlanApprovalSubmission = {
    plan_run_id: runId,
  };
  if (editedFeatures.length > 0) {
    submission.edited_features = editedFeatures;
  }
  const conceptId = resolveSelectedConceptId(draft, concepts);
  if (conceptId) {
    // Backend applies the concept's theme + style_direction; no theme_* overrides needed.
    submission.concept_id = conceptId;
    const trimmed = draft.note.trim();
    if (trimmed) submission.message = trimmed;
    return submission;
  }
  if (
    draft.themePreset &&
    isCatalogThemePreset(draft.themePreset) &&
    (draft.themeTouched || draft.themePreset !== initialPreset)
  ) {
    submission.theme_preset = draft.themePreset;
  }
  const initialRadius = spec.theme?.radius?.trim()
    ? normalizeConceptRadius(spec.theme.radius)
    : "";
  const initialFont = spec.theme?.font?.trim()
    ? normalizeConceptFont(spec.theme.font)
    : "";
  const initialDensity = spec.theme?.density?.trim()
    ? normalizeConceptDensity(spec.theme.density)
    : "";
  const nextRadius = draft.themeRadius?.trim()
    ? normalizeConceptRadius(draft.themeRadius)
    : "";
  const nextFont = draft.themeFont?.trim()
    ? normalizeConceptFont(draft.themeFont)
    : "";
  const nextDensity = draft.themeDensity?.trim()
    ? normalizeConceptDensity(draft.themeDensity)
    : "";
  if (nextRadius && (draft.themeTouched || nextRadius !== initialRadius)) {
    submission.theme_radius = nextRadius;
  }
  if (nextFont && (draft.themeTouched || nextFont !== initialFont)) {
    submission.theme_font = nextFont;
  }
  if (nextDensity && (draft.themeTouched || nextDensity !== initialDensity)) {
    submission.theme_density = nextDensity;
  }
  const trimmedNote = draft.note.trim();
  if (trimmedNote) {
    submission.message = trimmedNote;
  }

  return submission;
}

/**
 * Produce an updated snapshot of `spec` reflecting the user's approved edits
 * (feature titles/descriptions and theme tokens) for the frozen「已批准」card.
 */
export function applySubmissionToSpec(
  spec: Spec,
  submission: PlanApprovalSubmission,
  concepts?: PlanConcept[]
): Spec {
  const editById = new Map((submission.edited_features ?? []).map((f) => [f.id, f]));
  const nextFeatures = (spec.features ?? []).map((orig) => {
    const edit = editById.get(orig.id);
    if (!edit) return orig;
    return {
      ...orig,
      title: edit.title?.trim() || orig.title,
      desc: edit.desc !== undefined ? edit.desc : orig.desc,
    };
  });

  let nextTheme = spec.theme;
  let nextUi = spec.ui;
  const concept = submission.concept_id
    ? concepts?.find((c) => c.id === submission.concept_id)
    : undefined;
  if (concept) {
    nextTheme = {
      ...(spec.theme ?? {}),
      ...(concept.theme?.preset ? { accent: undefined } : {}),
      ...(concept.theme ?? {}),
    };
    if (concept.style_direction?.trim()) {
      nextUi = { ...spec.ui, style: concept.style_direction.trim() };
    }
  }
  const hasThemeOverride =
    (submission.theme_preset && isCatalogThemePreset(submission.theme_preset)) ||
    Boolean(submission.theme_radius) ||
    Boolean(submission.theme_font) ||
    Boolean(submission.theme_density);
  if (hasThemeOverride) {
    nextTheme = {
      ...(nextTheme ?? {}),
      ...(submission.theme_preset && isCatalogThemePreset(submission.theme_preset)
        ? { preset: submission.theme_preset, accent: undefined }
        : {}),
      ...(submission.theme_radius ? { radius: submission.theme_radius } : {}),
      ...(submission.theme_font ? { font: submission.theme_font } : {}),
      ...(submission.theme_density ? { density: submission.theme_density } : {}),
    };
  }

  return {
    ...spec,
    features: nextFeatures,
    ui: nextUi,
    ...(nextTheme ? { theme: nextTheme } : {}),
  };
}

/**
 * Live-update `plain_checks` text whenever the user renames a feature title in the Plan Gate editor.
 */
export function deriveLivePlainChecks(
  baseChecks: string[],
  origFeatures: Feature[],
  draftFeatures: Feature[]
): string[] {
  if (baseChecks.length === 0) return [];
  const draftById = new Map(draftFeatures.map((f) => [f.id, f]));
  const replacements: Array<{ orig: string; next: string }> = [];

  for (const orig of origFeatures) {
    const edited = draftById.get(orig.id);
    if (!edited) continue;
    const origTitle = orig.title.trim();
    const nextTitle = edited.title.trim();
    if (origTitle && nextTitle && origTitle !== nextTitle) {
      replacements.push({ orig: origTitle, next: nextTitle });
    }
  }
  if (replacements.length === 0) return baseChecks;

  return baseChecks.map((check, idx) => {
    let updated = check;
    let matched = false;
    for (const { orig, next } of replacements) {
      if (updated.includes(orig)) {
        updated = updated.split(orig).join(next);
        matched = true;
      }
    }
    // Also handle Go's 24-rune truncated feature title inside 「...」 (index 1..3 correspond to features 0..2)
    if (!matched && idx >= 1 && idx - 1 < origFeatures.length) {
      const orig = origFeatures[idx - 1];
      const edited = draftById.get(orig.id);
      const origTitle = orig.title.trim();
      const nextTitle = edited?.title.trim() ?? "";
      if (origTitle && nextTitle && origTitle !== nextTitle) {
        const quoted = updated.match(/「([^」]+)」/);
        if (quoted) {
          const inside = quoted[1].replace(/[….]+$/, "");
          if (inside.length >= 4 && origTitle.startsWith(inside)) {
            const runes = Array.from(nextTitle);
            const capped = runes.length > 24 ? `${runes.slice(0, 23).join("")}…` : nextTitle;
            updated = updated.replace(`「${quoted[1]}」`, `「${capped}」`);
          }
        }
      }
    }
    return updated;
  });
}

function AutoResizeTextarea({
  value,
  onChange,
  disabled,
  placeholder,
  ariaLabel,
}: {
  value: string;
  onChange: (value: string) => void;
  disabled?: boolean;
  placeholder?: string;
  ariaLabel: string;
}) {
  const ref = useRef<HTMLTextAreaElement | null>(null);

  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${el.scrollHeight}px`;
  }, [value]);

  return (
    <textarea
      ref={ref}
      rows={2}
      aria-label={ariaLabel}
      disabled={disabled}
      value={value}
      onChange={(e) => onChange(e.target.value)}
      placeholder={placeholder}
      className="mt-1.5 block w-full resize-none overflow-hidden rounded bg-transparent px-1 py-0.5 text-[11.5px] leading-relaxed text-[var(--color-text-secondary)] placeholder:text-[var(--color-text-muted)]/70 transition-colors hover:bg-white/[0.04] focus:bg-[var(--color-surface-2)] focus:text-[var(--color-text-primary)] focus:outline-none focus:ring-1 focus:ring-[var(--color-accent)] disabled:cursor-default disabled:opacity-75"
    />
  );
}

export function PlanApprovalCard({
  runId,
  spec,
  plainChecks,
  swatch,
  concepts,
  conceptsStatus,
  isActive,
  disabled = false,
  submitting = false,
  variant = "timeline",
  draft: externalDraft,
  onDraftChange,
  onApprove,
  onFocusPlan,
}: PlanApprovalCardProps) {
  const [internalDraft, setInternalDraft] = useState<PlanDraftState>(() =>
    createInitialPlanDraft(runId, spec)
  );
  const [skipAutoPlan, setSkipAutoPlan] = useState<boolean>(() => readSkipAutoPlanPreference());

  useEffect(() => {
    setInternalDraft(createInitialPlanDraft(runId, spec));
  }, [runId, spec]);

  const draft =
    externalDraft && externalDraft.runId === runId ? externalDraft : internalDraft;

  function updateDraft(updater: (prev: PlanDraftState) => PlanDraftState) {
    const next = updater(draft);
    if (onDraftChange) {
      onDraftChange(next);
    } else {
      setInternalDraft(next);
    }
  }

  const originalFeaturesMap = useMemo(
    () => new Map((spec.features ?? []).map((f) => [f.id, f])),
    [spec.features]
  );

  const initialPreset = useMemo(() => {
    const p = spec.theme?.preset?.trim().toLowerCase() ?? "";
    return isCatalogThemePreset(p) ? p : "";
  }, [spec.theme?.preset]);

  const modifiedFeatureCount = useMemo(() => {
    let count = 0;
    for (const f of draft.features) {
      if (isFeatureDraftModified(f, originalFeaturesMap.get(f.id))) {
        count += 1;
      }
    }
    return count;
  }, [draft.features, originalFeaturesMap]);

  const baseChecks = useMemo(() => {
    if (plainChecks.length > 0) return plainChecks;
    return (spec.acceptance_checks ?? []).map((c) => c.desc || c.id).filter(Boolean);
  }, [plainChecks, spec.acceptance_checks]);

  const effectiveChecks = useMemo(
    () => deriveLivePlainChecks(baseChecks, spec.features ?? [], draft.features),
    [baseChecks, spec.features, draft.features]
  );

  const selectedConceptId = resolveSelectedConceptId(draft, concepts);
  const selectedConcept = concepts?.find((c) => c.id === selectedConceptId) ?? null;
  const selectedConceptPreset = selectedConcept?.theme?.preset?.trim().toLowerCase() ?? "";

  const activePresetInfo = useMemo(() => {
    const presetKey = (
      isActive
        ? selectedConceptPreset || draft.themePreset
        : spec.theme?.preset?.trim().toLowerCase() ?? ""
    ).trim();
    if (!presetKey) return null;
    return THEME_PRESET_CATALOG.find((p) => p.name === presetKey) ?? null;
  }, [isActive, selectedConceptPreset, draft.themePreset, spec.theme?.preset]);

  // Respect planned brand accent until user explicitly picks a preset.
  const activeSwatchHex = useMemo(() => {
    if (isActive && selectedConceptPreset) {
      const found = THEME_PRESET_CATALOG.find((p) => p.name === selectedConceptPreset);
      if (found) return found.primary;
    }
    if (isActive && draft.themeTouched && draft.themePreset) {
      const found = THEME_PRESET_CATALOG.find((p) => p.name === draft.themePreset);
      if (found) return found.primary;
    }
    return (
      resolveThemeSwatchColor(spec.theme) ||
      swatch?.primary ||
      activePresetInfo?.primary ||
      "#5b6af0"
    );
  }, [
    isActive,
    selectedConceptPreset,
    draft.themeTouched,
    draft.themePreset,
    spec.theme,
    swatch?.primary,
    activePresetInfo,
  ]);

  const tagline = spec.ui?.tagline?.trim() || spec.summary?.trim() || "";
  const isCanvas = variant === "canvas";
  const controlsDisabled = !isActive || disabled || submitting;

  const initialRadius = spec.theme?.radius?.trim()
    ? normalizeConceptRadius(spec.theme.radius)
    : "";
  const initialFont = spec.theme?.font?.trim()
    ? normalizeConceptFont(spec.theme.font)
    : "";
  const initialDensity = spec.theme?.density?.trim()
    ? normalizeConceptDensity(spec.theme.density)
    : "";

  const hasChanges =
    modifiedFeatureCount > 0 ||
    (draft.themeTouched &&
      (draft.themePreset !== initialPreset ||
        (draft.themeRadius ? normalizeConceptRadius(draft.themeRadius) : "") !== initialRadius ||
        (draft.themeFont ? normalizeConceptFont(draft.themeFont) : "") !== initialFont ||
        (draft.themeDensity ? normalizeConceptDensity(draft.themeDensity) : "") !==
          initialDensity)) ||
    draft.customPalette ||
    Boolean(selectedConceptId && selectedConceptId !== "c1") ||
    Boolean(draft.note.trim());

  // Picking a concept (or the planner default card, id "") drops any custom palette override.
  function handleSelectConcept(conceptId: string) {
    const initial = createInitialPlanDraft(runId, spec);
    updateDraft((prev) => ({
      ...prev,
      themePreset: initial.themePreset,
      themeRadius: initial.themeRadius,
      themeFont: initial.themeFont,
      themeDensity: initial.themeDensity,
      themeTouched: false,
      conceptId,
      customPalette: false,
    }));
  }

  function handleSelectPreset(presetName: string) {
    updateDraft((prev) => ({
      ...prev,
      themePreset: presetName,
      themeTouched: true,
      conceptId: "",
      customPalette: true,
    }));
  }

  function handleToggleSkipAutoPlan() {
    const next = !skipAutoPlan;
    setSkipAutoPlan(next);
    try {
      if (next) {
        localStorage.setItem(SKIP_AUTO_PLAN_STORAGE_KEY, "1");
      } else {
        localStorage.removeItem(SKIP_AUTO_PLAN_STORAGE_KEY);
      }
    } catch {
      // Ignore storage errors in private browsing mode
    }
  }

  function handleFeatureChange(id: string, field: "title" | "desc", value: string) {
    updateDraft((prev) => ({
      ...prev,
      features: prev.features.map((f) => (f.id === id ? { ...f, [field]: value } : f)),
    }));
  }

  function handleResetDraft() {
    const fresh = createInitialPlanDraft(runId, spec);
    if (onDraftChange) {
      onDraftChange(fresh);
    } else {
      setInternalDraft(fresh);
    }
  }

  function handleSubmitApprove() {
    if (controlsDisabled) return;
    const submission = buildPlanApprovalSubmission(runId, spec, draft, concepts);
    onApprove(submission);
  }

  // Left chat sidebar: crisp compact summary card ONLY (never duplicate the giant editor!)
  if (!isCanvas) {
    const displayFeatures = isActive ? draft.features : spec.features ?? [];
    const themeLabel =
      (isActive && selectedConcept?.name) ||
      activePresetInfo?.label ||
      spec.theme?.preset?.trim() ||
      "";
    const dataCount = spec.data?.length ?? 0;

    return (
      <div
        data-plan-gate-card=""
        data-variant="timeline"
        className={`rounded-xl border p-3 transition-colors ${
          isActive
            ? "border-[var(--color-accent-border)] bg-[var(--color-surface-1)] shadow-md"
            : "border-[var(--color-border-subtle)] bg-[var(--color-surface-1)]"
        }`}
      >
        <div className="flex items-center justify-between gap-2">
          <div className="flex min-w-0 items-center gap-1.5">
            <span
              className="h-2.5 w-2.5 shrink-0 rounded-full ring-1 ring-white/25"
              style={{ backgroundColor: activeSwatchHex }}
              title={themeLabel ? `主题：${themeLabel}` : "主题配色"}
              aria-hidden="true"
            />
            <h3
              className="truncate text-[13px] font-semibold text-[var(--color-text-primary)]"
              title={spec.app_name || "未命名应用"}
            >
              {spec.app_name || "未命名应用"}
            </h3>
          </div>

          {isActive ? (
            <span className="inline-flex shrink-0 items-center gap-1 rounded-full border border-[var(--color-accent-border)] bg-[var(--color-accent-soft)] px-2 py-0.5 text-[10.5px] font-medium text-[var(--color-accent-text)]">
              等待确认方案
            </span>
          ) : (
            <span className="inline-flex shrink-0 items-center gap-1 rounded-full bg-emerald-500/15 px-2 py-0.5 text-[10.5px] font-medium text-emerald-300">
              <Check className="h-2.5 w-2.5" aria-hidden="true" />
              已批准
            </span>
          )}
        </div>

        <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-[11px] tabular-nums text-[var(--color-text-muted)]">
          <span>{displayFeatures.length} 项功能</span>
          {dataCount > 0 && (
            <>
              <span>·</span>
              <span>{dataCount} 个数据表</span>
            </>
          )}
          {themeLabel && (
            <>
              <span>·</span>
              <span className="text-[var(--color-text-secondary)]">{themeLabel}</span>
            </>
          )}
          {isActive && hasChanges && (
            <span className="rounded bg-[var(--color-accent-soft)] px-1.5 py-0.2 text-[10px] font-medium text-[var(--color-accent-text)]">
              已微调
            </span>
          )}
        </div>

        {!isActive && displayFeatures.length > 0 && (
          <div className="mt-2 flex flex-wrap gap-1">
            {displayFeatures.slice(0, 5).map((feat, idx) => (
              <span
                key={feat.id || idx}
                className="max-w-full truncate rounded-md border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] px-1.5 py-0.5 text-[10.5px] text-[var(--color-text-secondary)]"
                title={feat.title}
              >
                {feat.title}
              </span>
            ))}
          </div>
        )}

        {isActive && (
          <div className="mt-2.5 flex items-center justify-between gap-2 border-t border-[var(--color-border-subtle)] pt-2">
            <span className="truncate text-[11px] text-[var(--color-text-muted)]">
              在右侧画布审阅与微调方案
            </span>
            <button
              type="button"
              onClick={() => onFocusPlan?.()}
              className="inline-flex shrink-0 items-center gap-1 rounded-lg border border-[var(--color-accent-border)] bg-[var(--color-accent-soft)] px-2.5 py-1 text-[11px] font-medium text-[var(--color-accent-text)] transition-colors hover:bg-[var(--color-accent)]/25 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
            >
              <span>查看并编辑计划</span>
              <ArrowRight className="h-3 w-3" aria-hidden="true" />
            </button>
          </div>
        )}
      </div>
    );
  }

  // Right main stage: Full interactive Plan Gate editor with sticky top CTA above the fold
  return (
    <div data-plan-gate-card="" data-variant="canvas" className="min-h-full">
      {/* Sticky Top Action Header — pins primary「批准并开始构建」CTA above the fold */}
      <div className="sticky top-0 z-20 border-b border-[var(--color-border-subtle)] bg-[var(--color-surface-1)]/95 px-6 py-3.5 backdrop-blur-sm sm:px-8">
        <div className="mx-auto flex w-full max-w-3xl flex-wrap items-center justify-between gap-3">
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-2">
              <span
                className="h-3 w-3 shrink-0 rounded-full ring-1 ring-white/25"
                style={{ backgroundColor: activeSwatchHex }}
                aria-hidden="true"
              />
              <h3 className="truncate text-lg font-semibold tracking-tight text-[var(--color-text-primary)]">
                {spec.app_name || "未命名应用"}
              </h3>
              {activePresetInfo && (
                <span className="rounded-full border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2 py-0.5 text-[10.5px] font-medium text-[var(--color-text-secondary)]">
                  {activePresetInfo.label}
                </span>
              )}
              {!isActive && (
                <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/15 px-2 py-0.5 text-[10.5px] font-medium text-emerald-300">
                  <Check className="h-2.5 w-2.5" aria-hidden="true" />
                  已批准
                </span>
              )}
            </div>
            {tagline && (
              <p className="mt-1 line-clamp-1 text-xs text-[var(--color-text-secondary)]">
                {tagline}
              </p>
            )}
          </div>

          {isActive && (
            <div className="flex shrink-0 items-center gap-2">
              {hasChanges && (
                <button
                  type="button"
                  disabled={controlsDisabled}
                  onClick={handleResetDraft}
                  className="inline-flex items-center gap-1 rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-2.5 py-2 text-xs font-medium text-[var(--color-text-secondary)] transition-colors hover:bg-[var(--color-surface-3)] hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] disabled:opacity-40"
                >
                  <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />
                  还原
                </button>
              )}
              <button
                type="button"
                disabled={controlsDisabled}
                onClick={handleSubmitApprove}
                className="btn-primary h-8 rounded-lg px-4 text-xs"
              >
                {submitting ? (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                ) : (
                  <Play className="h-3.5 w-3.5 fill-current" aria-hidden="true" />
                )}
                批准并开始构建
              </button>
            </div>
          )}
        </div>
        {isActive && (
          <p
            data-approval-outcome=""
            className="mx-auto mt-1.5 w-full max-w-3xl truncate text-right text-[11px] text-[var(--color-text-muted)]"
          >
            {describeApprovalOutcome(draft, concepts, conceptsStatus)}
          </p>
        )}
      </div>

      {/* Main Editor Body */}
      <div className="mx-auto w-full max-w-3xl space-y-6 px-6 py-6 sm:px-8">
        {spec.ui?.tagline?.trim() &&
          spec.summary?.trim() &&
          spec.ui.tagline.trim() !== spec.summary.trim() && (
            <p className="text-xs leading-relaxed text-[var(--color-text-secondary)]">
              {spec.summary.trim()}
            </p>
          )}

        {/* Honest AI style concepts (async images) + custom palette override */}
        <DesignConceptCards
          spec={spec}
          concepts={concepts}
          conceptsStatus={conceptsStatus}
          selectedConceptId={selectedConceptId}
          customPreset={draft.customPalette ? draft.themePreset : ""}
          disabled={controlsDisabled}
          onSelectConcept={handleSelectConcept}
          onSelectPreset={handleSelectPreset}
        />

        {/* Editable Feature List (Inline Title + Auto-Expanding Textarea Desc) */}
        {draft.features.length > 0 && (
          <section className="space-y-3">
            <div className="flex items-center justify-between gap-2">
              <div className="inline-flex items-center gap-1.5 text-xs font-semibold text-[var(--color-text-primary)]">
                <Layers className="h-3.5 w-3.5 text-[var(--color-accent-text)]" aria-hidden="true" />
                <span>核心功能清单</span>
                {isActive && (
                  <span className="inline-flex items-center gap-0.5 text-[10.5px] font-normal text-[var(--color-text-muted)]">
                    <Pencil className="h-2.5 w-2.5" aria-hidden="true" />
                    可直接微调标题与说明
                  </span>
                )}
              </div>
              <span className="font-mono text-[11px] tabular-nums text-[var(--color-text-muted)]">
                {draft.features.length} 项
              </span>
            </div>

            <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
              {draft.features.map((feat, idx) => {
                const orig = originalFeaturesMap.get(feat.id);
                const isModified = isFeatureDraftModified(feat, orig);

                return (
                  <div
                    key={feat.id || idx}
                    className={`rounded-xl border p-3 transition-colors ${
                      isModified
                        ? "border-[var(--color-accent-border)] bg-[var(--color-accent-soft)]/35"
                        : "border-[var(--color-border-subtle)] bg-[var(--color-surface-0)]/80"
                    }`}
                  >
                    <div className="flex items-center gap-2">
                      <code
                        translate="no"
                        className="shrink-0 rounded bg-[var(--color-surface-2)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--color-accent-text)]"
                      >
                        {feat.id || `F${idx + 1}`}
                      </code>
                      {isActive ? (
                        <input
                          type="text"
                          aria-label={`功能 ${feat.id} 标题`}
                          disabled={controlsDisabled}
                          value={feat.title}
                          onChange={(e) => handleFeatureChange(feat.id, "title", e.target.value)}
                          placeholder={orig?.title || "功能名称"}
                          className="min-w-0 flex-1 rounded bg-transparent px-1 py-0.5 text-xs font-medium text-[var(--color-text-primary)] placeholder:text-[var(--color-text-muted)] transition-colors hover:bg-white/[0.04] focus:bg-[var(--color-surface-2)] focus:outline-none focus:ring-1 focus:ring-[var(--color-accent)]"
                        />
                      ) : (
                        <span className="truncate text-xs font-medium text-[var(--color-text-primary)]">
                          {feat.title}
                        </span>
                      )}
                    </div>

                    {isActive ? (
                      <AutoResizeTextarea
                        ariaLabel={`功能 ${feat.id} 说明`}
                        disabled={controlsDisabled}
                        value={feat.desc ?? ""}
                        onChange={(val) => handleFeatureChange(feat.id, "desc", val)}
                        placeholder="补充功能说明（可选）…"
                      />
                    ) : (
                      feat.desc && (
                        <p className="mt-1.5 text-[11.5px] leading-relaxed text-[var(--color-text-secondary)]">
                          {feat.desc}
                        </p>
                      )
                    )}
                  </div>
                );
              })}
            </div>
          </section>
        )}

        {/* Human-Readable Data Collections */}
        {spec.data && spec.data.length > 0 && (
          <section className="space-y-2.5">
            <div className="flex items-center justify-between gap-2">
              <div className="inline-flex items-center gap-1.5 text-xs font-semibold text-[var(--color-text-primary)]">
                <Database className="h-3.5 w-3.5 text-emerald-400" aria-hidden="true" />
                <span>数据集合</span>
              </div>
              <span className="font-mono text-[11px] tabular-nums text-[var(--color-text-muted)]">
                {spec.data.length} 个表
              </span>
            </div>
            <div className="overflow-hidden rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)]">
              <div className="divide-y divide-[var(--color-border-subtle)]">
                {spec.data.map((coll, idx) => {
                  const fieldsHint = formatCollectionFields(coll.fields);
                  return (
                    <div
                      key={coll.collection || idx}
                      className="flex flex-col gap-1 px-3.5 py-2.5 text-xs sm:flex-row sm:items-baseline sm:gap-3"
                    >
                      <code
                        translate="no"
                        className="w-36 shrink-0 font-mono text-[11.5px] font-medium text-[var(--color-text-primary)]"
                      >
                        {coll.collection}
                      </code>
                      <span className="min-w-0 flex-1 leading-relaxed text-[var(--color-text-secondary)]">
                        {fieldsHint || "自动推导字段"}
                      </span>
                    </div>
                  );
                })}
              </div>
            </div>
          </section>
        )}

        {/* Plain-Chinese Automatic Browser Verification Checks (updates live on feature edits) */}
        {effectiveChecks.length > 0 && (
          <section className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] p-4">
            <div className="flex items-center justify-between gap-2">
              <h4 className="inline-flex items-center gap-1.5 text-xs font-semibold text-[var(--color-text-primary)]">
                <ShieldCheck className="h-3.5 w-3.5 text-emerald-400" aria-hidden="true" />
                <span>浏览器将自动验证</span>
              </h4>
              <span className="font-mono text-[10.5px] tabular-nums text-[var(--color-text-muted)]">
                {effectiveChecks.length} 项
              </span>
            </div>
            <ul className="mt-2.5 space-y-1.5">
              {effectiveChecks.map((item, idx) => (
                <li
                  key={idx}
                  className="flex items-start gap-2 text-xs leading-relaxed text-[var(--color-text-secondary)]"
                >
                  <CheckCircle2
                    className="mt-0.5 h-3.5 w-3.5 shrink-0 text-emerald-400/80"
                    aria-hidden="true"
                  />
                  <span>{item}</span>
                </li>
              ))}
            </ul>
          </section>
        )}

        {/* Optional Engineer Note */}
        {isActive && (
          <section className="space-y-2.5 border-t border-[var(--color-border-subtle)] pt-4">
            <div className="inline-flex items-center gap-1.5 text-xs font-medium text-[var(--color-text-secondary)]">
              <ClipboardCheck className="h-3.5 w-3.5 text-[var(--color-accent-text)]" aria-hidden="true" />
              <span>补充要求或调整方向</span>
            </div>
            <input
              type="text"
              aria-label="补充要求或调整方向"
              disabled={controlsDisabled}
              value={draft.note}
              onChange={(e) => updateDraft((prev) => ({ ...prev, note: e.target.value }))}
              placeholder="想调整风格、增减细节？在这里补充一句，例如「背景更明亮一些」「加一个排行榜」…"
              className="w-full rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] px-3 py-2 text-xs text-[var(--color-text-primary)] placeholder:text-[var(--color-text-muted)] transition-colors focus:border-[var(--color-border-focus)] focus:outline-none focus:ring-1 focus:ring-[var(--color-accent)] disabled:opacity-50"
            />
            <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
              <p className="text-[11px] text-[var(--color-text-muted)]">
                {hasChanges
                  ? "已记录微调，点击上方「批准并开始构建」立即生效"
                  : "如需大幅调整方向，可在左侧输入框发送修改意见重新规划"}
              </p>
              <button
                type="button"
                onClick={handleToggleSkipAutoPlan}
                className="text-[11px] text-[var(--color-text-muted)] underline decoration-white/15 underline-offset-4 transition-colors hover:text-[var(--color-text-secondary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
              >
                {skipAutoPlan
                  ? "已设为以后直接构建（点此恢复方案确认）"
                  : "以后跳过方案确认，直接构建"}
              </button>
            </div>
          </section>
        )}
      </div>
    </div>
  );
}
